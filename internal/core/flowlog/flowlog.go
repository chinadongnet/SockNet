// Package flowlog records an optional per-connection detail log (target host,
// port, resolved IP when known, URL, and per-connection byte counts) for the
// Stats page's "detail statistics" view.
//
// It is OFF by default and must be enabled explicitly: the records retain
// destination hostnames and URLs, which is sensitive browsing metadata. Records
// live only in a bounded in-memory ring (oldest evicted first) and are never
// written to disk — stopping SockNet discards them.
//
// Alongside the ring, a per-destination (host:port) summary map accumulates
// connection counts and byte totals for the life of the process, so a record
// evicted from the ring keeps counting in the aggregate view. The map is
// bounded by a configurable group cap (SetSummaryLimit); once full, new
// destinations fold into a single overflow bucket instead of evicting
// collected totals. Like the ring it lives only in memory and is discarded on
// Clear or exit.
//
// A single Recorder is shared by every line; each record carries the line name
// so the UI can show one merged, time-ordered view.
package flowlog

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MaxRecords is the ring capacity. Once full, the oldest record is evicted.
const MaxRecords = 1000

// DefaultSummaryGroups is the summary group cap used when none is configured.
const DefaultSummaryGroups = 10_000

// MaxSummaryGroups is the hard ceiling for the configurable group cap. One
// group costs ~0.8 KB even in the pathological case (128 B struct + a maximal
// 253-byte hostname stored twice, as map key and Summary.Host, + map
// bookkeeping), so half a million groups stay under ~400 MB; typical short
// hostnames cost ~0.2 KB each (~100 MB at the ceiling).
const MaxSummaryGroups = 500_000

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

	BytesUp    int64     `json:"bytesUp"`   // client -> upstream
	BytesDown  int64     `json:"bytesDown"` // upstream -> client
	Start      time.Time `json:"start"`
	DurationMs int64     `json:"durationMs"`
	Active     bool      `json:"active"` // still open
	Err        string    `json:"err,omitempty"`
}

// record is the live, mutable form held in the ring. Byte counters are atomic so
// the copying goroutines can update them while the UI reads a snapshot.
type record struct {
	rec      Record
	up, down atomic.Int64
	grp      *Summary // cumulative group this connection folds into on End
}

// Recorder is the shared, bounded detail-log ring plus the cumulative
// per-destination summary map.
type Recorder struct {
	enabled atomic.Bool

	mu   sync.Mutex
	buf  []*record // ring, len<=MaxRecords
	next int       // write position once full
	full bool
	seq  uint64

	// Cumulative summary, independent of ring eviction. groups holds finished
	// totals per host:port; overflow catches new destinations once the cap is
	// reached; actives lets Summaries fold in-flight byte counts into a
	// snapshot without them being double-counted after End.
	groups   map[string]*Summary
	overflow *Summary
	actives  map[*record]struct{}
	sumLimit int
}

// New returns a disabled Recorder.
func New() *Recorder {
	return &Recorder{
		buf:      make([]*record, 0, MaxRecords),
		groups:   make(map[string]*Summary),
		actives:  make(map[*record]struct{}),
		sumLimit: DefaultSummaryGroups,
	}
}

// SetEnabled turns detail recording on or off. Turning it off stops new records
// but keeps what was already collected (use Clear to discard).
func (r *Recorder) SetEnabled(on bool) { r.enabled.Store(on) }

// Enabled reports whether detail recording is on.
func (r *Recorder) Enabled() bool { return r != nil && r.enabled.Load() }

// SetSummaryLimit sets the cap on distinct destinations the cumulative summary
// tracks. n <= 0 selects DefaultSummaryGroups; values above MaxSummaryGroups
// are clamped. Shrinking below the current group count keeps what was already
// collected — new destinations then fold into the overflow bucket.
func (r *Recorder) SetSummaryLimit(n int) {
	if n <= 0 {
		n = DefaultSummaryGroups
	}
	if n > MaxSummaryGroups {
		n = MaxSummaryGroups
	}
	r.mu.Lock()
	r.sumLimit = n
	r.mu.Unlock()
}

// Clear discards every collected record and the cumulative summary. In-flight
// connections are forgotten too: they vanish from both views and do not
// resurface when they finish.
func (r *Recorder) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.buf = r.buf[:0]
	r.next = 0
	r.full = false
	r.groups = make(map[string]*Summary)
	r.overflow = nil
	r.actives = make(map[*record]struct{})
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
	g := r.groupFor(host, port, e.rec.Start)
	g.Count++
	g.Last = e.rec.Start
	e.grp = g
	r.actives[e] = struct{}{}
	r.mu.Unlock()
	return &Entry{r: r, e: e}
}

// groupFor resolves (creating if needed) the cumulative group for a
// destination. Once the group cap is reached, unseen destinations share the
// overflow bucket. Callers must hold r.mu.
func (r *Recorder) groupFor(host string, port int, start time.Time) *Summary {
	// DNS names are case-insensitive: fold the key so Example.com and
	// example.com share one group (and one slot of the cap).
	host = strings.ToLower(host)
	key := host + ":" + strconv.Itoa(port)
	if g, ok := r.groups[key]; ok {
		return g
	}
	if len(r.groups) < r.sumLimit {
		// Clone: for plain-HTTP proxying the host is a substring of the full
		// request URI; storing it as-is in a process-lifetime summary would
		// pin the whole URI's backing array (paths, queries) in memory.
		g := &Summary{Host: strings.Clone(host), Port: port, First: start}
		r.groups[key] = g
		return g
	}
	if r.overflow == nil {
		r.overflow = &Summary{Overflow: true, First: start}
	}
	return r.overflow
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

// Summary is the cumulative aggregate for one destination (host:port). Unlike
// the ring it is not subject to eviction: totals keep growing until Clear (or
// exit). The stored form holds finished-connection totals only; Summaries
// folds in-flight counts and bytes into the returned snapshot. The Overflow
// entry (Host empty, Port 0) collects every destination first seen after the
// group cap was reached.
type Summary struct {
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	Count     int       `json:"count"`  // connections, including in-flight
	Active    int       `json:"active"` // of Count, still open
	Errors    int       `json:"errors"` // of Count, recorded a terminal error
	BytesUp   int64     `json:"bytesUp"`
	BytesDown int64     `json:"bytesDown"`
	First     time.Time `json:"first"`              // earliest connection start
	Last      time.Time `json:"last"`               // latest connection start
	Overflow  bool      `json:"overflow,omitempty"` // the shared over-cap bucket
}

// Summaries returns a snapshot of the cumulative per-destination aggregates,
// in-flight connections included. Order is unspecified; the UI sorts.
func (r *Recorder) Summaries() []Summary {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]Summary, 0, len(r.groups)+1)
	idx := make(map[*Summary]int, len(r.groups)+1)
	for _, g := range r.groups {
		idx[g] = len(out)
		out = append(out, *g)
	}
	if r.overflow != nil {
		idx[r.overflow] = len(out)
		out = append(out, *r.overflow)
	}
	for e := range r.actives {
		i, ok := idx[e.grp]
		if !ok {
			continue
		}
		out[i].Active++
		out[i].BytesUp += e.up.Load()
		out[i].BytesDown += e.down.Load()
	}
	return out
}

// SummaryPage is one sorted, filtered slice of the cumulative summary plus the
// counts the UI needs to caption it.
type SummaryPage struct {
	Total   int       `json:"total"`   // groups tracked (incl. the overflow bucket)
	Matched int       `json:"matched"` // groups matching the filter
	Rows    []Summary `json:"rows"`    // sorted, at most the requested limit
}

// QuerySummaries returns the cumulative summary filtered by a case-insensitive
// substring match on host (or on the port's digits), sorted by sortBy
// ("count" | "up" | "down" | "last"; anything else = total traffic) with
// host:port as a deterministic tiebreaker, and truncated to limit rows
// (limit <= 0 = all). Sorting and truncation happen here so a huge summary is
// never serialized to the UI on every poll.
func (r *Recorder) QuerySummaries(filter, sortBy string, desc bool, limit int) SummaryPage {
	all := r.Summaries()
	page := SummaryPage{Total: len(all)}

	rows := all
	if f := strings.ToLower(strings.TrimSpace(filter)); f != "" {
		rows = make([]Summary, 0, len(all))
		for _, s := range all {
			// Hosts are stored lowercased (see groupFor).
			if strings.Contains(s.Host, f) || strings.Contains(strconv.Itoa(s.Port), f) {
				rows = append(rows, s)
			}
		}
	}
	page.Matched = len(rows)

	key := func(s *Summary) int64 {
		switch sortBy {
		case "count":
			return int64(s.Count)
		case "up":
			return s.BytesUp
		case "down":
			return s.BytesDown
		case "last":
			return s.Last.UnixNano()
		default:
			return s.BytesUp + s.BytesDown
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := &rows[i], &rows[j]
		if ka, kb := key(a), key(b); ka != kb {
			if desc {
				return ka > kb
			}
			return ka < kb
		}
		// Ties would otherwise keep Go's map iteration order and make equal
		// rows jump around between polls.
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		return a.Port < b.Port
	})

	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	page.Rows = rows
	return page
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

// End finalizes the record: it stops being Active, its duration is frozen, and
// its final byte counts fold into the cumulative summary. Only the first call
// folds — a repeated End must not double-count.
func (e *Entry) End() {
	if e == nil {
		return
	}
	e.r.mu.Lock()
	rec := &e.e.rec
	if rec.Active {
		rec.Active = false
		rec.DurationMs = time.Since(rec.Start).Milliseconds()
		delete(e.r.actives, e.e)
		// After Clear the group is orphaned (no longer in the maps); adding to
		// it is harmless and invisible, matching the ring's forget-on-clear.
		if g := e.e.grp; g != nil {
			g.BytesUp += e.e.up.Load()
			g.BytesDown += e.e.down.Load()
			if rec.Err != "" {
				g.Errors++
			}
		}
	}
	e.r.mu.Unlock()
}
