// Package logging provides a small bounded in-memory log buffer plus a fan-out
// to a sink, used to feed the UI recent logs on demand and live log events.
package logging

import (
	"sync"
	"time"

	"github.com/chinadong/socknet/internal/core"
)

// Sink receives each log entry as it is emitted (e.g. the Wails event adapter).
type Sink func(core.LogEntry)

// Ring is a concurrency-safe ring buffer of recent log entries. It also invokes
// an optional Sink for every entry so live entries can be streamed to the UI.
type Ring struct {
	mu   sync.Mutex
	buf  []core.LogEntry
	next int
	full bool
	sink Sink
}

// NewRing creates a ring holding up to size entries. size <= 0 defaults to 500.
func NewRing(size int) *Ring {
	if size <= 0 {
		size = 500
	}
	return &Ring{buf: make([]core.LogEntry, size)}
}

// Clear discards every buffered entry. Proxy activity puts destination hosts in
// this ring, so the UI must be able to purge it on demand rather than only
// clearing its own copy.
func (r *Ring) Clear() {
	r.mu.Lock()
	for i := range r.buf {
		r.buf[i] = core.LogEntry{}
	}
	r.next = 0
	r.full = false
	r.mu.Unlock()
}

// SetSink sets (or clears, with nil) the live sink invoked on each Log call.
func (r *Ring) SetSink(s Sink) {
	r.mu.Lock()
	r.sink = s
	r.mu.Unlock()
}

// Log records an entry and forwards it to the sink if set.
func (r *Ring) Log(level, msg string) {
	e := core.LogEntry{Time: time.Now(), Level: level, Msg: msg}
	r.mu.Lock()
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
	sink := r.sink
	r.mu.Unlock()

	if sink != nil {
		sink(e)
	}
}

func (r *Ring) Debug(msg string) { r.Log("debug", msg) }
func (r *Ring) Info(msg string)  { r.Log("info", msg) }
func (r *Ring) Warn(msg string)  { r.Log("warn", msg) }
func (r *Ring) Error(msg string) { r.Log("error", msg) }

// PrefixLogger writes to a Ring with a fixed prefix prepended to every message,
// so multi-instance logs can be told apart.
type PrefixLogger struct {
	r      *Ring
	prefix string
}

// Prefixed returns a logger that prepends prefix to every message.
func (r *Ring) Prefixed(prefix string) *PrefixLogger {
	return &PrefixLogger{r: r, prefix: prefix}
}

func (p *PrefixLogger) Debug(msg string) { p.r.Debug(p.prefix + msg) }
func (p *PrefixLogger) Info(msg string)  { p.r.Info(p.prefix + msg) }
func (p *PrefixLogger) Warn(msg string)  { p.r.Warn(p.prefix + msg) }
func (p *PrefixLogger) Error(msg string) { p.r.Error(p.prefix + msg) }

// Recent returns up to n most-recent entries in chronological order. n <= 0
// returns all buffered entries.
func (r *Ring) Recent(n int) []core.LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()

	all := r.ordered()
	if n <= 0 || n >= len(all) {
		return all
	}
	return all[len(all)-n:]
}

// ordered returns buffered entries oldest-first. Caller must hold r.mu.
func (r *Ring) ordered() []core.LogEntry {
	if !r.full {
		out := make([]core.LogEntry, r.next)
		copy(out, r.buf[:r.next])
		return out
	}
	out := make([]core.LogEntry, 0, len(r.buf))
	out = append(out, r.buf[r.next:]...)
	out = append(out, r.buf[:r.next]...)
	return out
}
