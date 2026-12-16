package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// commitTracker records whether a writer was committed (Close) or aborted
type commitTracker struct {
	committed bool
	aborted   bool
	failWrite bool
}

func (c *commitTracker) Write(p []byte) (int, error) {
	if c.failWrite {
		return 0, errors.New("simulated write failure")
	}
	return len(p), nil
}
func (c *commitTracker) Close() error { c.committed = true; return nil }
func (c *commitTracker) Abort() error { c.aborted = true; return nil }

func TestLocalWriterAbortPreservesPreviousObject(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	prov, err := NewLocalProvider("local", base)
	if err != nil {
		t.Fatalf("NewLocalProvider: %v", err)
	}

	// Seed a previous good archive
	w, err := prov.NewWriter(ctx, "ns/app.tar.zst.age")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	_, _ = w.Write([]byte("GOOD"))
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Start a new upload, write partial data, then abort
	w2, err := prov.NewWriter(ctx, "ns/app.tar.zst.age")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	_, _ = w2.Write([]byte("PART"))
	if _, ok := w2.(Aborter); !ok {
		t.Fatalf("local writer must implement Aborter")
	}
	if err := AbortWriter(w2); err != nil {
		t.Fatalf("Abort: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(base, "ns", "app.tar.zst.age"))
	if err != nil {
		t.Fatalf("previous archive missing after abort: %v", err)
	}
	if string(data) != "GOOD" {
		t.Fatalf("previous archive clobbered: got %q", data)
	}

	// No temp files may be left behind
	entries, _ := os.ReadDir(filepath.Join(base, "ns"))
	for _, e := range entries {
		if strings.Contains(e.Name(), ".castor-tmp-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}

	// Object must never be visible in List() while in flight
	w3, _ := prov.NewWriter(ctx, "ns/other.tar.zst.age")
	_, _ = w3.Write([]byte("X"))
	objs, _ := prov.List(ctx, "ns")
	for _, o := range objs {
		if strings.Contains(o.Name, "castor-tmp") {
			t.Fatalf("in-flight temp file leaked into List(): %s", o.Name)
		}
	}
	_ = AbortWriter(w3)
}

func TestLocalWriterCloseReplacesAtomically(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	prov, _ := NewLocalProvider("local", base)

	w, _ := prov.NewWriter(ctx, "ns/app.tar.zst.age")
	_, _ = w.Write([]byte("v1"))
	_ = w.Close()

	w2, _ := prov.NewWriter(ctx, "ns/app.tar.zst.age")
	_, _ = w2.Write([]byte("v2"))
	if err := w2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(base, "ns", "app.tar.zst.age"))
	if string(data) != "v2" {
		t.Fatalf("expected v2, got %q", data)
	}
}

func TestMemoryWriterAbortDoesNotCommit(t *testing.T) {
	ctx := context.Background()
	mp := NewMemoryProvider("mem")
	mp.SetData("k", []byte("GOOD"))

	w, _ := mp.NewWriter(ctx, "k")
	_, _ = w.Write([]byte("PART"))
	_ = AbortWriter(w)

	data, ok := mp.GetData("k")
	if !ok || string(data) != "GOOD" {
		t.Fatalf("memory object clobbered by aborted writer: %q", data)
	}
}

func TestMultiDestinationWriterAbortFansOut(t *testing.T) {
	a := &commitTracker{}
	b := &commitTracker{}
	mw := NewMultiDestinationWriter([]NamedWriter{{Name: "a", Writer: a}, {Name: "b", Writer: b}})
	_, _ = mw.Write([]byte("data"))
	if err := mw.Abort(); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if a.committed || b.committed {
		t.Fatalf("Abort must not commit any destination")
	}
	if !a.aborted || !b.aborted {
		t.Fatalf("Abort must reach every destination")
	}
}

func TestMultiDestinationWriterCloseAbortsFailedDestinations(t *testing.T) {
	healthy := &commitTracker{}
	broken := &commitTracker{failWrite: true}
	mw := NewMultiDestinationWriter([]NamedWriter{
		{Name: "healthy", Writer: healthy},
		{Name: "broken", Writer: broken},
	})
	if _, err := mw.Write([]byte("data")); err != nil {
		t.Fatalf("partial failure must not fail the multi-writer: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !healthy.committed || healthy.aborted {
		t.Fatalf("healthy destination must be committed")
	}
	if broken.committed {
		t.Fatalf("a destination that failed mid-stream must never be committed")
	}
	if !broken.aborted {
		t.Fatalf("a destination that failed mid-stream must be aborted")
	}
	if mw.Errors()["broken"] == nil {
		t.Fatalf("broken destination error must be preserved")
	}
}
