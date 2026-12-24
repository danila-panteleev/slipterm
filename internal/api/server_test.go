package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"slipterm/internal/config"
	"slipterm/internal/mcp"
	"slipterm/internal/session"
	"slipterm/internal/sshexec"
	"slipterm/internal/store"
)

func TestRoutesBuildAndHealth(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"), []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pool := sshexec.NewPool(nil, nil)
	defer pool.Close()
	mgr := session.NewManager(st, pool, &config.Config{DataDir: t.TempDir()})
	defer mgr.Close()
	mcpSrv := mcp.New(pool, func(string) (mcp.Target, bool) { return mcp.Target{}, false })
	s := New(st, pool, mgr, mcpSrv, &config.Config{})

	hs := httptest.NewServer(s.Handler())
	defer hs.Close()
	resp, err := http.Get(hs.URL + "/api/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("health failed: %v", err)
	}
	var m map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m["status"] != "ok" {
		t.Fatalf("unexpected health body: %v", m)
	}

	// Token-protected server (e.g. bound to non-loopback address)
	sProtected := New(st, pool, mgr, mcpSrv, &config.Config{Token: "my-access-token"})
	tsProtected := httptest.NewServer(sProtected.Handler())
	defer tsProtected.Close()

	resp2, err := http.Get(tsProtected.URL + "/api/tree")
	if err != nil || resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %v err=%v", resp2.StatusCode, err)
	}
	resp2.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, tsProtected.URL+"/api/tree", nil)
	req.Header.Set("X-SlipTerm-Token", "my-access-token")
	resp3, err := http.DefaultClient.Do(req)
	if err != nil || resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with header token, got %v err=%v", resp3.StatusCode, err)
	}
	resp3.Body.Close()

	resp4, err := http.Get(tsProtected.URL + "/api/tree?token=my-access-token")
	if err != nil || resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with query token (for WS), got %v", err)
	}
	resp4.Body.Close()

	resp5, err := http.Get(tsProtected.URL + "/api/health")
	if err != nil || resp5.StatusCode != http.StatusOK {
		t.Fatalf("expected health open, got %v", err)
	}
	resp5.Body.Close()

	// Static shell must be reachable without token so UI can prompt for token
	resp6, err := http.Get(tsProtected.URL + "/")
	if err != nil || resp6.StatusCode == http.StatusUnauthorized {
		t.Fatalf("expected static root not blocked by token middleware, got %v", resp6.StatusCode)
	}
	resp6.Body.Close()

	// User SSH public keys endpoint never leaks private key material; bad names rejected
	keysReq, _ := http.NewRequest(http.MethodGet, tsProtected.URL+"/api/ssh/user-keys", nil)
	keysReq.Header.Set("X-SlipTerm-Token", "my-access-token")
	keysResp, err := http.DefaultClient.Do(keysReq)
	if err != nil || keysResp.StatusCode != http.StatusOK {
		t.Fatalf("user-keys failed: %v", err)
	}
	keysBody := make(map[string]any)
	_ = json.NewDecoder(keysResp.Body).Decode(&keysBody)
	keysResp.Body.Close()
	if keysBody["username"] == "" || keysBody["keys"] == nil {
		t.Fatalf("unexpected user-keys body: %+v", keysBody)
	}

	badBody := strings.NewReader(`{"name":"../../etc/passwd"}`)
	badReq, _ := http.NewRequest(http.MethodPost, tsProtected.URL+"/api/ssh/use-user-key", badBody)
	badReq.Header.Set("X-SlipTerm-Token", "my-access-token")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil || badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal name, got %v", badResp.StatusCode)
	}
	badResp.Body.Close()
}
