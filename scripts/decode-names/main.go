// decode-names maps wasm core function indices in a wazero trap backtrace to
// the names in the module's name section. Usage:
//
//	go run ./scripts/decode-names tinybrowser.wasm 29541 21019 1616 ...
package main

import (
	"encoding/binary"
	"fmt"
	"os"
)

type reader struct {
	b   []byte
	off int
}

func (r *reader) byte() byte {
	c := r.b[r.off]
	r.off++
	return c
}

func (r *reader) u32() uint64 {
	v, n := binary.Uvarint(r.b[r.off:])
	r.off += n
	return v
}

func (r *reader) name() string {
	n := r.u32()
	s := string(r.b[r.off : r.off+int(n)])
	r.off += int(n)
	return s
}

// parseNameSection parses a custom section payload whose name is "name" and
// prints function names for the requested indices.
func parseNameSection(payload []byte, want map[uint64]bool) {
	r := &reader{b: payload}
	// Skip the custom-section name field itself: len-prefixed "name".
	nameLen := r.u32()
	r.off += int(nameLen)
	for r.off < len(r.b) {
		id := r.byte()
		size := r.u32()
		end := r.off + int(size)
		if id == 1 { // function-names subsection
			count := r.u32()
			for i := uint64(0); i < count && r.off < end; i++ {
				idx := r.u32()
				nm := r.name()
				if want[idx] {
					fmt.Printf("  $%d = %s\n", idx, nm)
					delete(want, idx)
				}
			}
		}
		r.off = end
	}
}

// walkCoreModules scans a wasm (core or component) binary and, for every
// embedded core module, parses its name section.
func walkCoreModules(b []byte, want map[uint64]bool) {
	if len(b) < 8 {
		return
	}
	version := b[4:8]
	_ = version
	r := &reader{b: b, off: 8}
	for r.off < len(r.b) {
		id := r.byte()
		size := r.u32()
		end := r.off + int(size)
		if end > len(r.b) {
			break
		}
		payload := b[r.off:end]
		if len(payload) > 8 && payload[0] == 0x00 && payload[1] == 'a' && payload[2] == 's' && payload[3] == 'm' {
			// Any nested module or component: recurse.
			walkCoreModules(payload, want)
		} else if id == 0 && len(payload) > 5 && payload[0] == 4 && string(payload[1:5]) == "name" {
			parseNameSection(payload, want)
		}
		r.off = end
	}
}

func main() {
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	want := map[uint64]bool{}
	for _, a := range os.Args[2:] {
		var idx uint64
		if _, err := fmt.Sscanf(a, "%d", &idx); err == nil {
			want[idx] = true
		}
	}
	walkCoreModules(b, want)
}
