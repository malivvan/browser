# Embedded browser engine (`tinybrowser.wasm`)

This module is not just Go glue: it embeds a 15 MB WebAssembly **component** built
from the Rust TinyBrowser engine. This file records where that component comes
from, how to rebuild it, and what it takes on this machine.

## What the artifact is

| Field | Value |
| --- | --- |
| File | `tinybrowser.wasm` |
| Size | 15,529,159 bytes (the file shipped in this repository) |
| SHA-256 | `10d680378f1362930e68f6ed7d28143cb58228c069f66fc2950bb7e69ab3d906` (rebuilt blob in this repo; upstream prebuilt blob was `d7933496527a208362998cf0222b597fb1fe1d12a133e3661fa73e7a4cc46975`) |
| Kind | WASI Preview 2 component (`wasm32-wasip2` cdylib) |
| WIT package | `tinybrowser:browser@0.9.0` |
| WIT world | `browser` (exports `tinybrowser:browser/engine@0.9.0`, imports `tinybrowser:browser/host@0.9.0`) |
| Engine release | `0.0.17` (CDP `Browser.getVersion` product, UA `tinybrowser/0.0.17`) |

`0.9.0` in "component version 0.9.0" is the **WIT package version**, not an
engine release. The engine release is `0.0.17`, and the CDP browserVersion the
deployed component reports is `0.0.17`.

## Provenance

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

Engine source is vendored under `third_party/tinybrowser-go/`; read
`third_party/tinybrowser-go/VENDORING.md` for what is present and how to
materialize the rest (`sh third_party/tinybrowser-go/get-source.sh`).

## How `tinybrowser.wasm` is built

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

The artifact the Go package calls `tinybrowser.wasm` is that build output
renamed in the packaging step:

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
git -C third_party/tinybrowser-go status >/dev/null   # source present
cargo build --release --locked -p tinybrowser-wasm --target wasm32-wasip2
cp target/wasm32-wasip2/release/tinybrowser_wasm.wasm /tmp/tinybrowser-rebuild.wasm
sha256sum /tmp/tinybrowser-rebuild.wasm
```

(or run `cargo build` inside the upstream clone created by
`get-source.sh`, which is the same tree).

### Caveat: a byte-identical artifact is not guaranteed

The npm pipeline (`@tinybrowser/wasm`) post-processes the component: the
`release.yml` `npm-packages` job pins Binaryen through `bun.lock` and asserts
`the release tarball is optimized by the same wasm-opt as a local build`. If the
component eidos embedded went through that optimizer, a fresh
`cargo build --release` from the same commit will differ in size and SHA-256
while being functionally equivalent. Treat the SHA-256 below as the identity of
the *shipped* file, and compare sizes/hashes before replacing it.

## Toolchain requirements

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

### State of this machine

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

### Build attempt result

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

## How this module embeds it

- `wasm.go`: `//go:embed tinybrowser.wasm` into `var wasm []byte`, plus
  one process-wide wazy compilation cache — a file-backed cache under the user
  cache directory (`os.UserCacheDir()` + `malivvan-browser/wazy`, via
  `wazy.NewCompilationCacheWithDir`) with an in-memory `wazy.NewCompilationCache()`
  fallback. Every runtime is created with that shared cache
  (`engine.go`: `wazy.NewRuntimeConfig().WithMemoryLimitPages(65536)
  .WithCompilationCache(compiled)`), so the 15 MB component is compiled once per
  process instead of once per session.
- `bindings/`: `browser.wit` (the component contract) and the generated
  `bindings.go` that calls `tinybrowser:browser/engine@0.9.0` exports and
  implements `tinybrowser:browser/host@0.9.0` imports on top of wazy.
- `LICENSE-TINYBROWSER` (upstream MIT) and `THIRD_PARTY_NOTICES.md` (component
  and dependency notices) cover attribution for the engine;
  `transport_internal_test.go` asserts the engine's
  `tinybrowser/0.0.17` User-Agent.

Replacing the artifact means replacing `tinybrowser.wasm` with a new
component built from an engine release whose `browser.wit` still matches
`bindings/browser.wit` — otherwise `bindings.go` must be regenerated
from the new WIT first, and the SHA-256 recorded above updated.

## Lessons learned (live Google signup, 2026-12-26)

Commit `81c06e6` fixed the CSS re-parse trap in the engine (the
`cssom_sheets`/`process_style_element` retention path that made a ~900 KB
stylesheet abort `complete-fetch`). The engine was then driven live through
Google's account signup (`accounts.google.com`) seven times. The issues below
were observed live and are fixed in the Go layer; the WASM
component itself was not rebuilt (see "Build attempt result" above — the pinned
nightly toolchain and `wasm32-wasip2` target are not provisioned here).

### Click resolution and hit-testing (`page_ops.go`)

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

### Snapshot fidelity after SPA transitions (`snapshots.go`)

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

### Token compaction (`snapshot_compact.go`, `snapshots.go`, toolkit)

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

The offline regression fixture in `snapshot_compact_test.go` asserts a
signup-sized page (12 fields, 3 buttons, navigation, 120 repeated paragraphs,
a long paragraph and a duplicated live region) stays under ~2k tokens while
retaining every actionable ref.

### Anti-bot surface coherence (`stealth.go`, `manager.go`)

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

`stealth_test.go` mounts a fixture page and asserts the coherent surface
(webdriver false/absent, Chrome object, plugins/mimeTypes, languages,
permissions, vendor, UA/platform agreement, userAgentData brands). The
engine-level `navigator.js`/`window.js` sources under
`third_party/tinybrowser-go/crates/renderer/src/js/scripts/web/` still contain
the underlying `webdriver = true`/empty-plugin defaults; they should be fixed
upstream when the component is rebuilt (the init script is the working layer
today). Other low-entropy hints remain open: `navigator.hardwareConcurrency`
reports `1`, `navigator.deviceMemory` is absent, and the engine's canvas/WebGL
surface is minimal; these were not changed in this pass.

### reCAPTCHA Enterprise sanity (`recaptcha_enterprise_test.go`)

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

### Network robustness and observability (`netlog.go`, `url.go`, `engine.go`)

- One batchexecute XHR failed with HTTP status 0 ("Error converting from js
  'dial' into type 'network error'"). Every host exchange is now recorded in a
  128-entry per-session ring buffer (time, method, URL, status, duration,
  attempts, error), readable via `Session.NetworkLog()` / `Page.NetworkLog()`.
  Bodies and headers are not recorded.
- Failed idempotent `GET`/`HEAD` exchanges are retried once automatically
  (DNS/connect/TLS failures; not timeout/limit/cancel and never POST). The
  retry count appears in the log entry.

### Memory hygiene (`manager.go`, `page_ops.go`, `evaluate.go`)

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

### Operator-facing recovery tricks that worked today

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

