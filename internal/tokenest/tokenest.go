// Package tokenest provides the conservative, deterministic token estimate
// used for extraction results and snapshot budgeting. It is a leaf package so
// every consumer measures the same way without importing each other.
package tokenest

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Estimate returns a conservative token estimate for s. runes/3 is
// deliberately tighter than runes/4: code and tool output carry many
// punctuation and short tokens where four runes per token under-counts by a
// quarter or more.
func Estimate(s string) int {
	return (utf8.RuneCountInString(s) + 2) / 3
}

// EstimateJSON estimates s as the framework renders a string tool result:
// JSON-encoded without HTML escaping. Measuring that form keeps escapes and
// newlines honest when a producer and the runtime's backstop share a ceiling.
func EstimateJSON(s string) int {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return Estimate(s)
	}
	return Estimate(strings.TrimSuffix(buf.String(), "\n"))
}
