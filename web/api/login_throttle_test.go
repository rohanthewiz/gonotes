package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

// N-070: the login endpoint refuses a client that keeps failing for a name,
// with 429 and Retry-After, even when it finally sends the right password.
func TestLoginIsThrottledAfterRepeatedFailures(t *testing.T) {
	ts := newTestServer(t)
	defer ts.cleanup()

	if status, resp := ts.request("POST", "/api/v1/auth/register", map[string]string{
		"username": "throttled", "password": "right-password-1", "registration_secret": "test-reg-secret",
	}); status != http.StatusCreated {
		t.Fatalf("register: %d %v", status, resp)
	}

	login := func(password string) *http.Response {
		body, _ := json.Marshal(map[string]string{"username": "throttled", "password": password})
		resp, err := http.Post(ts.baseURL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("login: %v", err)
		}
		resp.Body.Close()
		return resp
	}

	for i := 0; i < 5; i++ {
		if r := login("wrong"); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d: status %d, want 401", i+1, r.StatusCode)
		}
	}
	r := login("right-password-1")
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("after 5 failures: status %d, want 429", r.StatusCode)
	}
	if r.Header.Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}
}
