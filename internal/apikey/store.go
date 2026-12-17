// Package apikey implements API key management for the J-Box panel:
// persistent key/group storage on top of the storage.Store KV table,
// permission-group RBAC, per-key rate limiting, invalid-credential IP
// throttling and an in-memory + KV-backed audit trail.
//
// Plaintext tokens are NEVER persisted: only the SHA-256 hex digest of the
// issued secret is stored, and the secret itself is returned exactly once
// (on create and on rotate).
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

// KV keys used for persistence inside storage.Store (kv_storage table).
const (
	KVKeyKeys   = "apikey_keys"
	KVKeyGroups = "apikey_groups"
	KVKeyAudit  = "apikey_audit"
)

const (
	// TokenPrefix prefixes every issued secret so credentials are greppable
	// and easily distinguishable from panel session cookies.
	TokenPrefix = "jbx_"
	// TokenBytes is the number of random bytes mixed into a secret.
	TokenBytes = 32
	// prefixLen is how much of the secret is kept as the public identifier.
	prefixLen = 12

	// MaxKeys and MaxGroups bound the number of persisted entities.
	MaxKeys   = 256
	MaxGroups = 64

	// DefaultRateLimitPerMin is applied when a key does not configure one.
	DefaultRateLimitPerMin = 120

	maxNameLen = 64
)

// Sentinel errors returned by the store; the HTTP layer maps them to codes.
var (
	ErrNotFound = errors.New("apikey: not found")
	ErrConflict = errors.New("apikey: already exists")
	ErrInvalid  = errors.New("apikey: invalid input")
	ErrLimit    = errors.New("apikey: limit reached")
)

// knownModules mirrors the panel's module registry (see Modules()).
var knownModules = []string{
	"overview", "proxies", "routes", "connections", "logs", "subscriptions",
	"groups", "routing", "clients", "chain", "share", "client_apps", "dns",
	"panel", "kernel", "backup",
}

var knownModuleSet = func() map[string]bool {
	m := make(map[string]bool, len(knownModules))
	for _, id := range knownModules {
		m[id] = true
	}
	return m
}()

// Key is a persisted API key record. KeyHash is the SHA-256 hex digest of the
// plaintext secret and is the only credential material ever written to disk.
type Key struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Prefix          string   `json:"prefix"`
	KeyHash         string   `json:"keyHash"`
	GroupID         string   `json:"groupId,omitempty"`
	Scopes          []string `json:"scopes"`
	Enabled         bool     `json:"enabled"`
	RateLimitPerMin int      `json:"rateLimitPerMin"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
	LastUsedAt      string   `json:"lastUsedAt,omitempty"`
	ExpiresAt       string   `json:"expiresAt,omitempty"`
}

// expiredAt reports whether the key has an expiry in the past. An empty or
// unparsable expiry means "never expires".
func (k *Key) expiredAt(now time.Time) bool {
	raw := strings.TrimSpace(k.ExpiresAt)
	if raw == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return false
	}
	return now.After(t)
}

// Group is a permission group: a reusable bundle of scopes that keys inherit.
type Group struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Scopes      []string `json:"scopes"`
	Permissions []string `json:"permissions"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
}

// KeyDTO is the redacted, API-facing view of a Key. It never carries the hash
// or the plaintext secret. Both `prefix` and `keyPrefix` are emitted because
// the panel frontend reads `keyPrefix` while the API contract documents
// `prefix`.
type KeyDTO struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	KeyName         string            `json:"keyName"`
	Prefix          string            `json:"prefix"`
	KeyPrefix       string            `json:"keyPrefix"`
	GroupID         string            `json:"groupId"`
	GroupName       string            `json:"groupName"`
	Scopes          []string          `json:"scopes"`
	Modules         map[string]string `json:"modules"`
	AccessMode      string            `json:"accessMode"`
	Enabled         bool              `json:"enabled"`
	RateLimitPerMin int               `json:"rateLimitPerMin"`
	CreatedAt       string            `json:"createdAt"`
	UpdatedAt       string            `json:"updatedAt"`
	LastUsedAt      string            `json:"lastUsedAt"`
	ExpiresAt       string            `json:"expiresAt"`
	Expired         bool              `json:"expired"`
}

// GroupDTO is the API-facing view of a Group plus its bound key count.
type GroupDTO struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Scopes      []string `json:"scopes"`
	Permissions []string `json:"permissions"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
	KeyCount    int      `json:"keyCount"`
}

// Store persists keys and groups in the storage KV table and keeps an
// in-memory index (including a hash → key lookup for authentication).
type Store struct {
	kv *storage.Store

	mu     sync.RWMutex
	keys   map[string]*Key
	byHash map[string]*Key
	groups map[string]*Group

	// lastTouchPersist throttles LastUsedAt write-back so hot keys do not
	// rewrite the whole key set on every request.
	lastTouch map[string]time.Time
}

// NewStore loads (or initialises) the API key store.
func NewStore(kv *storage.Store) (*Store, error) {
	if kv == nil {
		return nil, errors.New("apikey: nil storage")
	}
	s := &Store{
		kv:        kv,
		keys:      map[string]*Key{},
		byHash:    map[string]*Key{},
		groups:    map[string]*Group{},
		lastTouch: map[string]time.Time{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	raw, ok, err := s.kv.GetKV(KVKeyKeys)
	if err != nil {
		return fmt.Errorf("apikey: read keys: %w", err)
	}
	if ok && strings.TrimSpace(raw) != "" {
		var keys []Key
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			return fmt.Errorf("apikey: decode keys: %w", err)
		}
		for i := range keys {
			k := keys[i]
			if k.ID == "" {
				continue
			}
			if k.Scopes == nil {
				k.Scopes = []string{}
			}
			cp := k
			s.keys[k.ID] = &cp
			if k.KeyHash != "" {
				s.byHash[k.KeyHash] = &cp
			}
		}
	}
	raw, ok, err = s.kv.GetKV(KVKeyGroups)
	if err != nil {
		return fmt.Errorf("apikey: read groups: %w", err)
	}
	if ok && strings.TrimSpace(raw) != "" {
		var groups []Group
		if err := json.Unmarshal([]byte(raw), &groups); err != nil {
			return fmt.Errorf("apikey: decode groups: %w", err)
		}
		for i := range groups {
			g := groups[i]
			if g.ID == "" {
				continue
			}
			if g.Scopes == nil {
				g.Scopes = []string{}
			}
			if g.Permissions == nil {
				g.Permissions = []string{}
			}
			cp := g
			s.groups[g.ID] = &cp
		}
	}
	return nil
}

// persistKeysLocked writes the key set to KV. Callers must hold s.mu.
func (s *Store) persistKeysLocked() error {
	out := make([]Key, 0, len(s.keys))
	for _, k := range s.keys {
		out = append(out, *k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	buf, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("apikey: encode keys: %w", err)
	}
	return s.kv.SetKV(KVKeyKeys, string(buf))
}

// persistGroupsLocked writes the group set to KV. Callers must hold s.mu.
func (s *Store) persistGroupsLocked() error {
	out := make([]Group, 0, len(s.groups))
	for _, g := range s.groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	buf, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("apikey: encode groups: %w", err)
	}
	return s.kv.SetKV(KVKeyGroups, string(buf))
}

// ---------- token material ----------

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("apikey: entropy: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func newID(prefix string) (string, error) {
	raw, err := randomHex(8)
	if err != nil {
		return "", err
	}
	return prefix + raw, nil
}

// generateSecret returns (plaintext, prefix, sha256-hex).
func generateSecret() (secret, prefix, hash string, err error) {
	raw, err := randomHex(TokenBytes)
	if err != nil {
		return "", "", "", err
	}
	secret = TokenPrefix + raw
	sum := sha256.Sum256([]byte(secret))
	hash = hex.EncodeToString(sum[:])
	prefix = secret
	if len(prefix) > prefixLen {
		prefix = prefix[:prefixLen]
	}
	return secret, prefix, hash, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ---------- validation & scope helpers ----------

// ValidateEntityName enforces the same name rules used by the panel for keys
// and groups: trimmed, 1..64 characters, no control characters.
func ValidateEntityName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if len([]rune(trimmed)) > maxNameLen {
		return "", fmt.Errorf("%w: name must be at most %d characters", ErrInvalid, maxNameLen)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: name contains control characters", ErrInvalid)
		}
	}
	return trimmed, nil
}

// splitScope splits "module:action" into its parts. A bare action yields an
// empty module, meaning "all modules".
func splitScope(scope string) (module, action string) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if i := strings.IndexByte(scope, ':'); i >= 0 {
		return scope[:i], scope[i+1:]
	}
	return "", scope
}

func validAction(action string) bool {
	switch action {
	case "read", "write", "admin":
		return true
	}
	return false
}

// NormalizeScopes trims, lowercases, validates and dedupes a scope list.
func NormalizeScopes(scopes []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		scope := strings.ToLower(strings.TrimSpace(raw))
		if scope == "" {
			continue
		}
		module, action := splitScope(scope)
		if !validAction(action) {
			return nil, fmt.Errorf("%w: unknown scope action in %q", ErrInvalid, raw)
		}
		if module != "" && !knownModuleSet[module] {
			return nil, fmt.Errorf("%w: unknown scope module in %q", ErrInvalid, raw)
		}
		scope = action
		if module != "" {
			scope = module + ":" + action
		}
		if seen[scope] {
			continue
		}
		seen[scope] = true
		out = append(out, scope)
	}
	sort.Strings(out)
	return out, nil
}

// scopeSatisfies reports whether granted scopes allow the required scope.
// A global action (read/write/admin with no module) applies to every module;
// write implies read and admin implies everything.
func scopeSatisfies(granted []string, required string) bool {
	reqModule, reqAction := splitScope(required)
	if reqAction == "" {
		return true
	}
	for _, g := range granted {
		gModule, gAction := splitScope(g)
		if gModule != "" && gModule != reqModule {
			continue
		}
		switch gAction {
		case "admin":
			return true
		case "write":
			if reqAction == "read" || reqAction == "write" {
				return true
			}
		case "read":
			if reqAction == "read" {
				return true
			}
		}
	}
	return false
}

// HasScope reports whether the principal satisfies scope.
func HasScope(p *Principal, scope string) bool {
	if p == nil {
		return false
	}
	return scopeSatisfies(p.Scopes, scope)
}

// HasAnyScope reports whether the principal satisfies at least one scope.
func HasAnyScope(p *Principal, scopes ...string) bool {
	for _, s := range scopes {
		if HasScope(p, s) {
			return true
		}
	}
	return false
}

// accessModeFor renders the panel's coarse access label.
func accessModeFor(scopes []string) string {
	for _, s := range scopes {
		_, action := splitScope(s)
		if action == "write" || action == "admin" {
			return "read_write"
		}
	}
	return "read_only"
}

// modulesFor maps scopes onto the panel's module → access dictionary.
func modulesFor(scopes []string) map[string]string {
	out := map[string]string{}
	for _, s := range scopes {
		module, action := splitScope(s)
		if module == "" {
			module = "all"
		}
		switch action {
		case "admin":
			out[module] = "admin"
		case "write":
			if out[module] != "admin" {
				out[module] = "write"
			}
		case "read":
			if _, ok := out[module]; !ok {
				out[module] = "read"
			}
		}
	}
	return out
}

// mergeScopes unions key scopes with the scopes/permissions of its group.
func mergeScopes(keyScopes, groupScopes, groupPermissions []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(keyScopes)+len(groupScopes)+len(groupPermissions))
	for _, list := range [][]string{keyScopes, groupScopes, groupPermissions} {
		for _, s := range list {
			s = strings.ToLower(strings.TrimSpace(s))
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// ---------- key CRUD ----------

// KeyPatch carries optional field updates; nil means "leave unchanged".
type KeyPatch struct {
	Name            *string   `json:"name"`
	GroupID         *string   `json:"groupId"`
	Scopes          *[]string `json:"scopes"`
	Enabled         *bool     `json:"enabled"`
	RateLimitPerMin *int      `json:"rateLimitPerMin"`
	ExpiresAt       *string   `json:"expiresAt"`
	ExpiresInDays   *int      `json:"expiresInDays"`
}

// CreateKeyInput is the accepted body for POST /api/jbox/api-keys.
type CreateKeyInput struct {
	Name            string   `json:"name"`
	GroupID         string   `json:"groupId"`
	Scopes          []string `json:"scopes"`
	Enabled         *bool    `json:"enabled"`
	RateLimitPerMin int      `json:"rateLimitPerMin"`
	ExpiresAt       string   `json:"expiresAt"`
	ExpiresInDays   int      `json:"expiresInDays"`
}

// GroupInput is the accepted body for creating/updating a group.
type GroupInput struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Scopes      []string `json:"scopes"`
	Permissions []string `json:"permissions"`
}

// toDTO renders a key for API output, redacting the hash.
func (s *Store) toDTOLocked(k *Key, now time.Time) KeyDTO {
	groupName := ""
	var gScopes, gPerms []string
	if k.GroupID != "" {
		if g, ok := s.groups[k.GroupID]; ok {
			groupName = g.Name
			gScopes = g.Scopes
			gPerms = g.Permissions
		}
	}
	effective := mergeScopes(k.Scopes, gScopes, gPerms)
	return KeyDTO{
		ID:              k.ID,
		Name:            k.Name,
		KeyName:         k.Name,
		Prefix:          k.Prefix,
		KeyPrefix:       k.Prefix,
		GroupID:         k.GroupID,
		GroupName:       groupName,
		Scopes:          effective,
		Modules:         modulesFor(effective),
		AccessMode:      accessModeFor(effective),
		Enabled:         k.Enabled,
		RateLimitPerMin: k.RateLimitPerMin,
		CreatedAt:       k.CreatedAt,
		UpdatedAt:       k.UpdatedAt,
		LastUsedAt:      k.LastUsedAt,
		ExpiresAt:       k.ExpiresAt,
		Expired:         k.expiredAt(now),
	}
}

// ListKeys returns every key, redacted, ordered by creation time.
func (s *Store) ListKeys(now time.Time) []KeyDTO {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]KeyDTO, 0, len(s.keys))
	for _, k := range s.keys {
		out = append(out, s.toDTOLocked(k, now))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

// CountKeys returns the number of stored keys.
func (s *Store) CountKeys() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.keys)
}

// GetKey returns a redacted key by id.
func (s *Store) GetKey(id string, now time.Time) (KeyDTO, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.keys[id]
	if !ok {
		return KeyDTO{}, ErrNotFound
	}
	return s.toDTOLocked(k, now), nil
}

// CreateKey persists a new key and returns its DTO plus the one-time secret.
func (s *Store) CreateKey(in CreateKeyInput, now time.Time) (KeyDTO, string, error) {
	name, err := ValidateEntityName(in.Name)
	if err != nil {
		return KeyDTO{}, "", err
	}
	scopes, err := NormalizeScopes(in.Scopes)
	if err != nil {
		return KeyDTO{}, "", err
	}
	rate := in.RateLimitPerMin
	if rate <= 0 {
		rate = DefaultRateLimitPerMin
	}
	expiresAt, err := resolveExpiry(in.ExpiresAt, in.ExpiresInDays, now)
	if err != nil {
		return KeyDTO{}, "", err
	}
	secret, prefix, hash, err := generateSecret()
	if err != nil {
		return KeyDTO{}, "", err
	}
	id, err := newID("key_")
	if err != nil {
		return KeyDTO{}, "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.keys) >= MaxKeys {
		return KeyDTO{}, "", fmt.Errorf("%w: maximum of %d keys reached", ErrLimit, MaxKeys)
	}
	for _, k := range s.keys {
		if strings.EqualFold(k.Name, name) {
			return KeyDTO{}, "", fmt.Errorf("%w: key %q already exists", ErrConflict, name)
		}
	}
	if in.GroupID != "" {
		if _, ok := s.groups[in.GroupID]; !ok {
			return KeyDTO{}, "", fmt.Errorf("%w: group %q not found", ErrInvalid, in.GroupID)
		}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	stamp := now.UTC().Format(time.RFC3339)
	k := &Key{
		ID:              id,
		Name:            name,
		Prefix:          prefix,
		KeyHash:         hash,
		GroupID:         in.GroupID,
		Scopes:          scopes,
		Enabled:         enabled,
		RateLimitPerMin: rate,
		CreatedAt:       stamp,
		UpdatedAt:       stamp,
		ExpiresAt:       expiresAt,
	}
	s.keys[id] = k
	s.byHash[hash] = k
	if err := s.persistKeysLocked(); err != nil {
		delete(s.keys, id)
		delete(s.byHash, hash)
		return KeyDTO{}, "", err
	}
	return s.toDTOLocked(k, now), secret, nil
}

func resolveExpiry(raw string, days int, now time.Time) (string, error) {
	if strings.TrimSpace(raw) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
		if err != nil {
			return "", fmt.Errorf("%w: expiresAt must be RFC3339", ErrInvalid)
		}
		if !t.After(now) {
			return "", fmt.Errorf("%w: expiresAt must be in the future", ErrInvalid)
		}
		return t.UTC().Format(time.RFC3339), nil
	}
	if days > 0 {
		return now.Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339), nil
	}
	if days < 0 {
		return "", fmt.Errorf("%w: expiresInDays must not be negative", ErrInvalid)
	}
	return "", nil
}

// UpdateKey applies a partial update and returns the new DTO.
func (s *Store) UpdateKey(id string, patch KeyPatch, now time.Time) (KeyDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[id]
	if !ok {
		return KeyDTO{}, ErrNotFound
	}
	if patch.Name != nil {
		name, err := ValidateEntityName(*patch.Name)
		if err != nil {
			return KeyDTO{}, err
		}
		for otherID, other := range s.keys {
			if otherID != id && strings.EqualFold(other.Name, name) {
				return KeyDTO{}, fmt.Errorf("%w: key %q already exists", ErrConflict, name)
			}
		}
		k.Name = name
	}
	if patch.GroupID != nil {
		groupID := strings.TrimSpace(*patch.GroupID)
		if groupID != "" {
			if _, ok := s.groups[groupID]; !ok {
				return KeyDTO{}, fmt.Errorf("%w: group %q not found", ErrInvalid, groupID)
			}
		}
		k.GroupID = groupID
	}
	if patch.Scopes != nil {
		scopes, err := NormalizeScopes(*patch.Scopes)
		if err != nil {
			return KeyDTO{}, err
		}
		k.Scopes = scopes
	}
	if patch.Enabled != nil {
		k.Enabled = *patch.Enabled
	}
	if patch.RateLimitPerMin != nil {
		if *patch.RateLimitPerMin <= 0 {
			return KeyDTO{}, fmt.Errorf("%w: rateLimitPerMin must be positive", ErrInvalid)
		}
		k.RateLimitPerMin = *patch.RateLimitPerMin
	}
	if patch.ExpiresAt != nil || patch.ExpiresInDays != nil {
		raw := k.ExpiresAt
		if patch.ExpiresAt != nil {
			raw = *patch.ExpiresAt
		}
		days := 0
		if patch.ExpiresInDays != nil {
			days = *patch.ExpiresInDays
		}
		if patch.ExpiresAt != nil && strings.TrimSpace(*patch.ExpiresAt) == "" && patch.ExpiresInDays == nil {
			k.ExpiresAt = ""
		} else {
			expiresAt, err := resolveExpiry(raw, days, now)
			if err != nil {
				return KeyDTO{}, err
			}
			k.ExpiresAt = expiresAt
		}
	}
	k.UpdatedAt = now.UTC().Format(time.RFC3339)
	if err := s.persistKeysLocked(); err != nil {
		return KeyDTO{}, err
	}
	return s.toDTOLocked(k, now), nil
}

// DeleteKey removes a key permanently.
func (s *Store) DeleteKey(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[id]
	if !ok {
		return ErrNotFound
	}
	delete(s.keys, id)
	if k.KeyHash != "" {
		delete(s.byHash, k.KeyHash)
	}
	delete(s.lastTouch, id)
	return s.persistKeysLocked()
}

// RotateKey issues a fresh secret for an existing key and returns it once.
func (s *Store) RotateKey(id string, now time.Time) (KeyDTO, string, error) {
	secret, prefix, hash, err := generateSecret()
	if err != nil {
		return KeyDTO{}, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[id]
	if !ok {
		return KeyDTO{}, "", ErrNotFound
	}
	if k.KeyHash != "" {
		delete(s.byHash, k.KeyHash)
	}
	k.Prefix = prefix
	k.KeyHash = hash
	k.UpdatedAt = now.UTC().Format(time.RFC3339)
	k.LastUsedAt = ""
	s.byHash[hash] = k
	delete(s.lastTouch, id)
	if err := s.persistKeysLocked(); err != nil {
		return KeyDTO{}, "", err
	}
	return s.toDTOLocked(k, now), secret, nil
}

// DisableAll disables every key and returns how many changed.
func (s *Store) DisableAll(now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stamp := now.UTC().Format(time.RFC3339)
	changed := 0
	for _, k := range s.keys {
		if k.Enabled {
			k.Enabled = false
			k.UpdatedAt = stamp
			changed++
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if err := s.persistKeysLocked(); err != nil {
		return 0, err
	}
	return changed, nil
}

// LookupByToken resolves a plaintext token to its key using a constant-time
// hash comparison.
func (s *Store) LookupByToken(token string) (*Key, error) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return nil, ErrNotFound
	}
	digest := hashToken(token)
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.byHash[digest]
	if !ok {
		return nil, ErrNotFound
	}
	if subtle.ConstantTimeCompare([]byte(k.KeyHash), []byte(digest)) != 1 {
		return nil, ErrNotFound
	}
	cp := *k
	return &cp, nil
}

// TouchLastUsed records key usage, throttling KV write-back per key.
func (s *Store) TouchLastUsed(id string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[id]
	if !ok {
		return
	}
	k.LastUsedAt = now.UTC().Format(time.RFC3339)
	last, seen := s.lastTouch[id]
	if seen && now.Sub(last) < time.Minute {
		return
	}
	s.lastTouch[id] = now
	_ = s.persistKeysLocked()
}

// GroupByID returns a copy of a group.
func (s *Store) GroupByID(id string) (*Group, bool) {
	if strings.TrimSpace(id) == "" {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.groups[id]
	if !ok {
		return nil, false
	}
	cp := *g
	return &cp, true
}

// ---------- group CRUD ----------

// ListGroups returns every group with its bound key count.
func (s *Store) ListGroups() []GroupDTO {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[string]int{}
	for _, k := range s.keys {
		if k.GroupID != "" {
			counts[k.GroupID]++
		}
	}
	out := make([]GroupDTO, 0, len(s.groups))
	for _, g := range s.groups {
		out = append(out, GroupDTO{
			ID:          g.ID,
			Name:        g.Name,
			Description: g.Description,
			Scopes:      append([]string{}, g.Scopes...),
			Permissions: append([]string{}, g.Permissions...),
			CreatedAt:   g.CreatedAt,
			UpdatedAt:   g.UpdatedAt,
			KeyCount:    counts[g.ID],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

// CountGroups returns the number of stored groups.
func (s *Store) CountGroups() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.groups)
}

// GetGroup returns a single group DTO.
func (s *Store) GetGroup(id string) (GroupDTO, error) {
	for _, g := range s.ListGroups() {
		if g.ID == id {
			return g, nil
		}
	}
	return GroupDTO{}, ErrNotFound
}

// CreateGroup persists a new permission group.
func (s *Store) CreateGroup(in GroupInput, now time.Time) (GroupDTO, error) {
	name, err := ValidateEntityName(in.Name)
	if err != nil {
		return GroupDTO{}, err
	}
	scopes, err := NormalizeScopes(in.Scopes)
	if err != nil {
		return GroupDTO{}, err
	}
	perms, err := NormalizeScopes(in.Permissions)
	if err != nil {
		return GroupDTO{}, err
	}
	id, err := newID("grp_")
	if err != nil {
		return GroupDTO{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.groups) >= MaxGroups {
		return GroupDTO{}, fmt.Errorf("%w: maximum of %d groups reached", ErrLimit, MaxGroups)
	}
	for _, g := range s.groups {
		if strings.EqualFold(g.Name, name) {
			return GroupDTO{}, fmt.Errorf("%w: group %q already exists", ErrConflict, name)
		}
	}
	stamp := now.UTC().Format(time.RFC3339)
	g := &Group{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		Scopes:      scopes,
		Permissions: perms,
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
	}
	s.groups[id] = g
	if err := s.persistGroupsLocked(); err != nil {
		delete(s.groups, id)
		return GroupDTO{}, err
	}
	return GroupDTO{
		ID:          g.ID,
		Name:        g.Name,
		Description: g.Description,
		Scopes:      append([]string{}, g.Scopes...),
		Permissions: append([]string{}, g.Permissions...),
		CreatedAt:   g.CreatedAt,
		UpdatedAt:   g.UpdatedAt,
	}, nil
}

// GroupPatch carries optional group updates.
type GroupPatch struct {
	Name        *string   `json:"name"`
	Description *string   `json:"description"`
	Scopes      *[]string `json:"scopes"`
	Permissions *[]string `json:"permissions"`
}

// UpdateGroup applies a partial update to a group.
func (s *Store) UpdateGroup(id string, patch GroupPatch, now time.Time) (GroupDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[id]
	if !ok {
		return GroupDTO{}, ErrNotFound
	}
	if patch.Name != nil {
		name, err := ValidateEntityName(*patch.Name)
		if err != nil {
			return GroupDTO{}, err
		}
		for otherID, other := range s.groups {
			if otherID != id && strings.EqualFold(other.Name, name) {
				return GroupDTO{}, fmt.Errorf("%w: group %q already exists", ErrConflict, name)
			}
		}
		g.Name = name
	}
	if patch.Description != nil {
		g.Description = strings.TrimSpace(*patch.Description)
	}
	if patch.Scopes != nil {
		scopes, err := NormalizeScopes(*patch.Scopes)
		if err != nil {
			return GroupDTO{}, err
		}
		g.Scopes = scopes
	}
	if patch.Permissions != nil {
		perms, err := NormalizeScopes(*patch.Permissions)
		if err != nil {
			return GroupDTO{}, err
		}
		g.Permissions = perms
	}
	g.UpdatedAt = now.UTC().Format(time.RFC3339)
	if err := s.persistGroupsLocked(); err != nil {
		return GroupDTO{}, err
	}
	count := 0
	for _, k := range s.keys {
		if k.GroupID == id {
			count++
		}
	}
	return GroupDTO{
		ID:          g.ID,
		Name:        g.Name,
		Description: g.Description,
		Scopes:      append([]string{}, g.Scopes...),
		Permissions: append([]string{}, g.Permissions...),
		CreatedAt:   g.CreatedAt,
		UpdatedAt:   g.UpdatedAt,
		KeyCount:    count,
	}, nil
}

// DeleteGroup removes a group and unbinds any keys that referenced it.
func (s *Store) DeleteGroup(id string, now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[id]; !ok {
		return 0, ErrNotFound
	}
	delete(s.groups, id)
	stamp := now.UTC().Format(time.RFC3339)
	unbound := 0
	for _, k := range s.keys {
		if k.GroupID == id {
			k.GroupID = ""
			k.UpdatedAt = stamp
			unbound++
		}
	}
	if err := s.persistGroupsLocked(); err != nil {
		return 0, err
	}
	if unbound > 0 {
		if err := s.persistKeysLocked(); err != nil {
			return 0, err
		}
	}
	return unbound, nil
}
