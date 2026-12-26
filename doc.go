// Package browser drives a real rendering engine embedded as WebAssembly: it
// opens sessions, mounts or navigates pages, clicks and types, captures the
// accessibility tree as compact snapshots for LLM consumption, evaluates
// JavaScript, screenshots the viewport, logs network activity, and keeps a
// stealth-coherent transport, cookie jar and captcha solver around it.
//
// The engine is TinyBrowser 0.0.17 (github.com/tinybrowser-dev/tinybrowser,
// MIT) driven through versioned WIT bindings generated for wazy. The Go API
// follows github.com/Lakeshore-Labs/tinybrowser-go (MIT). See the
// third-party notices and embedded-engine appendix in README.md. Everything builds
// with CGO_ENABLED=0 and needs no browser installation.
package browser
