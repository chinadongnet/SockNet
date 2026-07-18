package secrets

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

// These tests exercise the real OS vault and are skipped where unsupported.
// Names are namespaced under test/<nanotime> and removed afterwards.

func testName(t *testing.T, field string) string {
	t.Helper()
	name := fmt.Sprintf("test-%d/%s", time.Now().UnixNano(), field)
	t.Cleanup(func() { _ = Delete(name) })
	return name
}

func requireVault(t *testing.T) {
	t.Helper()
	if !Supported() {
		t.Skip("no credential vault on this platform")
	}
}

func TestSetGetDelete(t *testing.T) {
	requireVault(t)
	name := testName(t, "password")
	if err := Set(name, []byte("hunter2")); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := Get(name)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if string(got) != "hunter2" {
		t.Fatalf("got %q, want hunter2", got)
	}
	if err := Delete(name); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := Get(name); err == nil {
		t.Fatal("expected not-found after delete")
	}
}

func TestLargeValueChunks(t *testing.T) {
	requireVault(t)
	name := testName(t, "privateKey")
	// Larger than two chunks, like a 4096-bit RSA PEM key.
	big := bytes.Repeat([]byte("0123456789abcdef"), 400) // 6400 bytes
	if err := Set(name, big); err != nil {
		t.Fatalf("set large: %v", err)
	}
	got, err := Get(name)
	if err != nil {
		t.Fatalf("get large: %v", err)
	}
	if !bytes.Equal(got, big) {
		t.Fatalf("large value corrupted: got %d bytes, want %d", len(got), len(big))
	}

	// Overwrite with a small value: stale chunks must not resurface.
	if err := Set(name, []byte("small")); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got, err = Get(name)
	if err != nil {
		t.Fatalf("get after overwrite: %v", err)
	}
	if string(got) != "small" {
		t.Fatalf("got %q (len %d), want small — stale chunk appended?", got, len(got))
	}
}

func TestListSkipsChunkContinuations(t *testing.T) {
	requireVault(t)
	name := testName(t, "key")
	if err := Set(name, bytes.Repeat([]byte("x"), 3*chunkSize)); err != nil {
		t.Fatalf("set: %v", err)
	}
	names, err := List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	seen := 0
	for _, n := range names {
		if n == name {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("logical name listed %d times, want 1 (chunks must be collapsed)", seen)
	}
}

func TestDeleteMissingIsNoError(t *testing.T) {
	requireVault(t)
	if err := Delete("test-does-not-exist/none"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}
