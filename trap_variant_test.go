package browser_test

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func repeatByte(b string, n int) string {
	return strings.Repeat(b, n)
}

// TestSignupTrapSynthetic probes whether the trap depends on the raw style
// text size, the CSS content, or the surrounding page. Cases come from
// EIDOS_SYNTH_CASES (comma-separated); each case is a minimal document.
func TestSignupTrapSynthetic(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	wrapHead := func(inner string) string {
		return "<!doctype html><html><head><meta charset=\"utf-8\"><title>t</title>" + inner +
			"</head><body><p id=m>MARKER-OK</p></body></html>"
	}
	wrapBody := func(inner string) string {
		return "<!doctype html><html><head><title>t</title></head><body>" + inner +
			"<p id=m>MARKER-OK</p></body></html>"
	}
	styleDoc := func(css string) string {
		return wrapHead("<style>" + css + "</style>")
	}
	cases := map[string]string{
		"style-899k-a":       styleDoc(repeatByte("a", 899000)),
		"style-900k-a":       styleDoc(repeatByte("a", 900000)),
		"style-901k-a":       styleDoc(repeatByte("a", 901000)),
		"style-900k-space":   styleDoc(repeatByte(" ", 900000)),
		"style-900k-rules":   styleDoc(repeatByte(".z0{margin:0}", 900000/13)),
		"style-900k-comment": styleDoc("/*" + repeatByte("x", 899998) + "*/"),
		"style-900k-var":     styleDoc(":root{--x:0}" + repeatByte(" ", 900000-13)),
		"div-900k-a":         wrapBody("<div>" + repeatByte("a", 900000) + "</div>"),
		"comment-900k-a":     wrapBody("<!--" + repeatByte("a", 900000) + "-->"),
		"script-900k-a":      wrapHead("<script>" + repeatByte("a", 900000) + "</script>"),
	}
	spec := strings.TrimSpace(os.Getenv("EIDOS_SYNTH_CASES"))
	if spec == "" {
		t.Skip("set EIDOS_SYNTH_CASES to run")
	}
	_ = wrapBody
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		html, ok := cases[name]
		if !ok {
			t.Fatalf("unknown case %q", name)
		}
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, []byte(html), 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("CASE %s (%d bytes) TRAP after %s: %v", name, len(html), elapsed, err)
			case err != nil:
				t.Logf("CASE %s (%d bytes) ERROR after %s: %v", name, len(html), elapsed, err)
			default:
				t.Logf("CASE %s (%d bytes) OK after %s marker=%v textlen=%d", name, len(html), elapsed, strings.Contains(text, "MARKER-OK"), len(text))
			}
		})
	}
}

// TestSignupTrapCSS loads real CSS slices from /tmp/signup_engine.html into a
// minimal document to isolate the stylesheet content that traps. Cases come
// from EIDOS_CSS_CASES.
func TestSignupTrapCSS(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	const styleContent = 18811
	css := func(lo, hi int) string {
		return string(raw[styleContent+lo : styleContent+hi])
	}
	doc := func(cssText string) []byte {
		return []byte("<!doctype html><html><head><meta charset=\"utf-8\"><title>t</title><style>" +
			cssText + "</style></head><body><p id=m>MARKER-OK</p></body></html>")
	}
	absDoc := func(lo, hi int) []byte {
		return doc(string(raw[lo:hi]))
	}
	cases := map[string][]byte{
		"css-0-916000":      doc(css(0, 916000-styleContent)),
		"css-0-917100":      doc(css(0, 917100-styleContent)),
		"css-0-917148":      doc(css(0, 917148-styleContent)),
		"css-0-917152":      doc(css(0, 917152-styleContent)),
		"css-0-918000":      doc(css(0, 918000-styleContent)),
		"css-window-all":    absDoc(18811, 961499),
		"css-window-916152": absDoc(916000, 917152),
		"css-window-916100": absDoc(916087, 917100),
		"css-window-916988": absDoc(916988, 917100),
		"css-window-917100": absDoc(917100, 917950),
		"css-window-917950": absDoc(917950, 961499),
		"css-window-918411": absDoc(918411, 961499),
		"css-window-940000": absDoc(940000, 961499),
	}
	spec := strings.TrimSpace(os.Getenv("EIDOS_CSS_CASES"))
	if spec == "" {
		t.Skip("set EIDOS_CSS_CASES to run")
	}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		html, ok := cases[name]
		if !ok && strings.HasPrefix(name, "css-0-") {
			n, err := strconv.Atoi(strings.TrimPrefix(name, "css-0-"))
			if err == nil && n >= styleContent && n <= len(raw) {
				html = doc(css(0, n-styleContent))
				ok = true
			}
		}
		if !ok && strings.HasPrefix(name, "rules-") {
			n, err := strconv.Atoi(strings.TrimPrefix(name, "rules-"))
			if err == nil {
				html = doc(strings.Repeat(".z0{margin:0}", n/13))
				ok = true
			}
		}
		if !ok {
			t.Fatalf("unknown css case %q", name)
		}
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, html, 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("CSS %s (%d bytes) TRAP after %s: %v", name, len(html), elapsed, err)
			case err != nil:
				t.Logf("CSS %s (%d bytes) ERROR after %s: %v", name, len(html), elapsed, err)
			default:
				t.Logf("CSS %s (%d bytes) OK after %s marker=%v textlen=%d", name, len(html), elapsed, strings.Contains(text, "MARKER-OK"), len(text))
			}
		})
	}
}

// TestSignupTrapEdits applies named structural edits to the real captured page
// and reports whether the full page still traps. Cases come from
// EIDOS_EDIT_CASES (comma-separated). Offsets are fixed to /tmp/signup_engine.html.
func TestSignupTrapEdits(t *testing.T) {
	if os.Getenv("EIDOS_LIVE_TESTS") == "" {
		t.Skip("live engine test; set EIDOS_LIVE_TESTS=1 to run")
	}
	raw, err := os.ReadFile("/tmp/signup_engine.html")
	if err != nil {
		t.Skipf("no captured page: %v", err)
	}
	const (
		styleContent = 18811
		ruleStart    = 917100
		ruleEnd      = 917950
		declStart    = 917108
		declEnd      = 917159
		styleClose   = 961499 // offset of "</style>" start
	)
	splice := func(cut, resume int, between string) []byte {
		out := make([]byte, 0, len(raw)-(resume-cut)+len(between))
		out = append(out, raw[:cut]...)
		out = append(out, between...)
		out = append(out, raw[resume:]...)
		return out
	}
	truncStyle := func(n int) []byte {
		// keep raw[:n], close the style element, then keep the rest after the
		// original closing tag
		return splice(n, styleClose, "</style>")
	}
	insertTags := func(offsets []int, tag string) []byte {
		parts := make([][]byte, 0, len(offsets)*2+1)
		prev := 0
		for _, off := range offsets {
			parts = append(parts, raw[prev:off], []byte(tag))
			prev = off
		}
		parts = append(parts, raw[prev:])
		return bytes.Join(parts, nil)
	}
	edits := map[string][]byte{
		"split-style-chunks":    insertTags([]int{258811, 498811, 738811}, "</style><style>"),
		"comment-wrap-style":    bytes.Join([][]byte{raw[:styleContent], []byte("/*"), raw[styleContent:styleClose], []byte("*/"), raw[styleClose:]}, nil),
		"comment-open-style":    bytes.Join([][]byte{raw[:styleContent], []byte("/*"), raw[styleContent:]}, nil),
		"drop-tcucfd-rule":      splice(ruleStart, ruleEnd, ""),
		"drop-tcucfd-decl":      splice(declStart, declEnd, ""),
		"drop-style-first-100k": splice(styleContent, styleContent+100000, ""),
		"drop-style-first-500k": splice(styleContent, styleContent+500000, ""),
		"drop-916000-917152":    splice(916000, 917152, ""),
		"drop-916000-917100":    splice(916000, 917100, ""),
		"drop-916087-916565":    splice(916087, 916565, ""),
		"drop-916565-916988":    splice(916565, 916988, ""),
		"drop-916262-916565":    splice(916262, 916565, ""),
		"drop-916565-916822":    splice(916565, 916822, ""),
		"drop-916822-916988":    splice(916822, 916988, ""),
		"drop-916988-917100":    splice(916988, 917100, ""),
		"drop-916087-916262":    splice(916087, 916262, ""),
		"trunc-style-916000":    truncStyle(916000),
		"trunc-style-917100":    truncStyle(917100),
		"trunc-style-917148":    truncStyle(917148),
		"trunc-style-917152":    truncStyle(917152),
		"trunc-style-917950":    truncStyle(917950),
		"drop-rule-and-spaces":  splice(ruleStart, ruleEnd, strings.Repeat(" ", ruleEnd-ruleStart)),
	}
	spec := strings.TrimSpace(os.Getenv("EIDOS_EDIT_CASES"))
	if spec == "" {
		t.Skip("set EIDOS_EDIT_CASES to run")
	}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		html, ok := edits[name]
		if !ok {
			t.Fatalf("unknown edit %q", name)
		}
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			trapped, text, err := renderHTMLReplay(t, html, 45*time.Second)
			elapsed := time.Since(start).Round(time.Millisecond)
			switch {
			case trapped:
				t.Logf("EDIT %s (%d bytes) TRAP after %s: %v", name, len(html), elapsed, err)
			case err != nil:
				t.Logf("EDIT %s (%d bytes) ERROR after %s: %v", name, len(html), elapsed, err)
			default:
				t.Logf("EDIT %s (%d bytes) OK after %s textlen=%d head=%.60q", name, len(html), elapsed, len(text), text)
			}
		})
	}
}
