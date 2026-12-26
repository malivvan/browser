# browser

A virtual browser in Go. It embeds **TinyBrowser 0.0.17**, a Rust engine
compiled to a WASI Preview 2 WebAssembly component, and drives it through
versioned WIT bindings on [wazy](https://github.com/samyfodil/wazy). No Chrome,
no Selenium, no cgo, no browser installation: `CGO_ENABLED=0` and a Go binary.

What that gives you:

- **Real rendering-level browsing.** A page's HTML, CSS and JavaScript are
  parsed, styled, laid out and scripted inside the wasm component; a click
  dispatches real pointer events and the page's own handlers run.
- **Snapshots built for LLM consumption.** `Page.Snapshot` returns a compact
  accessibility-tree rendering with snapshot refs (`e12`), token-budget aware,
  delta-aware across calls, with layout settle and full-rebuild on SPA step
  transitions.
- **Stealth coherence.** The HTTP transport identity (profiles from
  `github.com/malivvan/client`) and the in-page JS surface agree: the same
  User-Agent in headers and `navigator.userAgent`, `navigator.webdriver`
  cleared, plugins/mimeTypes/languages/userAgentData filled coherently.
- **Automation-friendly APIs.** Click, type, fill, select, press key, scroll,
  wait for text/state, evaluate JS (also via CDP), screenshot, extract
  (article / markdown / structured), cookies and storage per page, network log,
  captcha detection and solving, and WebMCP tool discovery.

## Install

```sh
go get github.com/malivvan/browser
```

## Use

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/malivvan/browser"
)

const boardHTML = `<title>Board</title>
<button id="btn" onclick="document.getElementById('out').textContent='08:19 to Alder Park'">Westbound</button>
<div id="out">08:12 to Saltmarsh</div>`

func main() {
	ctx := context.Background()

	// nil hosts = offline: only HTML you mount yourself. Pass hostnames to allow
	// live HTTP(S) to them.
	m := browser.NewManager(
		browser.TransportConfig{Profile: "latest", Timeout: 30 * time.Second},
		nil,
		browser.CaptchaConfig{},
	)
	defer m.Close(ctx)

	page, err := m.Page(ctx, browser.CompanionOwner())
	if err != nil {
		panic(err)
	}
	if _, err := page.Mount(ctx, "https://station.test/", boardHTML); err != nil {
		panic(err)
	}

	snap, err := page.Snapshot(ctx, browser.SnapshotOptions{})
	if err != nil {
		panic(err)
	}
	fmt.Println(snap)

	// Click by a unique CSS selector (or by a snapshot ref like "e12"); button
	// 0 = left, modifiers 0 = none. The return value is the page's new snapshot.
	if snap, err = page.Click(ctx, "#btn", 0, 0); err != nil {
		panic(err)
	}
	fmt.Println(snap)
}
```

`Page.Extract(ctx, mode, selector)` returns the page (or a CSS-selected
subtree) as `article`, `markdown`, `structured`, or `auto`; `Page.Evaluate` and
`Page.EvaluateJSON` run page JavaScript with the result capped so a large value
cannot exhaust the wasm heap; `Page.Screenshot(ctx, scale)` returns PNG bytes;
`Page.NetworkLog()` and `Session.Refused()` explain what a page requested.

Lower-level entry points: `browser.Client{}.Open(ctx, hosts...)` opens a
`Session`; `bindings.Unwrap(tab.Goto(ctx, url))` drives a raw `bindings.Tab`
straight from the generated component bindings.

## Package layout

```
.
├── *.go                     package browser — the driver: engine/session/wazy
│                            plumbing, per-owner Manager and Page, page ops
│                            (click/type/select/scroll/wait/screenshot), snapshots
│                            and compaction, stealth, transport, netlog, cookies,
│                            selectors, element targets, captcha images, WebMCP
├── bindings/                WIT contract (browser.wit) + generated wazy bindings
├── captcha/                 captcha detection, solver interface, CapSolver provider
├── extract/                 extraction dispatcher behind Page.Extract
├── internal/readability/    Go reimplementation of the readability heuristic
├── internal/retry/          transient-failure rules and capped backoff
├── internal/tokenest/       deterministic token estimate
├── testdata/                offline HTML fixtures for the tests
├── tinybrowser.wasm         embedded WASI Preview 2 component (engine 0.0.17)
├── third_party/tinybrowser-go/  vendored Rust engine source (upstream v0.0.17)
├── scripts/decode-names/    wasm name-section decoder for attributing traps
├── docs/tinybrowser-go-README.md  upstream Go API README
├── ENGINE.md                engine provenance, rebuild recipe, live findings
├── LICENSE                  MIT (this repository's code)
├── LICENSE-TINYBROWSER      MIT (upstream tinybrowser-go)
└── THIRD_PARTY_NOTICES.md   vendored components and their terms
```

## Tests

```sh
go mod tidy                      # first checkout; also writes go.sum
CGO_ENABLED=0 go test ./...      # offline: every test mounts HTML locally
go vet -stdmethods=false ./...    # -stdmethods=false: generated bindings trip it
CGO_ENABLED=0 go test -race ./...
```

The suite compiles the 15 MB component once per process (a wazy compilation
cache is kept under `os.UserCacheDir()`), so the first test binary in a run is
slower than the rest. A few tests are opt-in and skip unless their env knob is
set:

- `EIDOS_LIVE_TESTS=1` — live navigation to corporate sign-up pages (network).
- `EIDOS_LIVE_SCRATCH=1` — live fetch-trap harness with capture/replay modes.

Rebuilding the wasm component (needs the pinned nightly and `wasm32-wasip2`)
is documented in [ENGINE.md](ENGINE.md); the vendored Rust workspace is in
`third_party/tinybrowser-go/`.

## License

The Go code in this repository is MIT (see [LICENSE](LICENSE)). The embedded
engine is TinyBrowser (MIT) and links crates under MPL-2.0, BSD-3-Clause,
Unicode-3.0 and SIL OFL 1.1; see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
and [LICENSE-TINYBROWSER](LICENSE-TINYBROWSER).
