package browser

import (
	"sync"
	"time"
)

// networkLogCapacity bounds one session's recorded exchanges. Failed requests
// are the interesting ones, but a bounded ring keeps memory flat on pages that
// make thousands of background XHRs.
const networkLogCapacity = 128

// NetworkLogEntry is one HTTP exchange the host performed for a page.
type NetworkLogEntry struct {
	Time       time.Time     `json:"time"`
	Method     string        `json:"method"`
	URL        string        `json:"url"`
	Status     int           `json:"status"`
	Duration   time.Duration `json:"duration"`
	DurationMs int64         `json:"durationMs"`
	Attempts   int           `json:"attempts,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// networkLog is a fixed-size ring buffer of exchanges, safe for concurrent use.
type networkLog struct {
	mu      sync.Mutex
	entries [networkLogCapacity]NetworkLogEntry
	count   int
	next    int
}

func (l *networkLog) add(entry NetworkLogEntry) {
	l.mu.Lock()
	l.entries[l.next] = entry
	l.next = (l.next + 1) % networkLogCapacity
	if l.count < networkLogCapacity {
		l.count++
	}
	l.mu.Unlock()
}

// snapshot returns the recorded entries oldest first.
func (l *networkLog) snapshot() []NetworkLogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count == 0 {
		return nil
	}
	out := make([]NetworkLogEntry, 0, l.count)
	start := l.next - l.count
	if start < 0 {
		start += networkLogCapacity
	}
	for i := 0; i < l.count; i++ {
		out = append(out, l.entries[(start+i)%networkLogCapacity])
	}
	return out
}
