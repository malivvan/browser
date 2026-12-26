package tokenest

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEstimate(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"a", 1},
		{"abc", 1},
		{"abcd", 2},
		{"abcdef", 2},
		{"é", 1},
		{strings.Repeat("x", 300), 100},
	}
	for _, tc := range cases {
		if got := Estimate(tc.in); got != tc.want {
			t.Errorf("Estimate(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	if got := Estimate("héllo wörld"); got != (utf8.RuneCountInString("héllo wörld")+2)/3 {
		t.Errorf("Estimate multi-byte = %d", got)
	}
}

func TestEstimateJSON(t *testing.T) {
	plain := Estimate(`hello`)
	// JSON quoting adds two characters plus escaping for quotes/backslashes.
	if got := EstimateJSON("hello"); got != Estimate(`"hello"`) {
		t.Errorf("EstimateJSON(hello) = %d, want %d", got, Estimate(`"hello"`))
	}
	if got := EstimateJSON("a\"b"); got != Estimate(`"a\"b"`) {
		t.Errorf("EstimateJSON(quote) = %d, want %d", got, Estimate(`"a\"b"`))
	}
	// HTML-escapable characters stay unescaped (encoding without SetEscapeHTML).
	if got := EstimateJSON("<a>&"); got != Estimate(`"<a>&"`) {
		t.Errorf("EstimateJSON(html) = %d, want %d", got, Estimate(`"<a>&"`))
	}
	if plain <= 0 {
		t.Error("plain estimate should be positive")
	}
}
