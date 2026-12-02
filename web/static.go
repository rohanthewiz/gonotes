package web

import (
	"io/fs"
	"net/http"
	"strings"
	"sync"

	"gonotes/web/static"

	"github.com/rohanthewiz/rweb"
)

// SetupStaticFiles configures static file serving from the embedded UI
// (package static).
//
// Caching (N-071):
//
//	/static/js/app.js?v=<its content hash>  → immutable, one year
//	/static/js/app.js (or a stale ?v)       → no-cache + ETag: revalidated,
//	                                          304 when unchanged
//
// Pages link every asset through static.URL, so the first form is what a
// browser normally asks for; it changes exactly when the file does. The
// second covers files nothing versions: Monaco's loader fetches its own
// modules by bare path. Those used to get a one-year max-age on the
// assumption that vendored files never change in place, but a re-vendor
// does exactly that, and browsers would have kept the old editor for a
// year.
//
// Text assets are sent gzipped to clients that accept it, compressed once
// per file and kept (the files cannot change while the process runs).
func SetupStaticFiles(s *rweb.Server) {
	// Serve /favicon.ico as an inline SVG so no separate icon file is needed
	const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 500 500"><rect width="500" height="500" rx="60" fill="#6b9f7b"/><text x="250" y="310" font-family="-apple-system,BlinkMacSystemFont,Segoe UI,Roboto,sans-serif" font-weight="800" font-size="240" fill="white" text-anchor="middle" letter-spacing="-12">GN</text><rect x="175" y="370" width="150" height="26" rx="13" fill="white" fill-opacity=".85"/></svg>`

	s.Get("/favicon.ico", func(c rweb.Context) error {
		c.Response().SetHeader("Content-Type", "image/svg+xml")
		c.Response().SetHeader("Cache-Control", "public, max-age=86400")
		return c.Bytes([]byte(faviconSVG))
	})

	// Serve static files at /static/ path
	s.Get("/static/*", serveStatic)
}

// serveStatic answers one /static/ request; see SetupStaticFiles.
func serveStatic(c rweb.Context) error {
	path := strings.TrimPrefix(c.Request().Path(), "/static/")

	content, err := fs.ReadFile(static.FS, path)
	if err != nil {
		// Missing, or a directory (ReadFile refuses those).
		c.SetStatus(http.StatusNotFound)
		return nil
	}

	if contentType := getContentType(path); contentType != "" {
		c.Response().SetHeader("Content-Type", contentType)
	}

	hash := static.Hash(path)
	etag := `"` + hash + `"`
	c.Response().SetHeader("ETag", etag)
	c.Response().SetHeader("Vary", "Accept-Encoding")
	if c.Request().QueryParam("v") == hash {
		c.Response().SetHeader("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		c.Response().SetHeader("Cache-Control", "no-cache")
	}
	if inm := c.Request().Header("If-None-Match"); inm != "" && etagMatches(inm, etag) {
		c.SetStatus(http.StatusNotModified)
		return nil
	}

	if acceptsGzip(c) && compressible(path) && len(content) >= gzipMinBytes {
		if gz := gzippedStatic(path, content); gz != nil {
			c.Response().SetHeader("Content-Encoding", "gzip")
			return c.Bytes(gz)
		}
	}
	return c.Bytes(content)
}

// gzippedStaticCache holds each compressed file, keyed by path: the files
// are embedded, so compressing one more than once would be wasted work.
var gzippedStaticCache sync.Map // path → []byte

func gzippedStatic(path string, content []byte) []byte {
	if gz, ok := gzippedStaticCache.Load(path); ok {
		return gz.([]byte)
	}
	gz := gzipBytes(content)
	if gz != nil {
		gzippedStaticCache.Store(path, gz)
	}
	return gz
}

// etagMatches reports whether an If-None-Match header names etag (or is *).
// Weak validators (W/"…") compare equal for this purpose, as RFC 9110 says
// they do for If-None-Match.
func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == "*" || part == etag {
			return true
		}
	}
	return false
}

// compressible reports whether a static file is text worth gzipping.
func compressible(path string) bool {
	for _, ext := range []string{".js", ".css", ".json", ".html", ".svg", ".map", ".txt", ".ttf"} {
		if strings.HasSuffix(path, ext) {
			return true
		}
	}
	return false
}

// getContentType returns the content type based on file extension
func getContentType(path string) string {
	switch {
	case strings.HasSuffix(path, ".css"):
		return "text/css"
	case strings.HasSuffix(path, ".js"):
		return "application/javascript"
	case strings.HasSuffix(path, ".json"):
		return "application/json"
	case strings.HasSuffix(path, ".html"):
		return "text/html"
	case strings.HasSuffix(path, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(path, ".png"):
		return "image/png"
	case strings.HasSuffix(path, ".jpg"), strings.HasSuffix(path, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(path, ".woff2"):
		return "font/woff2"
	case strings.HasSuffix(path, ".woff"):
		return "font/woff"
	case strings.HasSuffix(path, ".ttf"):
		return "font/ttf"
	default:
		return ""
	}
}
