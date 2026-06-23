// Package notify is a small progress-event fan-out, the native equivalent of
// libuuu's notify.cpp. Protocol code emits events; the CLI registers a callback
// to render them. Event ordinals match libuuu's NOTIFY_TYPE (0..17) for parity.
package notify

import "sync"

// Type enumerates notification kinds. Ordinals match libuuu's uuu_notify enum.
type Type int

const (
	CmdTotal        Type = iota // 0
	CmdStart                    // 1  Str = command name
	CmdEnd                      // 2  Status: 0 success
	CmdIndex                    // 3  Index: current command
	CmdInfo                     // 4  Str: info string
	PhaseTotal                  // 5
	PhaseIndex                  // 6
	TransSize                   // 7  Total: total bytes
	TransPos                    // 8  Index: bytes transferred
	WaitFor                     // 9
	DevAttach                   // 10 Str: device path
	DecompressStart             // 11
	DecompressSize              // 12
	DecompressPos               // 13
	DownloadStart               // 14
	DownloadEnd                 // 15
	ThreadExit                  // 16
	Done                        // 17
)

// Event is a single progress notification. The numeric fields are a tagged
// union in C; here they coexist and are interpreted per Type.
type Event struct {
	Type   Type
	ID     uint64 // device/session id
	Status int
	Index  uint64
	Total  uint64
	Str    string
}

// Func is a notification callback.
type Func func(Event)

var (
	mu  sync.Mutex
	cbs []Func
)

// Register adds a callback. Not removable individually in this minimal port.
func Register(f Func) {
	mu.Lock()
	cbs = append(cbs, f)
	mu.Unlock()
}

// Reset clears all callbacks (used by tests).
func Reset() {
	mu.Lock()
	cbs = nil
	mu.Unlock()
}

// Post delivers an event to all callbacks.
func Post(e Event) {
	mu.Lock()
	list := make([]Func, len(cbs))
	copy(list, cbs)
	mu.Unlock()
	for _, f := range list {
		f(e)
	}
}

// Info is a convenience for posting a CmdInfo string.
func Info(id uint64, s string) { Post(Event{Type: CmdInfo, ID: id, Str: s}) }
