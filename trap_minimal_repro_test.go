package browser_test

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestSignupTrapMinimalRepro is the deterministic regression test for the
// complete-fetch memory-allocation trap seen on the Google SignUp page
// (/tmp/signup_engine.html). It needs no network and no captured file: the
// minimal repro is a single <style> element carrying ~910 KB of valid CSS.
//
// Why this traps today: the engine streams a response body to the renderer in
// MAX_BODY_CHUNK_BYTES (256 KiB) chunks (crates/browser/src/wire/mod.rs,
// link.rs ResponseWriter::write). Each chunk feeds the HTML parser; every
// in-<style> text append makes blitz-dom re-parse the whole accumulated
// stylesheet (DocumentMutator::append_text_to_node -> maybe_record_node ->
// process_style_element -> Stylesheet::from_str), and
// BaseDocument::add_stylesheet_for_node keeps every previous Stylesheet alive
// in cssom_sheets. Four chunks of a ~900 KB stylesheet therefore retain several
// parsed copies of it, exhausting the wasm linear memory; the next allocation
// fails with "memory allocation of ... bytes failed" and Rust aborts with a
// wasm `unreachable` trap inside complete-fetch.
//
// This test asserts the engine does NOT trap (and renders the marker); it fails
// on the current engine and passes after the chunk-reparse/retention leak is
// fixed.
func TestSignupTrapMinimalRepro(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	const css = ".z0{margin:0}" // 13 bytes
	// 70,000 rules = 910,000 bytes of valid CSS; with the surrounding document
	// the response body is > 3 * 256 KiB, so it arrives in four chunks.
	html := "<!doctype html><html><head><meta charset=\"utf-8\"><title>t</title><style>" +
		strings.Repeat(css, 70000) +
		"</style></head><body><p id=m>MARKER-OK</p></body></html>"
	trapped, text, err := renderHTMLReplay(t, []byte(html), 45*time.Second)
	if trapped {
		t.Fatalf("engine trapped on minimal CSS repro (want render): %v", err)
	}
	if err != nil {
		t.Fatalf("render minimal CSS repro: %v", err)
	}
	if !strings.Contains(text, "MARKER-OK") {
		t.Fatalf("marker missing after render: %.120q", text)
	}
	t.Logf("minimal CSS repro rendered fine (%d bytes HTML, text %d chars)", len(html), len(text))
}
