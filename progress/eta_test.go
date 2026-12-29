package progress

import (
	"testing"
	"time"
)

func TestEstimatorDualClass(t *testing.T) {
	var e Estimator
	// Insufficient known samples -> nil.
	for i := 0; i < 4; i++ {
		e.RecordKnown(10 * time.Millisecond)
	}
	if got := e.EstimateSeconds(10, 0, 0); got != nil {
		t.Fatalf("expected nil with <5 known samples, got %v", *got)
	}
	e.RecordKnown(10 * time.Millisecond)
	if got := e.EstimateSeconds(100, 0, 0); got == nil || *got != 1 {
		t.Fatalf("expected ~1s for 100 known files at 10ms, got %v", got)
	}

	// Deep class requires 2 samples.
	e.RecordDeep(1000, 1*time.Second)
	if got := e.EstimateSeconds(0, 2, 2000); got != nil {
		t.Fatalf("expected nil with 1 deep sample, got %v", *got)
	}
	e.RecordDeep(1000, 1*time.Second)
	if got := e.EstimateSeconds(0, 5, 5000); got == nil || *got != 5 {
		t.Fatalf("expected ~5s for 5000 bytes at 1000 B/s, got %v", got)
	}

	// Zero remaining -> 0.
	if got := e.EstimateSeconds(0, 0, 0); got == nil || *got != 0 {
		t.Fatalf("expected 0 when nothing remains, got %v", got)
	}
}

func TestTrackerRecentCapAndSnapshotIsolation(t *testing.T) {
	tr := NewTracker(true)
	tr.BeginRun("r1", "test", true, []string{"/movies"})
	tr.FinishInventory(65, 6500, 0, 65, 6500, []RootProgress{{Path: "/movies", Total: 65, Bytes: 6500}})

	for i := 0; i < 65; i++ {
		p := "/movies/f.mkv"
		tr.BeginFile(p, "/movies", 100, "ffprobe", "probing")
		tr.FinishFile(p, "/movies", 100, false, true, "ok", "", "verified", 5*time.Millisecond)
	}

	snap := tr.Snapshot()
	if len(snap.Recent) != 50 {
		t.Fatalf("expected recent ring capped at 50, got %d", len(snap.Recent))
	}
	if snap.Scan.Processed != 65 || snap.Scan.Percent != 100 {
		t.Fatalf("unexpected scan progress: %+v", snap.Scan)
	}

	// Mutating returned snapshot must not affect tracker internal state.
	snap.Roots[0].Processed = 0
	snap2 := tr.Snapshot()
	if snap2.Roots[0].Processed != 65 {
		t.Fatalf("snapshot mutation leaked into tracker")
	}
}
