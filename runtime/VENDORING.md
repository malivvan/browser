# Vendored tinybrowser engine source

This directory pins the Rust source of the engine that this module embeds as
`runtime.wasm` at the repository root. See [`../../README.md#appendix-embedded-engine`](../../README.md#appendix-embedded-engine)
for the full provenance, build recipe and embedding notes.

## Provenance

| Item | Value |
| --- | --- |
| Engine source repo | `https://github.com/tinybrowser-dev/tinybrowser` |
| Tag | `v0.0.17` |
| Commit | `8fc78c86edd19e775af2bafad9759ddddc0c06ba` |
| Component interface | `package tinybrowser:browser@0.9.0`, world `browser` |
| Go bindings repo | `https://github.com/Lakeshore-Labs/tinybrowser-go` |
| Bindings commit inspected | `dc7768074f6b4e18246db5d9370025c4d2d13af5` (`main`, equals tag `v0.6.0`) |

Two corrections to the original plan, both verified against the GitHub API:

- `Lakeshore-Labs/tinybrowser-go` contains **no Rust source**. Every tag
  (`v0.1.0` .. `v0.6.0`), `main`, and the `engine-0.0.17` branch are Go code
  plus a prebuilt `tinybrowser.wasm` blob (15,526,404 bytes, git blob
  `5585215a6dca805a5772af34d027bb7032bb0bdd`). It carries the engine, not the
  engine's source.
- There is no `0.9.0` tag anywhere. `0.9.0` is the **WIT package version** of
  `tinybrowser:browser@0.9.0`, not an engine release. The engine release is
  `0.0.17` (the CDP `Browser.getVersion` product and the User-Agent
  `tinybrowser/0.0.17`). The `v0.0.17` tree's
  `crates/wasm/wit/browser.wit` is byte-identical to this module's
  `bindings/browser.wit` (same git blob
  `e9052334e6767e19652d446e247c8b189145c6f4`, 34,392 bytes), which is how the
  engine release is tied to this interface.

## What is in this directory

The whole upstream Rust workspace is materialized here verbatim from the pinned
commit (modulo `.git`, `target/`, `node_modules/`, the WPT tree and image
fixtures): root `Cargo.toml`/`Cargo.lock`/`build.rs`, `src/`, `crates/` (the
engine crates plus `crates/wasm`, which builds the component), the build
submodules under `third_party/` (`blitz`, `rquickjs` with its nested
`sys/quickjs`, `html5ever`, plus the vendored `fontconfig-parser` and
`weedle4`), `apps/`, `packages/`, `tools/`, `docs/` and `tests/`.

- `third_party/blitz`, `third_party/rquickjs` (with `sys/quickjs`) and
  `third_party/html5ever` are `[patch.crates-io]` path dependencies; the build
  fails without them.
- The wasm build needs the pinned nightly (`nightly-2026-11-06`) plus
  `rust-src` and the `wasm32-wasip2` target, not the stable toolchain.
- `get-source.sh` (added here, not upstream) re-fetches the same tree from the
  pinned commit into a scratch directory; it never touches `runtime.wasm`.
- `VENDORING.md` is this file; `AGENTS.md`, `CONTRIBUTING.md`, `README.md`,
  `CREDITS.md`, `LICENSE` and `NOTICE` are upstream's own.

## License

The engine is MIT (`LICENSE` in this directory, upstream
`tinybrowser-dev/tinybrowser`). It links crates under MPL-2.0, BSD-3-Clause,
Unicode-3.0, Apache-2.0 and SIL OFL 1.1 (the built-in fallback font); the
upstream `NOTICE` in this directory records those terms and
`../../README.md` (Third-party notices) summarizes them for this repository.
