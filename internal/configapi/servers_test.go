package configapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jbox/internal/secretseal"
)

func sealerTestService(t *testing.T) (*Service, *secretseal.Sealer) {
	t.Helper()
	svc := newTestService(t)
	sealer := secretseal.NewSealer(filepath.Join(t.TempDir(), "seal.key"))
	svc.Sealer = sealer
	return svc, sealer
}

func doServerReq(t *testing.T, h http.HandlerFunc, method, target, body string, pathID string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if pathID != "" {
		req.SetPathValue("id", pathID)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestCustomServerCRUDWithSealer(t *testing.T) {
	svc, sealer := sealerTestService(t)

	// Create.
	createBody := `{"name":"自建中转","host":"172.16.17.246","port":5000,"protocol":"vmess","username":"relay","password":"plainpw","secret":"topsecret","privateKey":"privkey-material"}`
	rec := doServerReq(t, svc.HandleServers, http.MethodPost, "/api/jbox/servers", createBody, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		OK     bool           `json:"ok"`
		Server map[string]any `json:"server"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}
	if !created.OK || created.Server["id"] == "" {
		t.Fatalf("unexpected create response: %s", rec.Body.String())
	}
	if created.Server["password"] != "" || created.Server["secret"] != "" || created.Server["privateKey"] != "" {
		t.Fatalf("create response leaked sensitive fields: %s", rec.Body.String())
	}
	if created.Server["hasPassword"] != true || created.Server["hasSecret"] != true || created.Server["hasPrivateKey"] != true {
		t.Fatalf("has* flags not set: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "plainpw") {
		t.Fatalf("plaintext password leaked in create response: %s", rec.Body.String())
	}
	id, _ := created.Server["id"].(string)

	// At rest: KV must hold sealed values, never plaintext.
	raw, ok, err := svc.store.GetKV(kvCustomServersKey)
	if err != nil || !ok {
		t.Fatalf("KV missing: ok=%v err=%v", ok, err)
	}
	for _, plain := range []string{"plainpw", "topsecret", "privkey-material"} {
		if strings.Contains(raw, plain) {
			t.Fatalf("plaintext secret %q stored in KV: %s", plain, raw)
		}
	}
	var stored []CustomServer
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatalf("stored JSON invalid: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("expected 1 stored server, got %d", len(stored))
	}
	if !secretseal.IsSealed(stored[0].Password) || !secretseal.IsSealed(stored[0].Secret) || !secretseal.IsSealed(stored[0].PrivateKey) {
		t.Fatalf("sensitive fields not sealed: %+v", stored[0])
	}
	if pw, err := sealer.Open(stored[0].Password); err != nil || pw != "plainpw" {
		t.Fatalf("Open(password) = %q, %v; want plainpw", pw, err)
	}
	sealedPasswordBefore := stored[0].Password

	// List: masked, count 1, no sealed payloads leak either.
	rec = doServerReq(t, svc.HandleServers, http.MethodGet, "/api/jbox/servers", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "plainpw") || strings.Contains(body, "v1.") {
		t.Fatalf("list response leaked secret material: %s", body)
	}
	var list struct {
		Servers []map[string]any `json:"servers"`
		Count   int              `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if list.Count != 1 || len(list.Servers) != 1 || list.Servers[0]["password"] != "" || list.Servers[0]["hasPassword"] != true {
		t.Fatalf("unexpected list: %s", body)
	}

	// GET by id.
	rec = doServerReq(t, svc.HandleServerByID, http.MethodGet, "/api/jbox/servers/"+id, "", id)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "plainpw") || strings.Contains(rec.Body.String(), "v1.") {
		t.Fatalf("get leaked sensitive data: %s", rec.Body.String())
	}

	// PUT with blank password keeps the stored sealed credential.
	rec = doServerReq(t, svc.HandleServerByID, http.MethodPut, "/api/jbox/servers/"+id,
		`{"name":"自建中转-改","port":5001,"password":""}`, id)
	if rec.Code != http.StatusOK {
		t.Fatalf("put status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw, _, _ = svc.store.GetKV(kvCustomServersKey)
	stored = nil
	_ = json.Unmarshal([]byte(raw), &stored)
	if len(stored) != 1 || stored[0].Name != "自建中转-改" || stored[0].Port != 5001 {
		t.Fatalf("put did not update fields: %+v", stored)
	}
	if stored[0].Password != sealedPasswordBefore {
		t.Fatalf("blank password must keep previous sealed value (was %q, now %q)", sealedPasswordBefore, stored[0].Password)
	}
	if pw, err := sealer.Open(stored[0].Password); err != nil || pw != "plainpw" {
		t.Fatalf("password changed after blank PUT: %q, %v", pw, err)
	}

	// PATCH with a new password reseals it.
	rec = doServerReq(t, svc.HandleServerByID, http.MethodPatch, "/api/jbox/servers/"+id,
		`{"password":"newpw123"}`, id)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw, _, _ = svc.store.GetKV(kvCustomServersKey)
	stored = nil
	_ = json.Unmarshal([]byte(raw), &stored)
	if strings.Contains(raw, "newpw123") {
		t.Fatalf("new password stored in plaintext: %s", raw)
	}
	if pw, err := sealer.Open(stored[0].Password); err != nil || pw != "newpw123" {
		t.Fatalf("patched password = %q, %v; want newpw123", pw, err)
	}

	// POST as long as json number port is missing/zero acceptable, but host required.
	rec = doServerReq(t, svc.HandleServers, http.MethodPost, "/api/jbox/servers", `{"name":"nohost"}`, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing host status=%d, want 400", rec.Code)
	}
	rec = doServerReq(t, svc.HandleServers, http.MethodPost, "/api/jbox/servers", `{"host":"10.0.0.9","port":70000}`, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad port status=%d, want 400", rec.Code)
	}

	// DELETE removes it; subsequent GET/PUT/DELETE are 404.
	rec = doServerReq(t, svc.HandleServerByID, http.MethodDelete, "/api/jbox/servers/"+id, "", id)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doServerReq(t, svc.HandleServerByID, http.MethodGet, "/api/jbox/servers/"+id, "", id)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted status=%d, want 404", rec.Code)
	}
	rec = doServerReq(t, svc.HandleServerByID, http.MethodDelete, "/api/jbox/servers/"+id, "", id)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing status=%d, want 404", rec.Code)
	}
	rec = doServerReq(t, svc.HandleServers, http.MethodGet, "/api/jbox/servers", "", "")
	var after struct {
		Servers []map[string]any `json:"servers"`
		Count   int              `json:"count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &after)
	if after.Count != 0 || len(after.Servers) != 0 {
		t.Fatalf("server not removed: %s", rec.Body.String())
	}
}

func TestCustomServerWithoutSealerStoresPlaintext(t *testing.T) {
	svc := newTestService(t) // Sealer == nil

	rec := doServerReq(t, svc.HandleServers, http.MethodPost, "/api/jbox/servers",
		`{"server":{"name":"无加密","host":"192.168.1.9","port":8443,"password":"plainpw"}}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw, _, _ := svc.store.GetKV(kvCustomServersKey)
	if !strings.Contains(raw, "plainpw") {
		t.Fatalf("expected plaintext storage when Sealer is nil: %s", raw)
	}
	// Response is still masked.
	if strings.Contains(rec.Body.String(), "plainpw") {
		t.Fatalf("response leaked password: %s", rec.Body.String())
	}
}
