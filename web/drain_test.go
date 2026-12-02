package web

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/rohanthewiz/rweb"
)

// N-069: shutdown waits for requests in flight and refuses new ones.
func TestDrainWaitsForRequestsInFlightAndRefusesNewOnes(t *testing.T) {
	t.Cleanup(func() {
		inflight.mu.Lock()
		inflight.stopping = false
		inflight.mu.Unlock()
	})

	release := make(chan struct{})
	started := make(chan struct{}, 1)
	ready := make(chan struct{}, 1)
	s := rweb.NewServer(rweb.ServerOptions{ReadyChan: ready, Address: "localhost:"})
	s.Use(DrainMiddleware)
	s.Get("/slow", func(c rweb.Context) error {
		started <- struct{}{}
		<-release
		return c.WriteString("done")
	})
	s.Get("/fast", func(c rweb.Context) error { return c.WriteString("ok") })
	go func() { _ = s.Run() }()
	<-ready
	base := fmt.Sprintf("http://localhost:%s", s.GetListenPort())

	slow := make(chan int, 1)
	go func() {
		resp, err := http.Get(base + "/slow")
		if err != nil {
			slow <- -1
			return
		}
		resp.Body.Close()
		slow <- resp.StatusCode
	}()
	<-started

	drained := make(chan bool, 1)
	go func() { drained <- Drain(5*time.Second, nil) }()

	// Drain is now waiting on /slow; a new request is turned away.
	time.Sleep(100 * time.Millisecond)
	select {
	case <-drained:
		t.Fatal("Drain returned while a request was in flight")
	default:
	}
	resp, err := http.Get(base + "/fast")
	if err != nil {
		t.Fatalf("GET /fast: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("request after shutdown began: status %d, want 503", resp.StatusCode)
	}

	close(release)
	if ok := <-drained; !ok {
		t.Error("Drain reported requests still running")
	}
	if code := <-slow; code != http.StatusOK {
		t.Errorf("the in-flight request ended with %d, want 200", code)
	}

	// An abort ends the wait at once.
	inflight.wg.Add(1)
	abort := make(chan struct{})
	close(abort)
	if Drain(5*time.Second, abort) {
		t.Error("Drain reported done with a request outstanding")
	}
	inflight.wg.Done()
}
