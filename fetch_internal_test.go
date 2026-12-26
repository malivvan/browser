package browser

import (
	"testing"

	browser "github.com/malivvan/browser/bindings"
)

func TestIsomorphicHeaderRoundTrip(t *testing.T) {
	for _, raw := range []string{"caf\xe9", "caf\xc3\xa9", "ascii-only"} {
		wit := isomorphicHeaderToWIT(raw)
		if got := isomorphicHeaderFromWIT(wit); got != raw {
			t.Fatalf("round trip of %q via %q = %q", raw, wit, got)
		}
	}
	if got := isomorphicHeaderToWIT("caf\xe9"); got != "caf\u00e9" {
		t.Fatalf("isomorphicHeaderToWIT = %q, want %q", got, "caf\u00e9")
	}
	if got := isomorphicHeaderFromWIT("caf\u00e9"); got != "caf\xe9" {
		t.Fatalf("isomorphicHeaderFromWIT = %q, want raw byte", got)
	}
}

func TestPageFetchGuardsDuplicateAndCancelledCompletions(t *testing.T) {
	f := &pageFetch{anyHost: true}
	req := browser.FetchRequest{ID: 1, Owner: 9, Method: "GET", URL: "https://example.test/"}
	if ok, err := f.StartFetch(t.Context(), req); err != nil || !ok {
		t.Fatalf("StartFetch = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, _ := f.StartFetch(t.Context(), req); ok {
		t.Fatal("a duplicate fetch id was queued twice")
	}
	got, ok := f.pop(9)
	if !ok || got.ID != req.ID {
		t.Fatalf("pop = (%+v, %v), want id %d", got, ok, req.ID)
	}
	if err := f.CancelFetch(t.Context(), req.ID); err != nil {
		t.Fatal(err)
	}
	if f.finish(req.ID) {
		t.Fatal("finish allowed completing a cancelled fetch")
	}
	if f.finish(req.ID) {
		t.Fatal("finish allowed completing the same fetch twice")
	}

	queued := req
	queued.ID = 2
	if ok, _ := f.StartFetch(t.Context(), queued); !ok {
		t.Fatal("second fetch was not queued")
	}
	if err := f.CancelFetch(t.Context(), queued.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.pop(9); ok {
		t.Fatal("pop returned a cancelled fetch")
	}
}
