package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aetaric/checkrr/check"
	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/gin-gonic/gin"
)

func (w *Webserver) registerV1Routes(g *gin.RouterGroup) {
	g.GET("/status", w.handleStatus)
	g.GET("/summary", w.handleSummary)
	g.GET("/events", w.handleEvents)
	g.GET("/stream", w.handleStream)

	g.POST("/scans", w.handleStartScan)
	g.DELETE("/scans/current", w.handleCancelScan)

	g.GET("/runs", w.handleListRuns)
	g.GET("/runs/:id", w.handleGetRun)

	g.GET("/findings", w.handleListFindings)
	g.POST("/findings/prune-missing", w.handlePruneMissingFindings)
	g.GET("/findings/:id", w.handleGetFinding)
	g.PATCH("/findings/:id", w.handleUpdateFinding)
	g.DELETE("/findings/:id", w.handleDeleteFinding)
	g.POST("/findings/:id/recheck", w.handleRecheckFinding)

	g.GET("/library/stats", w.handleLibraryStats)
	g.GET("/system", w.handleSystem)
}

type statusResponse struct {
	progress.Snapshot
	NextRunAt *time.Time       `json:"nextRunAt,omitempty"`
	LastRun   *store.RunRecord `json:"lastRun,omitempty"`
}

type summaryFinding struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Summary  string `json:"summary"`
}

type summaryLastRun struct {
	ID          string    `json:"id"`
	Status      string    `json:"status"`
	FinishedAt  time.Time `json:"finishedAt"`
	DurationMs  int64     `json:"durationMs"`
	Files       uint64    `json:"filesChecked"`
	NewFindings uint64    `json:"newFindings"`
}

type summaryResponse struct {
	State            string              `json:"state"`
	ReadOnly         bool                `json:"readonly"`
	Headline         string              `json:"headline"`
	Progress         map[string]any      `json:"progress"`
	Current          []progress.ActiveJob `json:"current"`
	ThisRun          map[string]uint64   `json:"thisRun"`
	OpenFindings     store.FindingCounts `json:"openFindings"`
	RecentFindings   []summaryFinding    `json:"recentFindings"`
	LastCompletedRun *summaryLastRun     `json:"lastCompletedRun,omitempty"`
	NextRunAt        *time.Time          `json:"nextRunAt,omitempty"`
	Attention        []string            `json:"attention"`
}

func (w *Webserver) handleHealth(c *gin.Context) {
	readOnly := true
	if w.checkrr != nil {
		readOnly = w.checkrr.IsReadOnly()
	}
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"version":   w.version,
		"uptimeSec": int64(time.Since(w.startedAt).Seconds()),
		"readonly":  readOnly,
	})
}

func (w *Webserver) buildStatus() (statusResponse, error) {
	snap := progress.Snapshot{
		State:   progress.StateIdle,
		Roots:   []progress.RootProgress{},
		Current: []progress.ActiveJob{},
		Recent:  []progress.RecentOutcome{},
	}
	if w.progress != nil {
		snap = w.progress.Snapshot()
	}
	resp := statusResponse{
		Snapshot:  snap,
		NextRunAt: w.nextRunAt(),
	}
	if w.store != nil {
		last, err := w.store.GetLastCompletedRun()
		if err != nil {
			return resp, err
		}
		resp.LastRun = last
	}
	return resp, nil
}

func (w *Webserver) handleStatus(c *gin.Context) {
	resp, err := w.buildStatus()
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	etag := fmt.Sprintf(`"%s-v%d"`, resp.RunID, resp.Version)
	if resp.NextRunAt != nil {
		etag = fmt.Sprintf(`"%s-v%d-%d"`, resp.RunID, resp.Version, resp.NextRunAt.Unix())
	}
	c.Header("ETag", etag)
	if match := c.GetHeader("If-None-Match"); match != "" && match == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (w *Webserver) buildSummary(ctx context.Context, includeFindings int) (summaryResponse, error) {
	snap := progress.Snapshot{
		State:    progress.StateIdle,
		ReadOnly: true,
		Roots:    []progress.RootProgress{},
		Current:  []progress.ActiveJob{},
		Recent:   []progress.RecentOutcome{},
	}
	if w.progress != nil {
		snap = w.progress.Snapshot()
	}
	if w.checkrr != nil {
		snap.ReadOnly = w.checkrr.IsReadOnly()
	}

	var openCounts store.FindingCounts
	recentFindings := []summaryFinding{}
	var lastRun *summaryLastRun
	attention := []string{}

	if w.store != nil {
		var err error
		openCounts, err = w.store.CountOpenFindings()
		if err != nil {
			return summaryResponse{}, err
		}
		if includeFindings > 0 {
			page, err := w.store.ListFindings(store.FindingFilter{
				Status: store.FindingStatusOpen,
				Sort:   "-lastSeenAt",
				Limit:  includeFindings,
			})
			if err != nil {
				return summaryResponse{}, err
			}
			for _, f := range page.Items {
				recentFindings = append(recentFindings, summaryFinding{
					ID:       f.ID,
					Category: f.Category,
					Severity: f.Severity,
					Path:     f.Path,
					Summary:  f.Summary,
				})
			}
		}
		if lr, err := w.store.GetLastCompletedRun(); err == nil && lr != nil {
			fin := lr.StartedAt
			if lr.FinishedAt != nil {
				fin = *lr.FinishedAt
			}
			lastRun = &summaryLastRun{
				ID:          lr.ID,
				Status:      lr.Status,
				FinishedAt:  fin,
				DurationMs:  lr.DurationMs,
				Files:       lr.Counters.FilesChecked,
				NewFindings: lr.Counters.Corrupt + lr.Counters.Suspect + lr.Counters.Policy + lr.Counters.Permission + lr.Counters.UnknownFileCount,
			}
			if lr.Status == store.RunStatusFailed {
				attention = append(attention, fmt.Sprintf("Last scan failed: %s", lr.Error))
			} else if lr.Status == store.RunStatusCancelled {
				attention = append(attention, "Last scan was cancelled before completion")
			}
		}
	}

	if w.checkrr != nil && w.checkrr.IsArrEnabled() {
		for _, cs := range w.checkrr.ConnectionStatuses(ctx) {
			if cs.Enabled && !cs.Reachable {
				attention = append(attention, fmt.Sprintf("%s '%s' unreachable: %s", cs.Type, cs.Name, cs.LastError))
			}
		}
	}

	headline := buildHeadline(snap, openCounts, lastRun)

	prog := map[string]any{
		"percent":      snap.Scan.Percent,
		"bytesPercent": snap.Scan.BytesPercent,
		"processed":    snap.Scan.Processed,
		"total":        snap.Scan.Total,
		"filesPerSec":  snap.Scan.FilesPerSec,
		"currentRoot":  snap.Scan.CurrentRoot,
		"filesFound":   snap.Inventory.FilesFound,
		"dirsWalked":   snap.Inventory.DirsWalked,
	}
	if snap.Scan.ETASec != nil {
		prog["etaSec"] = *snap.Scan.ETASec
	}

	thisRun := map[string]uint64{
		"corrupt":    snap.Counters.Corrupt,
		"suspect":    snap.Counters.Suspect,
		"policy":     snap.Counters.Policy,
		"permission": snap.Counters.Permission,
		"vanished":   snap.Counters.Vanished,
	}

	return summaryResponse{
		State:            snap.State,
		ReadOnly:         snap.ReadOnly,
		Headline:         headline,
		Progress:         prog,
		Current:          snap.Current,
		ThisRun:          thisRun,
		OpenFindings:     openCounts,
		RecentFindings:   recentFindings,
		LastCompletedRun: lastRun,
		NextRunAt:        w.nextRunAt(),
		Attention:        attention,
	}, nil
}

func buildHeadline(snap progress.Snapshot, open store.FindingCounts, last *summaryLastRun) string {
	switch snap.State {
	case progress.StateStarting:
		return "Starting scan…"
	case progress.StateInventorying:
		return fmt.Sprintf("Inventorying %s: %d files found across %d folders.", snap.Inventory.CurrentRoot, snap.Inventory.FilesFound, snap.Inventory.DirsWalked)
	case progress.StateScanning:
		eta := "calculating ETA"
		if snap.Scan.ETASec != nil {
			eta = fmt.Sprintf("ETA %s", (time.Duration(*snap.Scan.ETASec) * time.Second).String())
		}
		root := snap.Scan.CurrentRoot
		if root == "" {
			root = "library"
		}
		return fmt.Sprintf(
			"Scanning %s: %.1f%% (%d of %d files), %s. %d corrupt, %d suspect so far.",
			root, snap.Scan.Percent, snap.Scan.Processed, snap.Scan.Total, eta,
			snap.Counters.Corrupt, snap.Counters.Suspect,
		)
	case progress.StateCancelling:
		return fmt.Sprintf("Cancelling scan at %.1f%% (%d of %d files).", snap.Scan.Percent, snap.Scan.Processed, snap.Scan.Total)
	case progress.StateFinishing:
		return "Finishing scan and saving results…"
	default:
		if open.Total > 0 {
			return fmt.Sprintf("Idle. %d open findings (%d corrupt, %d suspect, %d policy).", open.Total, open.Corrupt, open.Suspect, open.Policy)
		}
		if last != nil {
			return fmt.Sprintf("Idle. No open findings. Last scan checked %d files (%s).", last.Files, last.Status)
		}
		return "Idle. No scans completed yet."
	}
}

func (w *Webserver) handleSummary(c *gin.Context) {
	include := 5
	if raw := c.Query("includeFindings"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 50 {
			include = n
		}
	}
	resp, err := w.buildSummary(c.Request.Context(), include)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (w *Webserver) handleEvents(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	var since int64
	if raw := c.Query("since"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			writeErr(c, http.StatusBadRequest, "invalid_cursor", "since must be a non-negative integer")
			return
		}
		since = n
	}
	limit := 200
	if raw := c.Query("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	var types []string
	if raw := strings.TrimSpace(c.Query("types")); raw != "" {
		for _, t := range strings.Split(raw, ",") {
			if t = strings.TrimSpace(t); t != "" {
				types = append(types, t)
			}
		}
	}

	items, nextCursor, hasMore, oldestSeq, latestSeq, err := w.store.ListEventsSince(since, limit, types)
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	// Detect expired or out-of-range cursor (e.g. after pruning or fresh DB).
	if since > 0 && ((oldestSeq > 0 && since < oldestSeq-1) || since > latestSeq || (oldestSeq == 0 && latestSeq == 0)) {
		c.JSON(http.StatusGone, gin.H{
			"error": gin.H{
				"code":    "cursor_expired",
				"message": "requested event cursor is outside retained event range; resync via /api/v1/summary",
			},
			"oldestCursor":  oldestSeq,
			"currentCursor": latestSeq,
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"events":        items,
		"nextCursor":    nextCursor,
		"hasMore":       hasMore,
		"oldestCursor":  oldestSeq,
		"currentCursor": latestSeq,
	})
}

func (w *Webserver) handleStream(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		writeErr(c, http.StatusInternalServerError, "stream_unsupported", "streaming unsupported")
		return
	}

	sendEvent := func(evtType string, data any) {
		b, err := json.Marshal(data)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", evtType, b)
		flusher.Flush()
	}

	// Initial state push.
	if status, err := w.buildStatus(); err == nil {
		sendEvent("snapshot", status)
	}
	if w.bus != nil {
		sendEvent("logs", w.bus.RecentLogs())
	}

	var ch <-chan events.LiveEvent
	var unsub func()
	if w.bus != nil {
		_, ch, unsub = w.bus.Subscribe(128)
		defer unsub()
	}

	snapTicker := time.NewTicker(1 * time.Second)
	defer snapTicker.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	lastSentVersion := uint64(0)
	if w.progress != nil {
		lastSentVersion = w.progress.Snapshot().Version
	}
	lastIdlePush := time.Now()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			// Coalesce raw inventory/stage bursts behind the 1s snapshot ticker while keeping notable events instant.
			switch evt.Type {
			case "inventory.progress", "file.stage":
				continue
			default:
				sendEvent(evt.Type, evt)
			}
		case <-snapTicker.C:
			if w.progress == nil {
				continue
			}
			snap := w.progress.Snapshot()
			isActive := snap.State != progress.StateIdle
			if snap.Version != lastSentVersion || (isActive) || time.Since(lastIdlePush) >= 10*time.Second {
				if status, err := w.buildStatus(); err == nil {
					sendEvent("snapshot", status)
					lastSentVersion = snap.Version
					lastIdlePush = time.Now()
				}
			}
		case <-keepalive.C:
			_, _ = io.WriteString(c.Writer, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func (w *Webserver) handleStartScan(c *gin.Context) {
	if w.checkrr == nil {
		writeErr(c, http.StatusInternalServerError, "engine_unavailable", "scan engine unavailable")
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(c, http.StatusBadRequest, "invalid_body", err.Error())
			return
		}
	}

	runID, err := w.checkrr.StartAsync(context.Background(), check.ScanOptions{
		Trigger: "api",
		Paths:   req.Paths,
	})
	if err != nil {
		switch {
		case errors.Is(err, check.ErrScanRunning):
			writeErr(c, http.StatusConflict, "scan_running", err.Error())
		case errors.Is(err, check.ErrInvalidPath):
			writeErr(c, http.StatusBadRequest, "invalid_path", err.Error())
		default:
			writeErr(c, http.StatusInternalServerError, "scan_error", err.Error())
		}
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"runId":  runID,
		"status": progress.StateStarting,
		"paths":  req.Paths,
	})
}

func (w *Webserver) handleCancelScan(c *gin.Context) {
	if w.checkrr == nil {
		writeErr(c, http.StatusInternalServerError, "engine_unavailable", "scan engine unavailable")
		return
	}
	if err := w.checkrr.Cancel(); err != nil {
		if errors.Is(err, check.ErrNotRunning) {
			writeErr(c, http.StatusConflict, "not_running", err.Error())
			return
		}
		writeErr(c, http.StatusInternalServerError, "cancel_error", err.Error())
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": progress.StateCancelling})
}

func (w *Webserver) handleListRuns(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	runs, err := w.store.ListRuns(limit, c.Query("before"))
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": runs})
}

func (w *Webserver) handleGetRun(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	run, err := w.store.GetRun(c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(c, http.StatusNotFound, "not_found", "run not found")
		return
	}
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, run)
}

func (w *Webserver) handleListFindings(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	offset, _ := strconv.Atoi(c.Query("offset"))
	page, err := w.store.ListFindings(store.FindingFilter{
		Status:   c.Query("status"),
		Category: c.Query("category"),
		Root:     c.Query("root"),
		Query:    c.Query("q"),
		Sort:     c.Query("sort"),
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, page)
}

func (w *Webserver) handleGetFinding(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	f, err := w.store.GetFinding(c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(c, http.StatusNotFound, "not_found", "finding not found")
		return
	}
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, f)
}

func (w *Webserver) handleUpdateFinding(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErr(c, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	updated, err := w.store.UpdateFindingStatus(c.Param("id"), req.Status)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(c, http.StatusNotFound, "not_found", "finding not found")
		return
	}
	if err != nil {
		writeErr(c, http.StatusBadRequest, "invalid_status", err.Error())
		return
	}
	if ev, err := w.store.AppendEvent("finding.updated", updated.LastRunID, map[string]any{
		"id":     updated.ID,
		"path":   updated.Path,
		"status": updated.Status,
	}); err == nil && w.bus != nil {
		w.bus.Publish(ev.Type, ev.Seq, ev.Payload)
	}
	c.JSON(http.StatusOK, updated)
}

func (w *Webserver) handleDeleteFinding(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	id := c.Param("id")
	if err := w.store.DeleteFinding(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(c, http.StatusNotFound, "not_found", "finding not found")
			return
		}
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true, "id": id})
}

func (w *Webserver) handlePruneMissingFindings(c *gin.Context) {
	if w.store == nil || w.checkrr == nil {
		writeErr(c, http.StatusInternalServerError, "engine_unavailable", "engine unavailable")
		return
	}
	items, err := w.checkrr.PruneMissingFindings(c.Request.Context())
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "prune_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"resolvedCount": len(items),
		"items":         items,
	})
}

func (w *Webserver) handleRecheckFinding(c *gin.Context) {
	if w.store == nil || w.checkrr == nil {
		writeErr(c, http.StatusInternalServerError, "engine_unavailable", "engine unavailable")
		return
	}
	f, err := w.store.GetFinding(c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(c, http.StatusNotFound, "not_found", "finding not found")
		return
	}
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	res, err := w.checkrr.RecheckFile(c.Request.Context(), f.Path)
	if err != nil {
		if errors.Is(err, check.ErrScanRunning) {
			writeErr(c, http.StatusConflict, "scan_running", err.Error())
			return
		}
		writeErr(c, http.StatusInternalServerError, "recheck_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, res)
}

func (w *Webserver) handleLibraryStats(c *gin.Context) {
	if w.store == nil {
		writeErr(c, http.StatusInternalServerError, "store_unavailable", "database store not initialized")
		return
	}
	stats, err := w.store.GetLibraryStats()
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	c.JSON(http.StatusOK, stats)
}

func (w *Webserver) buildSystemInfo(ctx context.Context) gin.H {
	readOnly := true
	arrEnabled := false
	cfg := check.ConfigSummary{}
	conns := []check.ConnectionStatus{}
	if w.checkrr != nil {
		readOnly = w.checkrr.IsReadOnly()
		arrEnabled = w.checkrr.IsArrEnabled()
		cfg = w.checkrr.ConfigSummary()
		conns = w.checkrr.ConnectionStatuses(ctx)
	}
	cronSpec := ""
	if w.fullConfig != nil {
		cronSpec = w.fullConfig.String("checkrr.cron")
	}
	return gin.H{
		"version":     w.version,
		"uptimeSec":   int64(time.Since(w.startedAt).Seconds()),
		"readonly":    readOnly,
		"arrEnabled":  arrEnabled,
		"cron":        cronSpec,
		"nextRunAt":   w.nextRunAt(),
		"config":      cfg,
		"connections": conns,
		"auth": gin.H{
			"enabled":          w.auth.Enabled(),
			"readOnlyKeySet":   w.auth.ReadOnlyAPIKey != "",
			"bypassCidrs":      w.auth.RawBypassCIDRs,
		},
		"mcp": gin.H{
			"enabled":    w.mcpEnabled,
			"allowWrite": w.mcpAllowWrite,
		},
	}
}

func (w *Webserver) handleSystem(c *gin.Context) {
	c.JSON(http.StatusOK, w.buildSystemInfo(c.Request.Context()))
}

func (w *Webserver) handleMetrics(c *gin.Context) {
	var b strings.Builder
	running := 0
	pct := 0.0
	var checked uint64
	if w.progress != nil {
		snap := w.progress.Snapshot()
		if snap.State != progress.StateIdle {
			running = 1
		}
		pct = snap.Scan.Percent
		checked = snap.Counters.FilesChecked
	}
	fmt.Fprintf(&b, "# HELP checkrr_scan_running Whether a scan is currently running (1=yes, 0=no).\n")
	fmt.Fprintf(&b, "# TYPE checkrr_scan_running gauge\n")
	fmt.Fprintf(&b, "checkrr_scan_running %d\n", running)

	fmt.Fprintf(&b, "# HELP checkrr_scan_progress_percent Current scan completion percentage.\n")
	fmt.Fprintf(&b, "# TYPE checkrr_scan_progress_percent gauge\n")
	fmt.Fprintf(&b, "checkrr_scan_progress_percent %.2f\n", pct)

	fmt.Fprintf(&b, "# HELP checkrr_files_checked_total Files checked in the current or most recent run.\n")
	fmt.Fprintf(&b, "# TYPE checkrr_files_checked_total gauge\n")
	fmt.Fprintf(&b, "checkrr_files_checked_total %d\n", checked)

	if w.store != nil {
		if counts, err := w.store.CountOpenFindings(); err == nil {
			fmt.Fprintf(&b, "# HELP checkrr_findings_open Open findings by category.\n")
			fmt.Fprintf(&b, "# TYPE checkrr_findings_open gauge\n")
			fmt.Fprintf(&b, "checkrr_findings_open{category=\"corrupt\"} %d\n", counts.Corrupt)
			fmt.Fprintf(&b, "checkrr_findings_open{category=\"suspect\"} %d\n", counts.Suspect)
			fmt.Fprintf(&b, "checkrr_findings_open{category=\"policy\"} %d\n", counts.Policy)
			fmt.Fprintf(&b, "checkrr_findings_open{category=\"unrecognized\"} %d\n", counts.Unrecognized)
			fmt.Fprintf(&b, "checkrr_findings_open{category=\"permission\"} %d\n", counts.Permission)
		}
		if lr, err := w.store.GetLastCompletedRun(); err == nil && lr != nil {
			fmt.Fprintf(&b, "# HELP checkrr_last_run_duration_seconds Duration of the last completed scan.\n")
			fmt.Fprintf(&b, "# TYPE checkrr_last_run_duration_seconds gauge\n")
			fmt.Fprintf(&b, "checkrr_last_run_duration_seconds %.3f\n", float64(lr.DurationMs)/1000.0)
			if lr.FinishedAt != nil {
				fmt.Fprintf(&b, "# HELP checkrr_last_run_timestamp_seconds Unix timestamp when the last scan finished.\n")
				fmt.Fprintf(&b, "# TYPE checkrr_last_run_timestamp_seconds gauge\n")
				fmt.Fprintf(&b, "checkrr_last_run_timestamp_seconds %d\n", lr.FinishedAt.Unix())
			}
		}
	}

	c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(b.String()))
}
