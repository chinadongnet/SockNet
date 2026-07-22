// Package flowlog records an optional per-connection detail log (target host,
// port, resolved IP when known, URL, and per-connection byte counts) for the
// Stats page's "detail statistics" view.
//
// It is OFF by default and must be enabled explicitly: the records retain
// destination hostnames and URLs, which is sensitive browsing metadata. Records
// live only in a bounded in-memory ring (oldest evicted first) and are never
// written to disk — stopping SockNet discards them.
//
// A single Recorder is shared by every line; each record carries the line name
// so the UI can show one merged, time-ordered view.
package flowlog

import (
	"sync"
	"sync/atomic"
	"time"
)

// MaxRecords is the ring capacity. Once full, the oldest record is evicted.
const MaxRecords = 1000

// Record is one connection's detail, as surfaced to the UI.
type Record struct {
	ID     uint64 `json:"id"`
	Line   string `json:"line"`   // instance (line) display name
	Proto  string `json:"proto"`  // "CONNECT" | "HTTP" | "SOCKS5"
	Client string `json:"client"` // client address (ip:port)
	Host   string `json:"host"`   // target host as requested (domain or IP literal)
	Port   int    `json:"port"`
	// IP is the destination IP. It is only set when genuinely known locally:
	// the target was already an IP literal, or a direct line resolved and dialed
	// it here. Through a SOCKS5/SSH upstream the name is resolved remotely, so
	// this stays empty rather than reporting the tunnel endpoint.
	IP     string `json:"ip"`
	Method string `json:"method,omitempty"` // plain-HTTP only
	URL    string `json:"url,omitempty"`    // plain-HTTP only (absolute request URI)
	Status int    `json:"status,omitempty"` // plain-HTTP response code

	BytesUp   int64     `json:"bytesUp"`   // client -> upstream
	BytesDown int64     `json:"bytesDown"` // upstream -> client
	Start     time.Time `json:"start"`
	DurationMs int64    `json:"durationMs"`
	Active    bool      `json:"active"` // still open
	Err       string    `json:"err,omitempty"`
}

// record is the live, mutable form held in the ring. Byte counters are atomic so
// the copying goroutines can update them while the UI reads a snapshot.
type record struct {
	rec      Record
	up, down atomic.Int64
}

// Recorder is the shared, bounded detail-log ring.
type Recorder struct {
	enabled atomic.Bool

	mu   sync.Mutex
	buf  []*record // ring, len<=MaxRecords
	next int       // write position once full
	full bool
	seq  uint64
}

// New returns a disabled Recorder.
func New() *Recorder {
	return &Recorder{buf: make([]*record, 0, MaxRecords)}
}

// SetEnabled turns detail recording on or off. Turning it off stops new records
// but keeps what was already collected (use Clear to discard).
func (r *Recorder) SetEnabled(on bool) { r.enabled.Store(on) }

// Enabled reports whether detail recording is on.
func (r *Recorder) Enabled() bool { return r != nil && r.enabled.Load() }

// Clear discards every collected record.
func (r *Recorder) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.buf = r.buf[:0]
	r.next = 0
	r.full = false
	r.mu.Unlock()
}

// Begin starts a record for a connection and returns a handle to finish it.
// It returns nil when the recorder is nil or disabled; every *Entry method is
// nil-safe, so callers can record unconditionally without branching.
func (r *Recorder) Begin(line, proto, client, host string, port int) *Entry {
	if !r.Enabled() {
		return nil
	}
	e := &record{}
	r.mu.Lock()
	r.seq++
	e.rec = Record{
		ID: r.seq, Line: line, Proto: proto, Client: client,
		Host: host, Port: port, Start: time.Now(), Active: true,
	}
	if !r.full {
		r.buf = append(r.buf, e)
		if len(r.buf) == MaxRecords {
			r.full = true
			r.next = 0
		}
	} else {
		r.buf[r.next] = e
		r.next = (r.next + 1) % MaxRecords
	}
	r.mu.Unlock()
	return &Entry{r: r, e: e}
}

// Records returns up to limit records, newest first. limit<=0 returns all.
func (r *Recorder) Records(limit int) []Record {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	// Walk the ring newest-first: entries were appended in start order.
	n := len(r.buf)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]Record, 0, n)
	for i := 0; i < len(r.buf) && len(out) < n; i++ {
		var e *record
		if r.full {
			// newest is at next-1, walking backwards
			e = r.buf[((r.next-1-i)%MaxRecords+MaxRecords)%MaxRecords]
		} else {
			e = r.buf[len(r.buf)-1-i]
		}
		rec := e.rec
		rec.BytesUp = e.up.Load()
		rec.BytesDown = e.down.Load()
		if rec.Active {
			rec.DurationMs = time.Since(rec.Start).Milliseconds()
		}
		out = append(out, rec)
	}
	return out
}

// Entry is a handle to one in-progress record. All methods are nil-safe.
type Entry struct {
	r *Recorder
	e *record
}

// Up returns the counter fed by client->upstream bytes (nil when not recording).
func (e *Entry) Up() *atomic.Int64 {
	if e == nil {
		return nil
	}
	return &e.e.up
}

// Down returns the counter fed by upstream->client bytes (nil when not recording).
func (e *Entry) Down() *atomic.Int64 {
	if e == nil {
		return nil
	}
	return &e.e.down
}

// SetIP records the destination IP. Callers must only pass an address that is
// genuinely the target (see Record.IP).
func (e *Entry) SetIP(ip string) {
	if e == nil {
		return
	}
	e.r.mu.Lock()
	e.e.rec.IP = ip
	e.r.mu.Unlock()
}

// SetRequest records the method and absolute URL of a plain-HTTP request.
func (e *Entry) SetRequest(method, url string) {
	if e == nil {
		return
	}
	e.r.mu.Lock()
	e.e.rec.Method, e.e.rec.URL = method, url
	e.r.mu.Unlock()
}

// SetStatus records a plain-HTTP response status code.
func (e *Entry) SetStatus(code int) {
	if e == nil {
		return
	}
	e.r.mu.Lock()
	e.e.rec.Status = code
	e.r.mu.Unlock()
}

// AddUp/AddDown add bytes that are not counted through a wrapped conn (plain
// HTTP, where the request/response bodies are copied by net/http).
func (e *Entry) AddUp(n int64) {
	if e != nil {
		e.e.up.Add(n)
	}
}

func (e *Entry) AddDown(n int64) {
	if e != nil {
		e.e.down.Add(n)
	}
}

// Fail records a terminal error for the connection.
func (e *Entry) Fail(err error) {
	if e == nil || err == nil {
		return
	}
	e.r.mu.Lock()
	e.e.rec.Err = err.Error()
	e.r.mu.Unlock()
}

// End finalizes the record: it stops being Active and its duration is frozen.
func (e *Entry) End() {
	if e == nil {
		return
	}
	e.r.mu.Lock()
	e.e.rec.Active = false
	e.e.rec.DurationMs = time.Since(e.e.rec.Start).Milliseconds()
	e.r.mu.Unlock()
}
