package models

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// N-069: shutdown did not wait for a sync cycle in flight. A cycle that found
// the lock held returned nil, so SyncNow and the exit sync reported success
// over a cycle still running when the databases closed.

func shutdownClient(t *testing.T) *SyncClient {
	t.Helper()
	n065DB(t)
	// A hub that is down: the exit cycle fails at its health check, which
	// is enough to tell that it ran.
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(hub.Close)
	sc := &SyncClient{config: &SyncConfig{HubURL: hub.URL, SyncOnExit: true}, peerID: "n069", httpClient: hub.Client()}
	sc.enabled.Store(true)
	// Something pending, so the exit sync has a reason to run.
	if _, err := CreateNote(NoteInput{GUID: "n069-note", Title: "T"}, ""); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	return sc
}

func TestACycleThatFindsTheLockHeldSaysSo(t *testing.T) {
	sc := shutdownClient(t)
	sc.syncMu.Lock()
	defer sc.syncMu.Unlock()
	if err := sc.runSyncCycle(t.Context()); !errors.Is(err, ErrSyncInProgress) {
		t.Errorf("runSyncCycle with the lock held = %v, want ErrSyncInProgress", err)
	}
	if err := sc.SyncNow(); !errors.Is(err, ErrSyncInProgress) || err.Error() != "sync already in progress" {
		t.Errorf("SyncNow with the lock held = %v, want ErrSyncInProgress (the API matches its text)", err)
	}
}

// The exit sync waits for a running cycle, then runs; a cancelled context
// (a second interrupt) ends the wait without running.
func TestExitSyncWaitsForTheRunningCycle(t *testing.T) {
	sc := shutdownClient(t)

	sc.syncMu.Lock()
	type result struct {
		ran bool
		err error
	}
	done := make(chan result, 1)
	go func() {
		ran, err := sc.SyncOnExit(context.Background())
		done <- result{ran, err}
	}()
	select {
	case r := <-done:
		t.Fatalf("exit sync returned while another cycle held the lock: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	sc.syncMu.Unlock()
	select {
	case r := <-done:
		if !r.ran {
			t.Errorf("exit sync did not run after the lock was released (err %v)", r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exit sync never ran")
	}

	sc.syncMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	ran, err := sc.SyncOnExit(ctx)
	sc.syncMu.Unlock()
	if ran || err == nil {
		t.Errorf("exit sync with the wait cancelled = %v, %v; want not run, with an error", ran, err)
	}
}

// Stop cancels the client's context, which SyncNow runs under, and waits for
// the loop to return.
func TestStopCancelsTheClientAndWaitsForItsLoop(t *testing.T) {
	sc := shutdownClient(t)
	sc.Start(context.Background()) // prompt mode: the loop idles
	if sc.runCtx.Err() != nil {
		t.Fatal("the client's context is already done")
	}
	start := time.Now()
	sc.Stop()
	if sc.runCtx.Err() == nil {
		t.Error("Stop did not cancel the client's context")
	}
	select {
	case <-sc.loopDone:
	default:
		t.Error("Stop returned before the loop did")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("Stop took %v", time.Since(start))
	}
	// The exit sync still runs after Stop, under its own context.
	if ran, _ := sc.SyncOnExit(context.Background()); !ran {
		t.Error("exit sync did not run after Stop")
	}
}
