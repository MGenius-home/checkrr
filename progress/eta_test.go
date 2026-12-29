package progress

import (
	"testing"
	"time"
)

func TestEstimatorDualClassAndWorkers(t *testing.T) {
	var e Estimator
	// Insufficient known samples -> nil.
	for i := 0; i < 4; i++ {
		e.RecordKnown(10 * time.Millisecond)
	}
	if got := e.EstimateSeconds(10, 0, 0, 1, false); got != nil {
		t.Fatalf("expected nil with <5 known samples, got %v", *got)
	}
	e.RecordKnown(10 * time.Millisecond)
	if got := e.EstimateSeconds(100, 0, 0, 1, false); got == nil || *got != 1 {
		t.Fatalf("expected ~1s for 100 known files at 10ms, got %v", got)
	}

	// Deep class requires 5 samples.
	for i := 0; i < 4; i++ {
		e.RecordDeep(1000, 10*time.Second)
	}
	if got := e.EstimateSeconds(0, 10, 10_000_000, 1, false); got != nil {
		t.Fatalf("expected nil with <5 deep samples, got %v", got)
	}
	e.RecordDeep(1000, 10*time.Second)

	// Per-file mode (ffmpeg-quick / ffprobe) must ignore huge remaining byte skew.
	if got := e.EstimateSeconds(0, 10, 1_000_000_000_000, 1, false); got == nil || *got != 100 {
		t.Fatalf("expected 100s in per-file mode regardless of bytes, got %v", got)
	}

	// Multi-worker scaling divides ETA by worker count.
	if got := e.EstimateSeconds(0, 10, 1_000_000_000_000, 4, false); got == nil || *got != 25 {
		t.Fatalf("expected 25s with 4 workers, got %v", got)
	}

	// Byte mode (ffmpeg-full) scales by remaining bytes.
	if got := e.EstimateSeconds(0, 10, 5000, 1, true); got == nil || *got != 50 {
		t.Fatalf("expected 50s in byte mode for 5000 bytes at 10s/1000B, got %v", got)
	}

	// Zero remaining -> 0.
	if got := e.EstimateSeconds(0, 0, 0, 4, false); got == nil || *got != 0 {
		t.Fatalf("expected 0 when nothing remains, got %v", got)
	}
}

func TestTrackerRecentCapAndSnapshotIsolation(t *testing.T) {
	tr := NewTracker(true)
	tr.ConfigureScan(4, false)
	tr.BeginRun("r1", "test", true, []string{"/movies"})
	tr.FinishInventory(65, 6500, 0, 65, 6500, []RootProgress{{Path: "/movies", Total: 65, Bytes: 6500}})

	for i := 0; i < 65; i++ {
		p := "/movies/f.mkv"
		tr.BeginFile(p, "/movies", 100, "ffprobe", "probing")
		tr.FinishFile(p, "/movies", 100, false, true, "ok", "", "verified", 5*time.Millisecond)
	}

	snap := tr.Snapshot()
	if snap.Workers != 4 {
		t.Fatalf("expected workers=4, got %d", snap.Workers)
	}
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
