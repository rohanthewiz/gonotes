package api

import (
	"context"
	"testing"
)

// N-083: a bounded number of summaries at once, and a run the page no longer
// wants can be cancelled by its request id.
func TestSummarySlotsAndCancel(t *testing.T) {
	var releases []func()
	for i := 0; i < maxSummaries; i++ {
		r, ok := acquireSummarySlot()
		if !ok {
			t.Fatalf("slot %d refused", i)
		}
		releases = append(releases, r)
	}
	if _, ok := acquireSummarySlot(); ok {
		t.Error("a slot past maxSummaries was granted")
	}
	releases[0]()
	r, ok := acquireSummarySlot()
	if !ok {
		t.Error("a released slot could not be taken again")
	}
	r()
	for _, r := range releases[1:] {
		r()
	}

	ctx, cancel := context.WithCancel(context.Background())
	forget := registerSummary("u/req-1", cancel)
	if cancelSummary("u/other") {
		t.Error("an unknown id cancelled something")
	}
	if !cancelSummary("u/req-1") || ctx.Err() == nil {
		t.Error("the run was not cancelled")
	}
	forget()
	if cancelSummary("u/req-1") {
		t.Error("a cancelled run was cancelled twice")
	}
}
