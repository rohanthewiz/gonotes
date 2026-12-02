package api

import (
	"net"
	"os"
	"strings"

	"github.com/rohanthewiz/rweb"
)

// TrustProxyEnv, when "true", says the server sits behind a reverse proxy
// that sets X-Forwarded-For / X-Real-IP, so those headers name the client.
// Off by default: without a proxy in front, anyone can send those headers,
// and a limit keyed on them is a limit the client chooses (N-070).
const TrustProxyEnv = "GONOTES_TRUST_PROXY"

// ClientAddr is the address a per-client limit is keyed on: the connection's
// remote host, or, with GONOTES_TRUST_PROXY=true, the client the proxy
// reports (rweb's ClientIP: X-Forwarded-For's first hop, then X-Real-IP).
func ClientAddr(c rweb.Context) string {
	if strings.EqualFold(os.Getenv(TrustProxyEnv), "true") {
		if ip := c.ClientIP(); ip != "" {
			return ip
		}
	}
	conn := c.GetConn()
	if conn == nil || conn.RemoteAddr() == nil {
		return "unknown"
	}
	addr := conn.RemoteAddr().String()
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}
