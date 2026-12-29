package progress

import (
	"math"
	"sync"
	"time"

	"github.com/aetaric/checkrr/store"
)

const (
	StateIdle         = "idle"
	StateStarting     = "starting"
	StateInventorying = "inventorying"
	StateScanning     = "scanning"
	StateCancelling   = "cancelling"
	StateFinishing    = "finishing"

	maxRecentOutcomes = 50
)

type InventoryProgress struct {
	FilesFound  int64  `json:"filesFound"`
	BytesFound  int64  `json:"bytesFound"`
	DirsWalked  int64  `json:"dirsWalked"`
	CurrentRoot string `json:"currentRoot,omitempty"`
	CurrentDir  string `json:"currentDir,omitempty"`
	KnownFiles  int64  `json:"knownFiles"`
	NewFiles    int64  `json:"newFiles"`
}

type ScanProgress struct {
	Processed      int64   `json:"processed"`
	Total          int64   `json:"total"`
	Percent        float64 `json:"percent"`
	BytesProcessed int64   `json:"bytesProcessed"`
	TotalBytes     int64   `json:"totalBytes"`
	BytesPercent   float64 `json:"bytesPercent"`
	FilesPerSec    float64 `json:"filesPerSec"`
	BytesPerSec    float64 `json:"bytesPerSec"`
	ETASec         *int64  `json:"etaSec,omitempty"`
	CurrentRoot    string  `json:"currentRoot,omitempty"`
}

type RootProgress struct {
	Path      string  `json:"path"`
	Total     int64   `json:"total"`
	Processed int64   `json:"processed"`
	Bytes     int64   `json:"bytes"`
	Percent   float64 `json:"percent"`
	Corrupt   uint64  `json:"corrupt"`
	Suspect   uint64  `json:"suspect"`
	Policy    uint64  `json:"policy"`
}

type ActiveJob struct {
	Path         string    `json:"path"`
	Root         string    `json:"root"`
	Stage        string    `json:"stage"`
	StageDetail  string    `json:"stageDetail,omitempty"`
	StagePercent *float64  `json:"stagePercent,omitempty"`
	SizeBytes    int64     `json:"sizeBytes"`
	StartedAt    time.Time `json:"startedAt"`
}

type RecentOutcome struct {
	Path       string    `json:"path"`
	Root       string    `json:"root"`
	Outcome    string    `json:"outcome"`
	Category   string    `json:"category,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	DurationMs int64     `json:"durationMs"`
	FinishedAt time.Time `json:"finishedAt"`
}

type Snapshot struct {
	RunID           string            `json:"runId,omitempty"`
	State           string            `json:"state"`
	Trigger         string            `json:"trigger,omitempty"`
	ReadOnly        bool              `json:"readonly"`
	Workers         int               `json:"workers"`
	StartedAt       *time.Time        `json:"startedAt,omitempty"`
	InventoryDoneAt *time.Time        `json:"inventoryDoneAt,omitempty"`
	ElapsedMs       int64             `json:"elapsedMs"`
	Inventory       InventoryProgress `json:"inventory"`
	Scan            ScanProgress      `json:"scan"`
	Roots           []RootProgress    `json:"roots"`
	Counters        store.RunCounters `json:"counters"`
	Current         []ActiveJob       `json:"current"`
	Recent          []RecentOutcome   `json:"recent"`
	Version         uint64            `json:"version"`
}

type Tracker struct {
	mu              sync.RWMutex
	runID           string
	state           string
	trigger         string
	readOnly        bool
	workers         int
	useByteRate     bool
	startedAt       time.Time
	inventoryDoneAt *time.Time
	inventory       InventoryProgress
	scan            ScanProgress
	roots           []RootProgress
	rootIdx         map[string]int
	counters        store.RunCounters
	current         []ActiveJob
	recent          []RecentOutcome
	estimator       Estimator
	remKnown        int64
	remDeepFiles    int64
	remDeepBytes    int64
	version         uint64
}

func NewTracker(readOnly bool) *Tracker {
	return &Tracker{
		state:    StateIdle,
		readOnly: readOnly,
		workers:  1,
		roots:    []RootProgress{},
		rootIdx:  map[string]int{},
		current:  []ActiveJob{},
		recent:   []RecentOutcome{},
	}
}

func (t *Tracker) ConfigureScan(workers int, useByteRate bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if workers < 1 {
		workers = 1
	}
	t.workers = workers
	t.useByteRate = useByteRate
	t.version++
}

func (t *Tracker) SetReadOnly(readOnly bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.readOnly = readOnly
	t.version++
}

func (t *Tracker) BeginRun(runID, trigger string, readOnly bool, roots []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now().UTC()
	t.runID = runID
	t.state = StateStarting
	t.trigger = trigger
	t.readOnly = readOnly
	t.startedAt = now
	t.inventoryDoneAt = nil
	t.inventory = InventoryProgress{}
	t.scan = ScanProgress{}
	t.counters = store.RunCounters{}
	t.current = []ActiveJob{}
	t.recent = []RecentOutcome{}
	t.estimator = Estimator{}
	t.remKnown = 0
	t.remDeepFiles = 0
	t.remDeepBytes = 0
	t.roots = make([]RootProgress, 0, len(roots))
	t.rootIdx = make(map[string]int, len(roots))
	for i, r := range roots {
		t.roots = append(t.roots, RootProgress{Path: r})
		t.rootIdx[r] = i
	}
	t.version++
}

func (t *Tracker) SetState(state string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state = state
	t.version++
}

func (t *Tracker) UpdateInventory(filesFound, bytesFound, dirsWalked int64, currentRoot, currentDir string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state == StateStarting {
		t.state = StateInventorying
	}
	t.inventory.FilesFound = filesFound
	t.inventory.BytesFound = bytesFound
	t.inventory.DirsWalked = dirsWalked
	t.inventory.CurrentRoot = currentRoot
	t.inventory.CurrentDir = currentDir
	t.version++
}

func (t *Tracker) FinishInventory(totalFiles, totalBytes, knownFiles, newFiles, newBytes int64, rootStats []RootProgress) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now().UTC()
	t.inventoryDoneAt = &now
	t.inventory.FilesFound = totalFiles
	t.inventory.BytesFound = totalBytes
	t.inventory.KnownFiles = knownFiles
	t.inventory.NewFiles = newFiles
	t.inventory.CurrentDir = ""
	t.scan = ScanProgress{
		Total:      totalFiles,
		TotalBytes: totalBytes,
	}
	if totalFiles == 0 {
		t.scan.Percent = 100
		t.scan.BytesPercent = 100
	}
	t.remKnown = knownFiles
	t.remDeepFiles = newFiles
	t.remDeepBytes = newBytes
	if rootStats != nil {
		t.roots = make([]RootProgress, len(rootStats))
		copy(t.roots, rootStats)
		t.rootIdx = make(map[string]int, len(rootStats))
		for i, r := range t.roots {
			t.rootIdx[r.Path] = i
		}
	}
	if t.state != StateCancelling {
		t.state = StateScanning
	}
	t.version++
}

func (t *Tracker) BeginFile(path, root string, sizeBytes int64, stage, stageDetail string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now().UTC()
	job := ActiveJob{
		Path:        path,
		Root:        root,
		Stage:       stage,
		StageDetail: stageDetail,
		SizeBytes:   sizeBytes,
		StartedAt:   now,
	}
	replaced := false
	for i := range t.current {
		if t.current[i].Path == path {
			t.current[i] = job
			replaced = true
			break
		}
	}
	if !replaced {
		t.current = append(t.current, job)
	}
	t.scan.CurrentRoot = root
	t.version++
}

func (t *Tracker) UpdateStage(path, stage, detail string, percent *float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.current {
		if t.current[i].Path == path {
			t.current[i].Stage = stage
			t.current[i].StageDetail = detail
			if percent != nil {
				p := math.Max(0, math.Min(100, *percent))
				t.current[i].StagePercent = &p
			} else {
				t.current[i].StagePercent = nil
			}
			t.version++
			return
		}
	}
}

func (t *Tracker) FinishFile(path, root string, sizeBytes int64, wasKnown, wasDeep bool, outcome, category, reason string, duration time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()

	// Remove from active jobs
	for i := range t.current {
		if t.current[i].Path == path {
			t.current = append(t.current[:i], t.current[i+1:]...)
			break
		}
	}

	t.scan.Processed++
	t.scan.BytesProcessed += sizeBytes
	if t.scan.Total > 0 {
		t.scan.Percent = round1(math.Min(100, float64(t.scan.Processed)/float64(t.scan.Total)*100))
	}
	if t.scan.TotalBytes > 0 {
		t.scan.BytesPercent = round1(math.Min(100, float64(t.scan.BytesProcessed)/float64(t.scan.TotalBytes)*100))
	}

	if wasKnown && !wasDeep {
		if t.remKnown > 0 {
			t.remKnown--
		}
		t.estimator.RecordKnown(duration)
	} else {
		if wasKnown {
			if t.remKnown > 0 {
				t.remKnown--
			}
		} else {
			if t.remDeepFiles > 0 {
				t.remDeepFiles--
			}
			if t.remDeepBytes >= sizeBytes {
				t.remDeepBytes -= sizeBytes
			} else {
				t.remDeepBytes = 0
			}
		}
		t.estimator.RecordDeep(sizeBytes, duration)
	}

	if t.inventoryDoneAt != nil {
		elapsed := time.Since(*t.inventoryDoneAt).Seconds()
		if elapsed > 0.1 {
			t.scan.FilesPerSec = round1(float64(t.scan.Processed) / elapsed)
			t.scan.BytesPerSec = math.Round(float64(t.scan.BytesProcessed) / elapsed)
		}
	}
	t.scan.ETASec = t.estimator.EstimateSeconds(t.remKnown, t.remDeepFiles, t.remDeepBytes, t.workers, t.useByteRate)

	if idx, ok := t.rootIdx[root]; ok {
		t.roots[idx].Processed++
		if t.roots[idx].Total > 0 {
			t.roots[idx].Percent = round1(math.Min(100, float64(t.roots[idx].Processed)/float64(t.roots[idx].Total)*100))
		}
		switch category {
		case store.FindingCategoryCorrupt:
			t.roots[idx].Corrupt++
		case store.FindingCategorySuspect:
			t.roots[idx].Suspect++
		case store.FindingCategoryPolicy:
			t.roots[idx].Policy++
		}
	}

	entry := RecentOutcome{
		Path:       path,
		Root:       root,
		Outcome:    outcome,
		Category:   category,
		Reason:     reason,
		DurationMs: duration.Milliseconds(),
		FinishedAt: time.Now().UTC(),
	}
	t.recent = append([]RecentOutcome{entry}, t.recent...)
	if len(t.recent) > maxRecentOutcomes {
		t.recent = t.recent[:maxRecentOutcomes]
	}
	t.version++
}

func (t *Tracker) UpdateCounters(fn func(c *store.RunCounters)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fn(&t.counters)
	t.version++
}

func (t *Tracker) MarkCancelling() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != StateIdle && t.state != StateFinishing {
		t.state = StateCancelling
		t.version++
	}
}

func (t *Tracker) MarkFinishing() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != StateIdle {
		t.state = StateFinishing
		t.version++
	}
}

func (t *Tracker) FinishRun() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state = StateIdle
	t.current = []ActiveJob{}
	t.scan.ETASec = nil
	t.version++
}

func (t *Tracker) Snapshot() Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()

	snap := Snapshot{
		RunID:     t.runID,
		State:     t.state,
		Trigger:   t.trigger,
		ReadOnly:  t.readOnly,
		Workers:   t.workers,
		Inventory: t.inventory,
		Scan:      t.scan,
		Counters:  t.counters,
		Version:   t.version,
	}
	if !t.startedAt.IsZero() {
		st := t.startedAt
		snap.StartedAt = &st
		if t.state != StateIdle {
			snap.ElapsedMs = time.Since(t.startedAt).Milliseconds()
		}
	}
	if t.inventoryDoneAt != nil {
		id := *t.inventoryDoneAt
		snap.InventoryDoneAt = &id
	}
	if t.scan.ETASec != nil {
		eta := *t.scan.ETASec
		snap.Scan.ETASec = &eta
	}
	snap.Roots = make([]RootProgress, len(t.roots))
	copy(snap.Roots, t.roots)
	snap.Current = make([]ActiveJob, len(t.current))
	for i, j := range t.current {
		jc := j
		if j.StagePercent != nil {
			p := *j.StagePercent
			jc.StagePercent = &p
		}
		snap.Current[i] = jc
	}
	snap.Recent = make([]RecentOutcome, len(t.recent))
	copy(snap.Recent, t.recent)
	return snap
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
