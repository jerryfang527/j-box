package apikey

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Guard tuning constants.
const (
	// InvalidKeyThreshold is the number of consecutive invalid-key attempts
	// from one client IP that triggers a temporary ban.
	InvalidKeyThreshold = 10
	// InvalidKeyBanDuration is how long an offending IP is blocked.
	InvalidKeyBanDuration = 60 * time.Second
	// InvalidKeyWindow is the sliding window for counting invalid attempts.
	InvalidKeyWindow = 5 * time.Minute
	// maxTrackedInvalidIPs bounds the invalid-IP tracker.
	maxTrackedInvalidIPs = 1024
	// maxTrackedRateKeys bounds the per-key limiter map.
	maxTrackedRateKeys = 1024
)

// Auth error reasons surfaced in audit records and API error bodies.
const (
	ReasonMissingKey   = "missing_key"
	ReasonMalformedKey = "malformed_key"
	ReasonInvalidKey   = "invalid_key"
	ReasonDisabled     = "disabled"
	ReasonExpired      = "expired"
	ReasonIPThrottled  = "ip_throttled"
	ReasonRateLimited  = "rate_limited"
	ReasonScopeDenied  = "scope_denied"
)

// Principal is the authenticated API key identity stored in the request
// context by GuardMiddleware.
type Principal struct {
	KeyID      string
	KeyName    string
	KeyPrefix  string
	GroupID    string
	GroupName  string
	Scopes     []string
	AccessMode string
	ExpiresAt  string
	ClientIP   string
}

// AuthError describes why authentication failed. Status maps onto the HTTP
// status the guard should emit.
type AuthError struct {
	Reason     string
	Status     int
	Message    string
	RetryAfter time.Duration
}

func (e *AuthError) Error() string { return e.Message }

func authErr(reason string, status int, msg string) *AuthError {
	return &AuthError{Reason: reason, Status: status, Message: msg}
}

// principalCtxKey is the context key for the authenticated principal.
type principalCtxKey struct{}

// PrincipalFromContext returns the principal injected by GuardMiddleware.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(principalCtxKey{}).(*Principal)
	return p, ok && p != nil
}

// IsAPIKeyContext reports whether the request was authenticated with an API key.
func IsAPIKeyContext(ctx context.Context) bool {
	_, ok := PrincipalFromContext(ctx)
	return ok
}

// RequireScopeInContext enforces a scope against the context principal.
func RequireScopeInContext(ctx context.Context, scope string) error {
	p, ok := PrincipalFromContext(ctx)
	if !ok {
		return authErr(ReasonMissingKey, http.StatusUnauthorized, "API key required")
	}
	if !HasScope(p, scope) {
		return authErr(ReasonScopeDenied, http.StatusForbidden, "API key lacks required scope "+scope)
	}
	return nil
}

// ---------- rate limiters ----------

// slidingWindow is a fixed-capacity timestamp ring used by both limiters.
type slidingWindow struct {
	stamps []time.Time
}

func (w *slidingWindow) allow(now time.Time, limit int, window time.Duration) (bool, time.Duration) {
	cutoff := now.Add(-window)
	kept := w.stamps[:0]
	for _, ts := range w.stamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	w.stamps = kept
	if limit <= 0 {
		return true, 0
	}
	if len(w.stamps) >= limit {
		oldest := w.stamps[0]
		return false, oldest.Add(window).Sub(now)
	}
	w.stamps = append(w.stamps, now)
	return true, 0
}

// KeyRateLimiter enforces per-key request budgets (default 120 req/min).
type KeyRateLimiter struct {
	mu     sync.Mutex
	window map[string]*slidingWindow
	fifo   []string
	// Now is injectable for tests; defaults to time.Now.
	Now func() time.Time
}

// NewKeyRateLimiter creates an empty per-key limiter.
func NewKeyRateLimiter() *KeyRateLimiter {
	return &KeyRateLimiter{window: map[string]*slidingWindow{}, Now: time.Now}
}

func (l *KeyRateLimiter) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Allow records a hit for keyID. It returns whether the request is allowed and,
// when denied, how long until the oldest hit leaves the window.
func (l *KeyRateLimiter) Allow(keyID string, limitPerMin int) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	if limitPerMin <= 0 {
		limitPerMin = DefaultRateLimitPerMin
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.window[keyID]
	if !ok {
		w = &slidingWindow{}
		l.window[keyID] = w
		l.fifo = append(l.fifo, keyID)
		for len(l.fifo) > maxTrackedRateKeys {
			oldest := l.fifo[0]
			l.fifo = l.fifo[1:]
			delete(l.window, oldest)
		}
	}
	return w.allow(now, limitPerMin, time.Minute)
}

// ForgetKey drops limiter state for a key (delete/rotate/disable).
func (l *KeyRateLimiter) ForgetKey(keyID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.window, keyID)
	for i, id := range l.fifo {
		if id == keyID {
			l.fifo = append(l.fifo[:i], l.fifo[i+1:]...)
			break
		}
	}
}

// Reset clears all limiter state.
func (l *KeyRateLimiter) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.window = map[string]*slidingWindow{}
	l.fifo = nil
}

// InvalidIPLimiter bans client IPs that keep presenting invalid credentials:
// InvalidKeyThreshold consecutive failures earn InvalidKeyBanDuration of 429s.
type InvalidIPLimiter struct {
	mu       sync.Mutex
	windows  map[string]*slidingWindow
	bannedTo map[string]time.Time
	fifo     []string
	Now      func() time.Time
}

// NewInvalidIPLimiter creates an empty invalid-credential limiter.
func NewInvalidIPLimiter() *InvalidIPLimiter {
	return &InvalidIPLimiter{
		windows:  map[string]*slidingWindow{},
		bannedTo: map[string]time.Time{},
		Now:      time.Now,
	}
}

func (l *InvalidIPLimiter) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// ClientIP extracts the caller address, preferring proxy headers.
func (l *InvalidIPLimiter) ClientIP(r *http.Request) string {
	return ExtractClientIP(r)
}

// ExtractClientIP resolves the client IP honouring X-Forwarded-For /
// X-Real-IP, then falling back to RemoteAddr.
func ExtractClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for _, p := range parts {
			candidate := NormalizeBucketIP(strings.TrimSpace(p))
			if candidate != "" {
				return candidate
			}
		}
	}
	if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" {
		if candidate := NormalizeBucketIP(xr); candidate != "" {
			return candidate
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return NormalizeBucketIP(host)
}

// NormalizeBucketIP canonicalises an address for bucket keys: IPv6 is
// truncated to its /64 prefix so a single client cannot rotate addresses.
func NormalizeBucketIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	ip := net.ParseIP(raw)
	if ip == nil {
		return raw
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String()
}

// BlockedFor reports whether ip is currently banned and for how long.
func (l *InvalidIPLimiter) BlockedFor(ip string) (time.Duration, bool) {
	if l == nil || ip == "" {
		return 0, false
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.bannedTo[ip]
	if !ok {
		return 0, false
	}
	if until.After(now) {
		return until.Sub(now), true
	}
	delete(l.bannedTo, ip)
	return 0, false
}

// RecordFailure counts one invalid attempt and bans the IP at the threshold.
func (l *InvalidIPLimiter) RecordFailure(ip string) (time.Duration, bool) {
	if l == nil || ip == "" {
		return 0, false
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.bannedTo[ip]; ok && until.After(now) {
		return until.Sub(now), true
	}
	w, ok := l.windows[ip]
	if !ok {
		w = &slidingWindow{}
		l.windows[ip] = w
		l.fifo = append(l.fifo, ip)
		for len(l.fifo) > maxTrackedInvalidIPs {
			oldest := l.fifo[0]
			l.fifo = l.fifo[1:]
			delete(l.windows, oldest)
			delete(l.bannedTo, oldest)
		}
	}
	// Count the attempt, ignoring the boolean (we only care about the count).
	w.allow(now, 1<<30, InvalidKeyWindow)
	if len(w.stamps) >= InvalidKeyThreshold {
		l.bannedTo[ip] = now.Add(InvalidKeyBanDuration)
		w.stamps = w.stamps[:0]
		return InvalidKeyBanDuration, true
	}
	return 0, false
}

// Reset clears a single IP's counters (called after a successful auth).
func (l *InvalidIPLimiter) Reset(ip string) {
	if l == nil || ip == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.windows, ip)
	delete(l.bannedTo, ip)
	for i, k := range l.fifo {
		if k == ip {
			l.fifo = append(l.fifo[:i], l.fifo[i+1:]...)
			break
		}
	}
}

// ---------- guard ----------

// AuthenticateRequest validates the API key on r.
//
// The returned Principal is non-nil only on success. The error is always an
// *AuthError so the HTTP layer can pick a status code.
func (m *Manager) AuthenticateRequest(r *http.Request) (*Principal, bool, error) {
	if m == nil || m.store == nil {
		return nil, false, authErr(ReasonInvalidKey, http.StatusUnauthorized, "API key store unavailable")
	}
	clientIP := ExtractClientIP(r)
	if d, blocked := m.invalidIPs.BlockedFor(clientIP); blocked {
		secs := int(d.Seconds())
		if secs < 1 {
			secs = 1
		}
		e := authErr(ReasonIPThrottled, http.StatusTooManyRequests,
			"too many invalid API key attempts; retry later")
		e.RetryAfter = time.Duration(secs) * time.Second
		return nil, false, e
	}
	token, ok := extractToken(r)
	if !ok {
		return nil, false, authErr(ReasonMissingKey, http.StatusUnauthorized,
			"missing API key (use X-API-Key or Authorization: Bearer)")
	}
	if !strings.HasPrefix(token, TokenPrefix) || len(token) <= len(TokenPrefix) {
		m.invalidIPs.RecordFailure(clientIP)
		return nil, false, authErr(ReasonMalformedKey, http.StatusUnauthorized, "malformed API key")
	}
	key, err := m.store.LookupByToken(token)
	if err != nil {
		m.invalidIPs.RecordFailure(clientIP)
		return nil, false, authErr(ReasonInvalidKey, http.StatusUnauthorized, "invalid API key")
	}
	now := m.now()
	if !key.Enabled {
		return nil, false, authErr(ReasonDisabled, http.StatusForbidden, "API key is disabled")
	}
	if key.expiredAt(now) {
		return nil, false, authErr(ReasonExpired, http.StatusForbidden, "API key has expired")
	}
	groupName := ""
	var gScopes, gPerms []string
	if key.GroupID != "" {
		if g, found := m.store.GroupByID(key.GroupID); found {
			groupName = g.Name
			gScopes = g.Scopes
			gPerms = g.Permissions
		}
	}
	scopes := mergeScopes(key.Scopes, gScopes, gPerms)
	p := &Principal{
		KeyID:      key.ID,
		KeyName:    key.Name,
		KeyPrefix:  key.Prefix,
		GroupID:    key.GroupID,
		GroupName:  groupName,
		Scopes:     scopes,
		AccessMode: accessModeFor(scopes),
		ExpiresAt:  key.ExpiresAt,
		ClientIP:   clientIP,
	}
	m.invalidIPs.Reset(clientIP)
	return p, true, nil
}

// extractToken pulls the credential from X-API-Key or Authorization: Bearer.
func extractToken(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	if raw := strings.TrimSpace(r.Header.Get("X-API-Key")); raw != "" {
		return raw, true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return "", false
	}
	parts := strings.Fields(auth)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return "", false
	}
	return strings.TrimSpace(parts[1]), true
}

// GuardMiddleware authenticates API keys and enforces per-key rate limits.
//
// A request without any API key credential is passed through untouched so the
// panel's cookie-session middleware can still serve the web UI. A request that
// *does* present a key is either authenticated (principal injected into the
// context, audit entry written) or rejected.
func (m *Manager) GuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, present := extractToken(r)
		if !present {
			next.ServeHTTP(w, r)
			return
		}
		principal, ok, err := m.AuthenticateRequest(r)
		if err != nil || !ok {
			m.auditRejection(r, token, err)
			status := http.StatusUnauthorized
			reason := ReasonInvalidKey
			message := "invalid API key"
			if ae, isAuth := err.(*AuthError); isAuth {
				status = ae.Status
				reason = ae.Reason
				message = ae.Message
				if ae.RetryAfter > 0 {
					w.Header().Set("Retry-After", itoa(int(ae.RetryAfter.Seconds())))
				}
			}
			writeAPIError(w, status, strings.ToUpper(reason), message)
			return
		}
		allowed, retry := m.keyLimiter.Allow(principal.KeyID, m.rateLimitFor(principal.KeyID))
		if !allowed {
			secs := int(retry.Seconds())
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", itoa(secs))
			m.audit.RecordRejection(principal.KeyID, principal.KeyName, principal.ClientIP,
				r.Method, r.URL.Path, ReasonRateLimited, http.StatusTooManyRequests)
			writeAPIError(w, http.StatusTooManyRequests, "API_KEY_RATE_LIMITED",
				"API key rate limit exceeded")
			return
		}
		m.store.TouchLastUsed(principal.KeyID, time.Now())
		m.audit.Record(AuditEntry{
			Event:     EventAPIWrite,
			KeyID:     principal.KeyID,
			KeyName:   principal.KeyName,
			GroupID:   principal.GroupID,
			GroupName: principal.GroupName,
			ClientIP:  principal.ClientIP,
			Method:    r.Method,
			Path:      r.URL.Path,
			Status:    http.StatusOK,
		})
		ctx := context.WithValue(r.Context(), principalCtxKey{}, principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// rateLimitFor returns the configured per-minute budget for a key.
func (m *Manager) rateLimitFor(keyID string) int {
	if m == nil || m.store == nil {
		return DefaultRateLimitPerMin
	}
	m.store.mu.RLock()
	defer m.store.mu.RUnlock()
	if k, ok := m.store.keys[keyID]; ok && k.RateLimitPerMin > 0 {
		return k.RateLimitPerMin
	}
	return DefaultRateLimitPerMin
}

// auditRejection records a failed authentication attempt without leaking the
// presented secret.
func (m *Manager) auditRejection(r *http.Request, token string, err error) {
	if m == nil || m.audit == nil {
		return
	}
	reason := ReasonInvalidKey
	status := http.StatusUnauthorized
	if ae, ok := err.(*AuthError); ok {
		reason = ae.Reason
		status = ae.Status
	}
	prefix := ""
	if len(token) > prefixLen {
		prefix = token[:prefixLen]
	}
	m.audit.Record(AuditEntry{
		Event:    EventAPIDenied,
		KeyName:  prefix,
		ClientIP: ExtractClientIP(r),
		Method:   r.Method,
		Path:     r.URL.Path,
		Status:   status,
		Reason:   reason,
		Detail:   reason,
	})
}

// ErrNoPrincipal is returned by RequireScope when no principal is present.
var ErrNoPrincipal = errors.New("apikey: no principal in context")

// RequireScope is the http-facing helper for module handlers.
func RequireScope(r *http.Request, scope string) error {
	if _, ok := PrincipalFromContext(r.Context()); !ok {
		return ErrNoPrincipal
	}
	return RequireScopeInContext(r.Context(), scope)
}
