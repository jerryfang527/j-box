package configapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"jbox/internal/secretseal"
)

// kvCustomServersKey stores the user-managed self-hosted server list as a JSON
// array inside the panel KV store. Sensitive fields are sealed ("v1." payloads)
// whenever Service.Sealer is configured.
const kvCustomServersKey = "__internal_custom_servers"

// CustomServer is a user-managed single (self-hosted) server entry: a LAN/WAN
// relay host the panel can use for self-built subscription delivery or node
// chains. Sensitive fields (Password/Secret/PrivateKey) are sealed at rest.
type CustomServer struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Protocol   string `json:"protocol,omitempty"`
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	Secret     string `json:"secret,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
	Remark     string `json:"remark,omitempty"`
	Enabled    bool   `json:"enabled"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
}

// customServerInput is the request payload; pointer fields let PATCH updates
// touch only the provided keys while omitted keys keep their stored value.
type customServerInput struct {
	Name       *string `json:"name"`
	Host       *string `json:"host"`
	Port       *int    `json:"port"`
	Protocol   *string `json:"protocol"`
	Username   *string `json:"username"`
	Password   *string `json:"password"`
	Secret     *string `json:"secret"`
	PrivateKey *string `json:"privateKey"`
	Remark     *string `json:"remark"`
	Enabled    *bool   `json:"enabled"`
}

// customServerPublic returns a masked copy of srv: sensitive values are never
// returned, only has* boolean flags tell the UI whether one is stored.
func customServerPublic(srv CustomServer) map[string]any {
	return map[string]any{
		"id":            srv.ID,
		"name":          srv.Name,
		"host":          srv.Host,
		"port":          srv.Port,
		"protocol":      srv.Protocol,
		"username":      srv.Username,
		"password":      "",
		"secret":        "",
		"privateKey":    "",
		"hasPassword":   srv.Password != "",
		"hasSecret":     srv.Secret != "",
		"hasPrivateKey": srv.PrivateKey != "",
		"remark":        srv.Remark,
		"enabled":       srv.Enabled,
		"createdAt":     srv.CreatedAt,
		"updatedAt":     srv.UpdatedAt,
	}
}

// decodeCustomServerInput accepts either a bare object or {"server": {...}}.
func decodeCustomServerInput(r *http.Request) (*customServerInput, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, errors.New("empty request body")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	if inner, ok := raw["server"]; ok && len(inner) > 0 && inner[0] == '{' {
		body = inner
	}
	var in customServerInput
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	return &in, nil
}

// sealServerSecrets seals Password/Secret/PrivateKey at rest when a Sealer is
// configured. Already-sealed values are left untouched; empty values stay empty.
func (s *Service) sealServerSecrets(srv *CustomServer) error {
	if s.Sealer == nil {
		return nil
	}
	for _, ptr := range []*string{&srv.Password, &srv.Secret, &srv.PrivateKey} {
		v := strings.TrimSpace(*ptr)
		if v == "" || secretseal.IsSealed(v) {
			*ptr = v
			continue
		}
		sealed, err := s.Sealer.Seal(v)
		if err != nil {
			return err
		}
		*ptr = sealed
	}
	return nil
}

// applyCustomServerInput merges non-nil input fields into srv. For sensitive
// fields an empty string, the scrub mask "***" or an already-sealed payload
// means "keep the stored value" so a masked GET → PUT round trip never erases
// a credential.
func applyCustomServerInput(srv *CustomServer, in *customServerInput) {
	if in == nil {
		return
	}
	if in.Name != nil {
		srv.Name = strings.TrimSpace(*in.Name)
	}
	if in.Host != nil {
		srv.Host = strings.TrimSpace(*in.Host)
	}
	if in.Port != nil {
		srv.Port = *in.Port
	}
	if in.Protocol != nil {
		srv.Protocol = strings.TrimSpace(*in.Protocol)
	}
	if in.Username != nil {
		srv.Username = strings.TrimSpace(*in.Username)
	}
	if in.Remark != nil {
		srv.Remark = strings.TrimSpace(*in.Remark)
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	applySecret := func(dst *string, src *string) {
		if src == nil {
			return
		}
		v := strings.TrimSpace(*src)
		if v == "" || v == "***" || secretseal.IsSealed(v) {
			return
		}
		*dst = v
	}
	applySecret(&srv.Password, in.Password)
	applySecret(&srv.Secret, in.Secret)
	applySecret(&srv.PrivateKey, in.PrivateKey)
}

func validateCustomServer(srv *CustomServer) error {
	if strings.TrimSpace(srv.Host) == "" {
		return errors.New("host is required")
	}
	if srv.Port < 0 || srv.Port > 65535 {
		return errors.New("port must be between 0 and 65535")
	}
	return nil
}

func (s *Service) loadCustomServers() ([]CustomServer, error) {
	raw, ok, err := s.store.GetKV(kvCustomServersKey)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return []CustomServer{}, nil
	}
	var list []CustomServer
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	if list == nil {
		list = []CustomServer{}
	}
	return list, nil
}

func (s *Service) saveCustomServers(list []CustomServer) error {
	if list == nil {
		list = []CustomServer{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return s.store.SetKV(kvCustomServersKey, string(b))
}

// HandleServers serves GET/POST /api/jbox/servers.
//
// GET  → {"servers": [...masked...], "count": n}
// POST → create a custom server, returns 201 {"ok":true,"server":{...masked...}}
func (s *Service) HandleServers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.serversMu.Lock()
		defer s.serversMu.Unlock()
		list, err := s.loadCustomServers()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		out := make([]map[string]any, 0, len(list))
		for _, srv := range list {
			out = append(out, customServerPublic(srv))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"servers": out,
			"count":   len(out),
		})
	case http.MethodPost:
		in, err := decodeCustomServerInput(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		s.serversMu.Lock()
		defer s.serversMu.Unlock()
		list, err := s.loadCustomServers()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		now := time.Now().UTC().Format(time.RFC3339)
		srv := CustomServer{
			ID:        uuid.NewString(),
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		}
		applyCustomServerInput(&srv, in)
		if srv.Name == "" {
			srv.Name = srv.Host
		}
		if err := validateCustomServer(&srv); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := s.sealServerSecrets(&srv); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		list = append(list, srv)
		if err := s.saveCustomServers(list); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"ok":     true,
			"server": customServerPublic(srv),
		})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

// HandleServerByID serves GET/PUT/PATCH/DELETE /api/jbox/servers/{id}.
// Responses always mask sensitive fields; a GET can never reveal a stored
// password/secret/privateKey.
func (s *Service) HandleServerByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing server id"})
		return
	}

	s.serversMu.Lock()
	defer s.serversMu.Unlock()

	list, err := s.loadCustomServers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}

	notFound := func() {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "server not found"})
	}

	switch r.Method {
	case http.MethodGet:
		if idx < 0 {
			notFound()
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"server": customServerPublic(list[idx]),
		})
	case http.MethodPut, http.MethodPatch:
		if idx < 0 {
			notFound()
			return
		}
		in, derr := decodeCustomServerInput(r)
		if derr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": derr.Error()})
			return
		}
		updated := list[idx]
		applyCustomServerInput(&updated, in)
		if updated.Name == "" {
			updated.Name = updated.Host
		}
		if verr := validateCustomServer(&updated); verr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": verr.Error()})
			return
		}
		if serr := s.sealServerSecrets(&updated); serr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": serr.Error()})
			return
		}
		updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		list[idx] = updated
		if serr := s.saveCustomServers(list); serr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": serr.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"server": customServerPublic(updated),
		})
	case http.MethodDelete:
		if idx < 0 {
			notFound()
			return
		}
		list = append(list[:idx], list[idx+1:]...)
		if serr := s.saveCustomServers(list); serr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": serr.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}
