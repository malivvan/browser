# browser

[![CI](https://github.com/malivvan/browser/actions/workflows/ci.yml/badge.svg)](https://github.com/malivvan/browser/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/malivvan/browser/branch/master/graph/badge.svg)](https://codecov.io/gh/malivvan/browser)
[![Go Reference](https://pkg.go.dev/badge/github.com/malivvan/browser.svg)](https://pkg.go.dev/github.com/malivvan/browser)
[![Go Version](https://img.shields.io/github/go-mod/go-version/malivvan/browser)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![CGO_ENABLED=0](https://img.shields.io/badge/CGO_ENABLED%3D0-no%20C%20toolchain-brightgreen)](https://github.com/malivvan/browser)

A virtual browser in Go. It embeds **TinyBrowser 0.0.17**, a Rust rendering
engine compiled to a WASI Preview 2 WebAssembly component, and drives it
through versioned WIT bindings on [wazy](https://github.com/samyfodil/wazy).
No Chrome, no Selenium, no cgo, no browser installation: a pure Go binary with
`CGO_ENABLED=0`.

## Why this exists

- **Real rendering-level browsing.** A page's HTML, CSS and JavaScript are
  parsed, styled, laid out and scripted inside the wasm component; a click
  dispatches real pointer events and the page's own handlers run.
- **Snapshots built for LLM consumption.** `Page.Snapshot` returns a compact
  accessibility-tree rendering with snapshot refs (`e12`), token-budget aware,
  delta-aware across calls, with layout settle and full-rebuild on SPA step
  transitions.
- **Stealth coherence.** The HTTP transport identity (TLS profiles from
  `github.com/malivvan/client`) and the in-page JS surface agree: the same
  User-Agent in headers and `navigator.userAgent`, `navigator.webdriver`
  cleared, plugins/mimeTypes/languages/userAgentData filled coherently.
- **Automation-friendly APIs.** Click, type, fill, select, press key, scroll,
  wait for text/state, evaluate JS (also via CDP), screenshot, extract
  (article / markdown / structured), cookies and storage per page, network log,
  captcha detection and solving, and WebMCP tool discovery.
- **Offline-first tests.** Every test mounts its own HTML locally; no network
  is needed. The same API mounts fixtures or drives live pages through a
  policy-guarded transport.

## Architecture

```mermaid
flowchart LR
    app[Your Go program] --> api[package browser]
    api --> mgr[Manager / Page<br/>owners, profiles, tabs, snapshots]
    api --> ses[Session / Tab<br/>engine lifecycle and stepping]
    mgr --> ses
    ses --> host[host callbacks<br/>HTTP fetch, prompts, storage, netlog]
    ses --> wazy[wazy runtime]
    wazy --> wasm[tinybrowser.wasm<br/>WASI Preview 2 component]
    wasm --> engine[TinyBrowser 0.0.17<br/>HTML · CSS · layout · JS]
    host --> client[malivvan/client transport<br/>TLS profile · UA · client hints]
```

`bindings/` is the WIT contract (`browser.wit`) and the generated wazy
bindings. `tinybrowser.wasm` is the embedded engine artifact. The Go package
implements the host side: transport, cookies, snapshots, extraction, captcha
and automation.

## Install

```sh
go get github.com/malivvan/browser
```

Requires Go **1.27.5+** (see `go.mod`). Builds with `CGO_ENABLED=0` on Linux,
macOS and Windows. The first session compiles the ~15 MB wasm component once
per process (a wazy compilation cache is kept under `os.UserCacheDir()`).

## Quick start (offline)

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

## Quick start (live pages)

```go
m := browser.NewManager(
	browser.TransportConfig{Profile: "latest", Timeout: 30 * time.Second},
	[]string{"example.com"}, // outbound allowlist: bare hosts or *.wildcards
	browser.CaptchaConfig{},
)
defer m.Close(ctx)

page, err := m.Page(ctx, browser.CompanionOwner())
if err != nil {
	return err
}
snap, err := page.Navigate(ctx, "https://example.com/", "", true)
```

With an empty allowlist, any `https` host (and loopback `http`) is reachable;
private, link-local, multicast and unspecified addresses are still refused by
the transport guard. `Client{}.Open(ctx, hosts...)` and
`bindings.Unwrap(tab.Goto(ctx, url))` are the lower-level entry points for a
raw `bindings.Tab`.

## Core concepts

### Managers, owners and profiles

A `Manager` gives each concurrently-running `Owner` its own engine, cookie
jar and profile. `CompanionOwner()` is the default; `AgentOwner(ref)` names a
subagent. `Manager.Inherit(parent, child)` hands the child a bounded,
read-only seed of the parent's open pages (`SeedPage`) without sharing live
handles or cookies.

Profiles (Chrome/Firefox/Safari TLS+UA identities from
`github.com/malivvan/client`) are first-class: `PageForProfile` /
`SwitchProfile` keep each profile's engine, cookies and tabs alive, and
`Profiles(owner)` lists them. Unknown profile keys are refused before an
engine is created.

### Snapshots for LLM consumption

`Page.Snapshot(ctx, SnapshotOptions{})` renders the accessibility tree with
stable refs (`e12`) that later actions accept. The default is compact; set
`Verbose`, `Full`, `Outline` (collapses nav/footer and appends an excerpt),
`Target` (one subtree) or `Selector` (projection with ancestors). Snapshots
are delta-aware across calls and rebuild fully after SPA step transitions or
title changes. `Page.SnapshotBaseline` + `DeltaFromBaseline` are the explicit
seam.

### Acting on a page

- `Click`, `Type`, `FillField`, `FillSecret`, `SelectOption` (native `<select>`
  or ARIA combobox/listbox), `PressKey`, `Scroll`, `PointerClick`.
- `WaitFor` (text appears / disappears / duration), `WaitState` ("there",
  "still_loading", "absent"), `WaitAndSnapshot`.
- `Find` returns matched refs with accessible names and ambiguity hints.
- `ResolveTarget` resolves a CSS selector, role+name or text to a ref.
- `Evaluate` / `EvaluateJSON` run page JS with a size-capped wrapper so a
  large result cannot exhaust the wasm heap; `Session.Evaluate` is the CDP
  `Runtime.evaluate` path with promise support.
- `Extract(ctx, mode, selector)` returns `article`, `markdown`, `structured`
  or `auto`; the `extract` package also exposes `StructuredFromHTML`.
- `Screenshot(ctx, scale)` returns PNG bytes with fields filled through
  `FillSecret` painted over; `RenderHTML` / `RenderURL` capture one-shot PNGs.
- `Cookies`, `Storage`, `RemoveCookie`, `ClearCookies`, `ClearStorage`,
  `AddCookieHeader`, `NetworkLog`, `DrainEvents`, `OuterHTML`, `PageText`,
  `AxNames`, `LastStatus`, `UserAgent`, `Reload`.

### Stealth, transport and network policy

`TransportConfig` selects a TLS profile (`Profile`), an optional User-Agent
override (`""`/`"auto"` derives it from the profile, `"none"` leaves the
request untouched), an optional proxy, timeouts, the host allowlist and a
test-only `InsecureSkipVerify`. `CheckURLPolicy` / `BlockedIP` implement the
guard; `Page` context creation also installs a coherence init script so
`navigator` matches the HTTP identity.

### Captcha and WebMCP

`captcha` provides side-effect-free detection (`DetectDOM`, `DetectText`,
`DetectNetwork`, `Detect`), a solver `Registry` with a hidden CapSolver
provider, token/cookie/pointer injection and per-session/per-page `Budget`s.
`Page.CaptchaImages` captures captcha images (data URL, transport fetch or
viewport crop) for image solvers.

`Page.DiscoveredTools`, `BestDeclaredTool` and `InvokeDeclaredTool` expose
pages that declare tools via WebMCP.

## API at a glance

| Area | Entry points |
| --- | --- |
| Lifecycle | `NewManager`, `Manager.Page`, `Manager.Close`, `Client.Open`, `Session.Close` |
| Navigation | `Page.Mount`, `Page.Navigate`, `Page.Reload`, `NewTab`, `SelectTab`, `CloseTab` |
| Snapshots | `Page.Snapshot`, `SnapshotBaseline`, `DeltaFromBaseline` |
| Interaction | `Click`, `Type`, `FillField`, `FillSecret`, `SelectOption`, `PressKey`, `Scroll`, `PointerClick`, `Find`, `ResolveTarget` |
| Waiting | `WaitFor`, `WaitState`, `WaitAndSnapshot`, `Session.Wait`, `Session.WaitFor` |
| Extraction | `Page.Extract`, `extract.Extract`, `extract.StructuredFromHTML`, `Page.CaptchaImages` |
| JS & render | `Evaluate`, `EvaluateJSON`, `Screenshot`, `RenderHTML`, `RenderURL` |
| State | `Cookies`, `Storage`, `RemoveCookie`, `ClearCookies`, `ClearStorage`, `NetworkLog`, `Tabs`, `OpenPages` |
| Policy | `CheckURLPolicy`, `BlockedIP`, `NewTransport`, `ResolveProfile`, `ProfileKey`, `ProfileNames`, `ProfileOptions`, `ValidateSelector`, `CascadiaMatchCount` |
| Captcha | `captcha.Detect*`, `captcha.Registry`, `captcha.NewCapSolver`, `captcha.InjectToken`, `captcha.NewBudget` |

Full docs: <https://pkg.go.dev/github.com/malivvan/browser>.

## Testing and coverage

```sh
go mod tidy                                   # first checkout; also writes go.sum
CGO_ENABLED=0 go test ./...                   # fast default: no wasm engine tests
EIDOS_FULL_TESTS=1 CGO_ENABLED=0 go test ./... # full suite incl. engine tests
EIDOS_FULL_TESTS=1 CGO_ENABLED=0 go test -race ./...
EIDOS_FULL_TESTS=1 CGO_ENABLED=0 go test -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1
go vet -stdmethods=false ./...                # -stdmethods=false: generated bindings trip it
```

The default `go test ./...` run stays fast: the slow end-to-end tests that
instantiate the embedded wasm engine are skipped unless `EIDOS_FULL_TESTS=1`
is set. CI always sets it, so the full suite (and the coverage report) runs on
GitHub Actions; `-short` is not required.

Coverage is tracked on [Codecov](https://codecov.io/gh/malivvan/browser) and
uploaded by the `coverage` job in
[`.github/workflows/ci.yml`](.github/workflows/ci.yml) using the
`CODECOV_TOKEN` repository secret. Generated WIT bindings (`bindings/`),
vendor sources and the developer helper under `scripts/` are excluded via
[`codecov.yml`](codecov.yml); hand-written package coverage is ~83% on the
full suite.

The 15 MB component is compiled once per test process; the wazy compilation
cache lives under `os.UserCacheDir()` and is cached in CI. A few tests are
opt-in and skip unless their env knob is set:

- `EIDOS_LIVE_TESTS=1` — live navigation to corporate sign-up pages (network).
- `EIDOS_LIVE_SCRATCH=1` — live fetch-trap harness with capture/replay modes.

## CI and automation

| Workflow | What it does |
| --- | --- |
| [`ci.yml`](.github/workflows/ci.yml) | `gofmt` check, `go mod tidy` check, `go vet`, full test matrix (Linux `-race`, macOS, Windows) with `EIDOS_FULL_TESTS=1`, and the coverage job that uploads to Codecov. |
| [`wasm.yml`](.github/workflows/wasm.yml) | Rebuilds `tinybrowser.wasm` from the vendored Rust engine on a schedule, on manual dispatch and on engine-path changes; opens or updates a pull request when the rebuilt artifact differs from the committed one. |

### Rebuilding the engine

The build recipe, toolchain pin (`nightly-2026-11-06`, `wasm32-wasip2`,
`rust-src`) and provenance are documented in [ENGINE.md](ENGINE.md). Locally:

```sh
cd third_party/tinybrowser-go
rustup toolchain install --profile minimal --component rust-src
rustup target add wasm32-wasip2
cargo build --release --locked -p tinybrowser-wasm --target wasm32-wasip2
cp target/wasm32-wasip2/release/tinybrowser_wasm.wasm ../../tinybrowser.wasm
```

`wasm.yml` runs the same build in CI, compares SHA-256 with the committed
artifact and opens a PR (branch `automation/update-tinybrowser-wasm`) when it
differs. See the workflow header for the repository settings it needs.

## Repository layout

```
.
├── *.go                     package browser — the driver: engine/session/wazy
│                            plumbing, per-owner Manager and Page, page ops,
│                            snapshots and compaction, stealth, transport,
│                            netlog, cookies, selectors, element targets,
│                            captcha images, WebMCP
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
├── .github/workflows/       CI, coverage and wasm automation
├── codecov.yml              coverage configuration (ignores generated/vendored code)
├── ENGINE.md                engine provenance, rebuild recipe, live findings
├── LICENSE                  MIT (this repository's code)
├── LICENSE-TINYBROWSER      MIT (upstream tinybrowser-go)
└── THIRD_PARTY_NOTICES.md   vendored components and their terms
```

## License

The Go code in this repository is MIT (see [LICENSE](LICENSE)). The embedded
engine is TinyBrowser (MIT) and links crates under MPL-2.0, BSD-3-Clause,
Unicode-3.0 and SIL OFL 1.1; see
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and
[LICENSE-TINYBROWSER](LICENSE-TINYBROWSER).
