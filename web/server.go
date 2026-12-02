package web

import (
	"os"
	"strconv"
	"strings"

	"gonotes/web/api"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/rweb"
)

const WebPort = "8444"

// NewServer creates and configures the RWeb server with the given port.
func NewServer(port string) *rweb.Server {
	// Create server instance with options
	s := rweb.NewServer(ServerOptions(port))

	// Apply middleware
	s.Use(rweb.RequestInfo)          // Logs request info
	s.Use(DrainMiddleware)           // Counts requests in flight; 503 once shutdown begins
	s.Use(GzipMiddleware)            // Compresses large text responses (gzip.go)
	s.Use(CorsMiddleware)            // Custom CORS middleware
	s.Use(JWTAuthMiddleware)         // JWT token validation and user context
	s.Use(SecurityHeadersMiddleware) // Security headers
	s.Use(LoggingMiddleware)         // Request logging

	// Setup routes
	setupRoutes(s)

	// Serve static files using embedded FS
	SetupStaticFiles(s)

	return s
}

// Environment for how the server listens (N-070).
const (
	// MaxBodyMBEnv caps a request body, in megabytes. rweb reads the whole
	// body before any handler (authentication included) runs, so the cap is
	// what bounds the memory one unauthenticated request can take.
	MaxBodyMBEnv = "GONOTES_MAX_BODY_MB"
	// TLSCertEnv and TLSKeyEnv, both set, serve HTTPS on the port instead
	// of HTTP. Without them, put the server behind a reverse proxy that
	// terminates TLS (see the README) before exposing it beyond your LAN.
	TLSCertEnv = api.TLSCertEnv
	TLSKeyEnv  = api.TLSKeyEnv
)

// defaultMaxBodyMB is rweb's 100 MB default cut to what a note needs. The
// largest bodies are a sync push of 100 changes and a note with pasted
// images; a push the hub turns away as too large is retried in smaller
// batches by the spoke (see pushChanges), so this bounds a request without
// bounding what can be synced.
const defaultMaxBodyMB = 32

// ServerOptions builds the listen options from the port and the environment:
// the body cap and, when a certificate and key are configured, TLS.
func ServerOptions(port string) rweb.ServerOptions {
	opts := rweb.ServerOptions{
		Address:            ":" + port,
		Verbose:            true,
		MaxRequestBodySize: int64(defaultMaxBodyMB) << 20,
	}
	if raw := strings.TrimSpace(os.Getenv(MaxBodyMBEnv)); raw != "" {
		if mb, err := strconv.Atoi(raw); err == nil && mb > 0 {
			opts.MaxRequestBodySize = int64(mb) << 20
		} else {
			logger.Warn("Ignoring invalid "+MaxBodyMBEnv+"; expected a positive number of megabytes",
				"value", raw, "using_mb", defaultMaxBodyMB)
		}
	}

	cert, key := strings.TrimSpace(os.Getenv(TLSCertEnv)), strings.TrimSpace(os.Getenv(TLSKeyEnv))
	switch {
	case cert != "" && key != "":
		opts.TLS = rweb.TLSCfg{UseTLS: true, TLSAddr: ":" + port, CertFile: cert, KeyFile: key}
		logger.Info("Serving HTTPS", "cert", cert)
	case cert != "" || key != "":
		logger.Warn("TLS needs both " + TLSCertEnv + " and " + TLSKeyEnv + "; serving plain HTTP")
	}
	return opts
}

// Run starts the server
func Run(s *rweb.Server) error {
	return s.Run()
}

// NewTestServer creates and configures the RWeb server with custom options.
// This is intended for testing, allowing tests to specify a ReadyChan and dynamic port.
func NewTestServer(opts rweb.ServerOptions) *rweb.Server {
	s := rweb.NewServer(opts)

	// Apply the same middleware as production server
	s.Use(rweb.RequestInfo)
	s.Use(DrainMiddleware)
	s.Use(GzipMiddleware)
	s.Use(CorsMiddleware)
	s.Use(JWTAuthMiddleware)
	s.Use(SecurityHeadersMiddleware)
	s.Use(LoggingMiddleware)

	// Setup routes
	setupRoutes(s)

	// Serve static files using embedded FS
	SetupStaticFiles(s)

	return s
}
