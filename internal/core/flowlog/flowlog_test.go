package flowlog

import (
	"errors"
	"testing"
)

func TestDisabledByDefault(t *testing.T) {
	r := New()
	if r.Enabled() {
		t.Fatal("recorder must start disabled")
	}
	if e := r.Begin("line", "HTTP", "1.2.3.4:5", "example.com", 80); e != nil {
		t.Fatal("Begin must return nil while disabled")
	}
	if got := r.Records(0); len(got) != 0 {
		t.Fatalf("records = %d, want 0", len(got))
	}
}

// A nil *Entry is the disabled path; every method must be a no-op, not a panic.
func TestNilEntryIsSafe(t *testing.T) {
	var e *Entry
	e.SetIP("1.1.1.1")
	e.SetRequest("GET", "http://x/")
	e.SetStatus(200)
	e.AddUp(1)
	e.AddDown(1)
	e.Fail(errors.New("boom"))
	e.End()
	if e.Up() != nil || e.Down() != nil {
		t.Fatal("nil entry counters must be nil")
	}
}

func TestRecordCapturesDetail(t *testing.T) {
	r := New()
	r.SetEnabled(true)

	e := r.Begin("线路A", "CONNECT", "127.0.0.1:5555", "example.com", 443)
	if e == nil {
		t.Fatal("Begin returned nil while enabled")
	}
	e.SetIP("93.184.216.34")
	e.Up().Add(120)
	e.Down().Add(3400)

	// While open the record is Active.
	if got := r.Records(0); len(got) != 1 || !got[0].Active {
		t.Fatalf("expected 1 active record, got %+v", got)
	}

	e.End()
	got := r.Records(0)
	if len(got) != 1 {
		t.Fatalf("records = %d, want 1", len(got))
	}
	rec := got[0]
	if rec.Line != "线路A" || rec.Proto != "CONNECT" || rec.Host != "example.com" || rec.Port != 443 {
		t.Errorf("unexpected identity fields: %+v", rec)
	}
	if rec.IP != "93.184.216.34" {
		t.Errorf("IP = %q", rec.IP)
	}
	if rec.BytesUp != 120 || rec.BytesDown != 3400 {
		t.Errorf("bytes = %d/%d, want 120/3400", rec.BytesUp, rec.BytesDown)
	}
	if rec.Active {
		t.Error("record should not be Active after End")
	}
}

func TestRecordsNewestFirstAndRingEviction(t *testing.T) {
	r := New()
	r.SetEnabled(true)

	// Overfill the ring so eviction wraps.
	total := MaxRecords + 250
	for i := 0; i < total; i++ {
		r.Begin("l", "HTTP", "c", hostFor(i), 80).End()
	}

	got := r.Records(0)
	if len(got) != MaxRecords {
		t.Fatalf("records = %d, want %d (ring cap)", len(got), MaxRecords)
	}
	// Newest first: the last Begin must lead.
	if got[0].Host != hostFor(total-1) {
		t.Errorf("newest = %q, want %q", got[0].Host, hostFor(total-1))
	}
	// Oldest retained is total-MaxRecords; everything before it was evicted.
	if got[len(got)-1].Host != hostFor(total-MaxRecords) {
		t.Errorf("oldest = %q, want %q", got[len(got)-1].Host, hostFor(total-MaxRecords))
	}
	// Strictly descending IDs — no duplicates or gaps in ordering.
	for i := 1; i < len(got); i++ {
		if got[i].ID >= got[i-1].ID {
			t.Fatalf("not newest-first at %d: %d >= %d", i, got[i].ID, got[i-1].ID)
		}
	}
}

func TestRecordsLimit(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	for i := 0; i < 10; i++ {
		r.Begin("l", "HTTP", "c", hostFor(i), 80).End()
	}
	got := r.Records(3)
	if len(got) != 3 {
		t.Fatalf("limit 3 returned %d", len(got))
	}
	if got[0].Host != hostFor(9) {
		t.Errorf("newest = %q, want %q", got[0].Host, hostFor(9))
	}
}

func TestClearAndDisable(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	r.Begin("l", "HTTP", "c", "a.example", 80).End()

	// Disabling stops new records but keeps existing ones.
	r.SetEnabled(false)
	r.Begin("l", "HTTP", "c", "b.example", 80).End()
	if got := r.Records(0); len(got) != 1 || got[0].Host != "a.example" {
		t.Fatalf("disable should stop new records, got %+v", got)
	}

	r.Clear()
	if got := r.Records(0); len(got) != 0 {
		t.Fatalf("after Clear records = %d, want 0", len(got))
	}

	// The ring must still work after being cleared.
	r.SetEnabled(true)
	r.Begin("l", "HTTP", "c", "c.example", 80).End()
	if got := r.Records(0); len(got) != 1 || got[0].Host != "c.example" {
		t.Fatalf("recording broken after Clear: %+v", got)
	}
}

func TestSummariesGroupsByHostPort(t *testing.T) {
	r := New()
	r.SetEnabled(true)

	// Two finished + one still-active connection to a.example:443, one failed
	// connection to a.example:80 (same host, different port → separate group),
	// one clean connection to b.example:80.
	e1 := r.Begin("l", "CONNECT", "c1", "a.example", 443)
	e1.Up().Add(10)
	e1.Down().Add(100)
	e1.End()
	e2 := r.Begin("l", "CONNECT", "c2", "a.example", 443)
	e2.Up().Add(5)
	e2.Down().Add(50)
	e2.End()
	e3 := r.Begin("l", "CONNECT", "c3", "a.example", 443)
	e3.Up().Add(1)
	e3.Down().Add(2) // still open
	e4 := r.Begin("l", "HTTP", "c4", "a.example", 80)
	e4.Fail(errors.New("boom"))
	e4.End()
	r.Begin("l", "HTTP", "c5", "b.example", 80).End()

	sums := r.Summaries()
	if len(sums) != 3 {
		t.Fatalf("groups = %d, want 3: %+v", len(sums), sums)
	}
	byKey := map[string]Summary{}
	for _, s := range sums {
		byKey[s.Host+":"+itoa(s.Port)] = s
	}

	a443 := byKey["a.example:443"]
	if a443.Count != 3 || a443.Active != 1 || a443.Errors != 0 {
		t.Errorf("a:443 count/active/errors = %d/%d/%d, want 3/1/0", a443.Count, a443.Active, a443.Errors)
	}
	if a443.BytesUp != 16 || a443.BytesDown != 152 {
		t.Errorf("a:443 bytes = %d/%d, want 16/152", a443.BytesUp, a443.BytesDown)
	}
	if a443.First.After(a443.Last) {
		t.Errorf("a:443 First %v after Last %v", a443.First, a443.Last)
	}

	a80 := byKey["a.example:80"]
	if a80.Count != 1 || a80.Errors != 1 {
		t.Errorf("a:80 count/errors = %d/%d, want 1/1", a80.Count, a80.Errors)
	}
	if b80 := byKey["b.example:80"]; b80.Count != 1 || b80.Errors != 0 {
		t.Errorf("b:80 count/errors = %d/%d, want 1/0", b80.Count, b80.Errors)
	}
}

// The cumulative summary must keep counting connections the ring has already
// evicted — that is its point.
func TestSummariesSurviveRingEviction(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	total := MaxRecords + 250
	for i := 0; i < total; i++ {
		e := r.Begin("l", "HTTP", "c", "hot.example", 80)
		e.AddUp(1)
		e.AddDown(2)
		e.End()
	}
	if got := r.Records(0); len(got) != MaxRecords {
		t.Fatalf("ring = %d, want %d", len(got), MaxRecords)
	}
	sums := r.Summaries()
	if len(sums) != 1 {
		t.Fatalf("groups = %d, want 1", len(sums))
	}
	s := sums[0]
	if s.Count != total || s.BytesUp != int64(total) || s.BytesDown != int64(2*total) {
		t.Errorf("count/up/down = %d/%d/%d, want %d/%d/%d",
			s.Count, s.BytesUp, s.BytesDown, total, total, 2*total)
	}
}

func TestSummaryOverflowBucket(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	r.SetSummaryLimit(2)
	r.Begin("l", "HTTP", "c", "a.example", 80).End()
	r.Begin("l", "HTTP", "c", "b.example", 80).End()
	// Cap reached: c and d share the overflow bucket; a repeat of a.example
	// still lands in its own group.
	e := r.Begin("l", "HTTP", "c", "c.example", 80)
	e.AddDown(7)
	e.End()
	r.Begin("l", "HTTP", "c", "d.example", 80).End()
	r.Begin("l", "HTTP", "c", "a.example", 80).End()

	sums := r.Summaries()
	if len(sums) != 3 {
		t.Fatalf("summaries = %d, want 2 groups + overflow: %+v", len(sums), sums)
	}
	var over *Summary
	counts := map[string]int{}
	for i := range sums {
		if sums[i].Overflow {
			over = &sums[i]
			continue
		}
		counts[sums[i].Host] = sums[i].Count
	}
	if over == nil {
		t.Fatal("no overflow bucket")
	}
	if over.Count != 2 || over.BytesDown != 7 {
		t.Errorf("overflow count/down = %d/%d, want 2/7", over.Count, over.BytesDown)
	}
	if counts["a.example"] != 2 || counts["b.example"] != 1 {
		t.Errorf("per-host counts = %v", counts)
	}
}

func TestSummaryLimitClamp(t *testing.T) {
	r := New()
	r.SetSummaryLimit(0)
	if r.sumLimit != DefaultSummaryGroups {
		t.Errorf("limit(0) = %d, want default %d", r.sumLimit, DefaultSummaryGroups)
	}
	r.SetSummaryLimit(MaxSummaryGroups + 1)
	if r.sumLimit != MaxSummaryGroups {
		t.Errorf("limit = %d, want ceiling %d", r.sumLimit, MaxSummaryGroups)
	}
	r.SetSummaryLimit(123)
	if r.sumLimit != 123 {
		t.Errorf("limit = %d, want 123", r.sumLimit)
	}
}

func TestClearForgetsSummariesAndInFlight(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	r.Begin("l", "HTTP", "c", "done.example", 80).End()
	inflight := r.Begin("l", "HTTP", "c", "open.example", 80)
	inflight.AddDown(100)

	r.Clear()
	if got := r.Summaries(); len(got) != 0 {
		t.Fatalf("after Clear summaries = %+v, want none", got)
	}
	// Finishing the pre-Clear connection must not resurrect anything.
	inflight.End()
	if got := r.Summaries(); len(got) != 0 {
		t.Fatalf("ended in-flight resurfaced: %+v", got)
	}
	// And the summary keeps working for fresh traffic.
	r.Begin("l", "HTTP", "c", "new.example", 80).End()
	got := r.Summaries()
	if len(got) != 1 || got[0].Host != "new.example" || got[0].Count != 1 {
		t.Fatalf("post-Clear summary broken: %+v", got)
	}
}

func TestEndFoldsOnce(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	e := r.Begin("l", "HTTP", "c", "x.example", 80)
	e.AddUp(5)
	e.End()
	e.End()
	sums := r.Summaries()
	if len(sums) != 1 || sums[0].BytesUp != 5 || sums[0].Active != 0 {
		t.Fatalf("double End double-counted: %+v", sums)
	}
}

// DNS names are case-insensitive: differing casings must share one group.
func TestSummaryFoldsHostCase(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	r.Begin("l", "CONNECT", "c1", "Example.com", 443).End()
	r.Begin("l", "CONNECT", "c2", "example.com", 443).End()
	r.Begin("l", "CONNECT", "c3", "EXAMPLE.COM", 443).End()

	sums := r.Summaries()
	if len(sums) != 1 {
		t.Fatalf("groups = %d, want 1: %+v", len(sums), sums)
	}
	if sums[0].Host != "example.com" || sums[0].Count != 3 {
		t.Errorf("host/count = %q/%d, want example.com/3", sums[0].Host, sums[0].Count)
	}
}

func TestQuerySummariesSortFilterLimit(t *testing.T) {
	r := New()
	r.SetEnabled(true)
	mk := func(host string, up, down int64) {
		e := r.Begin("l", "CONNECT", "c", host, 443)
		e.AddUp(up)
		e.AddDown(down)
		e.End()
	}
	mk("big.example", 10, 90) // total 100
	mk("mid.example", 20, 40) // total 60
	mk("small.example", 1, 2) // total 3
	mk("zzz.example", 0, 0)   // ties with aaa at 0
	mk("aaa.example", 0, 0)

	// Default sort: total traffic desc; zero-traffic ties break by host asc.
	page := r.QuerySummaries("", "total", true, 0)
	if page.Total != 5 || page.Matched != 5 || len(page.Rows) != 5 {
		t.Fatalf("total/matched/rows = %d/%d/%d, want 5/5/5", page.Total, page.Matched, len(page.Rows))
	}
	order := []string{"big.example", "mid.example", "small.example", "aaa.example", "zzz.example"}
	for i, want := range order {
		if page.Rows[i].Host != want {
			t.Fatalf("row %d = %q, want %q (rows %+v)", i, page.Rows[i].Host, want, page.Rows)
		}
	}

	// Ascending by up bytes.
	page = r.QuerySummaries("", "up", false, 0)
	if page.Rows[len(page.Rows)-1].Host != "mid.example" {
		t.Errorf("asc-up last = %q, want mid.example", page.Rows[len(page.Rows)-1].Host)
	}

	// Filter matches before truncation; limit caps rows but not Matched.
	page = r.QuerySummaries("EXAMPLE", "total", true, 2)
	if page.Total != 5 || page.Matched != 5 || len(page.Rows) != 2 {
		t.Fatalf("filtered total/matched/rows = %d/%d/%d, want 5/5/2", page.Total, page.Matched, len(page.Rows))
	}
	if page.Rows[0].Host != "big.example" {
		t.Errorf("filtered top = %q, want big.example", page.Rows[0].Host)
	}
	page = r.QuerySummaries("mid", "total", true, 0)
	if page.Matched != 1 || page.Rows[0].Host != "mid.example" {
		t.Fatalf("filter mid: %+v", page)
	}
	// Port digits are searchable too.
	page = r.QuerySummaries("443", "total", true, 0)
	if page.Matched != 5 {
		t.Errorf("port filter matched = %d, want 5", page.Matched)
	}
}

func TestSummariesNilAndEmpty(t *testing.T) {
	var nilR *Recorder
	if got := nilR.Summaries(); got != nil {
		t.Fatalf("nil recorder summaries = %+v, want nil", got)
	}
	if got := New().Summaries(); len(got) != 0 {
		t.Fatalf("empty recorder summaries = %d, want 0", len(got))
	}
}

func hostFor(i int) string { return "h" + itoa(i) + ".example" }

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}
