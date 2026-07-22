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
