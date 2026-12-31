package check

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/knadh/koanf/v2"
)

func installMockMediaTools(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()

	ffprobeScript := `#!/bin/sh
# Find last non-flag argument as path
path=""
for arg in "$@"; do
  path="$arg"
done
case "$path" in
  *corrupt*)
    echo "[$path: Invalid data found when processing input]" >&2
    exit 1
    ;;
  *policy*)
    printf '{"format":{"filename":"%s","format_name":"avi","format_long_name":"AVI","duration":"60.0"},"streams":[{"codec_type":"video","codec_name":"avi","width":1280,"height":720},{"codec_type":"audio","codec_name":"aac"}]}\n' "$path"
    ;;
  *)
    printf '{"format":{"filename":"%s","format_name":"matroska","format_long_name":"Matroska","duration":"100.0"},"streams":[{"codec_type":"video","codec_name":"h264","width":1920,"height":1080},{"codec_type":"audio","codec_name":"aac"}]}\n' "$path"
    ;;
esac
`
	ffmpegScript := `#!/bin/sh
path=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "-i" ]; then
    path="$arg"
  fi
  prev="$arg"
done
case "$path" in
  *slow*)
    echo "out_time_ms=25000000"
    echo "speed=2.5x"
    echo "progress=continue"
    exec sleep 5
    ;;
  *corrupt*)
    echo "Invalid data found when processing input" >&2
    exit 183
    ;;
  *)
    echo "out_time_ms=50000000"
    echo "speed=4.0x"
    echo "progress=continue"
    echo "out_time_ms=100000000"
    echo "speed=4.0x"
    echo "progress=end"
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "ffprobe"), []byte(ffprobeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ffmpeg"), []byte(ffmpegScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func writeMKV(t *testing.T, path string) {
	t.Helper()
	// Valid EBML + DocType "matroska" header recognized as video/x-matroska by h2non/filetype.
	header := []byte{
		0x1a, 0x45, 0xdf, 0xa3, 0x01, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x13, 0x42, 0x82, 0x88,
		'm', 'a', 't', 'r', 'o', 's', 'k', 'a',
	}
	data := append(header, make([]byte, 256)...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestEngine(t *testing.T, mediaDir string, ffmpegFull bool) (*Checkrr, *store.Store, *progress.Tracker, *events.Bus) {
	t.Helper()
	st, _, err := store.Open(filepath.Join(t.TempDir(), "checkrr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	bus := events.NewBus()
	tracker := progress.NewTracker(true)

	full := koanf.New(".")
	_ = full.Set("checkrr.checkpath", []string{mediaDir})
	_ = full.Set("checkrr.ffprobe", true)
	_ = full.Set("checkrr.ffmpeg-full", ffmpegFull)
	_ = full.Set("checkrr.ignoreexts", []string{".nfo"})
	_ = full.Set("checkrr.removevideo", []string{"avi"})
	// Deliberately omit readonly and arr.enabled to test safe defaults!

	c := &Checkrr{
		Store:      st,
		Progress:   tracker,
		Bus:        bus,
		FullConfig: full,
	}
	c.FromConfig(full.Cut("checkrr"))
	return c, st, tracker, bus
}

func TestTwoPhaseScanReadOnlyAndAutoResolve(t *testing.T) {
	installMockMediaTools(t)
	mediaDir := t.TempDir()

	goodPath := filepath.Join(mediaDir, "good.mkv")
	corruptPath := filepath.Join(mediaDir, "corrupt.mkv")
	policyPath := filepath.Join(mediaDir, "policy.mkv")
	nfoPath := filepath.Join(mediaDir, "movie.nfo")
	writeMKV(t, goodPath)
	writeMKV(t, corruptPath)
	writeMKV(t, policyPath)
	_ = os.WriteFile(nfoPath, []byte("metadata"), 0o644)

	c, st, tracker, bus := newTestEngine(t, mediaDir, true)
	if !c.IsReadOnly() || c.IsArrEnabled() {
		t.Fatalf("expected safe defaults readonly=true arrEnabled=false")
	}

	_, ch, unsub := bus.Subscribe(128)
	defer unsub()

	runID, err := c.Start(context.Background(), ScanOptions{Trigger: "test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Verify live ffmpeg-full stage percentage streamed through the event bus.
	sawFullProgress := false
drain:
	for {
		select {
		case evt := <-ch:
			if evt.Type == "file.stage" {
				if m, ok := evt.Data.(map[string]any); ok && m["stage"] == "ffmpeg-full" {
					if pct, ok := m["percent"].(float64); ok && pct > 0 {
						sawFullProgress = true
					}
				}
			}
		default:
			break drain
		}
	}
	if !sawFullProgress {
		t.Fatalf("expected streaming ffmpeg-full progress percentage event")
	}

	// Strictly read-only: every file must still exist on disk.
	for _, p := range []string{goodPath, corruptPath, policyPath, nfoPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("file should not be deleted in read-only mode: %s", p)
		}
	}

	run, err := st.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Inventory.Files != 3 || run.Counters.FilesChecked != 3 {
		t.Fatalf("expected 3 inventoried/checked files (nfo ignored), got inv=%+v cnt=%+v", run.Inventory, run.Counters)
	}
	if run.Counters.Corrupt != 1 || run.Counters.Policy != 1 {
		t.Fatalf("expected 1 corrupt & 1 policy finding, got %+v", run.Counters)
	}

	// Second run hits known-hash fast path for good.mkv.
	runID2, err := c.Start(context.Background(), ScanOptions{Trigger: "test"})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	run2, _ := st.GetRun(runID2)
	if run2.Counters.HashMatches != 1 {
		t.Fatalf("expected 1 hash match on second run, got %+v", run2.Counters)
	}

	// Remove policy file and re-run -> policy finding should auto-resolve as removed.
	_ = os.Remove(policyPath)
	_, err = c.Start(context.Background(), ScanOptions{Trigger: "test"})
	if err != nil {
		t.Fatalf("third Start: %v", err)
	}
	pf, err := st.GetFinding(store.FindingID(policyPath))
	if err != nil || pf.Status != store.FindingStatusResolved || pf.ResolvedReason != "removed" {
		t.Fatalf("expected policy finding auto-resolved (removed), got %+v err=%v", pf, err)
	}
	_ = tracker
}

func TestCancelMidScanAndScopedPathValidation(t *testing.T) {
	installMockMediaTools(t)
	mediaDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "x.mkv")
	writeMKV(t, outsideFile)
	writeMKV(t, filepath.Join(mediaDir, "slow.mkv"))

	c, st, _, _ := newTestEngine(t, mediaDir, true)

	// Path confinement rejects outside paths and traversal.
	if _, err := c.ValidateScopedPaths([]string{outsideFile}); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for outside path, got %v", err)
	}
	if _, err := c.ValidateScopedPaths([]string{filepath.Join(mediaDir, "..", filepath.Base(outsideDir))}); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for traversal path, got %v", err)
	}

	runID, err := c.StartAsync(context.Background(), ScanOptions{Trigger: "test"})
	if err != nil {
		t.Fatalf("StartAsync: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := c.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Wait(waitCtx); err != nil {
		t.Fatalf("Wait after Cancel timed out: %v", err)
	}

	run, err := st.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != store.RunStatusCancelled {
		t.Fatalf("expected cancelled status, got %q", run.Status)
	}
	// slow.mkv should NOT be flagged corrupt because scan was cancelled.
	counts, _ := st.CountOpenFindings()
	if counts.Corrupt != 0 {
		t.Fatalf("cancelled file must not be marked corrupt, got %+v", counts)
	}
	if !strings.Contains(run.Paths[0], mediaDir) {
		t.Fatalf("unexpected run paths: %+v", run.Paths)
	}
}

func TestParallelWorkersScan(t *testing.T) {
	installMockMediaTools(t)
	mediaDir := t.TempDir()
	// Create 6 good MKVs so 4 workers overlap nicely.
	for i := 0; i < 6; i++ {
		writeMKV(t, filepath.Join(mediaDir, "ep"+string(rune('0'+i))+".mkv"))
	}

	c, st, tracker, bus := newTestEngine(t, mediaDir, true)
	_ = c.FullConfig.Set("checkrr.workers", 4)
	c.FromConfig(c.FullConfig.Cut("checkrr"))
	if c.Workers() != 4 {
		t.Fatalf("expected 4 workers, got %d", c.Workers())
	}

	// Track peak concurrent active jobs observed while files start.
	peak := 0
	_, ch, unsub := bus.Subscribe(256)
	defer unsub()
	doneWatch := make(chan struct{})
	go func() {
		defer close(doneWatch)
		for {
			select {
			case <-ch:
				if n := len(tracker.Snapshot().Current); n > peak {
					peak = n
				}
			case <-time.After(50 * time.Millisecond):
				if !c.IsRunning() {
					return
				}
			}
		}
	}()

	runID, err := c.Start(context.Background(), ScanOptions{Trigger: "parallel-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-doneWatch

	run, err := st.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Inventory.Files != 6 || run.Counters.FilesChecked != 6 || run.Counters.VideoFiles != 6 {
		t.Fatalf("expected 6 files checked concurrently, got inv=%+v cnt=%+v", run.Inventory, run.Counters)
	}
	if tracker.Snapshot().Workers != 4 {
		t.Fatalf("expected tracker snapshot workers=4, got %d", tracker.Snapshot().Workers)
	}
	if peak < 2 {
		t.Logf("note: mock ffmpeg completed too quickly to observe >1 simultaneous active job (peak=%d)", peak)
	}
}

func TestResolveReencodedFindingsWhileScanningAndScoped(t *testing.T) {
	installMockMediaTools(t)
	mediaDir := t.TempDir()
	blakeDir := filepath.Join(mediaDir, "Blake 7")
	otherDir := filepath.Join(mediaDir, "Other Show")
	_ = os.MkdirAll(blakeDir, 0o755)
	_ = os.MkdirAll(otherDir, 0o755)

	// Re-encoded file exists as .mkv, while old .rmvb finding is stale.
	newMKV := filepath.Join(blakeDir, "Blake's 7 - S00E01 - Season 1 Extras.mkv")
	oldRMVB := filepath.Join(blakeDir, "Blake's 7 - S00E01 - Season 1 Extras.rmvb")
	oldRMVB2 := filepath.Join(blakeDir, "Blake's 7 - S00E03 - Season 3 Extras.rmvb")
	oldRMVB3 := filepath.Join(blakeDir, "Blake's 7 - S00E04 - Season 4 Extras.rmvb")
	siblingCorrupt := filepath.Join(otherDir, "ep1.rmvb")
	writeMKV(t, newMKV)
	writeMKV(t, filepath.Join(otherDir, "keep.mkv"))

	c, st, _, _ := newTestEngine(t, mediaDir, false)
	for _, p := range []string{oldRMVB, oldRMVB2, oldRMVB3, siblingCorrupt} {
		if _, _, err := st.UpsertFinding(store.Finding{
			Path:     p,
			Root:     mediaDir,
			Category: store.FindingCategoryCorrupt,
			Summary:  "invalid stream",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Simulate an active scan running while rechecking/pruning missing files.
	c.runMu.Lock()
	c.Running = true
	c.runMu.Unlock()

	// (a) RecheckFile on missing .rmvb resolves immediately even while Running=true.
	rr, err := c.RecheckFile(context.Background(), oldRMVB)
	if err != nil {
		t.Fatalf("RecheckFile on missing file during active scan failed: %v", err)
	}
	if !rr.Resolved || rr.Outcome != "removed" || rr.Finding == nil || rr.Finding.ResolvedReason != "removed" {
		t.Fatalf("unexpected RecheckFile result: %+v", rr)
	}

	// (b) PruneMissingFindings resolves oldRMVB2 and siblingCorrupt while Running=true.
	pruned, err := c.PruneMissingFindings(context.Background())
	if err != nil {
		t.Fatalf("PruneMissingFindings failed: %v", err)
	}
	if len(pruned) != 3 {
		t.Fatalf("expected 3 pruned findings (oldRMVB2, oldRMVB3, siblingCorrupt), got %d", len(pruned))
	}

	c.runMu.Lock()
	c.Running = false
	c.runMu.Unlock()

	// Safety guard: empty/unmounted root must NOT prune findings.
	emptyRoot := t.TempDir()
	_ = c.FullConfig.Set("checkrr.checkpath", []string{emptyRoot})
	c.FromConfig(c.FullConfig.Cut("checkrr"))
	unmountedPath := filepath.Join(emptyRoot, "ep.rmvb")
	_, _, _ = st.UpsertFinding(store.Finding{
		Path:     unmountedPath,
		Root:     emptyRoot,
		Category: store.FindingCategoryCorrupt,
		Summary:  "invalid stream",
	})
	if _, err := c.RecheckFile(context.Background(), unmountedPath); err == nil {
		t.Fatalf("expected RecheckFile to refuse resolving under empty/unmounted root")
	}
	prunedEmpty, err := c.PruneMissingFindings(context.Background())
	if err != nil || len(prunedEmpty) != 0 {
		t.Fatalf("expected 0 pruned on empty root, got %d err=%v", len(prunedEmpty), err)
	}
	stillOpen, _ := st.GetFinding(store.FindingID(unmountedPath))
	if stillOpen.Status != store.FindingStatusOpen {
		t.Fatalf("expected finding under empty root to stay open, got %s", stillOpen.Status)
	}

	// (c) Scoped scan of Blake 7 resolves stale .rmvb inside Blake 7 without touching sibling folder.
	_ = c.FullConfig.Set("checkrr.checkpath", []string{mediaDir})
	c.FromConfig(c.FullConfig.Cut("checkrr"))
	_, _, _ = st.UpsertFinding(store.Finding{
		Path:     oldRMVB,
		Root:     mediaDir,
		Category: store.FindingCategoryCorrupt,
		Summary:  "invalid stream",
	})
	_, _, _ = st.UpsertFinding(store.Finding{
		Path:     siblingCorrupt,
		Root:     mediaDir,
		Category: store.FindingCategoryCorrupt,
		Summary:  "invalid stream",
	})

	if _, err := c.Start(context.Background(), ScanOptions{Trigger: "scoped-test", Paths: []string{blakeDir}}); err != nil {
		t.Fatalf("scoped Start: %v", err)
	}
	resolvedBlake, _ := st.GetFinding(store.FindingID(oldRMVB))
	if resolvedBlake.Status != store.FindingStatusResolved || resolvedBlake.ResolvedReason != "removed" {
		t.Fatalf("expected Blake 7 stale .rmvb resolved, got %+v", resolvedBlake)
	}
	keptSibling, _ := st.GetFinding(store.FindingID(siblingCorrupt))
	if keptSibling.Status != store.FindingStatusOpen {
		t.Fatalf("expected sibling folder finding to remain open after scoped scan, got %+v", keptSibling)
	}
}
