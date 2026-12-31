package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestSQLiteCRUDAndCrashRecovery(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "checkrr.db")
	st, migrated, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if migrated {
		t.Fatalf("expected fresh DB not to report bolt migration")
	}

	if err := st.UpsertFile(FileRecord{
		Path:        "/media/movies/a.mkv",
		Root:        "/media/movies",
		Hash:        "abc123",
		SizeBytes:   1024,
		MediaType:   "Video",
		VideoCodec:  "h264",
		AudioCodec:  "aac",
		Width:       1920,
		Height:      1080,
		DurationSec: 120,
		LastRunID:   "run1",
	}); err != nil {
		t.Fatalf("UpsertFile: %v", err)
	}

	known, err := st.KnownHashesBatch([]string{"/media/movies/a.mkv", "/media/movies/missing.mkv"})
	if err != nil {
		t.Fatalf("KnownHashesBatch: %v", err)
	}
	if known["/media/movies/a.mkv"] != "abc123" || len(known) != 1 {
		t.Fatalf("unexpected known hashes: %+v", known)
	}

	runID := NewULID(time.Now().UTC())
	if err := st.CreateRun(RunRecord{
		ID:       runID,
		Trigger:  "manual",
		Status:   RunStatusRunning,
		ReadOnly: true,
		Paths:    []string{"/media/movies"},
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	_ = st.Close()

	// Reopen should mark abandoned running run as interrupted.
	st2, _, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()

	r, err := st2.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != RunStatusInterrupted {
		t.Fatalf("expected interrupted status, got %q", r.Status)
	}
	if r.FinishedAt == nil {
		t.Fatalf("expected FinishedAt to be set on interrupted run")
	}
}

func TestFindingsLifecycleAndAutoResolve(t *testing.T) {
	st, _, err := Open(filepath.Join(t.TempDir(), "checkrr.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	f1 := Finding{
		Path:     "/media/tv/bad1.mkv",
		Root:     "/media/tv",
		Category: FindingCategoryCorrupt,
		Summary:  "invalid NAL",
		Details:  "full stderr",
	}
	created, stored, err := st.UpsertFinding(f1)
	if err != nil || !created {
		t.Fatalf("expected created finding, got created=%v err=%v", created, err)
	}
	if stored.Status != FindingStatusOpen || stored.Severity != FindingSeverityError {
		t.Fatalf("unexpected finding: %+v", stored)
	}

	// Acknowledge and confirm same issue stays acknowledged.
	if _, err := st.UpdateFindingStatus(stored.ID, FindingStatusAcknowledged); err != nil {
		t.Fatalf("UpdateFindingStatus: %v", err)
	}
	created, stored, err = st.UpsertFinding(f1)
	if err != nil || created || stored.Status != FindingStatusAcknowledged {
		t.Fatalf("expected acknowledged to stick, got created=%v status=%s err=%v", created, stored.Status, err)
	}

	// Ignore and confirm resolve does not override ignored.
	if _, err := st.UpdateFindingStatus(stored.ID, FindingStatusIgnored); err != nil {
		t.Fatalf("ignore: %v", err)
	}
	resolved, _, err := st.ResolveFindingByPath(f1.Path, "fixed")
	if err != nil || resolved {
		t.Fatalf("ignored finding should not auto-resolve, got resolved=%v err=%v", resolved, err)
	}

	// Missing resolution resolves open finding not in existing set.
	f2 := Finding{
		Path:     "/media/tv/bad2.mkv",
		Root:     "/media/tv",
		Category: FindingCategoryPolicy,
		Summary:  "video codec: avi",
	}
	_, stored2, err := st.UpsertFinding(f2)
	if err != nil {
		t.Fatalf("upsert f2: %v", err)
	}
	missing, err := st.ResolveMissingFindings([]string{"/media/tv"}, map[string]struct{}{})
	if err != nil {
		t.Fatalf("ResolveMissingFindings: %v", err)
	}
	if len(missing) != 1 || missing[0].ID != stored2.ID || missing[0].ResolvedReason != "removed" {
		t.Fatalf("unexpected resolved missing findings: %+v", missing)
	}

	// Scoped subfolder matching and SQL wildcard characters (% and _) in paths.
	_, wf, err := st.UpsertFinding(Finding{
		Path:     "/media/tv/Show_100%/ep1.rmvb",
		Root:     "/media/tv",
		Category: FindingCategoryCorrupt,
		Summary:  "invalid stream",
	})
	if err != nil {
		t.Fatalf("upsert wildcard finding: %v", err)
	}
	_, sib, err := st.UpsertFinding(Finding{
		Path:     "/media/tv/OtherShow/ep1.rmvb",
		Root:     "/media/tv",
		Category: FindingCategoryCorrupt,
		Summary:  "invalid stream",
	})
	if err != nil {
		t.Fatalf("upsert sibling finding: %v", err)
	}
	scopedResolved, err := st.ResolveMissingFindings([]string{"/media/tv/Show_100%"}, map[string]struct{}{})
	if err != nil {
		t.Fatalf("scoped ResolveMissingFindings: %v", err)
	}
	if len(scopedResolved) != 1 || scopedResolved[0].ID != wf.ID {
		t.Fatalf("expected only scoped wildcard finding resolved, got %+v", scopedResolved)
	}
	sibCheck, err := st.GetFinding(sib.ID)
	if err != nil || sibCheck.Status != FindingStatusOpen {
		t.Fatalf("expected sibling finding to stay open, got %+v err=%v", sibCheck, err)
	}
}

func TestDurableEventsAndLibraryStats(t *testing.T) {
	st, _, err := Open(filepath.Join(t.TempDir(), "checkrr.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ev1, _ := st.AppendEvent("run.started", "r1", map[string]any{"x": 1})
	ev2, _ := st.AppendEvent("finding.created", "r1", map[string]any{"x": 2})
	ev3, _ := st.AppendEvent("run.finished", "r1", map[string]any{"x": 3})

	if !(ev1.Seq < ev2.Seq && ev2.Seq < ev3.Seq) {
		t.Fatalf("expected monotonic seqs: %d, %d, %d", ev1.Seq, ev2.Seq, ev3.Seq)
	}

	items, next, hasMore, oldest, latest, err := st.ListEventsSince(ev1.Seq, 1, nil)
	if err != nil {
		t.Fatalf("ListEventsSince: %v", err)
	}
	if len(items) != 1 || items[0].Seq != ev2.Seq || next != ev2.Seq || !hasMore || oldest != ev1.Seq || latest != ev3.Seq {
		t.Fatalf("unexpected page: len=%d next=%d hasMore=%v oldest=%d latest=%d", len(items), next, hasMore, oldest, latest)
	}

	filtered, next2, _, _, _, err := st.ListEventsSince(0, 10, []string{"finding.created"})
	if err != nil || len(filtered) != 1 || filtered[0].Type != "finding.created" || next2 != ev2.Seq {
		t.Fatalf("unexpected filtered events: %+v next=%d err=%v", filtered, next2, err)
	}

	_ = st.UpsertFile(FileRecord{Path: "/movies/4k.mkv", Root: "/movies", Hash: "h1", SizeBytes: 4000, MediaType: "Video", VideoCodec: "hevc", AudioCodec: "eac3", Height: 2160, LastRunID: "r1"})
	_ = st.UpsertFile(FileRecord{Path: "/movies/hd.mkv", Root: "/movies", Hash: "h2", SizeBytes: 2000, MediaType: "Video", VideoCodec: "h264", AudioCodec: "aac", Height: 1080, LastRunID: "r1"})
	_ = st.UpsertFile(FileRecord{Path: "/music/t.flac", Root: "/music", Hash: "h3", SizeBytes: 500, MediaType: "Audio", AudioCodec: "flac", LastRunID: "r1"})

	lib, err := st.GetLibraryStats()
	if err != nil {
		t.Fatalf("GetLibraryStats: %v", err)
	}
	if lib.TotalFiles != 3 || lib.TotalBytes != 6500 {
		t.Fatalf("unexpected library totals: %+v", lib)
	}
	if len(lib.ByResolution) != 2 || len(lib.ByVideoCodec) != 2 {
		t.Fatalf("unexpected breakdown: %+v", lib)
	}
}

func TestBoltToSQLiteMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	bdb, err := bolt.Open(dbPath, 0o600, nil)
	if err != nil {
		t.Fatalf("bolt.Open: %v", err)
	}
	err = bdb.Update(func(tx *bolt.Tx) error {
		b1, _ := tx.CreateBucket([]byte("Checkrr"))
		_ = b1.Put([]byte("/media/ok.mkv"), []byte{0xde, 0xad, 0xbe, 0xef})

		b2, _ := tx.CreateBucket([]byte("Checkrr-files"))
		badJSON, _ := json.Marshal(LegacyBadFile{
			FileExt: ".mkv",
			Service: "unknown",
			Date:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(),
			Reason:  "ffprobe: Invalid data found when processing input",
			Size:    12345,
			Runtime: 600,
		})
		_ = b2.Put([]byte("/media/bad.mkv"), badJSON)

		b3, _ := tx.CreateBucket([]byte("Checkrr-stats"))
		stJSON, _ := json.Marshal(LegacyStats{FilesChecked: 42, HashMatches: 40, Diff: 5 * time.Second})
		_ = b3.Put([]byte("current-stats"), stJSON)
		_ = b3.Put([]byte("2026-01-01T12:00:00Z"), stJSON)
		return nil
	})
	_ = bdb.Close()
	if err != nil {
		t.Fatalf("populate bolt db: %v", err)
	}

	st, migrated, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated: %v", err)
	}
	defer st.Close()
	if !migrated {
		t.Fatalf("expected migrated=true")
	}
	if _, err := os.Stat(dbPath + ".bolt.bak"); err != nil {
		t.Fatalf("expected backup file at .bolt.bak: %v", err)
	}

	hash, ok, err := st.GetFileHash("/media/ok.mkv")
	if err != nil || !ok || hash != "deadbeef" {
		t.Fatalf("unexpected migrated hash: %q ok=%v err=%v", hash, ok, err)
	}
	page, err := st.ListFindings(FindingFilter{Status: FindingStatusOpen})
	if err != nil || page.Total != 1 || page.Items[0].Category != FindingCategoryCorrupt {
		t.Fatalf("unexpected migrated findings: %+v err=%v", page, err)
	}
	runs, err := st.ListRuns(10, "")
	if err != nil || len(runs) != 1 || runs[0].Counters.FilesChecked != 42 {
		t.Fatalf("unexpected migrated runs: %+v err=%v", runs, err)
	}
}
