package web

import (
	"net/http"
	"sync"
	"time"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/rweb"
)

// drain.go lets shutdown wait for requests already being served.
//
// rweb's Run returns as soon as a signal closes the listener, but the
// connections it already accepted keep being served on their own
// goroutines, keep-alive included. Shutdown then ran the exit sync and
// closed the databases under those requests (N-069). The middleware here
// counts requests in flight; Drain marks the server as stopping, so any
// request that starts after that is refused with a 503, and waits for the
// count to reach zero.
//
//	signal ─► Run returns ─► Drain: stopping=true ─► wait in-flight == 0
//	                                │                  (bounded; a second
//	          new request ──────────┴─► 503              signal ends it)
//	                                                 ─► exit sync ─► CloseDB

// inflight is the server's request accounting. The mutex orders the
// stopping flag against wg.Add: a request either registers before Drain sets
// stopping, and is waited for, or sees stopping and is refused. Without it a
// request could Add after Wait had started, which WaitGroup does not allow.
var inflight struct {
	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
}

// DrainMiddleware counts the request in flight, or refuses it with a 503
// once Drain has begun. Installed first, so it brackets everything else.
func DrainMiddleware(c rweb.Context) error {
	inflight.mu.Lock()
	if inflight.stopping {
		inflight.mu.Unlock()
		c.Response().SetHeader("Connection", "close")
		c.Response().SetHeader("Retry-After", "5")
		c.SetStatus(http.StatusServiceUnavailable)
		return c.WriteString("server is shutting down")
	}
	inflight.wg.Add(1)
	inflight.mu.Unlock()
	defer inflight.wg.Done()
	return c.Next()
}

// Drain stops new requests and waits up to timeout for those in flight, or
// until abort is closed (a second interrupt). It reports whether every
// request finished. Requests still running after it returns run on, which is
// what happened to all of them before; the bound keeps a stuck request (a
// summarize waiting on the model, say) from holding shutdown hostage.
func Drain(timeout time.Duration, abort <-chan struct{}) bool {
	inflight.mu.Lock()
	inflight.stopping = true
	inflight.mu.Unlock()

	done := make(chan struct{})
	go func() {
		inflight.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		logger.Warn("Requests were still running when shutdown stopped waiting for them",
			"waited", timeout.String())
	case <-abort:
		logger.Warn("Shutdown asked again; not waiting for requests still running")
	}
	return false
}
