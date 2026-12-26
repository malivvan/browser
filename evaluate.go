package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	browser "github.com/malivvan/browser/bindings"
)

// evaluateWait bounds how long Evaluate waits for an answer. The engine gives a promise 30 seconds itself.
const evaluateWait = 40 * time.Second

// Size caps for evaluation results. A page script can otherwise return a result
// large enough to exhaust the wasm JS heap ("Allocation failed while creating
// object"), killing the call and the session. The JS wrapper caps before the
// value crosses the engine boundary; these Go limits are the last line.
const (
	maxEvaluateResultChars = 64 * 1024
	maxEvaluateResultBytes = 256 * 1024
)

// boundedEvaluateScript wraps an expression or function so its result is
// evaluated (awaiting promises) and size-limited inside the page. asJSON makes
// the wrapper return JSON text (null for undefined) matching EvaluateJSON.
func boundedEvaluateScript(expression string, asJSON bool) string {
	capLit := strconv.Itoa(maxEvaluateResultChars)
	if asJSON {
		return `(async () => {
			const cap = ` + capLit + `;
			let v = (` + expression + `);
			if (typeof v === "function") v = v();
			v = await v;
			if (v === undefined) return "null";
			if (typeof v === "number" && !Number.isFinite(v)) return JSON.stringify(String(v));
			if (typeof v === "bigint") return JSON.stringify(String(v));
			const clip = (k, x) => typeof x === "string" && x.length > cap ? x.slice(0, cap) + "\n…[truncated " + String(x.length - cap) + " chars]" : x;
			let s;
			try { s = JSON.stringify(v, clip); } catch (_) { s = JSON.stringify(String(v)); }
			if (typeof s !== "string") return "null";
			if (s.length > ` + strconv.Itoa(maxEvaluateResultBytes) + `) return JSON.stringify({ truncated: true, originalLength: s.length, preview: s.slice(0, Math.min(4096, cap)) });
			return s;
		})()`
	}
	return `(async () => {
		const cap = ` + capLit + `;
		const clip = s => s.length > cap ? s.slice(0, cap) + "\n…[truncated " + String(s.length - cap) + " chars]" : s;
		let v = (` + expression + `);
		if (typeof v === "function") v = v();
		v = await v;
		if (typeof v === "string") return clip(v);
		if (v === undefined) return undefined;
		if (typeof v === "number" && !Number.isFinite(v)) return String(v);
		if (typeof v === "bigint") return String(v);
		if (v === null) return "null";
		const clipValue = (k, x) => typeof x === "string" && x.length > cap ? x.slice(0, cap) + "\n…[truncated " + String(x.length - cap) + " chars]" : x;
		try {
			const s = JSON.stringify(v, clipValue);
			if (typeof s === "string") return clip(s);
		} catch (_) {}
		return clip(String(v));
	})()`
}

// truncateEvaluateText caps a Go-side evaluate result without splitting a UTF-8
// rune and appends a marker naming how many bytes were dropped.
func truncateEvaluateText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n…[truncated " + strconv.Itoa(len(text)-cut) + " bytes]"
}

// Evaluate runs source in the main frame of a tab from this session and returns its value: a string as it is,
// anything else as JSON, and a promise's value once it settles, advancing the tab meanwhile as Wait does. A throw
// or a rejection is the error. A promise that has not settled after 30 seconds is an error too.
//
// It is the Chrome DevTools Protocol's Runtime.evaluate, which the engine serves, so a page's Content Security
// Policy does not apply to it. [browser.Tab.Eval] answers at once, with the value coerced to a string and a
// promise as "[object Promise]".
func (s *Session) Evaluate(ctx context.Context, tab browser.Tab, source string) (string, error) {
	value, err := s.evaluate(ctx, tab, source)
	if err != nil {
		return "", err
	}
	var text string
	switch {
	case value.Type == "string" && json.Unmarshal(value.Value, &text) == nil:
		return truncateEvaluateText(text, maxEvaluateResultBytes), nil
	case value.UnserializableValue != "":
		return truncateEvaluateText(value.UnserializableValue, maxEvaluateResultBytes), nil
	case len(value.Value) > 0:
		var compact bytes.Buffer
		if err := json.Compact(&compact, value.Value); err != nil {
			return "", err
		}
		return truncateEvaluateText(compact.String(), maxEvaluateResultBytes), nil
	case value.Description != "":
		return truncateEvaluateText(value.Description, maxEvaluateResultBytes), nil
	}
	return value.Type, nil
}

// EvaluateJSON is Evaluate's value as the DevTools protocol gives it, JSON: null for undefined, and as a string a
// number JSON cannot spell (NaN, Infinity, a BigInt) or the description of a value JSON cannot hold,
// such as a function.
func (s *Session) EvaluateJSON(ctx context.Context, tab browser.Tab, source string) (json.RawMessage, error) {
	value, err := s.evaluate(ctx, tab, source)
	switch {
	case err != nil:
		return nil, err
	case len(value.Value) > 0:
		if len(value.Value) > maxEvaluateResultBytes {
			return marshalTruncatedJSON(value.Value), nil
		}
		return value.Value, nil
	case value.UnserializableValue != "":
		return json.Marshal(value.UnserializableValue)
	case value.Description != "":
		return json.Marshal(truncateEvaluateText(value.Description, maxEvaluateResultBytes))
	}
	return json.RawMessage("null"), nil
}

func marshalTruncatedJSON(raw json.RawMessage) json.RawMessage {
	preview := raw
	if len(preview) > 4096 {
		preview = preview[:4096]
	}
	encoded, _ := json.Marshal(map[string]any{
		"truncated":      true,
		"originalLength": len(raw),
		"preview":        truncateEvaluateText(string(preview), 4096),
	})
	return encoded
}

// remoteObject is the DevTools protocol's Runtime.RemoteObject, as far as Evaluate reads it.
type remoteObject struct {
	Type, Description, UnserializableValue string
	Value                                  json.RawMessage
}

func (s *Session) evaluate(ctx context.Context, tab browser.Tab, source string) (remoteObject, error) {
	if !s.Owns(tab) {
		return remoteObject{}, errors.New("TinyBrowser: tab belongs to a different session")
	}
	target, err := tab.Owner(ctx)
	if err != nil {
		return remoteObject{}, err
	}
	devtools, err := browser.Unwrap(s.NewCdpSession(ctx, &target))
	if err != nil {
		return remoteObject{}, err
	}
	defer devtools.Drop(context.WithoutCancel(ctx))
	call, _ := json.Marshal(map[string]any{"id": 1, "method": "Runtime.evaluate", "params": map[string]any{
		"expression": source, "awaitPromise": true, "returnByValue": true,
	}})
	if _, err := browser.Unwrap(devtools.HandleMessage(ctx, string(call))); err != nil {
		return remoteObject{}, err
	}
	until := time.Now().Add(evaluateWait)
	for {
		if _, err := s.WaitFor(ctx, tab, 100*time.Millisecond); err != nil {
			return remoteObject{}, err
		}
		if _, err := devtools.Step(ctx); err != nil {
			return remoteObject{}, err
		}
		messages, err := devtools.TakeOutbound(ctx)
		if err != nil {
			return remoteObject{}, err
		}
		for _, message := range messages {
			var reply struct {
				ID     int
				Error  *struct{ Message string }
				Result struct {
					Result           remoteObject
					ExceptionDetails *struct{ Text string }
				}
			}
			// The connection also sends events, which have no id.
			if json.Unmarshal([]byte(message), &reply) != nil || reply.ID != 1 {
				continue
			}
			if reply.Error != nil {
				return remoteObject{}, errors.New("TinyBrowser: " + reply.Error.Message)
			}
			if thrown := reply.Result.ExceptionDetails; thrown != nil {
				// The message, without the stack the engine puts after it.
				message, _, _ := strings.Cut(thrown.Text, " |")
				return remoteObject{}, errors.New(strings.TrimSpace(message))
			}
			return reply.Result.Result, nil
		}
		if !time.Now().Before(until) {
			return remoteObject{}, fmt.Errorf("TinyBrowser: no answer to the evaluation within %s", evaluateWait)
		}
	}
}
