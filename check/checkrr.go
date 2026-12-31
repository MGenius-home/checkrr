package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aetaric/checkrr/connections"
	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/features"
	"github.com/aetaric/checkrr/logging"
	"github.com/aetaric/checkrr/notifications"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/h2non/filetype"
	"github.com/h2non/filetype/matchers"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	log "github.com/sirupsen/logrus"
)

var (
	// acceptedFFmpegHwaccel is used to sanitize configuration.
	// Values from: https://trac.ffmpeg.org/wiki/HWAccelIntro#PlatformAPIAvailability
	acceptedFFmpegHwaccel = []string{
		"none", "amf", "opencl", "vaapi", "vdpau", "vulkan", "cuda", "qsv",
	}

	ErrScanRunning = errors.New("a scan is already running")
	ErrNotRunning  = errors.New("no scan is currently running")
	ErrInvalidPath = errors.New("path is outside configured checkpath roots")
)

type ScanOptions struct {
	Trigger string
	Paths   []string
}

type RecheckResult struct {
	Path     string         `json:"path"`
	Outcome  string         `json:"outcome"`
	Resolved bool           `json:"resolved"`
	Finding  *store.Finding `json:"finding,omitempty"`
	Duration int64          `json:"durationMs"`
	ReadOnly bool           `json:"readonly"`
}

type ConnectionStatus struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Address   string `json:"address,omitempty"`
	Enabled   bool   `json:"enabled"`
	Reachable bool   `json:"reachable"`
	Mode      string `json:"mode"`
	LastError string `json:"lastError,omitempty"`
}

type ConfigSummary struct {
	ReadOnly           bool     `json:"readonly"`
	ArrEnabled         bool     `json:"arrEnabled"`
	Workers            int      `json:"workers"`
	CheckPaths         []string `json:"checkPaths"`
	IgnoreExts         []string `json:"ignoreExts"`
	IgnorePaths        []string `json:"ignorePaths"`
	IgnoreHidden       bool     `json:"ignoreHidden"`
	RequireAudio       bool     `json:"requireAudio"`
	FFProbe            bool     `json:"ffprobe"`
	FFMpegQuick        bool     `json:"ffmpegQuick"`
	FFMpegQuickSeconds int64    `json:"ffmpegQuickSeconds"`
	FFMpegQuickWindows int64    `json:"ffmpegQuickWindows"`
	FFMpegQuickConfirm bool     `json:"ffmpegQuickConfirm"`
	FFMpegFull         bool     `json:"ffmpegFull"`
	FFMpegHwaccel      string   `json:"ffmpegHwaccel"`
	RemoveVideo        []string `json:"removeVideo"`
	RemoveAudio        []string `json:"removeAudio"`
	RemoveLang         []string `json:"removeLang"`
	RemoveSubtitle     []string `json:"removeSubtitle"`
	ProgressLogPct     int      `json:"progressLogPct"`
	Notifiers          []string `json:"notifiers"`
}

type MediaMeta struct {
	MediaType     string
	Container     string
	VideoCodec    string
	AudioCodec    string
	Width         int
	Height        int
	DurationSec   int64
	StatedRuntime float64
}

type BadFile struct {
	FileExt   string `json:"fileExt"`
	Reacquire bool   `json:"reacquire"`
	Service   string `json:"service"`
	Date      int64  `json:"date"`
	Reason    string `json:"reason"`
	Size      int64  `json:"size,omitempty"`
	Runtime   int64  `json:"runtime,omitempty"`
}

type Checkrr struct {
	Stats                     features.Stats
	Store                     *store.Store
	Progress                  *progress.Tracker
	Bus                       *events.Bus
	Running                   bool
	csv                       features.CSV
	notifications             notifications.Notifications
	sonarr                    []connections.Sonarr
	radarr                    []connections.Radarr
	lidarr                    []connections.Lidarr
	ignoreExts                []string
	ignorePaths               []string
	removeVideo               []string
	removeAudio               []string
	removeLang                []string
	removeSubtitle            []string
	checkPaths                []string
	ignoreHidden              bool
	requireAudio              bool
	ffProbe                   bool
	ffMpegFull                bool
	ffMpegQuick               bool
	ffMpegQuickSeconds        int64
	ffMpegQuickWindows        int64
	ffMpegQuickConfirm        bool
	ffMpegHwaccel             string
	ffMpegHwaccelDevice       string
	ffMpegHwaccelOutputFormat string
	readOnly                  bool
	arrEnabled                bool
	workers                   int
	progressLogPct            int
	FullConfig                *koanf.Koanf
	config                    *koanf.Koanf
	Chan                      *chan []string
	Logger                    *logging.Log
	Localizer                 *i18n.Localizer

	runMu       sync.Mutex
	notifyMu    sync.Mutex
	activeRunID string
	cancelFn    context.CancelFunc
	runDone     chan struct{}
	cfgMu       sync.RWMutex

	connCacheMu sync.Mutex
	connCache   []ConnectionStatus
	connCacheAt time.Time
}

func (c *Checkrr) FromConfig(conf *koanf.Koanf) {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()

	c.config = conf
	if conf == nil {
		c.readOnly = true
		c.arrEnabled = false
		return
	}

	// Strictly read-only unless explicitly opted out.
	c.readOnly = !conf.Exists("readonly") || conf.Bool("readonly")
	c.arrEnabled = c.FullConfig != nil && c.FullConfig.Bool("arr.enabled")
	c.checkPaths = conf.Strings("checkpath")
	c.ignoreExts = conf.Strings("ignoreexts")
	c.ignorePaths = conf.Strings("ignorepaths")
	c.removeVideo = conf.Strings("removevideo")
	c.removeAudio = conf.Strings("removeaudio")
	c.removeLang = conf.Strings("removelang")
	c.removeSubtitle = conf.Strings("removesubtitle")
	c.ignoreHidden = conf.Bool("ignorehidden")
	c.requireAudio = conf.Bool("requireaudio")
	c.ffMpegFull = conf.Bool("ffmpeg-full")
	c.ffMpegQuick = conf.Bool("ffmpeg-quick")
	c.ffMpegQuickSeconds = conf.Int64("ffmpeg-quick-seconds")
	c.ffMpegQuickWindows = conf.Int64("ffmpeg-quick-windows")
	c.ffMpegQuickConfirm = conf.Bool("ffmpeg-quick-confirm")
	c.ffMpegHwaccel = conf.String("ffmpeg-hwaccel")
	c.ffMpegHwaccelDevice = conf.String("ffmpeg-hwaccel-device")
	c.ffMpegHwaccelOutputFormat = conf.String("ffmpeg-hwaccel-output-format")
	c.ffProbe = conf.Bool("ffprobe")
	if !conf.Exists("progresslog") {
		c.progressLogPct = 5
	} else {
		c.progressLogPct = conf.Int("progresslog")
	}
	w := conf.Int("workers")
	if w < 1 {
		w = 1
	} else if w > 32 {
		w = 32
	}
	c.workers = w

	if c.Progress != nil {
		c.Progress.SetReadOnly(c.readOnly)
		c.Progress.ConfigureScan(c.workers, c.ffMpegFull)
	}

	c.connCacheMu.Lock()
	c.connCacheAt = time.Time{}
	c.connCacheMu.Unlock()
}

func (c *Checkrr) IsReadOnly() bool {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.readOnly
}

func (c *Checkrr) IsArrEnabled() bool {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.arrEnabled
}

func (c *Checkrr) Workers() int {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	if c.workers < 1 {
		return 1
	}
	return c.workers
}

func (c *Checkrr) IsRunning() bool {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	return c.Running
}

func (c *Checkrr) ActiveRunID() string {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	return c.activeRunID
}

func (c *Checkrr) ConfiguredPaths() []string {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	out := make([]string, len(c.checkPaths))
	copy(out, c.checkPaths)
	return out
}

func (c *Checkrr) ConfigSummary() ConfigSummary {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	hw := c.ffMpegHwaccel
	if hw == "" {
		hw = "none"
	}
	return ConfigSummary{
		ReadOnly:           c.readOnly,
		ArrEnabled:         c.arrEnabled,
		Workers:            max(1, c.workers),
		CheckPaths:         copyStrings(c.checkPaths),
		IgnoreExts:         copyStrings(c.ignoreExts),
		IgnorePaths:        copyStrings(c.ignorePaths),
		IgnoreHidden:       c.ignoreHidden,
		RequireAudio:       c.requireAudio,
		FFProbe:            c.ffProbe,
		FFMpegQuick:        c.ffMpegQuick,
		FFMpegQuickSeconds: c.ffMpegQuickSeconds,
		FFMpegQuickWindows: c.ffMpegQuickWindows,
		FFMpegQuickConfirm: c.ffMpegQuickConfirm,
		FFMpegFull:         c.ffMpegFull,
		FFMpegHwaccel:      hw,
		RemoveVideo:        copyStrings(c.removeVideo),
		RemoveAudio:        copyStrings(c.removeAudio),
		RemoveLang:         copyStrings(c.removeLang),
		RemoveSubtitle:     copyStrings(c.removeSubtitle),
		ProgressLogPct:     c.progressLogPct,
		Notifiers:          c.NotifierNames(),
	}
}

func (c *Checkrr) NotifierNames() []string {
	if c.FullConfig == nil {
		return []string{}
	}
	nc := c.FullConfig.Cut("notifications")
	if nc == nil {
		return []string{}
	}
	seen := map[string]bool{}
	names := []string{}
	for _, k := range nc.Keys() {
		name := strings.Split(k, ".")[0]
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// ValidateScopedPaths verifies every requested path resolves inside one of the
// configured checkpath roots and exists on disk.
func (c *Checkrr) ValidateScopedPaths(paths []string) ([]string, error) {
	roots := c.ConfiguredPaths()
	if len(roots) == 0 {
		return nil, fmt.Errorf("%w: no checkpath configured", ErrInvalidPath)
	}

	resolvedRoots := make([]string, 0, len(roots))
	for _, r := range roots {
		abs, err := resolvePath(r)
		if err != nil {
			continue
		}
		resolvedRoots = append(resolvedRoots, abs)
	}

	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			return nil, fmt.Errorf("%w: empty path", ErrInvalidPath)
		}
		if _, err := os.Stat(raw); err != nil {
			return nil, fmt.Errorf("%w: %s (%v)", ErrInvalidPath, raw, err)
		}
		abs, err := resolvePath(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidPath, raw)
		}
		allowed := false
		for _, root := range resolvedRoots {
			if isWithinRoot(abs, root) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("%w: %s", ErrInvalidPath, raw)
		}
		out = append(out, abs)
	}
	return out, nil
}

func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	if realPath, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(realPath), nil
	}
	return abs, nil
}

func isWithinRoot(target, root string) bool {
	target = filepath.Clean(target)
	root = filepath.Clean(root)
	if target == root {
		return true
	}
	if root == string(filepath.Separator) {
		return strings.HasPrefix(target, root)
	}
	return strings.HasPrefix(target, root+string(filepath.Separator))
}

func matchRoot(path string, roots []string) string {
	best := ""
	cleanPath := filepath.Clean(path)
	for _, r := range roots {
		cleanRoot := filepath.Clean(r)
		if isWithinRoot(cleanPath, cleanRoot) && len(cleanRoot) > len(best) {
			best = r
		}
	}
	if best == "" && len(roots) > 0 {
		return roots[0]
	}
	return best
}

// Run satisfies cron.Job.
func (c *Checkrr) Run() {
	_, err := c.Start(context.Background(), ScanOptions{Trigger: "cron"})
	if err != nil && !errors.Is(err, ErrScanRunning) && c.Logger != nil {
		c.Logger.Error(err.Error())
	}
}

// Start runs a scan synchronously, returning its RunID once completed or cancelled.
func (c *Checkrr) Start(ctx context.Context, opts ScanOptions) (string, error) {
	runID, runCtx, doneCh, roots, scoped, err := c.prepareRun(ctx, opts)
	if err != nil {
		return "", err
	}
	c.executeRun(runCtx, runID, opts.Trigger, roots, scoped, doneCh)
	return runID, nil
}

// StartAsync acquires the run lock, creates the run record, and runs the scan in a goroutine.
func (c *Checkrr) StartAsync(ctx context.Context, opts ScanOptions) (string, error) {
	runID, runCtx, doneCh, roots, scoped, err := c.prepareRun(ctx, opts)
	if err != nil {
		return "", err
	}
	go c.executeRun(runCtx, runID, opts.Trigger, roots, scoped, doneCh)
	return runID, nil
}

func (c *Checkrr) Cancel() error {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if !c.Running || c.cancelFn == nil {
		return ErrNotRunning
	}
	if c.Progress != nil {
		c.Progress.MarkCancelling()
	}
	c.cancelFn()
	return nil
}

// Wait blocks until any active scan finishes or ctx is cancelled.
func (c *Checkrr) Wait(ctx context.Context) error {
	c.runMu.Lock()
	ch := c.runDone
	c.runMu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Checkrr) prepareRun(parent context.Context, opts ScanOptions) (string, context.Context, chan struct{}, []string, bool, error) {
	if opts.Trigger == "" {
		opts.Trigger = "manual"
	}
	scoped := len(opts.Paths) > 0
	roots := c.ConfiguredPaths()
	if scoped {
		validated, err := c.ValidateScopedPaths(opts.Paths)
		if err != nil {
			return "", nil, nil, nil, false, err
		}
		roots = validated
	}

	c.runMu.Lock()
	defer c.runMu.Unlock()
	if c.Running {
		msg := c.localize("CheckMultiRunError", nil, "Tried to run more than one check at a time.")
		if c.Logger != nil {
			c.Logger.Error(msg)
		}
		return "", nil, nil, nil, false, ErrScanRunning
	}

	if c.Logger != nil {
		c.Logger.Debug(c.localize("CheckDebugMultiRun", nil, "Setting Lock to prevent multi-runs"))
	}

	now := time.Now().UTC()
	runID := store.NewULID(now)
	runCtx, cancel := context.WithCancel(parent)
	doneCh := make(chan struct{})

	c.Running = true
	c.activeRunID = runID
	c.cancelFn = cancel
	c.runDone = doneCh

	if c.Progress != nil {
		c.Progress.BeginRun(runID, opts.Trigger, c.IsReadOnly(), roots)
	}
	if c.Store != nil {
		_ = c.Store.CreateRun(store.RunRecord{
			ID:        runID,
			Trigger:   opts.Trigger,
			Status:    store.RunStatusRunning,
			ReadOnly:  c.IsReadOnly(),
			Paths:     roots,
			StartedAt: now,
		})
		if ev, err := c.Store.AppendEvent("run.started", runID, map[string]any{
			"runId":    runID,
			"trigger":  opts.Trigger,
			"readonly": c.IsReadOnly(),
			"paths":    roots,
		}); err == nil && c.Bus != nil {
			c.Bus.Publish(ev.Type, ev.Seq, ev.Payload)
		}
	} else if c.Bus != nil {
		c.Bus.Publish("run.started", 0, map[string]any{
			"runId":    runID,
			"trigger":  opts.Trigger,
			"readonly": c.IsReadOnly(),
			"paths":    roots,
		})
	}

	return runID, runCtx, doneCh, roots, scoped, nil
}

func (c *Checkrr) executeRun(ctx context.Context, runID, trigger string, roots []string, scoped bool, doneCh chan struct{}) {
	startedAt := time.Now().UTC()
	var runErr error

	defer func() {
		c.runMu.Lock()
		c.Running = false
		c.activeRunID = ""
		if c.cancelFn != nil {
			c.cancelFn()
			c.cancelFn = nil
		}
		c.runDone = nil
		c.runMu.Unlock()
		close(doneCh)

		if c.Progress != nil {
			c.Progress.FinishRun()
		}
		if c.Chan != nil {
			select {
			case *c.Chan <- []string{"time"}:
			default:
			}
		}
	}()

	// Refresh runtime settings snapshot for this run.
	if c.config != nil {
		c.FromConfig(c.config)
	}

	var statsLog logging.Log
	if c.Logger != nil {
		statsLog = *c.Logger
	}
	c.Stats = features.Stats{Log: statsLog, Localizer: c.Localizer}
	if c.FullConfig != nil {
		c.Stats.FromConfig(c.FullConfig.Cut("stats"))
	}

	// Only connect to *arr services if explicitly enabled.
	c.sonarr = nil
	c.radarr = nil
	c.lidarr = nil
	if c.IsArrEnabled() {
		c.connectServices()
	} else if c.Logger != nil {
		c.Logger.WithFields(log.Fields{"readonly": c.IsReadOnly(), "arr.enabled": false}).Info("Skipping *arr connections (arr.enabled is false)")
	}

	c.connectNotifications()

	if c.config != nil && c.config.String("csvfile") != "" && c.Logger != nil {
		c.csv = features.CSV{FilePath: c.config.String("csvfile"), Log: c.Logger, Localizer: c.Localizer}
		c.csv.Open()
		defer c.csv.Close()
	}

	c.warnFFProbeDisabledOptions()
	c.normalizeHwaccel()
	registerMatchers()

	c.Stats.Start()
	if c.Logger != nil {
		c.Logger.Debug(roots)
	}

	// Phase 1: Inventory
	if c.Progress != nil {
		c.Progress.SetState(progress.StateInventorying)
	}
	inv, err := c.inventoryRoots(ctx, runID, roots)
	if err != nil && !errors.Is(err, context.Canceled) {
		runErr = err
	}

	invDoneAt := time.Now().UTC()
	if c.Progress != nil {
		c.Progress.ConfigureScan(c.Workers(), c.ffMpegFull)
		c.Progress.FinishInventory(inv.TotalFiles, inv.TotalBytes, inv.KnownFiles, inv.NewFiles, inv.NewBytes, inv.RootStats)
	}
	if c.Bus != nil {
		c.Bus.Publish("inventory.done", 0, map[string]any{
			"runId": runID,
			"files": inv.TotalFiles,
			"bytes": inv.TotalBytes,
			"known": inv.KnownFiles,
			"new":   inv.NewFiles,
		})
	}
	c.flushRunToStore(runID, trigger, store.RunStatusRunning, roots, startedAt, &invDoneAt, nil, inv, "")

	// Phase 2: Scan
	status := store.RunStatusCompleted
	if ctx.Err() != nil {
		status = store.RunStatusCancelled
	} else if runErr != nil {
		status = store.RunStatusFailed
	} else {
		existingPaths := make(map[string]struct{}, len(inv.Items))
		for _, item := range inv.Items {
			existingPaths[item.Path] = struct{}{}
		}
		healthyRoots := c.healthyRootsFor(roots, inv)

		// Resolve missing/re-encoded findings right after inventory finishes
		// so they clear immediately for both full and scoped scans.
		if c.Store != nil && len(healthyRoots) > 0 {
			c.resolveMissingAndEmit(runID, healthyRoots, existingPaths)
		}

		c.scanInventory(ctx, runID, trigger, roots, startedAt, &invDoneAt, inv)

		if ctx.Err() != nil {
			status = store.RunStatusCancelled
		} else if c.Store != nil {
			// Catch files removed mid-scan as well.
			if len(healthyRoots) > 0 {
				c.resolveMissingAndEmit(runID, healthyRoots, existingPaths)
			}
			if !scoped {
				_, _ = c.Store.PruneStaleFiles(healthyRoots, runID)
			}
		}
	}

	if c.Progress != nil {
		c.Progress.MarkFinishing()
	}

	finishedAt := time.Now().UTC()
	errText := ""
	if runErr != nil {
		errText = runErr.Error()
	}
	c.flushRunToStore(runID, trigger, status, roots, startedAt, &invDoneAt, &finishedAt, inv, errText)

	if c.Store != nil && c.FullConfig != nil {
		keep := c.FullConfig.Int("webserver.history.keep")
		if keep <= 0 {
			keep = 200
		}
		_ = c.Store.PruneRuns(keep)
	}

	title := c.localize("NotificationsRunFinishTitle", nil, "Checkrr Finished")
	desc := c.localize("NotificationsRunFinishDesc", nil, "A checkrr run has ended")
	if status == store.RunStatusCancelled {
		desc = "A checkrr scan was cancelled"
	}
	c.notify(title, desc, "endrun", "")

	c.Stats.SyncFromCounters(c.snapshotCounters())
	c.Stats.Stop()
	c.Stats.Render()

	c.notifications.Wait()
	c.Stats.Wait()

	evtType := "run.finished"
	if status == store.RunStatusCancelled {
		evtType = "run.cancelled"
	}
	c.emitDurableEvent(evtType, runID, map[string]any{
		"runId":      runID,
		"trigger":    trigger,
		"status":     status,
		"durationMs": finishedAt.Sub(startedAt).Milliseconds(),
		"counters":   c.snapshotCounters(),
		"inventory": store.RunInventory{
			Files: inv.TotalFiles,
			Bytes: inv.TotalBytes,
			Known: inv.KnownFiles,
			New:   inv.NewFiles,
		},
	})
}

// RecheckFile checks a single file on demand without mutating scan counters or files on disk.
// If the file no longer exists on disk and its configured root is mounted/non-empty,
// the finding is immediately resolved as "removed" even while a full scan is active.
func (c *Checkrr) RecheckFile(ctx context.Context, path string) (*RecheckResult, error) {
	start := time.Now()
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			root := matchRoot(path, c.ConfiguredPaths())
			if !isDirNonEmpty(root) {
				return nil, fmt.Errorf("root %s is empty or unmounted; refusing to mark %s as removed", root, path)
			}
			resolved := false
			var finding *store.Finding
			if c.Store != nil {
				resolved, finding, _ = c.Store.ResolveFindingByPath(path, "removed")
				if resolved && finding != nil {
					c.emitDurableEvent("finding.resolved", "", map[string]any{
						"id":     finding.ID,
						"path":   finding.Path,
						"reason": "removed",
					})
				}
			}
			return &RecheckResult{
				Path:     path,
				Outcome:  "removed",
				Resolved: resolved,
				Finding:  finding,
				Duration: time.Since(start).Milliseconds(),
				ReadOnly: c.IsReadOnly(),
			}, nil
		}
		return nil, err
	}

	c.runMu.Lock()
	if c.Running {
		c.runMu.Unlock()
		return nil, ErrScanRunning
	}
	c.Running = true
	c.runMu.Unlock()
	defer func() {
		c.runMu.Lock()
		c.Running = false
		c.runMu.Unlock()
	}()

	if c.config != nil {
		c.FromConfig(c.config)
	}
	c.normalizeHwaccel()
	registerMatchers()

	root := matchRoot(path, c.ConfiguredPaths())
	item := InventoryItem{
		Path: path,
		Root: root,
		Size: info.Size(),
	}

	res := c.checkFileCore(ctx, "recheck", item, false, nil)
	resolved := false
	var finding *store.Finding
	if res.Outcome == "ok" {
		if c.Store != nil {
			_ = c.Store.UpsertFile(store.FileRecord{
				Path:          path,
				Root:          root,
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
				LastRunID:     "recheck",
			})
			resolved, finding, _ = c.Store.ResolveFindingByPath(path, "fixed")
			if resolved && finding != nil {
				c.emitDurableEvent("finding.resolved", "", map[string]any{
					"id":     finding.ID,
					"path":   finding.Path,
					"reason": "fixed",
				})
			}
		}
	} else if res.Category != "" && c.Store != nil {
		id := store.FindingID(path)
		finding, _ = c.Store.GetFinding(id)
	}

	return &RecheckResult{
		Path:     path,
		Outcome:  res.Outcome,
		Resolved: resolved,
		Finding:  finding,
		Duration: time.Since(start).Milliseconds(),
		ReadOnly: c.IsReadOnly(),
	}, nil
}

// PruneMissingFindings stats all open/acknowledged findings and resolves any
// whose file no longer exists on disk (provided its configured root is mounted
// and non-empty). Safe to call while a scan is actively running.
func (c *Checkrr) PruneMissingFindings(ctx context.Context) ([]store.Finding, error) {
	if c.Store == nil {
		return []store.Finding{}, nil
	}
	active, err := c.Store.ListOpenAndAcknowledgedFindings()
	if err != nil {
		return nil, err
	}

	cfgRoots := c.ConfiguredPaths()
	rootHealthy := make(map[string]bool, len(cfgRoots))
	isHealthy := func(root string) bool {
		if root == "" {
			return false
		}
		if ok, cached := rootHealthy[root]; cached {
			return ok
		}
		ok := isDirNonEmpty(root)
		rootHealthy[root] = ok
		return ok
	}

	resolved := make([]store.Finding, 0)
	for _, f := range active {
		if ctx.Err() != nil {
			return resolved, ctx.Err()
		}
		root := f.Root
		if root == "" {
			root = matchRoot(f.Path, cfgRoots)
		}
		if !isHealthy(root) {
			continue
		}
		if _, err := os.Stat(f.Path); err != nil && errors.Is(err, fs.ErrNotExist) {
			ok, rf, err := c.Store.ResolveFindingByPath(f.Path, "removed")
			if err != nil {
				return resolved, err
			}
			if ok && rf != nil {
				resolved = append(resolved, *rf)
				c.emitDurableEvent("finding.resolved", "", map[string]any{
					"id":     rf.ID,
					"path":   rf.Path,
					"reason": "removed",
				})
			}
		}
	}
	return resolved, nil
}

func (c *Checkrr) healthyRootsFor(roots []string, inv InventoryResult) []string {
	cfgRoots := c.ConfiguredPaths()
	totals := make(map[string]int64, len(inv.RootStats))
	for _, rs := range inv.RootStats {
		totals[rs.Path] = rs.Total
	}
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		walkErr := inv.WalkErrors[r]
		cfgRoot := matchRoot(r, cfgRoots)
		if filepath.Clean(r) == filepath.Clean(cfgRoot) {
			if walkErr == nil && (totals[r] > 0 || isDirNonEmpty(r)) {
				out = append(out, r)
			}
			continue
		}
		// Scoped subfolder: resolve if walk succeeded (or folder itself was removed/renamed)
		// while the parent configured root is still mounted and non-empty.
		if (walkErr == nil || errors.Is(walkErr, fs.ErrNotExist)) && isDirNonEmpty(cfgRoot) {
			out = append(out, r)
		}
	}
	return out
}

func (c *Checkrr) resolveMissingAndEmit(runID string, healthyRoots []string, existingPaths map[string]struct{}) {
	resolved, err := c.Store.ResolveMissingFindings(healthyRoots, existingPaths)
	if err != nil {
		return
	}
	for _, rf := range resolved {
		c.emitDurableEvent("finding.resolved", runID, map[string]any{
			"id":     rf.ID,
			"path":   rf.Path,
			"reason": rf.ResolvedReason,
		})
	}
}

func isDirNonEmpty(dir string) bool {
	if dir == "" {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return len(names) > 0
	}
	return len(names) > 0
}

func (c *Checkrr) warnFFProbeDisabledOptions() {
	if c.ffProbe || c.Logger == nil {
		return
	}
	if len(c.removeVideo) > 0 {
		c.Logger.Warn(c.localize("CheckFFProbeDisabled", map[string]any{"Option": "removevideo"}, "removevideo is set, but ffprobe is disabled"))
	}
	if len(c.removeAudio) > 0 {
		c.Logger.Warn(c.localize("CheckFFProbeDisabled", map[string]any{"Option": "removeaudio"}, "removeaudio is set, but ffprobe is disabled"))
	}
	if len(c.removeLang) > 0 {
		c.Logger.Warn(c.localize("CheckFFProbeDisabled", map[string]any{"Option": "removelang"}, "removelang is set, but ffprobe is disabled"))
	}
	if len(c.removeSubtitle) > 0 {
		c.Logger.Warn(c.localize("CheckFFProbeDisabled", map[string]any{"Option": "removesubtitle"}, "removesubtitle is set, but ffprobe is disabled"))
	}
	if c.requireAudio {
		c.Logger.Warn(c.localize("CheckFFProbeDisabled", map[string]any{"Option": "requireaudio"}, "requireaudio is set, but ffprobe is disabled"))
	}
}

func (c *Checkrr) normalizeHwaccel() {
	if c.ffMpegHwaccel == "" {
		c.ffMpegHwaccel = "none"
	}
	if !slices.Contains(acceptedFFmpegHwaccel, c.ffMpegHwaccel) {
		msg := c.localize("CheckHwaccelInvalid", map[string]any{
			"Value":     c.ffMpegHwaccel,
			"Supported": strings.Join(acceptedFFmpegHwaccel, ", "),
		}, fmt.Sprintf("invalid ffmpeg-hwaccel: %s", c.ffMpegHwaccel))
		if c.Logger != nil {
			c.Logger.Warn(msg)
		}
		c.ffMpegHwaccel = "none"
	}

	if c.ffMpegHwaccel == "none" {
		if c.ffMpegHwaccelDevice != "" && c.Logger != nil {
			c.Logger.Warn(c.localize("CheckHwaccelOptionUnused", map[string]any{"Option": "ffmpeg-hwaccel-device"}, "ffmpeg-hwaccel-device unused when hwaccel=none"))
		}
		if c.ffMpegHwaccelOutputFormat != "" && c.Logger != nil {
			c.Logger.Warn(c.localize("CheckHwaccelOptionUnused", map[string]any{"Option": "ffmpeg-hwaccel-output-format"}, "ffmpeg-hwaccel-output-format unused when hwaccel=none"))
		}
	} else {
		if c.ffMpegHwaccelOutputFormat == "" {
			c.ffMpegHwaccelOutputFormat = c.ffMpegHwaccel
		}
		if c.ffMpegHwaccelDevice != "" {
			c.validateFFmpegDevice()
		}
	}
}

func (c *Checkrr) connectServices() {
	if c.FullConfig == nil || c.FullConfig.Get("arr") == nil {
		return
	}
	arrConfig := c.FullConfig.Cut("arr")
	arrKeys := arrConfig.Keys()
	seen := map[string]bool{}
	for _, key := range arrKeys {
		if !strings.Contains(key, "service") {
			continue
		}
		k := strings.Split(key, ".")[0]
		if seen[k] {
			continue
		}
		seen[k] = true
		config := arrConfig.Cut(k)

		switch config.String("service") {
		case "sonarr":
			s := connections.Sonarr{Log: c.Logger, Localizer: c.Localizer}
			s.FromConfig(config)
			connected, msg := s.Connect()
			field := c.localize("ArrConnectField", map[string]any{"Arr": k, "Service": "Sonarr"}, "Sonarr '"+k+"' Connected")
			c.Logger.WithFields(log.Fields{"Startup": true, field: connected}).Info(msg)
			if connected {
				c.sonarr = append(c.sonarr, s)
			}
		case "radarr":
			r := connections.Radarr{Log: c.Logger, Localizer: c.Localizer}
			r.FromConfig(config)
			connected, msg := r.Connect()
			field := c.localize("ArrConnectField", map[string]any{"Arr": k, "Service": "Radarr"}, "Radarr '"+k+"' Connected")
			c.Logger.WithFields(log.Fields{"Startup": true, field: connected}).Info(msg)
			if connected {
				c.radarr = append(c.radarr, r)
			}
		case "lidarr":
			l := connections.Lidarr{Log: c.Logger, Localizer: c.Localizer}
			l.FromConfig(config)
			connected, msg := l.Connect()
			field := c.localize("ArrConnectField", map[string]any{"Arr": k, "Service": "Lidarr"}, "Lidarr '"+k+"' Connected")
			c.Logger.WithFields(log.Fields{"Startup": true, field: connected}).Info(msg)
			if connected {
				c.lidarr = append(c.lidarr, l)
			}
		}
	}
}

func (c *Checkrr) connectNotifications() {
	if c.FullConfig != nil && c.FullConfig.Cut("notifications") != nil && len(c.FullConfig.Cut("notifications").Keys()) > 0 {
		c.notifications = notifications.Notifications{Log: c.Logger, Localizer: c.Localizer}
		c.notifications.FromConfig(c.FullConfig.Cut("notifications"))
		c.notifications.Connect()
	} else if c.Logger != nil {
		msg := c.localize("NotificationsNone", nil, "No config options for notifications found.")
		c.Logger.WithFields(log.Fields{"Startup": true, "Notifications Connected": false}).Warn(msg)
	}
	title := c.localize("NotificationsRunStartedTitle", nil, "Checkrr Starting")
	desc := c.localize("NotificationsRunStartedDesc", nil, "A checkrr run has begun")
	c.notifications.Notify(title, desc, "startrun", "")
}

func (c *Checkrr) validateFFmpegDevice() {
	if !filepath.IsAbs(c.ffMpegHwaccelDevice) {
		return
	}
	info, err := os.Stat(c.ffMpegHwaccelDevice)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.Logger.WithFields(log.Fields{"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice}).Warn(
				c.localize("CheckHwaccelDeviceMissing", map[string]any{"Device": c.ffMpegHwaccelDevice}, "missing hwaccel device"),
			)
		} else {
			c.Logger.WithFields(log.Fields{"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice}).Warn(
				c.localize("CheckHwaccelDeviceStat", map[string]any{"Device": c.ffMpegHwaccelDevice, "Error": err.Error()}, "cannot stat hwaccel device"),
			)
		}
		c.ffMpegHwaccel = "none"
		return
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		c.Logger.WithFields(log.Fields{"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice}).Warn(
			c.localize("CheckHwaccelDeviceInvalid", map[string]any{"Device": c.ffMpegHwaccelDevice}, "hwaccel device is not a char device"),
		)
		c.ffMpegHwaccel = "none"
		return
	}
	f, err := os.OpenFile(c.ffMpegHwaccelDevice, os.O_RDWR, 0)
	if err != nil {
		c.Logger.WithFields(log.Fields{"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice}).Warn(
			c.localize("CheckHwaccelDeviceOpen", map[string]any{"Device": c.ffMpegHwaccelDevice, "Error": err.Error()}, "cannot open hwaccel device"),
		)
		c.ffMpegHwaccel = "none"
		return
	}
	_ = f.Close()
}

func (c *Checkrr) localize(id string, data map[string]any, fallback string) string {
	if c.Localizer == nil {
		return fallback
	}
	msg, err := c.Localizer.Localize(&i18n.LocalizeConfig{
		MessageID:    id,
		TemplateData: data,
	})
	if err != nil || msg == "" {
		return fallback
	}
	return msg
}

func (c *Checkrr) snapshotCounters() store.RunCounters {
	if c.Progress == nil {
		return store.RunCounters{}
	}
	return c.Progress.Snapshot().Counters
}

func copyStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

var registerMatchersOnce sync.Once

// registerMatchers adds checkrr's own matchers to filetype.
func registerMatchers() {
	registerMatchersOnce.Do(func() {
		ts := filetype.AddType("ts", "MPEG-TS")
		m2ts := filetype.AddType("m2ts", "MPEG-TS")
		matchers.Video[ts] = mpegtsMatcher
		matchers.Video[m2ts] = mpegtsMatcher
		qt := filetype.AddType("qt", "video/quicktime")
		matchers.Video[qt] = quicktimeMatcher
	})
}

func mpegtsMatcher(buf []byte) bool {
	return len(buf) > 1 && buf[0] == 0x47
}
