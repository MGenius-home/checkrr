package check

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aetaric/checkrr/store"
	"github.com/h2non/filetype"
	"github.com/kalafut/imohash"
	log "github.com/sirupsen/logrus"
	"gopkg.in/vansante/go-ffprobe.v2"
)

type fileCheckResult struct {
	Outcome  string // ok|finding|skipped|vanished|timeout|error
	Category string
	Reason   string
	Hash     string
	Meta     MediaMeta
	WasDeep  bool
}

func (c *Checkrr) scanInventory(
	ctx context.Context,
	runID, trigger string,
	roots []string,
	startedAt time.Time,
	invDoneAt *time.Time,
	inv InventoryResult,
) {
	workerCount := c.Workers()
	if workerCount < 1 {
		workerCount = 1
	}

	if c.Logger != nil && workerCount > 1 {
		c.Logger.Infof("Starting scan with %d parallel workers for %d files", workerCount, len(inv.Items))
	}

	// Coordinator goroutine periodically flushes counters to SQLite and logs scan progress.
	coordDone := make(chan struct{})
	coordExited := make(chan struct{})
	go func() {
		defer close(coordExited)
		flushTicker := time.NewTicker(5 * time.Second)
		defer flushTicker.Stop()
		logTicker := time.NewTicker(10 * time.Second)
		defer logTicker.Stop()
		lastLogTime := time.Now()
		lastLogPct := 0

		for {
			select {
			case <-coordDone:
				return
			case <-flushTicker.C:
				c.flushRunToStore(runID, trigger, store.RunStatusRunning, roots, startedAt, invDoneAt, nil, inv, "")
			case <-logTicker.C:
				if c.Progress == nil || c.Logger == nil {
					continue
				}
				snap := c.Progress.Snapshot()
				pct := int(snap.Scan.Percent)
				pctStep := c.progressLogPct > 0 && pct >= lastLogPct+c.progressLogPct
				timeStep := time.Since(lastLogTime) >= 60*time.Second
				if pctStep || timeStep {
					eta := "calculating"
					if snap.Scan.ETASec != nil {
						eta = (time.Duration(*snap.Scan.ETASec) * time.Second).String()
					}
					c.Logger.Infof("Scan %.1f%% (%d/%d) · %d active · ETA %s", snap.Scan.Percent, snap.Scan.Processed, snap.Scan.Total, len(snap.Current), eta)
					lastLogPct = pct
					lastLogTime = time.Now()
				}
			}
		}
	}()

	jobs := make(chan InventoryItem, workerCount*2)
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				if ctx.Err() != nil {
					return
				}
				fileStart := time.Now()
				c.setActiveFile(item, "hash-compare", "checking file hash")
				if c.Bus != nil {
					c.Bus.Publish("file.started", 0, map[string]any{
						"runId": runID,
						"path":  item.Path,
						"root":  item.Root,
						"size":  item.Size,
						"known": item.Known,
					})
				}

				res := c.processInventoryItem(ctx, runID, item)
				if ctx.Err() != nil {
					return
				}

				dur := time.Since(fileStart)
				if c.Progress != nil {
					c.Progress.FinishFile(item.Path, item.Root, item.Size, item.Known, res.WasDeep, res.Outcome, res.Category, res.Reason, dur)
				}
				if c.Bus != nil {
					c.Bus.Publish("file.done", 0, map[string]any{
						"runId":      runID,
						"path":       item.Path,
						"outcome":    res.Outcome,
						"category":   res.Category,
						"reason":     res.Reason,
						"durationMs": dur.Milliseconds(),
					})
				}
			}
		}()
	}

feedLoop:
	for _, item := range inv.Items {
		select {
		case <-ctx.Done():
			break feedLoop
		case jobs <- item:
		}
	}
	close(jobs)
	wg.Wait()
	close(coordDone)
	<-coordExited
}

func (c *Checkrr) processInventoryItem(ctx context.Context, runID string, item InventoryItem) fileCheckResult {
	// Detect files removed between inventory and scan.
	if _, err := os.Stat(item.Path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.incCounter(func(cnt *store.RunCounters) { cnt.Vanished++ })
			if c.Store != nil {
				if resolved, rf, err := c.Store.ResolveFindingByPath(item.Path, "removed"); err == nil && resolved && rf != nil {
					c.emitDurableEvent("finding.resolved", runID, map[string]any{
						"id":     rf.ID,
						"path":   rf.Path,
						"reason": "removed",
					})
				}
			}
			return fileCheckResult{Outcome: "vanished", Reason: "removed since inventory"}
		}
		if errors.Is(err, fs.ErrPermission) {
			c.reportPermissionProblem(runID, item.Path, item.Root, err, item.Size, true)
			return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryPermission, Reason: "permission denied"}
		}
	}

	c.incCounter(func(cnt *store.RunCounters) { cnt.FilesChecked++ })

	if item.Known && item.StoredHash != "" {
		c.updateStage(item.Path, "hash-compare", "comparing imohash against database", nil)
		filehash := imohash.New()
		sum, err := filehash.SumFile(item.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				c.incCounter(func(cnt *store.RunCounters) { cnt.Vanished++ })
				return fileCheckResult{Outcome: "vanished", Reason: "removed during hash"}
			}
			if errors.Is(err, fs.ErrPermission) {
				c.reportPermissionProblem(runID, item.Path, item.Root, err, item.Size, true)
				return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryPermission, Reason: "permission denied"}
			}
			c.incCounter(func(cnt *store.RunCounters) { cnt.Errors++ })
			return fileCheckResult{Outcome: "error", Reason: err.Error()}
		}

		computed := hex.EncodeToString(sum[:])
		if computed == item.StoredHash {
			if c.Logger != nil {
				c.Logger.WithFields(log.Fields{"Hash Match": true}).Infof("\"%v\"", item.Path)
			}
			c.incCounter(func(cnt *store.RunCounters) { cnt.HashMatches++ })
			if c.Store != nil {
				_ = c.Store.TouchFile(item.Path, item.Root, item.Size, runID, time.Now().UTC())
				if resolved, rf, err := c.Store.ResolveFindingByPath(item.Path, "fixed"); err == nil && resolved && rf != nil {
					c.emitDurableEvent("finding.resolved", runID, map[string]any{
						"id":     rf.ID,
						"path":   rf.Path,
						"reason": "fixed",
					})
				}
			}
			return fileCheckResult{Outcome: "ok", Reason: "hash match", Hash: computed, WasDeep: false}
		}

		if c.Logger != nil {
			c.Logger.WithFields(log.Fields{"Hash Match": false}).Infof("\"%v\"", item.Path)
		}
		c.incCounter(func(cnt *store.RunCounters) { cnt.HashMismatches++ })
	}

	res := c.checkFileCore(ctx, runID, item, true, func(stage, detail string, pct *float64) {
		c.updateStage(item.Path, stage, detail, pct)
	})
	res.WasDeep = true

	if res.Outcome == "ok" && c.Store != nil {
		_ = c.Store.UpsertFile(store.FileRecord{
			Path:          item.Path,
			Root:          item.Root,
			Hash:          res.Hash,
			SizeBytes:     item.Size,
			MediaType:     res.Meta.MediaType,
			Container:     res.Meta.Container,
			VideoCodec:    res.Meta.VideoCodec,
			AudioCodec:    res.Meta.AudioCodec,
			Width:         res.Meta.Width,
			Height:        res.Meta.Height,
			DurationSec:   res.Meta.DurationSec,
			LastCheckedAt: time.Now().UTC(),
			LastRunID:     runID,
		})
		if resolved, rf, err := c.Store.ResolveFindingByPath(item.Path, "fixed"); err == nil && resolved && rf != nil {
			c.emitDurableEvent("finding.resolved", runID, map[string]any{
				"id":     rf.ID,
				"path":   rf.Path,
				"reason": "fixed",
			})
		}
	}
	return res
}

type stageFn func(stage, detail string, percent *float64)

func (c *Checkrr) checkFileCore(ctx context.Context, runID string, item InventoryItem, countStats bool, onStage stageFn) fileCheckResult {
	path := item.Path
	emitStage := func(stage, detail string, pct *float64) {
		if onStage != nil {
			onStage(stage, detail, pct)
		}
	}

	emitStage("detect", "reading file signature", nil)

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			c.reportPermissionProblem(runID, path, item.Root, err, item.Size, countStats)
			return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryPermission, Reason: "permission denied"}
		}
		if errors.Is(err, fs.ErrNotExist) {
			if countStats {
				c.incCounter(func(cnt *store.RunCounters) { cnt.Vanished++ })
			}
			return fileCheckResult{Outcome: "vanished", Reason: "file vanished"}
		}
		if c.Logger != nil {
			c.Logger.WithFields(log.Fields{"fileopen": true}).Warn(
				c.localize("CheckErrorReading", map[string]any{"Path": path, "Error": err.Error()}, err.Error()),
			)
		}
		if countStats {
			c.incCounter(func(cnt *store.RunCounters) { cnt.Errors++ })
		}
		return fileCheckResult{Outcome: "error", Reason: err.Error()}
	}

	buf := make([]byte, 33000)
	n, err := io.ReadFull(f, buf)
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		err = nil
	}
	buf = buf[:n]
	closeErr := f.Close()
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			c.reportPermissionProblem(runID, path, item.Root, err, item.Size, countStats)
			return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryPermission, Reason: "permission denied"}
		}
		if countStats {
			c.incCounter(func(cnt *store.RunCounters) { cnt.Errors++ })
		}
		return fileCheckResult{Outcome: "error", Reason: err.Error()}
	}
	if closeErr != nil {
		if countStats {
			c.incCounter(func(cnt *store.RunCounters) { cnt.Errors++ })
		}
		return fileCheckResult{Outcome: "error", Reason: closeErr.Error()}
	}

	mediaType := ""
	if filetype.IsAudio(buf) {
		mediaType = "Audio"
	} else if filetype.IsVideo(buf) {
		mediaType = "Video"
	}
	isOther := mediaType == "" && (filetype.IsImage(buf) || filetype.IsDocument(buf) || http.DetectContentType(buf) == "text/plain; charset=utf-8")

	// Fallback to ffprobe before treating an unknown file as unrecognized.
	if mediaType == "" && !isOther && c.ffProbe {
		emitStage("detect", "probing unrecognized signature with ffprobe", nil)
		var timedOut bool
		mediaType, timedOut = probeMediaType(ctx, path)
		if ctx.Err() != nil {
			return fileCheckResult{Outcome: "error", Reason: "cancelled"}
		}
		if timedOut {
			c.ffprobeTimedOut(path)
			return fileCheckResult{Outcome: "timeout", Reason: "ffprobe timeout"}
		}
		if mediaType != "" && c.Logger != nil {
			c.Logger.WithFields(log.Fields{"FFProbe": true, "Type": mediaType}).Info(
				c.localize("CheckFFProbeFallback", map[string]any{"Path": path, "Type": mediaType}, "ffprobe detected "+mediaType),
			)
		}
	}

	if mediaType != "" {
		meta := MediaMeta{MediaType: mediaType}
		if countStats {
			if mediaType == "Audio" {
				c.incCounter(func(cnt *store.RunCounters) { cnt.AudioFiles++ })
			} else {
				c.incCounter(func(cnt *store.RunCounters) { cnt.VideoFiles++ })
			}
		}

		if c.ffProbe {
			emitStage("ffprobe", "inspecting container and streams", nil)
			probeCtx, probeCancel := context.WithTimeout(ctx, ffprobeTimeout)
			data, err := ffprobe.ProbeURL(probeCtx, path, "-loglevel", "error")
			timedOut := errors.Is(probeCtx.Err(), context.DeadlineExceeded)
			probeCancel()
			if ctx.Err() != nil {
				return fileCheckResult{Outcome: "error", Reason: "cancelled"}
			}
			if timedOut {
				c.ffprobeTimedOut(path)
				return fileCheckResult{Outcome: "timeout", Reason: "ffprobe timeout"}
			}
			if err != nil {
				reason := ffprobeReason(err, path)
				if strings.Contains(reason, "Permission denied") {
					c.reportPermissionProblem(runID, path, item.Root, err, item.Size, countStats)
					return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryPermission, Reason: "permission denied", Meta: meta}
				}
				c.handleProblem(runID, path, item.Root, store.FindingCategoryCorrupt, reason, item.Size, meta, countStats)
				return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryCorrupt, Reason: shortReason(reason), Meta: meta}
			}

			meta = extractMediaMeta(data, mediaType)
			if c.Logger != nil && data.Format != nil {
				c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": mediaType, "FFProbe": true}).Info(data.Format.Filename)
			}

			if policyReason := c.checkPolicy(data, mediaType); policyReason != "" {
				c.handleProblem(runID, path, item.Root, store.FindingCategoryPolicy, policyReason, item.Size, meta, countStats)
				return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryPolicy, Reason: policyReason, Meta: meta}
			}
		}

		fullCheck := c.ffMpegFull
		suspect := false

		if c.ffMpegQuick {
			quick, err := c.quickCheck(
				ctx,
				path,
				meta.DurationSec,
				func(index, total int, start float64, whole bool) {
					pct := float64(index-1) / float64(max(1, total)) * 100
					detail := fmt.Sprintf("window %d/%d @ %s", index, total, formatTimecode(start))
					if whole {
						detail = "decoding short file"
					}
					emitStage("ffmpeg-quick", detail, &pct)
				},
				func(decoded float64, speed string, winIdx, winTotal int, win ffmpegWindow) {
					var pct float64
					if win.seconds > 0 {
						pct = (float64(winIdx-1) + math.Min(1, decoded/float64(win.seconds))) / float64(max(1, winTotal)) * 100
					} else if meta.DurationSec > 0 {
						pct = math.Min(100, decoded/float64(meta.DurationSec)*100)
					}
					detail := fmt.Sprintf("window %d/%d · %s", winIdx, winTotal, formatTimecode(decoded))
					if speed != "" {
						detail = fmt.Sprintf("window %d/%d · %s (%s)", winIdx, winTotal, speed, formatTimecode(decoded))
					}
					emitStage("ffmpeg-quick", detail, &pct)
				},
			)
			if err != nil {
				if ctx.Err() != nil {
					return fileCheckResult{Outcome: "error", Reason: "cancelled", Meta: meta}
				}
				if c.Logger != nil {
					c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Error(err)
				}
				if countStats {
					c.incCounter(func(cnt *store.RunCounters) { cnt.Errors++ })
				}
				return fileCheckResult{Outcome: "error", Reason: err.Error(), Meta: meta}
			}
			if quick.reason != "" && !quick.suspect {
				c.handleProblem(runID, path, item.Root, store.FindingCategoryCorrupt, quick.reason, item.Size, meta, countStats)
				return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryCorrupt, Reason: shortReason(quick.reason), Meta: meta}
			}
			if quick.suspect {
				if !fullCheck && !c.ffMpegQuickConfirm {
					c.reportSuspect(runID, path, item.Root, quick.reason, quick.start, item.Size, meta, countStats)
					return fileCheckResult{Outcome: "finding", Category: store.FindingCategorySuspect, Reason: shortReason(quick.reason), Meta: meta}
				}
				if c.Logger != nil {
					c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Info(
						c.localize("CheckFFmpegConfirm", map[string]any{"Time": formatTimecode(quick.start), "Path": path, "Error": quick.reason}, "confirming suspect file with full decode"),
					)
				}
				fullCheck = true
				suspect = true
			} else if quick.whole {
				fullCheck = false
			}
		}

		if fullCheck {
			emitStage("ffmpeg-full", "starting full decode", nil)
			out, decoded, err := c.ffmpegCheck(ctx, path, ffmpegWindow{measure: true}, "ffmpeg-full", func(dec float64, speed string) {
				var pctPtr *float64
				detail := fmt.Sprintf("decoding %s", formatTimecode(dec))
				if meta.DurationSec > 0 {
					p := math.Min(100, dec/float64(meta.DurationSec)*100)
					pctPtr = &p
					detail = fmt.Sprintf("decoding (%s / %s)", formatTimecode(dec), formatTimecode(float64(meta.DurationSec)))
				}
				if speed != "" {
					if meta.DurationSec > 0 {
						detail = fmt.Sprintf("decoding %s (%s / %s)", speed, formatTimecode(dec), formatTimecode(float64(meta.DurationSec)))
					} else {
						detail = fmt.Sprintf("decoding %s (%s)", speed, formatTimecode(dec))
					}
				}
				emitStage("ffmpeg-full", detail, pctPtr)
			})
			if err != nil {
				if ctx.Err() != nil {
					return fileCheckResult{Outcome: "error", Reason: "cancelled", Meta: meta}
				}
				if c.Logger != nil {
					c.Logger.WithFields(log.Fields{"FFMPEG-Full": true}).Error(err)
				}
				if countStats {
					c.incCounter(func(cnt *store.RunCounters) { cnt.Errors++ })
				}
				return fileCheckResult{Outcome: "error", Reason: err.Error(), Meta: meta}
			}
			if out != "" {
				c.handleProblem(runID, path, item.Root, store.FindingCategoryCorrupt, out, item.Size, meta, countStats)
				return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryCorrupt, Reason: shortReason(out), Meta: meta}
			}
			if suspect {
				if short := c.decodedShort(ctx, path, decoded, meta.StatedRuntime); short != "" {
					c.reportSuspect(runID, path, item.Root, short, decoded, item.Size, meta, countStats)
					return fileCheckResult{Outcome: "finding", Category: store.FindingCategorySuspect, Reason: shortReason(short), Meta: meta}
				}
			}
		}

		// Compute and store hash for passing file.
		fileHash := imohash.New()
		sum, _ := fileHash.SumFile(path)
		hashHex := hex.EncodeToString(sum[:])
		if c.Logger != nil {
			c.Logger.WithFields(log.Fields{"Format": meta.Container, "Type": mediaType, "File Hashed": true}).Debug(
				c.localize("CheckNewFileHash", map[string]any{"Hash": sum}, "New File Hash"),
			)
		}
		return fileCheckResult{Outcome: "ok", Reason: "verified", Hash: hashHex, Meta: meta}
	}

	if isOther {
		if c.Logger != nil {
			c.Logger.WithFields(log.Fields{"FFProbe": false, "Type": "Other"}).Info(
				c.localize("CheckInvalidFile", map[string]any{"Path": path}, "skipping non-media file"),
			)
		}
		if countStats {
			c.incCounter(func(cnt *store.RunCounters) { cnt.NonVideo++ })
		}
		return fileCheckResult{Outcome: "skipped", Reason: "non-media file"}
	}

	content := http.DetectContentType(buf)
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"FFProbe": false, "Type": "Unknown"}).Debug(
			c.localize("CheckDebugFileType", map[string]any{"Path": path, "Content": content}, content),
		)
		c.Logger.WithFields(log.Fields{"FFProbe": false, "Type": "Unknown"}).Info(
			c.localize("CheckNotRecognized", map[string]any{"Path": path}, "not recognized"),
		)
	}
	c.notify(
		c.localize("NotificationsUnknownFileTitle", nil, "Unknown file detected"),
		c.localize("NotificationsUnknownFileDesc", map[string]any{"Path": path}, path+" is not recognized"),
		"unknowndetected",
		path,
	)
	if countStats {
		c.incCounter(func(cnt *store.RunCounters) { cnt.UnknownFileCount++ })
	}
	c.handleProblem(runID, path, item.Root, store.FindingCategoryUnrecognized, "not recognized", item.Size, MediaMeta{}, countStats)
	return fileCheckResult{Outcome: "finding", Category: store.FindingCategoryUnrecognized, Reason: "not recognized"}
}

func (c *Checkrr) checkPolicy(data *ffprobe.ProbeData, detectedFileType string) string {
	if data == nil {
		return ""
	}
	if c.requireAudio {
		hasAudio := false
		for _, stream := range data.Streams {
			if stream != nil && stream.CodecType == "audio" {
				hasAudio = true
				break
			}
		}
		if !hasAudio {
			return "no audio streams"
		}
	}

	if detectedFileType == "Video" {
		for _, stream := range data.Streams {
			if stream == nil {
				continue
			}
			for _, codec := range c.removeVideo {
				if stream.CodecName == codec {
					return fmt.Sprintf("video codec: %s", stream.CodecName)
				}
			}
			for _, codec := range c.removeAudio {
				if stream.CodecName == codec {
					return fmt.Sprintf("audio codec: %s", stream.CodecName)
				}
			}
			for _, language := range c.removeLang {
				streamlang, err := stream.TagList.GetString("Language")
				if err == nil && streamlang == language {
					return fmt.Sprintf("audio lang: %s", streamlang)
				}
			}
			for _, codec := range c.removeSubtitle {
				if stream.CodecType == "subtitle" && strings.EqualFold(stream.CodecName, codec) {
					return fmt.Sprintf("subtitle codec: %s", stream.CodecName)
				}
			}
		}
	} else {
		if data.FirstAudioStream() == nil {
			return "no audio in audio file"
		}
		for _, stream := range data.Streams {
			if stream == nil {
				continue
			}
			for _, codec := range c.removeAudio {
				if stream.CodecName == codec {
					return fmt.Sprintf("audio codec: %s", stream.CodecName)
				}
			}
		}
	}
	return ""
}

func extractMediaMeta(data *ffprobe.ProbeData, mediaType string) MediaMeta {
	meta := MediaMeta{MediaType: mediaType}
	if data == nil {
		return meta
	}
	if data.Format != nil {
		meta.Container = data.Format.FormatName
		if data.Format.DurationSeconds > 0 {
			meta.DurationSec = int64(math.Max(1, math.Round(data.Format.DurationSeconds)))
		}
	}
	meta.StatedRuntime = statedRuntimeFromData(data)

	for _, stream := range data.Streams {
		if stream == nil {
			continue
		}
		if stream.CodecType == "video" && stream.Disposition.AttachedPic == 0 && meta.VideoCodec == "" {
			meta.VideoCodec = stream.CodecName
			meta.Width = stream.Width
			meta.Height = stream.Height
		}
		if stream.CodecType == "audio" && meta.AudioCodec == "" {
			meta.AudioCodec = stream.CodecName
		}
	}
	return meta
}

func (c *Checkrr) ffmpegCheck(
	ctx context.Context,
	path string,
	window ffmpegWindow,
	stage string,
	onProgress func(decoded float64, speed string),
) (string, float64, error) {
	reason, decoded, err := c.ffmpegDecode(ctx, path, window, c.ffMpegHwaccel, onProgress)
	if err != nil || reason == "" || c.ffMpegHwaccel == "none" {
		return reason, decoded, err
	}

	// Verify GPU/driver failures with software decoding before trusting the error.
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"ffmpeg-hwaccel": c.ffMpegHwaccel}).Warn(
			c.localize("CheckFFmpegHwaccelMismatch", map[string]any{"Path": path, "Error": reason}, "verifying hardware decode failure with software decode"),
		)
	}
	c.updateStage(path, "hwaccel-verify", "re-decoding in software after hardware error", nil)
	softReason, decoded, err := c.ffmpegDecode(ctx, path, window, "none", func(d float64, speed string) {
		if stage == "ffmpeg-full" && onProgress != nil {
			onProgress(d, speed)
		}
	})
	return softReason, decoded, err
}

func (c *Checkrr) ffmpegDecode(
	ctx context.Context,
	path string,
	window ffmpegWindow,
	hwaccel string,
	onProgress func(decoded float64, speed string),
) (string, float64, error) {
	cmdCtx := ctx
	if window.seconds > 0 {
		var cancel context.CancelFunc
		cmdCtx, cancel = context.WithTimeout(ctx, time.Duration(window.seconds+10)*time.Second)
		defer cancel()
	}

	// Always emit progress when a callback or measurement is requested.
	if onProgress != nil {
		window.measure = true
	}

	args := c.buildFFmpegArgs(path, window, hwaccel)
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"args": args}).Debug("ffmpeg arguments")
	}

	reason, decoded, err := runFFmpegStream(cmdCtx, args, onProgress)
	if err == nil && reason == "" && window.start > 0 && decoded == 0 && cmdCtx.Err() == nil {
		reason = c.localize("CheckFFmpegNothingDecoded", nil, "nothing to decode, the file may be cut off")
	}
	return reason, decoded, err
}

func (c *Checkrr) buildFFmpegArgs(path string, window ffmpegWindow, hwaccel string) []string {
	args := []string{"-v", "error"}
	if c.Workers() > 1 && hwaccel == "none" {
		args = append(args, "-threads", "2")
	}
	if window.measure {
		args = append(args, "-progress", "pipe:1", "-nostats")
	}
	if hwaccel != "none" {
		args = append(args,
			"-hwaccel", hwaccel,
			"-hwaccel_output_format", c.ffMpegHwaccelOutputFormat,
		)
		if c.ffMpegHwaccelDevice != "" {
			args = append(args, "-hwaccel_device", c.ffMpegHwaccelDevice)
		}
	}
	if window.start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(window.start, 'f', 3, 64))
	}
	if window.seconds > 0 {
		args = append(args, "-t", strconv.FormatInt(window.seconds, 10))
	}
	return append(args, "-i", path, "-f", "null", "-")
}

const (
	ffmpegExitErrorRate   = 69
	ffmpegExitInvalidData = 183
)

// runFFmpegStream launches ffmpeg and streams -progress pipe:1 output live while it runs.
// StdoutPipe is always fully drained before cmd.Wait() returns.
func runFFmpegStream(ctx context.Context, args []string, onProgress func(decoded float64, speed string)) (string, float64, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.WaitDelay = 500 * time.Millisecond
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", 0, fmt.Errorf("ffmpeg stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return "", 0, fmt.Errorf("ffmpeg start: %w", err)
	}

	var decoded float64
	decodedCh := make(chan float64, 1)
	go func() {
		var localDecoded float64
		var speed string
		var lastEmit time.Time
		defer func() {
			decodedCh <- localDecoded
			close(decodedCh)
		}()
		scanner := bufio.NewScanner(stdoutPipe)
		for scanner.Scan() {
			line := scanner.Text()
			if val, ok := parseOutTimeMicros(line); ok {
				if val > localDecoded {
					localDecoded = val
				}
			} else if sp, ok := parseSpeed(line); ok {
				speed = sp
			} else if strings.HasPrefix(strings.TrimSpace(line), "progress=") {
				if onProgress != nil && (strings.Contains(line, "end") || time.Since(lastEmit) >= 250*time.Millisecond) {
					onProgress(localDecoded, speed)
					lastEmit = time.Now()
				}
			}
		}
		_, _ = io.Copy(io.Discard, stdoutPipe)
	}()

	select {
	case decoded = <-decodedCh:
	case <-ctx.Done():
		// Stop waiting on an inherited pipe fd if a subprocess ignores termination.
	}

	runErr := cmd.Wait()
	if d, ok := <-decodedCh; ok {
		decoded = d
	}
	output := dropNullMuxerErrors(stderr.String())
	firstLine, _, _ := strings.Cut(output, "\n")
	firstLine = strings.TrimSpace(firstLine)

	// Parent cancellation stops the scan rather than marking the file corrupt.
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return "", decoded, ctx.Err()
	}
	// Timeout during bounded quick check goes with whatever ffmpeg found so far.
	if runErr == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return firstLine, decoded, nil
	}
	if isCorruptExit(runErr, output) {
		if firstLine == "" {
			firstLine = "ffmpeg: " + runErr.Error()
		}
		return firstLine, decoded, nil
	}
	if firstLine != "" {
		return "", decoded, fmt.Errorf("ffmpeg: %w: %s", runErr, firstLine)
	}
	return "", decoded, fmt.Errorf("ffmpeg: %w", runErr)
}

func dropNullMuxerErrors(output string) string {
	var kept []string
	dropped := false
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Last message repeated") {
			if dropped {
				continue
			}
		} else {
			dropped = strings.HasPrefix(line, "[null @ ")
		}
		if !dropped {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func isCorruptExit(err error, output string) bool {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return false
	}
	switch exitErr.ExitCode() & 0xff {
	case ffmpegExitErrorRate, ffmpegExitInvalidData:
		return true
	case 1:
		return strings.HasSuffix(output, "Invalid data found when processing input")
	}
	return false
}

func (c *Checkrr) setActiveFile(item InventoryItem, stage, detail string) {
	if c.Progress != nil {
		c.Progress.BeginFile(item.Path, item.Root, item.Size, stage, detail)
	}
}

func (c *Checkrr) updateStage(path, stage, detail string, percent *float64) {
	if c.Progress != nil {
		c.Progress.UpdateStage(path, stage, detail, percent)
	}
	if c.Bus != nil {
		payload := map[string]any{
			"path":   path,
			"stage":  stage,
			"detail": detail,
		}
		if percent != nil {
			payload["percent"] = *percent
		}
		c.Bus.Publish("file.stage", 0, payload)
	}
}

func (c *Checkrr) incCounter(fn func(cnt *store.RunCounters)) {
	if c.Progress != nil {
		c.Progress.UpdateCounters(fn)
	}
}
