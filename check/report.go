package check

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aetaric/checkrr/connections"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	log "github.com/sirupsen/logrus"
	"gopkg.in/vansante/go-ffprobe.v2"
)

func (c *Checkrr) handleProblem(
	runID, path, root, category, details string,
	size int64,
	meta MediaMeta,
	countStats bool,
) {
	if countStats {
		c.incCounter(func(cnt *store.RunCounters) {
			switch category {
			case store.FindingCategoryCorrupt:
				cnt.Corrupt++
			case store.FindingCategorySuspect:
				cnt.Suspect++
			case store.FindingCategoryPolicy:
				cnt.Policy++
			case store.FindingCategoryPermission:
				cnt.Permission++
			}
		})
	}

	severity := store.FindingSeverityWarning
	if category == store.FindingCategoryCorrupt || category == store.FindingCategoryPermission {
		severity = store.FindingSeverityError
	}

	c.recordFinding(runID, path, root, category, severity, shortReason(details), details, size, meta, countStats)

	// Hard safety lock: NEVER invoke *arr mutations when readOnly is true or arr.enabled is false.
	service := ""
	if !c.IsReadOnly() && c.IsArrEnabled() &&
		(category == store.FindingCategoryCorrupt || category == store.FindingCategoryPolicy || category == store.FindingCategoryUnrecognized) {
		service = c.dispatchToArr(path, countStats)
	}

	c.notifyProblem(path, details, service)
}

func (c *Checkrr) notify(title, desc, notifType, path string) {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	c.notifications.Notify(title, desc, notifType, path)
}

func (c *Checkrr) dispatchToArr(path string, countStats bool) string {
	title := c.localize("NotificationsReacquireTitle", nil, "File Reacquire")
	for _, sonarr := range c.sonarr {
		if sonarr.Process && sonarr.MatchPath(path) {
			sonarr.RemoveFile(path)
			c.notify(title, c.localize("NotificationsReacquireDesc", map[string]any{"Path": path, "Service": "sonarr"}, path+" sent to sonarr"), "reacquire", path)
			if countStats {
				c.incCounter(func(cnt *store.RunCounters) { cnt.SonarrSubmissions++ })
			}
			return "sonarr"
		}
	}
	for _, radarr := range c.radarr {
		if radarr.Process && radarr.MatchPath(path) {
			radarr.RemoveFile(path)
			c.notify(title, c.localize("NotificationsReacquireDesc", map[string]any{"Path": path, "Service": "radarr"}, path+" sent to radarr"), "reacquire", path)
			if countStats {
				c.incCounter(func(cnt *store.RunCounters) { cnt.RadarrSubmissions++ })
			}
			return "radarr"
		}
	}
	for _, lidarr := range c.lidarr {
		if lidarr.Process && lidarr.MatchPath(path) {
			lidarr.RemoveFile(path)
			c.notify(title, c.localize("NotificationsReacquireDesc", map[string]any{"Path": path, "Service": "lidarr"}, path+" sent to lidarr"), "reacquire", path)
			if countStats {
				c.incCounter(func(cnt *store.RunCounters) { cnt.LidarrSubmissions++ })
			}
			return "lidarr"
		}
	}
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"Unknown File": true}).Info(
			c.localize("CheckUnknownFile", map[string]any{"Path": path}, "No arr target for "+path),
		)
	}
	return ""
}

func (c *Checkrr) recordFinding(
	runID, path, root, category, severity, summary, details string,
	size int64,
	meta MediaMeta,
	writeCSV bool,
) {
	if size <= 0 {
		size = fileSize(path)
	}
	now := time.Now().UTC()
	finding := store.Finding{
		ID:          store.FindingID(path),
		Path:        path,
		Root:        root,
		Category:    category,
		Severity:    severity,
		Status:      store.FindingStatusOpen,
		Summary:     summary,
		Details:     details,
		FileExt:     filepath.Ext(path),
		SizeBytes:   size,
		DurationSec: meta.DurationSec,
		VideoCodec:  meta.VideoCodec,
		AudioCodec:  meta.AudioCodec,
		FirstSeenAt: now,
		LastSeenAt:  now,
		LastRunID:   runID,
	}

	if c.Store != nil {
		created, stored, err := c.Store.UpsertFinding(finding)
		if err != nil {
			if c.Logger != nil {
				c.Logger.WithFields(log.Fields{"DB Update": "Failure"}).Warn(
					c.localize("DBFailure", map[string]any{"Error": err.Error()}, err.Error()),
				)
			}
		} else {
			evtType := "finding.updated"
			if created {
				evtType = "finding.created"
			}
			c.emitDurableEvent(evtType, runID, map[string]any{
				"id":       stored.ID,
				"path":     stored.Path,
				"root":     stored.Root,
				"category": stored.Category,
				"severity": stored.Severity,
				"status":   stored.Status,
				"summary":  stored.Summary,
			})
		}
	}

	if writeCSV && c.config != nil && len(c.config.String("csvfile")) > 0 {
		c.csv.Write(path, category, size, meta.DurationSec, details)
	}
}

func (c *Checkrr) notifyProblem(path, reason, service string) {
	title := c.localize("NotificationsProblemTitle", nil, "Problem detected")
	var desc string
	if service != "" {
		desc = c.localize("NotificationsProblemDesc", map[string]any{
			"Path":    path,
			"Reason":  shortReason(reason),
			"Service": service,
		}, fmt.Sprintf("%s has a problem (%s) and was sent to %s", path, shortReason(reason), service))
	} else {
		desc = c.localize("NotificationsProblemDescNotHandled", map[string]any{
			"Path":   path,
			"Reason": shortReason(reason),
		}, fmt.Sprintf("%s has a problem (%s). Read-only mode: no action taken.", path, shortReason(reason)))
	}
	c.notify(title, desc, "problemdetected", path)
}

func (c *Checkrr) reportSuspect(runID, path, root, problem string, start float64, size int64, meta MediaMeta, countStats bool) {
	timecode := formatTimecode(start)
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Warn(
			c.localize("CheckSuspectFile", map[string]any{"Time": timecode, "Path": path, "Error": problem}, problem),
		)
	}
	if countStats {
		c.incCounter(func(cnt *store.RunCounters) { cnt.Suspect++ })
	}
	reason := c.localize("CheckSuspectReason", map[string]any{"Time": timecode, "Error": problem}, fmt.Sprintf("suspected bad file at %s: %s", timecode, problem))
	c.recordFinding(runID, path, root, store.FindingCategorySuspect, store.FindingSeverityWarning, shortReason(reason), reason, size, meta, countStats)

	c.notify(
		c.localize("NotificationsProblemTitle", nil, "Problem detected"),
		c.localize("NotificationsSuspectDesc", map[string]any{"Time": timecode, "Path": path, "Error": shortReason(problem)}, reason),
		"problemdetected",
		path,
	)
}

func (c *Checkrr) ffprobeTimedOut(path string) {
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"FFProbe": "timeout"}).Warn(
			c.localize("CheckFFProbeTimeout", map[string]any{"Path": path, "Seconds": int(ffprobeTimeout.Seconds())}, "ffprobe timed out reading "+path),
		)
	}
}

func (c *Checkrr) reportPermissionProblem(runID, path, root string, err error, size int64, countStats bool) {
	if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"Permissions": false}).Warn(
			c.localize("CheckPermissionDenied", map[string]any{"Path": path, "Error": err.Error()}, "permission denied: "+path),
		)
	}
	if countStats {
		c.incCounter(func(cnt *store.RunCounters) { cnt.Permission++ })
	}
	c.recordFinding(runID, path, root, store.FindingCategoryPermission, store.FindingSeverityError, "permission denied", err.Error(), size, MediaMeta{}, countStats)

	c.notify(
		c.localize("NotificationsProblemTitle", nil, "Problem detected"),
		c.localize("NotificationsProblemDescPermission", map[string]any{"Path": path}, "permission denied reading "+path),
		"problemdetected",
		path,
	)
}

func (c *Checkrr) flushRunToStore(
	runID, trigger, status string,
	roots []string,
	startedAt time.Time,
	invDoneAt *time.Time,
	finishedAt *time.Time,
	inv InventoryResult,
	errText string,
) {
	if c.Store == nil {
		return
	}
	snap := progress.Snapshot{}
	if c.Progress != nil {
		snap = c.Progress.Snapshot()
	}
	rootSummaries := make([]store.RootSummary, 0, len(snap.Roots))
	for _, rs := range snap.Roots {
		rootSummaries = append(rootSummaries, store.RootSummary{
			Path:      rs.Path,
			Total:     rs.Total,
			Processed: rs.Processed,
			Bytes:     rs.Bytes,
			Corrupt:   rs.Corrupt,
			Suspect:   rs.Suspect,
			Policy:    rs.Policy,
		})
	}
	durMs := time.Since(startedAt).Milliseconds()
	if finishedAt != nil {
		durMs = finishedAt.Sub(startedAt).Milliseconds()
	}
	_ = c.Store.UpdateRun(store.RunRecord{
		ID:              runID,
		Trigger:         trigger,
		Status:          status,
		ReadOnly:        c.IsReadOnly(),
		Paths:           roots,
		StartedAt:       startedAt,
		InventoryDoneAt: invDoneAt,
		FinishedAt:      finishedAt,
		DurationMs:      durMs,
		Inventory: store.RunInventory{
			Files: inv.TotalFiles,
			Bytes: inv.TotalBytes,
			Known: inv.KnownFiles,
			New:   inv.NewFiles,
		},
		Counters: snap.Counters,
		Roots:    rootSummaries,
		Error:    errText,
	})
}

func (c *Checkrr) emitDurableEvent(evtType, runID string, payload any) {
	if c.Store != nil {
		ev, err := c.Store.AppendEvent(evtType, runID, payload)
		if err == nil && c.Bus != nil {
			c.Bus.Publish(ev.Type, ev.Seq, ev.Payload)
			return
		}
	}
	if c.Bus != nil {
		c.Bus.Publish(evtType, 0, payload)
	}
}

// ConnectionStatuses reports configured *arr service states with a 60s probe cache.
func (c *Checkrr) ConnectionStatuses(ctx context.Context) []ConnectionStatus {
	if !c.IsArrEnabled() {
		return []ConnectionStatus{}
	}

	c.connCacheMu.Lock()
	if time.Since(c.connCacheAt) < 60*time.Second && c.connCache != nil {
		out := make([]ConnectionStatus, len(c.connCache))
		copy(out, c.connCache)
		c.connCacheMu.Unlock()
		return out
	}
	c.connCacheMu.Unlock()

	results := make([]ConnectionStatus, 0)
	mode := "enabled (read-only blocked writes)"
	if !c.IsReadOnly() {
		mode = "active"
	}
	if c.FullConfig != nil && c.FullConfig.Get("arr") != nil {
		arrConfig := c.FullConfig.Cut("arr")
		seen := map[string]bool{}
		for _, key := range arrConfig.Keys() {
			if !strings.Contains(key, ".") {
				continue
			}
			name := strings.Split(key, ".")[0]
			if seen[name] {
				continue
			}
			seen[name] = true
			sub := arrConfig.Cut(name)
			svcType := sub.String("service")
			if svcType == "" {
				continue
			}
			scheme := "http"
			if sub.Bool("ssl") {
				scheme = "https"
			}
			addr := fmt.Sprintf("%s://%s:%d%s", scheme, sub.String("address"), sub.Int("port"), sub.String("baseurl"))
			cs := ConnectionStatus{
				Name:    name,
				Type:    svcType,
				Address: addr,
				Enabled: sub.Bool("process"),
				Mode:    mode,
			}
			if sub.Bool("process") {
				switch svcType {
				case "sonarr":
					s := connections.Sonarr{Log: c.Logger, Localizer: c.Localizer}
					s.FromConfig(sub)
					ok, msg := s.Connect()
					cs.Reachable = ok
					if !ok {
						cs.LastError = msg
					}
				case "radarr":
					r := connections.Radarr{Log: c.Logger, Localizer: c.Localizer}
					r.FromConfig(sub)
					ok, msg := r.Connect()
					cs.Reachable = ok
					if !ok {
						cs.LastError = msg
					}
				case "lidarr":
					l := connections.Lidarr{Log: c.Logger, Localizer: c.Localizer}
					l.FromConfig(sub)
					ok, msg := l.Connect()
					cs.Reachable = ok
					if !ok {
						cs.LastError = msg
					}
				}
			}
			results = append(results, cs)
		}
	}

	c.connCacheMu.Lock()
	c.connCache = results
	c.connCacheAt = time.Now()
	c.connCacheMu.Unlock()

	return results
}

func ffprobeReason(err error, path string) string {
	msg := err.Error()
	start := strings.Index(msg, "[")
	end := strings.LastIndex(msg, "]")
	if start < 0 || end <= start {
		return "ffprobe: " + strings.TrimSpace(msg)
	}
	var lines []string
	for _, line := range strings.Split(msg[start+1:end], "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), path+": "))
		if line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "ffprobe: " + strings.TrimSpace(msg)
	}
	summary := lines[len(lines)-1]
	details := lines[:len(lines)-1]
	if len(details) == 0 {
		return "ffprobe: " + summary
	}
	return "ffprobe: " + summary + "\n" + strings.Join(details, "\n")
}

func shortReason(reason string) string {
	const maxLen = 200
	lines := strings.Split(strings.TrimSpace(reason), "\n")
	short := strings.TrimSpace(lines[0])
	truncated := len(lines) > 1
	if r := []rune(short); len(r) > maxLen {
		short = string(r[:maxLen])
		truncated = true
	}
	if truncated {
		short += " …"
	}
	return short
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

func probeRuntime(ctx context.Context, path string) int64 {
	probeCtx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
	defer cancel()
	data, err := ffprobe.ProbeURL(probeCtx, path)
	if err != nil || data == nil || data.Format == nil || data.Format.DurationSeconds <= 0 {
		return 0
	}
	return int64(math.Max(1, math.Round(data.Format.DurationSeconds)))
}
