package check

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/knadh/koanf/v2"
)

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func runTool(t *testing.T, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
}

func TestRealFFmpegEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed in PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed in PATH")
	}

	mediaDir := t.TempDir()
	goodVideo := filepath.Join(mediaDir, "good_video.mkv")
	goodAudio := filepath.Join(mediaDir, "good_audio.flac")
	noAudio := filepath.Join(mediaDir, "no_audio.mkv")
	corruptTrunc := filepath.Join(mediaDir, "corrupt_truncated.mkv")
	corruptStream := filepath.Join(mediaDir, "corrupt_stream.mkv")

	// 1. Healthy 2s H.264/AAC MKV
	runTool(t, "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=640x360:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest",
		goodVideo,
	)

	// 2. Healthy 2s FLAC audio
	runTool(t, "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:a", "flac",
		goodAudio,
	)

	// 3. Policy violation: video with no audio stream
	runTool(t, "ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=640x360:rate=25",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-an",
		noAudio,
	)

	// 4. Truncated/garbage container with valid MKV magic header
	goodBytes, err := os.ReadFile(goodVideo)
	if err != nil {
		t.Fatal(err)
	}
	truncBuf := make([]byte, 256+4096)
	copy(truncBuf[:256], goodBytes[:256])
	for i := 256; i < len(truncBuf); i++ {
		truncBuf[i] = byte((i*37 + 13) & 0xff)
	}
	if err := os.WriteFile(corruptTrunc, truncBuf, 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Corrupt stream payload (preserve header, corrupt 50%..90% of payload)
	streamBuf := make([]byte, len(goodBytes))
	copy(streamBuf, goodBytes)
	start := len(streamBuf) / 2
	end := (len(streamBuf) * 9) / 10
	for i := start; i < end; i++ {
		streamBuf[i] = 0xff
	}
	if err := os.WriteFile(corruptStream, streamBuf, 0o644); err != nil {
		t.Fatal(err)
	}

	allFiles := []string{goodVideo, goodAudio, noAudio, corruptTrunc, corruptStream}
	beforeHashes := make(map[string]string, len(allFiles))
	for _, p := range allFiles {
		beforeHashes[p] = sha256File(t, p)
	}

	st, _, err := store.Open(filepath.Join(t.TempDir(), "checkrr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	bus := events.NewBus()
	tracker := progress.NewTracker(true)

	full := koanf.New(".")
	_ = full.Set("checkrr.readonly", true)
	_ = full.Set("checkrr.checkpath", []string{mediaDir})
	_ = full.Set("checkrr.ffprobe", true)
	_ = full.Set("checkrr.requireaudio", true)
	_ = full.Set("checkrr.ffmpeg-quick", true)
	_ = full.Set("checkrr.ffmpeg-quick-seconds", 1)
	_ = full.Set("checkrr.ffmpeg-quick-windows", 2)
	_ = full.Set("checkrr.ffmpeg-full", true)
	_ = full.Set("arr.enabled", false)

	c := &Checkrr{
		Store:      st,
		Progress:   tracker,
		Bus:        bus,
		FullConfig: full,
	}
	c.FromConfig(full.Cut("checkrr"))

	_, ch, unsub := bus.Subscribe(512)
	defer unsub()

	runID, err := c.Start(context.Background(), ScanOptions{Trigger: "real-ffmpeg-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Verify live ffmpeg stage event with percent emitted.
	sawStagePct := false
drain:
	for {
		select {
		case evt := <-ch:
			if evt.Type == "file.stage" {
				if m, ok := evt.Data.(map[string]any); ok {
					stage, _ := m["stage"].(string)
					if stage == "ffmpeg-full" || stage == "ffmpeg-quick" {
						if _, hasPct := m["percent"].(float64); hasPct {
							sawStagePct = true
						}
					}
				}
			}
		default:
			break drain
		}
	}
	if !sawStagePct {
		t.Fatalf("expected at least one file.stage event for ffmpeg-full/ffmpeg-quick with percent")
	}

	// Strict read-only guarantee: every file untouched with identical SHA-256.
	for _, p := range allFiles {
		after := sha256File(t, p)
		if after != beforeHashes[p] {
			t.Fatalf("file %s modified during read-only scan!", p)
		}
	}

	run, err := st.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Inventory.Files != 5 || run.Counters.FilesChecked != 5 {
		t.Fatalf("expected 5 inventoried/checked files, got inv=%+v cnt=%+v", run.Inventory, run.Counters)
	}

	// Verify policy finding on no_audio.mkv.
	nf, err := st.GetFinding(store.FindingID(noAudio))
	if err != nil {
		t.Fatalf("expected policy finding for no_audio.mkv: %v", err)
	}
	if nf.Category != store.FindingCategoryPolicy || nf.Status != store.FindingStatusOpen {
		t.Fatalf("unexpected no_audio finding: %+v", nf)
	}
	t.Logf("no_audio.mkv finding: category=%s summary=%q", nf.Category, nf.Summary)

	// Verify corrupt_truncated.mkv finding.
	cf1, err := st.GetFinding(store.FindingID(corruptTrunc))
	if err != nil {
		t.Fatalf("expected corrupt finding for corrupt_truncated.mkv: %v", err)
	}
	if cf1.Category != store.FindingCategoryCorrupt || cf1.Status != store.FindingStatusOpen || cf1.Details == "" {
		t.Fatalf("unexpected corrupt_truncated finding: %+v", cf1)
	}
	t.Logf("corrupt_truncated.mkv finding: category=%s summary=%q details=%q", cf1.Category, cf1.Summary, cf1.Details)

	// Log corrupt_stream.mkv outcome (real ffmpeg may catch stream errors or ffprobe errors).
	if cf2, err := st.GetFinding(store.FindingID(corruptStream)); err == nil {
		t.Logf("corrupt_stream.mkv finding: category=%s summary=%q details=%q", cf2.Category, cf2.Summary, cf2.Details)
		if cf2.Category != store.FindingCategoryCorrupt || cf2.Details == "" {
			t.Fatalf("unexpected corrupt_stream finding: %+v", cf2)
		}
	} else {
		t.Fatalf("expected corrupt finding for corrupt_stream.mkv, got err=%v", err)
	}

	// Verify library stats captured real codec metadata.
	lib, err := st.GetLibraryStats()
	if err != nil {
		t.Fatalf("GetLibraryStats: %v", err)
	}
	if lib.TotalFiles < 2 {
		t.Fatalf("expected >= 2 indexed healthy files, got %+v", lib)
	}
	hasH264, hasFlac := false, false
	for _, nc := range lib.ByVideoCodec {
		if nc.Name == "h264" {
			hasH264 = true
		}
	}
	for _, nc := range lib.ByAudioCodec {
		if nc.Name == "flac" {
			hasFlac = true
		}
	}
	if !hasH264 || !hasFlac {
		t.Fatalf("expected h264 and flac in library stats, got video=%+v audio=%+v", lib.ByVideoCodec, lib.ByAudioCodec)
	}

	// Second scan should hit known-hash fast path for the 2 healthy files.
	runID2, err := c.Start(context.Background(), ScanOptions{Trigger: "real-ffmpeg-test-2"})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	run2, err := st.GetRun(runID2)
	if err != nil {
		t.Fatalf("GetRun 2: %v", err)
	}
	if run2.Counters.HashMatches != 2 {
		t.Fatalf("expected 2 hash matches on second run, got %+v", run2.Counters)
	}

	// Replace corrupt_truncated.mkv with valid copy and recheck -> should auto-resolve.
	if err := os.WriteFile(corruptTrunc, goodBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	rr, err := c.RecheckFile(context.Background(), corruptTrunc)
	if err != nil {
		t.Fatalf("RecheckFile: %v", err)
	}
	if !rr.Resolved || rr.Finding == nil || rr.Finding.Status != store.FindingStatusResolved || rr.Finding.ResolvedReason != "fixed" {
		t.Fatalf("expected recheck to resolve corrupt_truncated as fixed, got %+v", rr)
	}
}
