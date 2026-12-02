package web

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"gonotes/web/static"

	"github.com/rohanthewiz/rweb"
)

// N-071: assets are linked by content hash and served immutable at that
// hash, revalidated by ETag otherwise, and gzipped for clients that accept it.

func staticTestServer(t *testing.T) string {
	t.Helper()
	ready := make(chan struct{}, 1)
	s := rweb.NewServer(rweb.ServerOptions{ReadyChan: ready, Address: "localhost:"})
	s.Use(GzipMiddleware)
	SetupStaticFiles(s)
	s.Get("/json", func(c rweb.Context) error {
		return c.WriteJSON(map[string]string{"body": strings.Repeat("note text ", 500)})
	})
	go func() { _ = s.Run() }()
	<-ready
	return fmt.Sprintf("http://localhost:%s", s.GetListenPort())
}

// get fetches without Go's transparent gzip handling, so the encoding the
// server chose is visible.
func get(t *testing.T, url string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestStaticAssetsCachingAndCompression(t *testing.T) {
	base := staticTestServer(t)

	url := static.URL("js/app.js")
	if !strings.HasPrefix(url, "/static/js/app.js?v=") || len(static.Hash("js/app.js")) != 10 {
		t.Fatalf("URL = %q", url)
	}
	if u := static.URL("js/no-such-file.js"); strings.Contains(u, "?v=") {
		t.Errorf("a missing file got a version: %q", u)
	}

	resp, body := get(t, base+url, nil)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("versioned asset: %d, Cache-Control %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("Content-Type") != "application/javascript" || len(body) == 0 {
		t.Errorf("versioned asset: Content-Type %q, %d bytes", resp.Header.Get("Content-Type"), len(body))
	}
	plain := body

	// A stale or missing version revalidates instead.
	for _, u := range []string{"/static/js/app.js", "/static/js/app.js?v=stale"} {
		resp, _ := get(t, base+u, nil)
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" || resp.Header.Get("ETag") == "" {
			t.Errorf("%s: Cache-Control %q, ETag %q", u, cc, resp.Header.Get("ETag"))
		}
	}
	etag := resp.Header.Get("ETag")
	if resp, body := get(t, base+"/static/js/app.js", map[string]string{"If-None-Match": etag}); resp.StatusCode != http.StatusNotModified || len(body) != 0 {
		t.Errorf("revalidation with the current ETag: %d, %d bytes", resp.StatusCode, len(body))
	}

	// Gzip for a client that asks, identical once decoded.
	resp, gz := get(t, base+url, map[string]string{"Accept-Encoding": "gzip, deflate"})
	if resp.Header.Get("Content-Encoding") != "gzip" || len(gz) >= len(plain) {
		t.Fatalf("gzip: encoding %q, %d bytes vs %d", resp.Header.Get("Content-Encoding"), len(gz), len(plain))
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	decoded, _ := io.ReadAll(zr)
	if !bytes.Equal(decoded, plain) {
		t.Error("gzipped asset does not decode to the file")
	}
	if resp, _ := get(t, base+url, map[string]string{"Accept-Encoding": "gzip;q=0"}); resp.Header.Get("Content-Encoding") != "" {
		t.Error("gzip sent to a client that refused it")
	}

	// Missing files and directories are 404.
	for _, u := range []string{"/static/js/nope.js", "/static/js", "/static/vendor"} {
		if resp, _ := get(t, base+u, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", u, resp.StatusCode)
		}
	}

	// Dynamic JSON is compressed by the middleware.
	resp, _ = get(t, base+"/json", map[string]string{"Accept-Encoding": "gzip"})
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Errorf("large JSON not compressed: %q", resp.Header.Get("Content-Encoding"))
	}
}
