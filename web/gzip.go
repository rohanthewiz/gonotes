package web

import (
	"bytes"
	"compress/gzip"
	"strings"

	"github.com/rohanthewiz/rweb"
)

// gzip.go compresses text responses for clients that accept it (N-071).
//
// The largest responses are JSON: the note list with every body, which the
// web UI and the TUI fetch whole, and pull pages. Text compresses several
// times over, and on a phone that is most of the wait. Static files are
// compressed by their own handler (once per file, cached); this middleware
// covers everything built per request.

// gzipMinBytes is the smallest body worth compressing: below it the gzip
// header and the CPU cost more than they save.
const gzipMinBytes = 1024

// GzipMiddleware gzips a response body after the handler has produced it,
// when the client accepts gzip, the body is text and large enough, and the
// handler has not encoded it already.
func GzipMiddleware(c rweb.Context) error {
	if err := c.Next(); err != nil {
		return err
	}
	if !acceptsGzip(c) {
		return nil
	}
	res := c.Response()
	body := res.Body()
	if len(body) < gzipMinBytes || res.Header("Content-Encoding") != "" || !compressibleType(res.Header("Content-Type")) {
		return nil
	}
	gz := gzipBytes(body)
	if gz == nil || len(gz) >= len(body) {
		return nil
	}
	res.SetHeader("Content-Encoding", "gzip")
	res.SetHeader("Vary", "Accept-Encoding")
	res.SetBody(gz)
	return nil
}

// acceptsGzip reports whether the request's Accept-Encoding lists gzip
// (without q=0).
func acceptsGzip(c rweb.Context) bool {
	for _, part := range strings.Split(c.Request().Header("Accept-Encoding"), ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") {
			for _, p := range fields[1:] {
				if q := strings.ReplaceAll(strings.TrimSpace(p), " ", ""); q == "q=0" || q == "q=0.0" || q == "q=0.00" || q == "q=0.000" {
					return false
				}
			}
			return true
		}
	}
	return false
}

// compressibleType reports whether a Content-Type is text worth gzipping.
func compressibleType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.HasPrefix(ct, "text/") || strings.HasPrefix(ct, "application/json") ||
		strings.HasPrefix(ct, "application/javascript") || strings.HasPrefix(ct, "image/svg+xml")
}

// gzipBytes compresses b, or returns nil if it could not.
func gzipBytes(b []byte) []byte {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil
	}
	if _, err := zw.Write(b); err != nil {
		return nil
	}
	if err := zw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}
