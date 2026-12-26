package bindings

import (
	"fmt"
	"unicode/utf8"

	"github.com/samyfodil/wazy/component/witgo"
)

// keys is each key that is not a character, by the name KeyboardEvent.key gives it, as the code point the engine
// takes it by: WebDriver's (W3C WebDriver, keyboard actions). The engine types any other string as text, a key's
// name too.
var keys = map[string]rune{
	"Backspace": 0xE003, "Tab": 0xE004, "Enter": 0xE006, "Escape": 0xE00C, "PageUp": 0xE00E, "PageDown": 0xE00F,
	"End": 0xE010, "Home": 0xE011, "ArrowLeft": 0xE012, "ArrowUp": 0xE013, "ArrowRight": 0xE014, "ArrowDown": 0xE015,
	"Insert": 0xE016, "Delete": 0xE017,
}

// Key is the key event of one character, or of a key by its KeyboardEvent.key name: Enter, Tab, Escape,
// Backspace, Delete, Insert, Home, End, PageUp, PageDown, ArrowLeft, ArrowRight, ArrowUp or ArrowDown. Pass it to
// [InputEventKeyDown] and [InputEventKeyUp].
func Key(name string) (KeyEvent, error) {
	if code, named := keys[name]; named {
		return KeyEvent{Key: string(code)}, nil
	}
	if utf8.RuneCountInString(name) != 1 {
		return KeyEvent{}, fmt.Errorf("TinyBrowser: no key %q", name)
	}
	return KeyEvent{Key: name}, nil
}

//go:generate go run github.com/samyfodil/wazy/cmd/wazy-bindgen -wit browser.wit -world browser -package bindings -o bindings.go

// Unwrap converts a component result and a runtime error into a Go value and error.
// A DOM error remains available through errors.As.
func Unwrap[T, E any](r witgo.Result[T, E], err error) (T, error) {
	if err == nil && r.IsErr {
		if cause, ok := any(r.Err).(error); ok {
			err = cause
		} else {
			err = fmt.Errorf("TinyBrowser: %v", r.Err)
		}
	}
	if err != nil {
		var zero T
		return zero, err
	}
	return r.Ok, nil
}

func (e DomError) Error() string {
	switch e.Case {
	case DomErrorCaseStale:
		return "TinyBrowser: stale node"
	case DomErrorCaseMissing:
		return "TinyBrowser: missing node"
	default:
		msg, _ := e.Failed()
		return "TinyBrowser: " + msg
	}
}

// Owns reports whether tab belongs to this engine instance.
func (e Engine) Owns(tab Tab) bool {
	return e.inst != nil && e.inst == tab.inst
}
