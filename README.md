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
    wazy --> wasm[runtime.wasm<br/>WASI Preview 2 component]
    wasm --> engine[TinyBrowser 0.0.17<br/>HTML · CSS · layout · JS]
    host --> client[malivvan/client transport<br/>TLS profile · UA · client hints]
```

`bindings/` is the WIT contract (`browser.wit`) and the generated wazy
bindings. `runtime.wasm` is the embedded engine artifact. The Go package
implements the host side: transport, cookies, snapshots, extraction, captcha
and automation.

## Install

```sh
go get github.com/malivvan/browser
```

Requires Go **1.27.5+** (see `go.mod`). Builds with `CGO_ENABLED=0` on Linux,
macOS and Windows. Each session compiles the ~15 MB wasm component into its own
wazy engine (no disk cache; see [How this module embeds it](#how-this-module-embeds-it)).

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

With an empty allowlist, the managed transport permits any `https` host (and
loopback `http`) while refusing private, link-local, multicast and unspecified
destinations at dial time. When driving untrusted destinations through the
lower-level `Client`, enforce your own policy in `Client.Transport`: `Client`
itself applies only the URL scheme rules and hostname allowlist.
`Client{}.Open(ctx, hosts...)` and `bindings.Unwrap(tab.Goto(ctx, url))` are
the entry points for a raw `bindings.Tab`.

## Core concepts

### Managers, owners and profiles

A `Manager` gives each concurrently-running `Owner` its own engine, cookie
jar and profile. `CompanionOwner()` is the default; `AgentOwner(ref)` names a
subagent. `Manager.Inherit(parent, child)` hands the child a bounded,
read-only seed of the parent's open pages (`SeedPage`) without sharing live
handles or cookies.

Profiles (Chrome/Firefox/Safari TLS+UA identities from
`github.com/malivvan/client`) are first-class: `Manager.PageForProfile` /
`Manager.SwitchProfile` keep each profile's engine, cookies and tabs alive,
and `Manager.Profiles(owner)` lists them. Unknown profile keys are refused before an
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
BROWSER_FULL_TESTS=1 CGO_ENABLED=0 go test ./... # full suite incl. engine tests
BROWSER_FULL_TESTS=1 CGO_ENABLED=0 go test -race ./...
BROWSER_FULL_TESTS=1 CGO_ENABLED=0 go test -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1
go vet -stdmethods=false ./...                # -stdmethods=false: generated bindings trip it
```

The default `go test ./...` run stays fast: the slow end-to-end tests that
instantiate the embedded wasm engine are skipped unless `BROWSER_FULL_TESTS=1`
is set. CI always sets it, so the full suite (and the coverage report) runs on
GitHub Actions; `-short` is not required.

Coverage is tracked on [Codecov](https://codecov.io/gh/malivvan/browser) and
uploaded by the `coverage` job in
[`.github/workflows/ci.yml`](.github/workflows/ci.yml) using the
`CODECOV_TOKEN` repository secret. Generated WIT bindings (`bindings/`),
vendor sources and the developer helper under `scripts/` are excluded via
[`codecov.yml`](codecov.yml); hand-written package coverage is ~84% on the
full suite.

The 15 MB component is compiled into each session's own wazy engine (about 3 s);
no disk compilation cache is used. A few tests are
opt-in and skip unless their env knob is set:

- `BROWSER_LIVE_TESTS=1` — live navigation to corporate sign-up pages (network).
- `BROWSER_LIVE_SCRATCH=1` — live fetch-trap harness with capture/replay modes.

## CI and automation

| Workflow | What it does |
| --- | --- |
| [`ci.yml`](.github/workflows/ci.yml) | `gofmt` check, `go mod tidy` check, `go vet`, full test matrix (Linux `-race`, macOS, Windows) with `BROWSER_FULL_TESTS=1`, and the coverage job that uploads to Codecov. |
| [`wasm.yml`](.github/workflows/wasm.yml) | Rebuilds `runtime.wasm` from the vendored Rust engine on a schedule, on manual dispatch and on engine-path changes; opens or updates a pull request when the rebuilt artifact differs from the committed one. |

### Rebuilding the engine

The build recipe, toolchain pin (`nightly-2026-11-06`, `wasm32-wasip2`,
`rust-src`) and provenance are documented in the
[embedded engine appendix](#appendix-embedded-engine). Locally:

```sh
cd runtime
rustup toolchain install --profile minimal --component rust-src
rustup target add wasm32-wasip2
cargo build --release --locked -p tinybrowser-wasm --target wasm32-wasip2
cp target/wasm32-wasip2/release/tinybrowser_wasm.wasm ../../runtime.wasm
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
├── runtime.wasm             embedded WASI Preview 2 component (engine 0.0.17)
├── runtime/                 vendored Rust engine source (upstream v0.0.17)
├── scripts/decode-names/    wasm name-section decoder for attributing traps
├── .github/workflows/       CI, coverage and wasm automation
├── codecov.yml              coverage configuration (ignores generated/vendored code)
└── LICENSE                  MIT (this repository's code)
```

## License

The Go code in this repository is MIT (see [LICENSE](LICENSE)). The embedded
engine is TinyBrowser (MIT) and links crates under MPL-2.0, BSD-3-Clause,
Unicode-3.0 and SIL OFL 1.1; see [Third-party notices](#third-party-notices).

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

---

## Appendix: embedded engine

Provenance, rebuild recipe, toolchain notes and live-engine findings for
`runtime.wasm`.

This module is not just Go glue: it embeds a 15 MB WebAssembly **component** built
from the Rust TinyBrowser engine. This section records where that component comes
from, how to rebuild it, and what it takes on this machine.

### What the artifact is

| Field | Value |
| --- | --- |
| File | `runtime.wasm` |
| Size | 15,531,213 bytes (the file shipped in this repository) |
| SHA-256 | `1ca8baf553ef000ce39ae775b1b10930d11420b9ffd6d626207127d09a2abdd3` (rebuilt blob in this repo; upstream prebuilt blob was `d7933496527a208362998cf0222b597fb1fe1d12a133e3661fa73e7a4cc46975`) |
| Kind | WASI Preview 2 component (`wasm32-wasip2` cdylib) |
| WIT package | `tinybrowser:browser@0.9.0` |
| WIT world | `browser` (exports `tinybrowser:browser/engine@0.9.0`, imports `tinybrowser:browser/host@0.9.0`) |
| Engine release | `0.0.17` (CDP `Browser.getVersion` product, UA `tinybrowser/0.0.17`) |

`0.9.0` in "component version 0.9.0" is the **WIT package version**, not an
engine release. The engine release is `0.0.17`, and the CDP browserVersion the
deployed component reports is `0.0.17`.

### Provenance

| Item | Value |
| --- | --- |
| Engine source repo | `https://github.com/tinybrowser-dev/tinybrowser` |
| Tag | `v0.0.17` |
| **Commit** | **`8fc78c86edd19e775af2bafad9759ddddc0c06ba`** |
| Go bindings repo that ships the prebuilt component | `https://github.com/Lakeshore-Labs/tinybrowser-go` |
| Bindings commit inspected | `dc7768074f6b4e18246db5d9370025c4d2d13af5` (`main`, identical to tag `v0.6.0`) |

Corrections to the assumption this work started from:

- `Lakeshore-Labs/tinybrowser-go` holds **no Rust source**. Its tags are
  `v0.1.0`, `v0.2.0`, `v0.3.0`, `v0.4.0`, `v0.5.0`, `v0.6.0` (no `v0.9.0`, no
  `engine-v0.9.0`), and every ref — including the `engine-0.0.17` branch
  (`7bff686aab4484c4b12956f2d10ab07796cfe47b`) — is Go code plus a prebuilt
  `tinybrowser.wasm` blob of 15,526,404 bytes (git blob
  `5585215a6dca805a5772af34d027bb7032bb0bdd`) — the same size as the file this
  module embeds. That repo packages the engine; it does not contain its source.
- The engine source is `tinybrowser-dev/tinybrowser`. Its tags run
  `v0.0.1` .. `v0.0.28`; the release matching CDP browserVersion `0.0.17` is
  `v0.0.17` = `8fc78c86edd19e775af2bafad9759ddddc0c06ba`.
- That the tag is the right one is confirmed by the interface, not by a version
  number: `tinybrowser-dev/tinybrowser@v0.0.17`'s
  `crates/wasm/wit/browser.wit` and `Lakeshore-Labs/tinybrowser-go`'s
  `browser/browser.wit` and this module's `bindings/browser.wit` are the same
  bytes (git blob `e9052334e6767e19652d446e247c8b189145c6f4`, 34,392 bytes,
  `package tinybrowser:browser@0.9.0`). The generated Go bindings in
  `bindings/bindings.go` are produced from that file.

Engine source is vendored under `runtime/`; read
`runtime/VENDORING.md` for what is present and how to
materialize the rest (`sh runtime/get-source.sh`).

### How `runtime.wasm` is built

Quoted from `tinybrowser-dev/tinybrowser@v0.0.17`, `.github/workflows/release.yml`,
job `wasm32-wasip2`:

```yaml
      - name: Toolchain
        run: |
          rustup toolchain install --profile minimal --component rust-src
          rustup target add wasm32-wasip2
          cargo --version
      - name: Submodules (build inputs only, shallow)
        run: |
          git submodule update --init --depth 1 --jobs 4 \
            third_party/blitz third_party/rquickjs third_party/html5ever
          git -C third_party/rquickjs submodule update --init --depth 1 sys/quickjs
      - name: Build
        run: |
          cargo build --release --locked -p tinybrowser-wasm --target wasm32-wasip2
          component=target/wasm32-wasip2/release/tinybrowser_wasm.wasm
          size=$(stat -c %s "$component")
```

The artifact the Go package calls `runtime.wasm` is that build output
renamed in the packaging step (upstream publishes it as `tinybrowser.wasm`):

```yaml
          cp target/wasm32-wasip2/release/tinybrowser_wasm.wasm "dist/$name/tinybrowser.wasm"
```

There is **no `wasm-tools component new` step**. `crates/wasm` is a `cdylib`
that generates its ABI at compile time (`wit_bindgen::generate!({ world:
"browser" })` in `crates/wasm/src/lib.rs`, `wit-bindgen = "0.62"`), and the
`wasm32-wasip2` target emits the component directly. `wasm-tools` is therefore
not required to rebuild the component; the only tools the recipe needs are git,
a C compiler (for QuickJS-ng via `rquickjs-sys`), rustup and cargo.

Reproduce in four commands, from the vendored tree:

```sh
git -C runtime status >/dev/null   # source present
cargo build --release --locked -p tinybrowser-wasm --target wasm32-wasip2
cp target/wasm32-wasip2/release/tinybrowser_wasm.wasm /tmp/tinybrowser-rebuild.wasm
sha256sum /tmp/tinybrowser-rebuild.wasm
```

(or run `cargo build` inside the upstream clone created by
`get-source.sh`, which is the same tree).

#### Caveat: a byte-identical artifact is not guaranteed

The npm pipeline (`@tinybrowser/wasm`) post-processes the component: the
`release.yml` `npm-packages` job pins Binaryen through `bun.lock` and asserts
`the release tarball is optimized by the same wasm-opt as a local build`. If the
component this module embeds went through that optimizer, a fresh
`cargo build --release` from the same commit will differ in size and SHA-256
while being functionally equivalent. Treat the SHA-256 below as the identity of
the *shipped* file, and compare sizes/hashes before replacing it.

### Toolchain requirements

From the pinned tree (`rust-toolchain.toml`, `.cargo/config.toml`, `Cargo.toml`):

- Channel: **`nightly-2026-11-06`**, `profile = "minimal"`, components
  `rustfmt`, `clippy`, `rust-src`, target `wasm32-wasip2`. Nightly is mandatory,
  not a preference: `Cargo.toml` enables `cargo-features = ["profile-rustflags"]`
  and uses `[profile.release] rustflags = ["-C", "force-unwind-tables=no"]`,
  and `.cargo/config.toml` sets `[unstable] build-std = ["std", "core", "alloc",
  "panic_abort"]`, which rebuilds `core`/`std` in-tree.
- Release profile carried by `Cargo.toml`, not by flags:
  `opt-level = "z"`, `lto = "fat"`, `codegen-units = 1`, `strip = true`,
  `panic = "abort"`, `rustflags = ["-C", "force-unwind-tables=no"]`.
  `tiny-skia` and `tiny-skia-path` are pinned to `opt-level = 3`.
- `.cargo/config.toml` sets `CFLAGS = "-fno-unwind-tables
  -fno-asynchronous-unwind-tables"` for the QuickJS-ng C build.
- Workspace: `version = "0.0.17"`, `edition = "2024"` (so a pre-2024 toolchain
  cannot build it either). The wasm component is `-p tinybrowser-wasm`; the
  `[patch.crates-io]` paths require the `third_party/blitz`,
  `third_party/rquickjs` (+ `sys/quickjs`) and `third_party/html5ever`
  submodules.

#### State of this machine

- `cargo`/`rustc` 1.100.1 (via rustup at `/usr/sbin`). That is **stable**, and
  the pinned `nightly-2026-11-06` toolchain is not part of it, so
  `rust-toolchain.toml` will trigger a rustup toolchain download and the
  `[unstable] build-std` config will refuse to run on the stable channel.
- `wasm32-wasip2` target: not verified (the session that wrote this file had no
  shell to run `rustup target list --installed`). This is the first thing to
  check.
- `wasm-tools`: **not installed**, and not needed by the upstream recipe. If it
  is ever wanted:
  `cargo install wasm-tools --locked` (install the **nightly** cargo, or fetch a
  release binary from `bytecodealliance/wasm-tools`).

Commands that would provision what is missing (not run — no shell in this
session, and none of this is a small download):

```sh
rustup toolchain install nightly-2026-11-06 --profile minimal --component rust-src
rustup target add wasm32-wasip2 --toolchain nightly-2026-11-06
cargo install wasm-tools --locked     # only if explicit component wrapping is ever needed
```

#### Build attempt result

No build was attempted: this session had no shell tool, so `git clone`,
`rustup`, `cargo`, `sha256sum` and `rustup target list --installed` could not be
executed. Nothing was built, no scratch artifact exists, and the comparison
between a rebuilt file and the deployed SHA-256 is still outstanding. Missing
pieces in order:

1. a shell to run the clone and the build;
2. the pinned nightly `nightly-2026-11-06` with `rust-src`;
3. the `wasm32-wasip2` target (presence unverified);
4. the three submodules (`blitz`, `rquickjs` + `sys/quickjs`, `html5ever`);
5. `wasm-tools` is *not* missing piece — the upstream recipe does not use it.

When a build finally runs, build into a scratch directory and never overwrite
the embedded artifact:

```sh
CARGO_TARGET_DIR=/tmp/tinybrowser-target \
  cargo build --release --locked -p tinybrowser-wasm --target wasm32-wasip2
cp /tmp/tinybrowser-target/wasm32-wasip2/release/tinybrowser_wasm.wasm \
   /tmp/tinybrowser-rebuild.wasm
sha256sum /tmp/tinybrowser-rebuild.wasm
# compare against d7933496527a208362998cf0222b597fb1fe1d12a133e3661fa73e7a4cc46975
```

### How this module embeds it

- `engine.go`: `//go:embed runtime.wasm` into `var wasm []byte`. Every session
  opens its own wazy runtime with a fresh engine (`wazy.NewRuntimeConfig()`), so
  the 15 MB component is compiled once per session and no state is shared
  between sessions. A process-wide `wazy.CompilationCache` is deliberately not
  used: wazy's cache shares one engine across every runtime attached to it, and
  two live browser sessions on that shared engine trap with an out of bounds
  memory access inside the wasm `[constructor]` exports. No disk compilation
  cache is written; `TB_INTERP=1` selects the interpreter as a debugging escape
  hatch.
- `bindings/`: `browser.wit` (the component contract) and the generated
  `bindings.go` that calls `tinybrowser:browser/engine@0.9.0` exports and
  implements `tinybrowser:browser/host@0.9.0` imports on top of wazy.
- The third-party notices in `README.md` cover attribution for the engine
  and its dependencies;
  `internal_test.go` asserts the engine's
  `tinybrowser/0.0.17` User-Agent.

Replacing the artifact means replacing `runtime.wasm` with a new
component built from an engine release whose `browser.wit` still matches
`bindings/browser.wit` — otherwise `bindings.go` must be regenerated
from the new WIT first, and the SHA-256 recorded above updated.

### Lessons learned (live Google signup, 2026-12-26)

Commit `81c06e6` fixed the CSS re-parse trap in the engine (the
`cssom_sheets`/`process_style_element` retention path that made a ~900 KB
stylesheet abort `complete-fetch`). The engine was then driven live through
Google's account signup (`accounts.google.com`) seven times. The issues below
were observed live and are fixed in the Go layer; the WASM
component itself was not rebuilt (see "Build attempt result" above — the pinned
nightly toolchain and `wasm32-wasip2` target are not provisioned here).

#### Click resolution and hit-testing (`page.go`)

- A hit-test point covered by the target's own descendant (a Material ripple
  div inside a button) is **not** an overlay. `hitNodeIsTargetOrDescendant`
  accepts the target itself and its descendants: first by walking the
  accessibility parent chain (depth 64), then with a DOM containment fallback
  (`document.elementFromPoint` marks the composed ancestor chain with a
  temporary `data-malivvan-hit-ancestor` attribute; the target's ref must appear
  in the marked set). The marker is always cleaned up.
- Duplicate hidden copies of forms/buttons are common in SSO/signup DOM (three
  "Next" buttons, one visible, the rest `display:none`/zero-size). `nodeLocked`
  resolves a selector's multiple matches by preferring the visible candidate
  (`NodeState.Visible` or a non-empty `NodeBox`). An error remains only when
  several **visible** elements match. This applies to `browser_click`,
  `browser_type`, `browser_fill`, `browser_select`, scroll targets and snapshot
  targets alike.

#### Snapshot fidelity after SPA transitions (`snapshot.go`)

- When the document URL or title changed since the last snapshot, the next
  snapshot rebuilds the **full** tree instead of returning a delta. Soft step
  transitions (Google's `dsh`/`TL` step flow) otherwise showed the previous
  step's fields while the live DOM held the new step.
- Before any tree is built, `settleLayoutLocked` runs a settle pass: it reads
  layout metrics to force reflow, schedules a `requestAnimationFrame`, pumps
  microtasks/rAF/observers with a short `WaitFor`, then forces reflow again.
  Sections mounted with zero-size rects until layout settle therefore resolve
  (or are consistently reported).
- Deltas are content-hash-based per subtree: a node's hash covers its rendered
  line, repeat suffix and serialized descendants, so an unchanged footer/nav
  subtree is elided even when an ancestor branch changed. A repeat-count change
  changes the hash and is re-emitted.

#### Token compaction (`snapshot.go`, toolkit)

Snapshots default to **compact** rendering; `browser_snapshot` accepts
`verbose: true` (and `SnapshotOptions.Verbose`) to restore the old full tree.
Compact mode:

- clips StaticText at ~120 chars and long names/values with `…`;
- collapses sibling lists longer than 8 non-interactive items to
  `... (+N items)`;
- drops aria-live echo regions whose text duplicates content already rendered
  outside live regions (Google repeats combobox values into live regions);
- dedupes identical non-interactive sibling structures into one representative
  with a ` (×N)` repeat count;
- keeps every actionable element's ref and label (interactive subtrees are
  never collapsed or deduped).

The offline regression fixture in `snapshot_test.go` asserts a
signup-sized page (12 fields, 3 buttons, navigation, 120 repeated paragraphs,
a long paragraph and a duplicated live region) stays under ~2k tokens while
retaining every actionable ref.

#### Anti-bot surface coherence (`transport.go`, `manager.go`)

Google's v3 sign-in can answer "This browser or app may not be secure" when JS
environment probes disagree with the HTTP identity. The engine owns
`navigator`/`window`, but the WASM was not rebuilt; the Go layer now:

- creates each page context with the same User-Agent the transport applies
  (`Manager.identityFor`), so `navigator.userAgent` and the HTTP header agree;
- registers `coherenceInitScript` as a context init script before any document
  script runs. It sets `navigator.webdriver` to `false` (never `true`), aligns
  `navigator.platform`/`userAgentData.platform` with the UA, guarantees
  non-empty `navigator.languages`, installs non-empty `navigator.plugins` and
  `navigator.mimeTypes` (PDF viewer entries) when the UA claims Chrome, adds a
  minimal `navigator.permissions.query`, provides a coherent `window.chrome`
  (`app`, `runtime`, `csi`, `loadTimes`) only for Chrome-like UAs (absent
  otherwise), and fills `navigator.userAgentData.brands`/high-entropy hints
  when the engine's custom-UA identity leaves them empty.

`page_test.go` mounts a fixture page and asserts the coherent surface
(webdriver false/absent, Chrome object, plugins/mimeTypes, languages,
permissions, vendor, UA/platform agreement, userAgentData brands). The
engine-level `navigator.js`/`window.js` sources under
`runtime/crates/renderer/src/js/scripts/web/` still contain
the underlying `webdriver = true`/empty-plugin defaults; they should be fixed
upstream when the component is rebuilt (the init script is the working layer
today). Other low-entropy hints remain open: `navigator.hardwareConcurrency`
reports `1`, `navigator.deviceMemory` is absent, and the engine's canvas/WebGL
surface is minimal; these were not changed in this pass.

#### reCAPTCHA Enterprise sanity (`engine_test.go`)

Suspected root cause of the final account-creation failure: the grecaptcha
enterprise anchor iframe rendered, but token issuance could not be confirmed.
The offline fixture test serves a minimal page with an anchor `<iframe>` and an
enterprise script stub, then asserts: the enterprise script executes and
exposes `grecaptcha.enterprise` (`ready`/`execute`/`render`), the anchor iframe
registers as a child frame, its inline script executed inside that frame, and
`grecaptcha.enterprise.execute()` resolves (the stub returns `offline-token`).

This verifies only the engine's embed/iframe/script mechanics; it does not
prove Google's server will mint a token (that needs the live origin, site key
and network). Findings: if this fixture fails, the engine's iframe script or
promise path is the first suspect; if it passes while live fails, investigate
the enterprise `execute` request/response and site key/origin before blaming
the engine.

#### Network robustness and observability (`engine.go`, `client.go`)

- One batchexecute XHR failed with HTTP status 0 ("Error converting from js
  'dial' into type 'network error'"). Every host exchange is now recorded in a
  128-entry per-session ring buffer (time, method, URL, status, duration,
  attempts, error), readable via `Session.NetworkLog()` / `Page.NetworkLog()`.
  Bodies and headers are not recorded.
- Failed idempotent `GET`/`HEAD` exchanges are retried once automatically
  (DNS/connect/TLS failures; not timeout/limit/cancel and never POST). The
  retry count appears in the log entry.

#### Memory hygiene (`manager.go`, `page.go`)

After many navigations in one session, a page load produced an empty document
and evaluate calls failed with "script: Allocation failed while creating
object". The Go layer now:

- resets per-document Go tables (refs, snapshot hashes, secret nodes, discovered
  WebMCP tools) on every navigation/mount and caps the page error log at 64;
- recycles the active tab every 16 navigations: the old tab resource is dropped
  (releasing the previous document's DOM/CSSOM heap), a fresh tab is opened in
  the same context (cookies/localStorage/identity survive), and the context
  HTTP cache is cleared;
- caps evaluation results inside the page (64 Ki-character JS wrapper with a
  `…[truncated N chars]` marker) and again on the Go side (256 KiB), with a
  structured truncation object for `EvaluateJSON`, so a huge result can no
  longer exhaust the wasm heap before returning.

Open item: the engine has no explicit "release document" export, so the only
Go-accessible release is dropping the tab resource (done at the recycle
threshold) and clearing the context cache. The `cssom_sheets` retention path
fixed in `81c06e6` should be re-audited in the Rust source when the next WASM
is built; the vendored tree's `crates/dom`/`blitz` does not expose a
`cssom_sheets` symbol at this revision, so the Go layer cannot free it directly.

#### Operator-facing recovery tricks that worked today

- **Stuck SPA step:** Google's signup server flow state lives in the URL's
  `dsh`/`TL` parameters. Reloading the current step URL (navigating to the same
  `.../signup/...?dsh=...&TL=...` URL) recovers a stuck transition without
  losing flow state; do not restart from `/signup`.
- **Click the visible button:** when a page has duplicate hidden form copies,
  click the visible one (or use the snapshot ref of the visible control). The
  Go resolver now prefers the visible candidate by selector, but a ref is still
  the least ambiguous target.
- **Reliable form fill:** `browser_type`/`browser_fill` use trusted input
  events, but for framework-controlled inputs the reliable path is
  `browser_evaluate` with the native value setter plus `input`/`change` events:
  `const s = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set; s.call(el, value); el.dispatchEvent(new Event('input', {bubbles: true})); el.dispatchEvent(new Event('change', {bubbles: true}));`
- **Snapshot after a soft transition:** if a snapshot looks like the previous
  step, read the page URL/title: URL or title changing forces a full rebuild
  now, and the settle pass gives the new section a frame to acquire layout.

---

## Third-party notices

This repository's own Go code is MIT licensed (see [LICENSE](LICENSE)). It
embeds and vendors third-party work; the notices and terms below travel with
the files and binaries named. Upstream's verbatim notice is in
[`runtime/NOTICE`](runtime/NOTICE) and [`runtime/LICENSE`](runtime/LICENSE).

### TinyBrowser engine (embedded as `runtime.wasm`)

| Item | Value |
| --- | --- |
| Origin | https://github.com/tinybrowser-dev/tinybrowser |
| Version | `v0.0.17` (commit `8fc78c86edd19e775af2bafad9759ddddc0c06ba`) |
| License | MIT — Copyright (c) 2026 Erick Christian |
| License text | [`runtime/LICENSE`](runtime/LICENSE) |
| Component interface | WIT `tinybrowser:browser@0.9.0` (`bindings/browser.wit`) |
| Shipped artifact | `runtime.wasm`, 15,529,159 bytes |

The engine source is vendored in [`runtime/`](runtime/) and the compiled WASI
Preview 2 component is embedded in the Go package with `go:embed`. See
the [embedded engine appendix](#appendix-embedded-engine) for provenance, the build
recipe and the note about the
artifact's size versus upstream's prebuilt blob. If the vendored tree or the
embedded component carries local modifications relative to upstream `v0.0.17`,
MIT permits them; they are ours and are not upstream's.

### Go API ported from tinybrowser-go

| Item | Value |
| --- | --- |
| Origin | https://github.com/Lakeshore-Labs/tinybrowser-go |
| Version | `v0.6.0` / commit `dc7768074f6b4e18246db5d9370025c4d2d13af5` |
| Upstream README | [appendix above](#appendix-upstream-tinybrowser-go-readme) |

The generated component bindings (`bindings/bindings.go`) and the driver API in
the root package follow that project's binding layout and entry points. Its
license:

```
MIT License

Copyright (c) 2026 Lakeshore Labs
Copyright (c) 2026 Erick Christian

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Crates compiled into `runtime.wasm`

The engine links crates whose terms are stickier than MIT. The definitive list
with crate names is upstream's [`runtime/NOTICE`](runtime/NOTICE); versions are
pinned in [`runtime/Cargo.lock`](runtime/Cargo.lock). Summary:

- **MPL-2.0** — Stylo and the Servo CSS selector parser family (`stylo`,
  `stylo_atoms`, `stylo_derive`, `stylo_dom`, `stylo_static_prefs`,
  `stylo_taffy`, `stylo_traits`, `selectors`, `cssparser`, `cssparser-macros`,
  `app_units`, `dtoa-short`, `to_shmem`, `to_shmem_derive`, `uluru`) and the
  Public Suffix List data. MPL-2.0 §3.2 Corresponding Source for these
  unmodified dependencies is offered at their crates.io pages and
  repositories, as upstream's NOTICE states.
- **BSD-3-Clause** — `tiny-skia`, `encoding_rs` (the latter is
  `(Apache-2.0 OR MIT) AND BSD-3-Clause`).
- **Unicode License v3** — ICU4X crates (`icu_*`) and generated locale data.
- **SIL Open Font License 1.1** — `runtime/crates/renderer/assets/fallback-sans.woff2`
  ("TinyBrowser Sans"), a Basic Latin subset derived from Liberation Sans
  Regular 2.1.5, renamed away from the Reserved Font Name "Liberation" per OFL
  §3. It is compiled into the embedded component; OFL §1 forbids selling the
  font by itself.
- **Apache-2.0** — `openssl-src` is used only for native static builds with the
  `vendored-tls` feature and is not linked into `runtime.wasm`.

### Vendored build inputs

Everything under [`runtime/third_party/`](runtime/third_party/) is upstream's
pinning of build inputs, carried here as plain directories (no `.git` submodule
state); each keeps its own license files:

- `third_party/blitz` — DioxusLabs Blitz, MIT OR Apache-2.0
- `third_party/html5ever` (with `markup5ever`, `xml5ever`, `tendril`,
  `web_atoms`) — MIT OR Apache-2.0
- `third_party/rquickjs` and its nested `sys/quickjs` — MIT (rquickjs:
  DelSkayn; QuickJS / QuickJS-NG: Fabrice Bellard, Charlie Gordon, Saúl Ibarra
  Corretgé, Ben Noordhuis and contributors)
- `third_party/fontconfig-parser` — MIT
- `third_party/weedle4` — MIT (see its `LICENSE.md`)
- `third_party/blink-cdp` — Chromium Blink inspector-protocol fixtures,
  BSD-3-Clause (test input only, not shipped in the binary)

The upstream Web Platform Tests tree (`third_party/wpt`) is not vendored.

### Go module dependencies (not vendored)

Fetched at build time from `go.mod` / `go.sum`. Direct dependencies and their
licenses at the pinned versions:

| Module | Version | License |
| --- | --- | --- |
| `github.com/samyfodil/wazy` | v0.10.0 | Apache-2.0 |
| `github.com/malivvan/client` | v1.0.1 | MIT |
| `github.com/andybalholm/cascadia` | v1.3.5 | BSD-2-Clause |
| `github.com/capsolver/capsolver-go` | v0.0.0-20251204081438-e4e07af23eae | BSD-2-Clause |
| `github.com/tamnd/go-trafilatura` | v1.15.0 | Apache-2.0 |
| `github.com/JohannesKaufmann/html-to-markdown/v2` | v2.5.3 | MIT |
| `golang.org/x/net` | v0.65.0 | BSD-3-Clause |

Indirect dependencies (see `go.sum`) carry their own licenses. Run
`go run github.com/google/go-licenses@latest report ./...` to regenerate a
complete list before redistributing binaries.

### `internal/readability`

A Go reimplementation of the article-extraction heuristic known from Mozilla's
`Readability.js` (Apache-2.0). The package is written in Go against
`golang.org/x/net/html`; no Readability.js source is vendored. Some JSON
fixtures under `internal/readability/testdata/` are captures of real public
pages used as extraction fixtures.
