package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// N-086: the exported hub address can be given explicitly, is validated, and
// a loopback address (what an admin browsing as localhost got) is flagged.
func TestExportSpokeConfigHubURL(t *testing.T) {
	ts := newTestServer(t)
	defer ts.cleanup()

	// newTestServer's first account ("notetest") is the admin.
	token := ts.authToken

	export := func(body map[string]string) (*http.Response, map[string]string) {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", ts.baseURL+"/api/v1/admin/export-spoke-config", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("export: %v", err)
		}
		defer r.Body.Close()
		out, _ := io.ReadAll(r.Body)
		cfg := map[string]string{}
		_ = json.Unmarshal(out, &cfg)
		return r, cfg
	}

	// Browsing as localhost (this test client): exported, with a warning.
	r, cfg := export(map[string]string{"password": "testpassword123"})
	if r.StatusCode != http.StatusOK || !strings.HasPrefix(cfg["hub_url"], "http://localhost:") {
		t.Fatalf("default export: %d, hub_url %q", r.StatusCode, cfg["hub_url"])
	}
	if r.Header.Get("X-Hub-URL-Warning") == "" {
		t.Error("a loopback hub_url was exported without a warning")
	}

	// An explicit address wins, trailing slash dropped, and no warning.
	r, cfg = export(map[string]string{"password": "testpassword123", "hub_url": "https://notes.example.com/"})
	if r.StatusCode != http.StatusOK || cfg["hub_url"] != "https://notes.example.com" {
		t.Errorf("explicit export: %d, hub_url %q", r.StatusCode, cfg["hub_url"])
	}
	if w := r.Header.Get("X-Hub-URL-Warning"); w != "" {
		t.Errorf("warning on a non-loopback address: %s", w)
	}

	// Not an http(s) base address: refused.
	for _, bad := range []string{"notes.example.com", "ftp://x", "http://x/api", "http://127.0.0.1:8444?x=1"} {
		if r, _ := export(map[string]string{"password": "testpassword123", "hub_url": bad}); r.StatusCode != http.StatusBadRequest {
			t.Errorf("hub_url %q: status %d, want 400", bad, r.StatusCode)
		}
	}
	// An explicit loopback address is exported, and warned about.
	if r, _ := export(map[string]string{"password": "testpassword123", "hub_url": "http://127.0.0.1:8444"}); r.Header.Get("X-Hub-URL-Warning") == "" {
		t.Error("no warning for an explicit loopback address")
	}
}
