package web

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"gonotes/models"
	"gonotes/web/api"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/rweb"
)

// CorsMiddleware handles CORS headers for cross-origin requests
func CorsMiddleware(c rweb.Context) error {
	// Set CORS headers for all responses
	c.Response().SetHeader("Access-Control-Allow-Origin", "*")
	c.Response().SetHeader("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	c.Response().SetHeader("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With")

	// Handle preflight OPTIONS requests
	if c.Request().Method() == "OPTIONS" {
		c.SetStatus(http.StatusOK)
		return nil
	}

	return c.Next()
}

// SessionMiddleware manages user sessions
func SessionMiddleware(c rweb.Context) error {
	// Get session cookie from header
	cookieValue, err := c.GetCookie("session_id")

	if err != nil {
		// No session cookie - create one for anonymous users
		sessionID := generateSessionID()
		err = c.SetCookie("session_id", sessionID)
		if err != nil {
			logger.LogErr(err, "failed to set session cookie")
		}

		// Set default user in context
		c.Set("user_guid", "default-user-guid")
		c.Set("session_id", sessionID)
	} else {
		// Validate session
		userGUID := validateSession(cookieValue)
		if userGUID == "" {
			// Invalid session - use default user
			userGUID = "default-user-guid"
		}
		c.Set("user_guid", userGUID)
		c.Set("session_id", cookieValue)
	}

	return c.Next()
}

// JWTAuthMiddleware validates JWT tokens and populates user context.
// This middleware extracts the Bearer token from the Authorization header,
// validates it, and sets user_guid and authenticated in the context.
// If no token is present or token is invalid, the request continues
// unauthenticated (middleware doesn't block - use RequireAuth for that).
func JWTAuthMiddleware(c rweb.Context) error {
	// Extract token from Authorization header
	authHeader := c.Request().Header("Authorization")

	if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
		// No token provided - continue as unauthenticated
		c.Set("user_guid", "")
		c.Set("authenticated", false)
		return c.Next()
	}

	// Parse and validate the token
	tokenString := strings.TrimPrefix(authHeader, "Bearer ")
	claims, err := models.ValidateToken(tokenString)

	if err != nil {
		// Invalid token - continue as unauthenticated
		// Don't log every invalid token attempt (could be attack)
		c.Set("user_guid", "")
		c.Set("authenticated", false)
		return c.Next()
	}

	// A valid signature proves the token was issued, not that its account
	// still exists. The GUID can go away under a live session: a hub-identity
	// reconcile (AlignLocalUserWithHub) re-keys the local account to the hub's
	// GUID, and `gonotes account merge` deletes the source account. Trusting
	// the claim would leave that session acting as a GUID no account holds:
	// it sees no notes, and anything it creates is owned by nobody. So the
	// account is looked up on every authenticated request.
	user := currentUserForToken(claims)
	if user == nil {
		// Treated like an invalid token: unauthenticated, so RequireAuth
		// answers 401 and the client goes back to sign-in, which issues a
		// token for the account as it is now.
		c.Set("user_guid", "")
		c.Set("authenticated", false)
		return c.Next()
	}

	// Valid token, live account. Username and admin status come from the
	// record rather than the claims: the row is already loaded, and a rename
	// or an admin change should not wait for the token to expire.
	c.Set("user_guid", user.GUID)
	c.Set("username", user.Username)
	c.Set("is_admin", user.IsAdmin)
	c.Set("authenticated", true)

	return c.Next()
}

// currentUserForToken returns the account a validated token belongs to, or nil
// when the token should no longer authenticate: the GUID matches no account,
// or the account is disabled (the same rule Login and RefreshToken apply).
//
// There is deliberately no cache. The lookup is one indexed read (guid is
// UNIQUE) against bytdb, which holds every row in memory, so it costs far less
// than the handler it guards. A cache would need invalidating from the
// in-server reconcile, and an entry that outlived its account is exactly the
// stale-GUID gap this check exists to close.
//
// A lookup error fails closed: a request that cannot be tied to a live account
// is not authenticated. It is logged, unlike a bad token, because it means the
// database is unhealthy rather than that a client is guessing.
func currentUserForToken(claims *models.TokenClaims) *models.User {
	user, err := models.GetUserByGUID(claims.UserGUID)
	if err != nil {
		logger.LogErr(err, "auth: looking up the token's account", "user_guid", claims.UserGUID)
		return nil
	}
	if user == nil || !user.IsActive {
		return nil
	}
	return user
}

// RequireAuth is a middleware that blocks unauthenticated requests.
// Use this after JWTAuthMiddleware for protected endpoints.
// Returns 401 Unauthorized if not authenticated.
func RequireAuth(c rweb.Context) error {
	authenticated, _ := c.Get("authenticated").(bool)
	if !authenticated {
		c.SetStatus(http.StatusUnauthorized)
		return c.WriteJSON(map[string]interface{}{
			"success": false,
			"error":   "authentication required",
		})
	}
	return c.Next()
}

// SecurityHeadersMiddleware adds security headers to responses
func SecurityHeadersMiddleware(c rweb.Context) error {
	// Add security headers
	c.Response().SetHeader("X-Content-Type-Options", "nosniff")
	c.Response().SetHeader("X-Frame-Options", "DENY")
	c.Response().SetHeader("X-XSS-Protection", "1; mode=block")
	c.Response().SetHeader("Referrer-Policy", "strict-origin-when-cross-origin")

	// Content Security Policy - adjust as needed
	// Allow CDN domains for external libraries (marked, highlight.js, msgpack, monaco, mermaid)
	csp := []string{
		"default-src 'self'",
		"script-src 'self' 'unsafe-inline' 'unsafe-eval' https://cdn.jsdelivr.net https://unpkg.com", // Monaco requires unsafe-eval; CDNs for libraries
		"style-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net",                                  // highlight.js theme CSS
		"img-src 'self' data: https: blob:",
		"font-src 'self' data: https://cdn.jsdelivr.net",                // Monaco's codicon icon font loads from its CDN CSS
		"connect-src 'self' https://cdn.jsdelivr.net https://unpkg.com", // Allow CDN source maps
		// Monaco language-service workers: created from a data: URI shim that
		// importScripts the real worker from the CDN (cross-origin workers
		// can't be created directly, so the shim is the standard approach)
		"worker-src 'self' blob: data:",
	}
	c.Response().SetHeader("Content-Security-Policy", strings.Join(csp, "; "))

	return c.Next()
}

// RateLimitMiddleware implements basic rate limiting. Not installed today:
// the one endpoint that needs a limit, login, has its own on failed attempts
// (api/login_limit.go), which never slows a correct password.
func RateLimitMiddleware(requestsPerMinute int) rweb.Handler {
	// Simple in-memory rate limiter (production should use Redis or similar)
	type visitor struct {
		lastSeen time.Time
		count    int
	}

	var mu sync.Mutex
	visitors := make(map[string]*visitor)

	return func(c rweb.Context) error {
		// The connection's address, not a header the client chooses: keyed
		// on X-Forwarded-For, every request could claim a fresh address and
		// never be limited (N-070). Behind a reverse proxy, set
		// GONOTES_TRUST_PROXY=true and the proxy's header is used instead.
		ip := api.ClientAddr(c)

		mu.Lock()

		// Clean up old entries periodically
		now := time.Now()
		for addr, v := range visitors {
			if now.Sub(v.lastSeen) > time.Minute {
				delete(visitors, addr)
			}
		}

		// Check rate limit for current IP
		v, exists := visitors[ip]
		if !exists {
			visitors[ip] = &visitor{lastSeen: now, count: 1}
			mu.Unlock()
		} else {
			if now.Sub(v.lastSeen) < time.Minute {
				v.count++
				if v.count > requestsPerMinute {
					mu.Unlock()
					logger.Info("Rate limit exceeded", "ip", ip)
					c.SetStatus(http.StatusTooManyRequests)
					return nil
				}
				mu.Unlock()
			} else {
				v.lastSeen = now
				v.count = 1
				mu.Unlock()
			}
		}

		return c.Next()
	}
}

// LoggingMiddleware provides detailed request logging
func LoggingMiddleware(c rweb.Context) error {
	start := time.Now()

	// Log request details
	logger.Debug("Request started",
		"method", c.Request().Method(),
		"path", c.Request().Path(),
		"ip", c.Request().Header("X-Forwarded-For"),
	)

	// Process request
	err := c.Next()

	// Log response details
	duration := time.Since(start)
	logger.Debug("Request completed",
		"method", c.Request().Method(),
		"path", c.Request().Path(),
		"duration", duration,
		"error", err,
	)

	return err
}

// Helper functions

func generateSessionID() string {
	// Simple session ID generation - should use crypto/rand in production
	return time.Now().Format("20060102150405") + "-session"
}

func validateSession(sessionID string) string {
	// TODO: Implement actual session validation against database
	// For now, return default user
	return "default-user-guid"
}

func isProductionEnvironment() bool {
	// TODO: Check actual environment
	return false
}
