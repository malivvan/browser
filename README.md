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
cd runtime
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
├── runtime/                 vendored Rust engine source (upstream v0.0.17)
├── scripts/decode-names/    wasm name-section decoder for attributing traps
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

---

## Appendix: upstream tinybrowser-go README

The section below is the README of
[`Lakeshore-Labs/tinybrowser-go`](https://github.com/Lakeshore-Labs/tinybrowser-go)
(v0.6.0), preserved as the reference for the Go API this module ports. In this
repository the package is `github.com/malivvan/browser` (not
`tinybrowser-go`); relative links in the appendix point to the upstream
repository at that tag.

### tinybrowser-go

**Drive a headless browser from Go.** Open a tab, run a page’s JavaScript, find controls by accessible name, send keyboard or pointer input, and read back what changed. The tab stays alive between calls. Your Go binary embeds the TinyBrowser WebAssembly engine. It builds with `CGO_ENABLED=0` and needs no separate browser installation.

#### Read the next westbound departure

From a checkout with Go 1.25 or newer, run the offline example.

```sh
go run ./examples/departures
```

```text
Eastbound: 08:12 to Saltmarsh
Westbound: 08:19 to Alder Park
```

The page starts eastbound. Go reads the next departure from the DOM, finds **Westbound** in the accessibility tree, clicks the center of that button, and advances the same tab. The second line comes from the timetable after its JavaScript click handler runs. [Run through the Go code](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/examples/departures/main.go) · [Page source](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/examples/departures/board.html)

| On page load | After the click |
| --- | --- |
| ![Eastbound selected at North Pier. Next train at 08:12 to Saltmarsh from platform 2.](https://raw.githubusercontent.com/Lakeshore-Labs/tinybrowser-go/v0.6.0/examples/departures/eastbound.png) | ![Westbound selected in the same tab. Next train at 08:19 to Alder Park from platform 3.](https://raw.githubusercontent.com/Lakeshore-Labs/tinybrowser-go/v0.6.0/examples/departures/westbound.png) |

Add `-out ./out` to save both PNGs in the `out` directory.

#### Install

```sh
go get github.com/Lakeshore-Labs/tinybrowser-go
go install github.com/Lakeshore-Labs/tinybrowser-go/cmd/tinyshot@latest
```

The root Go package is `tinybrowser`. The `browser` subpackage contains the typed tab, event, input, and screenshot APIs. The CLI is `tinyshot`. [Go reference](https://pkg.go.dev/github.com/Lakeshore-Labs/tinybrowser-go) · [Migrating from v0.2](https://github.com/Lakeshore-Labs/tinybrowser-go/releases/tag/v0.3.0)

#### Inspect a page from Go

An agent can ask which actions are available on a JavaScript-rendered page. This function opens an offline session, lets the page run, and returns the names of its accessible buttons. With the timetable HTML above, the result is `["Eastbound", "Westbound"]`.

```go
package inspect

import (
	"context"

	"github.com/Lakeshore-Labs/tinybrowser-go"
	"github.com/Lakeshore-Labs/tinybrowser-go/browser"
)

func ButtonNames(ctx context.Context, html string) ([]string, error) {
	session, err := (tinybrowser.Client{}).Open(ctx)
	if err != nil {
		return nil, err
	}
	defer session.Close(context.Background())

	tab, err := browser.Unwrap(session.NewTab(ctx, "https://preview.test/", ""))
	if err != nil {
		return nil, err
	}
	if _, err := browser.Unwrap(tab.Mount(ctx, "https://preview.test/", html)); err != nil {
		return nil, err
	}
	if err := session.Wait(ctx, tab); err != nil {
		return nil, err
	}
	tree, err := browser.Unwrap(tab.AxTree(ctx, nil))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, node := range tree.Nodes {
		if node.Role == "button" && node.Name != nil {
			names = append(names, *node.Name)
		}
	}
	return names, nil
}
```

To act on a control, keep the session open. The timetable example passes the node’s handle to `NodeBox`, sends a pointer-down and pointer-up with `DispatchInput`, then calls `Wait` before reading the updated DOM with `EvalBounded`. [Interaction example](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/examples/departures/main.go) · [Tab API](https://pkg.go.dev/github.com/Lakeshore-Labs/tinybrowser-go/browser#Tab)

#### Diagnose a page that opened but did not finish rendering

An uncaught JavaScript exception is a page event. After advancing the tab, drain its pending events to see what failed. This helper uses `context`, `fmt`, and the `browser` subpackage.

```go
func pageError(ctx context.Context, tab browser.Tab) error {
	events, err := browser.Unwrap(tab.Events(ctx))
	if err != nil {
		return err
	}
	for _, e := range events {
		if ex, ok := e.Event.ExceptionThrown(); ok {
			return fmt.Errorf("page script failed at %s:%d: %s", ex.Filename, ex.Line, ex.Text)
		}
	}
	return nil
}
```

`browser.Unwrap` combines the component result and runtime error into a Go value and error. [Working exception test](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/session_test.go)

#### Exercise a React app and capture its layout

The Fieldwork dashboard starts with an empty React root. Its integration test mounts the page, reads five orders from the table, selects **Paid**, and verifies the three remaining rows before taking a second screenshot. [Order-filter test](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/examples/dashboard/session_test.go)

The same app can be rendered at two viewport widths. At desktop width the chart and sales channels sit side by side. At narrow width they stack and the sidebar becomes top navigation.

| Desktop · 1440 × 1080 | Narrow · 540 × 1540 |
| --- | --- |
| <a href="https://raw.githubusercontent.com/Lakeshore-Labs/tinybrowser-go/v0.6.0/examples/dashboard/dashboard.png"><img src="https://raw.githubusercontent.com/Lakeshore-Labs/tinybrowser-go/v0.6.0/examples/dashboard/dashboard.png" width="610" alt="Desktop dashboard with a left sidebar, four metrics across, and a five-row order table."></a> | <a href="https://raw.githubusercontent.com/Lakeshore-Labs/tinybrowser-go/v0.6.0/examples/dashboard/dashboard-mobile.png"><img src="https://raw.githubusercontent.com/Lakeshore-Labs/tinybrowser-go/v0.6.0/examples/dashboard/dashboard-mobile.png" width="164" alt="Narrow dashboard with top navigation, two metrics per row, and vertically stacked charts."></a> |

Open either image for the full resolution. Node builds this fixture once. The Go CLI renders both images offline. [Build and reproduce both captures](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/examples/dashboard/)

#### Take a one-shot screenshot with `tinyshot`

From the repository root, the first command captures the timetable’s initial state. The second opens a trusted website. Go callers can use `RenderHTML` or `RenderURL` to get the PNG bytes directly.

```sh
tinyshot -width 500 -height 340 -out board.png examples/departures/board.html
tinyshot -width 1280 -height 720 -out site.png https://example.org
```

#### Give an agent the browser

`tinybrowser-mcp` serves one tab as a Model Context Protocol server on standard input and output. An agent opens a page, reads it as an accessibility snapshot in which every control has a ref, and acts on those refs. The tab keeps its page state between calls.

```sh
go install github.com/Lakeshore-Labs/tinybrowser-go/cmd/tinybrowser-mcp@latest
tinybrowser-mcp -hosts example.org
```

The tools are a subset of Playwright MCP's, with its names and arguments, so an agent that knows Playwright MCP knows them. Not supported: Playwright's other tools (such as back, hover, tabs and console), `doubleClick`, `button` and `modifiers` on a click, more than one value on a select, `target` on `browser_evaluate`, and `fullPage`, `type` and `filename` on a screenshot.

| Tool | Result |
| --- | --- |
| `browser_navigate(url)` | Open an address and return the page's snapshot. |
| `browser_snapshot(target)` | Return the snapshot of the page as it is now, or of one element. A snapshot holds at most 1,000 elements and says when it stops short. |
| `browser_click(target)`, `browser_type(target, text, submit)`, `browser_select_option(target, values)`, `browser_press_key(key)` | Act on an element, its `target` a ref from a snapshot or a CSS selector, let the page finish its work, and return the new snapshot. |
| `browser_wait_for(text, textGone, time)` | Wait for content that arrives late, until the page shows the text or has nothing left to do. |
| `browser_evaluate(function)` | Run JavaScript in the page and return its value as JSON and as structured content, a Promise's once it resolves. |
| `browser_take_screenshot()` | Return the 1280 × 720 viewport as a PNG image. |

After a snapshot come the errors the page logged and the hosts it asked for that the browser may not reach, so a page that looks broken says why.

A Go program embeds the same server with the `mcpserver` package and supplies the `Client`, so the transport and the permitted hostnames stay the caller's policy. Without `-hosts` the browser reaches nothing. A call that has begun finishes even if its caller cancels it, within the engine's own limits (about a minute at most), because the engine does not run again once a call of it is cut short. [Server package](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/mcpserver/server.go) · [Tool tests](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/mcpserver/server_test.go)

#### Choose the right entry point

| If you need to… | Use |
| --- | --- |
| Inspect or change a page across calls | `Client.Open`, then `NewTab` with no document and `Mount` or `Goto`. Engine 0.0.17 fails on a `NewTab` given more than about 2 KB of HTML. Call `Wait` on that tab after mounting, navigating, or sending input. |
| Isolate cookies and storage within one session | `NewContext`, then `Context.OpenTab`. Export or import its storage state when you need to restore it. |
| Get a script's value, also a Promise's | `Session.Evaluate`, the DevTools protocol's `Runtime.evaluate`, which a page's Content Security Policy does not stop. `Tab.Eval` answers at once and gives a Promise as `[object Promise]`. |
| Press Enter, Tab or an arrow key | `browser.Key("Enter")`. The engine takes a named key as a WebDriver code point and types any other string as text. |
| Learn why an image or script is missing | `Session.Refused` lists the hosts a page asked for outside the permitted ones. |
| Read a specific element or form | `QuerySelector`, `NodeState`, and `NodeAttributes`. Use `AxTree` for roles and accessible names. |
| Let an agent drive a tab over MCP | `tinybrowser-mcp`, or `mcpserver.New` in a Go program. |
| Render a self-contained HTML string once | `RenderHTML`. Inline CSS, JavaScript, and images. External requests and sibling files are unavailable in this mode. |
| Capture a trusted website once | `RenderURL`. Pass additional asset hostnames for CDNs, or use `-asset-hosts` in the CLI. |

**Network and lifecycle.** Sessions start offline. Pass permitted hostnames to `client.Open(ctx, hosts...)` for live requests. Each hostname permits any port, including after a redirect. With `Client.AnyHost` every request goes to `Client.Transport`, which is then the whole network policy. The default transport can reach internal addresses. If a user or model chooses the URL, enforce outbound policy in `Client.Transport`. Serialize calls within a session and use separate sessions for concurrent work. Drop finished tabs and contexts in long-running sessions. Closing the session releases its runtime.

**Capture limits.** One-shot calls start fresh tabs, accept up to 16 million pixels, and set a 30-second deadline that callers can shorten. TinyBrowser has its own CSS, font, and JavaScript support. Check a representative page when a particular browser’s rendering matters.

**Related tools.** go-webengine also renders scripted pages in-process. Ogre renders HTML/CSS templates for cards and slides. chromedp drives a separate Chrome process when you need Chrome’s rendering. Upstream TinyBrowser supplies the embedded engine and offers CDP and WebDriver through its native daemon. [go-webengine](https://github.com/go-webengine/engine) · [Ogre](https://ogre.macawls.dev/) · [chromedp](https://github.com/chromedp/chromedp) · [TinyBrowser](https://github.com/tinybrowser-dev/tinybrowser/tree/v0.0.17)

#### Development and license

```sh
CGO_ENABLED=0 go test ./...
go vet ./...
go generate ./browser
```

The Go bindings are MIT licensed. They are generated from the versioned interface and run the unmodified TinyBrowser 0.0.17 component with wazy. [License](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/LICENSE) · [Notices](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/NOTICE) · [Credits](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/CREDITS.md) · [Component interface](https://github.com/Lakeshore-Labs/tinybrowser-go/blob/v0.6.0/browser/browser.wit) · [Upstream dependency lockfile](https://github.com/tinybrowser-dev/tinybrowser/blob/v0.0.17/Cargo.lock) · [wazy](https://github.com/samyfodil/wazy)
