# Third-party notices

This repository's own code is MIT licensed (see [LICENSE](LICENSE)). It embeds
and vendors third-party work, listed here. Nothing in this list restricts the
MIT licensing of this repository's own files, but the terms below travel with
the files and binaries named.

## 1. TinyBrowser engine (embedded as `tinybrowser.wasm`)

| Item | Value |
| --- | --- |
| Origin | https://github.com/tinybrowser-dev/tinybrowser |
| Version | `v0.0.17` (commit `8fc78c86edd19e775af2bafad9759ddddc0c06ba`) |
| License | MIT — Copyright (c) 2026 Erick Christian |
| License text | [`third_party/tinybrowser-go/LICENSE`](third_party/tinybrowser-go/LICENSE) |
| Component interface | WIT `tinybrowser:browser@0.9.0` (`bindings/browser.wit`) |
| Shipped artifact | `tinybrowser.wasm`, 15,529,159 bytes |

The engine source is vendored in [`third_party/tinybrowser-go/`](third_party/tinybrowser-go/)
and the compiled WASI Preview 2 component is embedded in the Go package with
`go:embed`. See [ENGINE.md](ENGINE.md) for provenance, the build recipe and the
note about the artifact's size versus upstream's prebuilt blob.

**Patches.** If the vendored tree or the embedded component carries local
modifications relative to upstream `v0.0.17`, MIT permits them; they are ours
and are not upstream's. `ENGINE.md` records what is known about the shipped
artifact (including that its byte size differs from the 15,526,404-byte blob
published by `Lakeshore-Labs/tinybrowser-go`).

## 2. Go API ported from tinybrowser-go

| Item | Value |
| --- | --- |
| Origin | https://github.com/Lakeshore-Labs/tinybrowser-go |
| Version | `v0.6.0` / commit `dc7768074f6b4e18246db5d9370025c4d2d13af5` |
| License | MIT — Copyright (c) 2026 Lakeshore Labs, Copyright (c) 2026 Erick Christian |
| License text | [`LICENSE-TINYBROWSER`](LICENSE-TINYBROWSER) |
| Upstream README | [`docs/tinybrowser-go-README.md`](docs/tinybrowser-go-README.md) |

The generated component bindings (`bindings/bindings.go`) and the driver API in
the root package follow that project's binding layout and entry points.

## 3. Third-party code compiled into `tinybrowser.wasm`

The engine links crates whose terms are stickier than MIT. The definitive list
with crate names is upstream's
[`third_party/tinybrowser-go/NOTICE`](third_party/tinybrowser-go/NOTICE), which
ships here verbatim; the versions are the ones pinned in
[`third_party/tinybrowser-go/Cargo.lock`](third_party/tinybrowser-go/Cargo.lock).
Summary:

- **MPL-2.0** — Stylo and the Servo CSS selector parser family (`stylo`,
  `stylo_atoms`, `stylo_derive`, `stylo_dom`, `stylo_static_prefs`,
  `stylo_taffy`, `stylo_traits`, `selectors`, `cssparser`, `cssparser-macros`,
  `app_units`, `dtoa-short`, `to_shmem`, `to_shmem_derive`, `uluru`), plus the
  Public Suffix List data (`crates/cookies/src/public_suffix_list.dat`).
  License text: https://www.mozilla.org/MPL/2.0/ — MPL-2.0 §3.2 Corresponding
  Source for these unmodified dependencies is offered at their crates.io pages
  and repositories, as upstream's NOTICE states.
- **BSD-3-Clause** — `tiny-skia`, `encoding_rs` (the latter is
  `(Apache-2.0 OR MIT) AND BSD-3-Clause`).
- **Unicode License v3** — ICU4X crates (`icu_*`) and generated locale data.
  https://www.unicode.org/license.txt
- **SIL Open Font License 1.1** — `crates/renderer/assets/fallback-sans.woff2`
  ("TinyBrowser Sans"), a Basic Latin subset derived from Liberation Sans
  Regular 2.1.5, renamed away from the Reserved Font Name "Liberation" per OFL
  §3. This font is compiled into the embedded component, so the OFL notice and
  the OFL text in upstream's NOTICE travel with this repository and its
  binaries. OFL §1 forbids selling the font by itself.
- **Apache-2.0** — `openssl-src` is used only for native static builds with the
  `vendored-tls` feature. It is **not** linked into the `wasm32-wasip2`
  component embedded here.

## 4. Vendored Rust submodules and crates

Everything under `third_party/tinybrowser-go/third_party/` is upstream's
pinning of build inputs, carried here as plain directories (no `.git`
submodule state). Each keeps its own license files:

- `third_party/blitz` — DioxusLabs Blitz, MIT OR Apache-2.0
  (`LICENSE-MIT`, `LICENSE-APACHE`)
- `third_party/html5ever` (with `markup5ever`, `xml5ever`, `tendril`,
  `web_atoms`) — MIT OR Apache-2.0
- `third_party/rquickjs` and its nested `sys/quickjs` — MIT (rquickjs:
  DelSkayn; QuickJS / QuickJS-NG: Fabrice Bellard, Charlie Gordon, Saúl Ibarra
  Corretgé, Ben Noordhuis and contributors)
- `third_party/fontconfig-parser` — MIT
- `third_party/weedle4` — MIT (see its `LICENSE.md`)
- `third_party/blink-cdp` — Chromium Blink inspector-protocol fixtures, BSD-3-Clause
  (test input only, per upstream's NOTICE: not shipped in the binary)

The upstream Web Platform Tests tree (`third_party/wpt`) is **not** vendored
here.

## 5. Go module dependencies (not vendored)

Fetched at build time from `go.mod` / `go.sum`. The licenses of the direct
dependencies were checked against the module cache at the pinned versions:

| Module | Version | License |
| --- | --- | --- |
| `github.com/samyfodil/wazy` | v0.8.2 | Apache-2.0 |
| `github.com/malivvan/client` | v1.0.1 | MIT |
| `github.com/andybalholm/cascadia` | v1.3.5 | BSD-2-Clause (Andy Balholm) |
| `github.com/capsolver/capsolver-go` | v0.0.0-20251204081438-e4e07af23eae | BSD-2-Clause |
| `github.com/tamnd/go-trafilatura` | v1.15.0 | Apache-2.0 |
| `github.com/JohannesKaufmann/html-to-markdown/v2` | v2.5.3 | MIT |
| `golang.org/x/net` | v0.65.0 | BSD-3-Clause (The Go Authors) |

Indirect dependencies (see `go.sum`) each carry their own license. Run
`go run github.com/google/go-licenses@latest report ./...` to regenerate a
complete list before redistributing binaries.

## 6. `internal/readability`

A Go reimplementation of the article-extraction heuristic known from Mozilla's
`Readability.js` (Apache-2.0). The package here is written in Go against
`golang.org/x/net/html` and states in its doc comment that it "implements an
algorithm similar to Mozilla's Readability.js"; no Readability.js source is
vendored. Some of its JSON fixtures under `internal/readability/testdata/`
are captures of real public pages used as extraction fixtures.
