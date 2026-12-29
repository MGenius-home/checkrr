package store

import (
	"encoding/json"
	"time"
)

const (
	RunStatusRunning     = "running"
	RunStatusCompleted   = "completed"
	RunStatusCancelled   = "cancelled"
	RunStatusFailed      = "failed"
	RunStatusInterrupted = "interrupted"

	FindingCategoryCorrupt      = "corrupt"
	FindingCategorySuspect      = "suspect"
	FindingCategoryPolicy       = "policy"
	FindingCategoryUnrecognized = "unrecognized"
	FindingCategoryPermission   = "permission"

	FindingSeverityError   = "error"
	FindingSeverityWarning = "warning"

	FindingStatusOpen         = "open"
	FindingStatusAcknowledged = "acknowledged"
	FindingStatusIgnored      = "ignored"
	FindingStatusResolved     = "resolved"
)

type FileRecord struct {
	Path          string     `json:"path"`
	Root          string     `json:"root"`
	Hash          string     `json:"hash"`
	SizeBytes     int64      `json:"sizeBytes"`
	MediaType     string     `json:"mediaType,omitempty"`
	Container     string     `json:"container,omitempty"`
	VideoCodec    string     `json:"videoCodec,omitempty"`
	AudioCodec    string     `json:"audioCodec,omitempty"`
	Width         int        `json:"width,omitempty"`
	Height        int        `json:"height,omitempty"`
	DurationSec   int64      `json:"durationSec,omitempty"`
	LastCheckedAt time.Time  `json:"lastCheckedAt"`
	LastRunID     string     `json:"lastRunId"`
}

type RunInventory struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	Known int64 `json:"known"`
	New   int64 `json:"new"`
}

type RunCounters struct {
	FilesChecked      uint64 `json:"filesChecked"`
	HashMatches       uint64 `json:"hashMatches"`
	HashMismatches    uint64 `json:"hashMismatches"`
	VideoFiles        uint64 `json:"videoFiles"`
	AudioFiles        uint64 `json:"audioFiles"`
	NonVideo          uint64 `json:"nonVideo"`
	UnknownFileCount  uint64 `json:"unknownFileCount"`
	Corrupt           uint64 `json:"corrupt"`
	Suspect           uint64 `json:"suspect"`
	Policy            uint64 `json:"policy"`
	Permission        uint64 `json:"permission"`
	Vanished          uint64 `json:"vanished"`
	Errors            uint64 `json:"errors"`
	SonarrSubmissions uint64 `json:"sonarrSubmissions"`
	RadarrSubmissions uint64 `json:"radarrSubmissions"`
	LidarrSubmissions uint64 `json:"lidarrSubmissions"`
}

type RootSummary struct {
	Path      string `json:"path"`
	Total     int64  `json:"total"`
	Processed int64  `json:"processed"`
	Bytes     int64  `json:"bytes"`
	Corrupt   uint64 `json:"corrupt"`
	Suspect   uint64 `json:"suspect"`
	Policy    uint64 `json:"policy"`
}

type RunRecord struct {
	ID              string        `json:"id"`
	Trigger         string        `json:"trigger"`
	Status          string        `json:"status"`
	ReadOnly        bool          `json:"readonly"`
	Paths           []string      `json:"paths"`
	StartedAt       time.Time     `json:"startedAt"`
	InventoryDoneAt *time.Time    `json:"inventoryDoneAt,omitempty"`
	FinishedAt      *time.Time    `json:"finishedAt,omitempty"`
	DurationMs      int64         `json:"durationMs"`
	Inventory       RunInventory  `json:"inventory"`
	Counters        RunCounters   `json:"counters"`
	Roots           []RootSummary `json:"roots"`
	Error           string        `json:"error,omitempty"`
}

type Finding struct {
	ID             string     `json:"id"`
	Path           string     `json:"path"`
	Root           string     `json:"root"`
	Category       string     `json:"category"`
	Severity       string     `json:"severity"`
	Status         string     `json:"status"`
	Summary        string     `json:"summary"`
	Details        string     `json:"details"`
	FileExt        string     `json:"fileExt"`
	SizeBytes      int64      `json:"sizeBytes"`
	DurationSec    int64      `json:"durationSec"`
	VideoCodec     string     `json:"videoCodec,omitempty"`
	AudioCodec     string     `json:"audioCodec,omitempty"`
	FirstSeenAt    time.Time  `json:"firstSeenAt"`
	LastSeenAt     time.Time  `json:"lastSeenAt"`
	LastRunID      string     `json:"lastRunId"`
	ResolvedAt     *time.Time `json:"resolvedAt,omitempty"`
	ResolvedReason string     `json:"resolvedReason,omitempty"`
}

type FindingFilter struct {
	Status   string
	Category string
	Root     string
	Query    string
	Sort     string
	Limit    int
	Offset   int
}

type FindingPage struct {
	Items  []Finding `json:"items"`
	Total  int64     `json:"total"`
	Limit  int       `json:"limit"`
	Offset int       `json:"offset"`
}

type FindingCounts struct {
	Total        int64 `json:"total"`
	Corrupt      int64 `json:"corrupt"`
	Suspect      int64 `json:"suspect"`
	Policy       int64 `json:"policy"`
	Unrecognized int64 `json:"unrecognized"`
	Permission   int64 `json:"permission"`
}

type EventRecord struct {
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"`
	RunID     string          `json:"runId,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type NameCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes,omitempty"`
}

type RootStat struct {
	Root         string `json:"root"`
	Files        int64  `json:"files"`
	Bytes        int64  `json:"bytes"`
	OpenFindings int64  `json:"openFindings"`
}

type LibraryStats struct {
	TotalFiles   int64       `json:"totalFiles"`
	TotalBytes   int64       `json:"totalBytes"`
	ByRoot       []RootStat  `json:"byRoot"`
	ByMediaType  []NameCount `json:"byMediaType"`
	ByVideoCodec []NameCount `json:"byVideoCodec"`
	ByAudioCodec []NameCount `json:"byAudioCodec"`
	ByResolution []NameCount `json:"byResolution"`
}

// LegacyBadFile matches the historical BoltDB Checkrr-files JSON format.
type LegacyBadFile struct {
	FileExt   string `json:"fileExt"`
	Reacquire bool   `json:"reacquire"`
	Service   string `json:"service"`
	Date      int64  `json:"date"`
	Reason    string `json:"reason"`
	Size      int64  `json:"size,omitempty"`
	Runtime   int64  `json:"runtime,omitempty"`
}

// LegacyStats matches the historical BoltDB Checkrr-stats JSON format.
type LegacyStats struct {
	SonarrSubmissions uint64        `json:"sonarrSubmissions"`
	RadarrSubmissions uint64        `json:"radarrSubmissions"`
	LidarrSubmissions uint64        `json:"lidarrSubmissions"`
	FilesChecked      uint64        `json:"filesChecked"`
	HashMatches       uint64        `json:"hashMatches"`
	HashMismatches    uint64        `json:"hashMismatches"`
	VideoFiles        uint64        `json:"videoFiles"`
	AudioFiles        uint64        `json:"audioFiles"`
	UnknownFileCount  uint64        `json:"unknownFileCount"`
	NonVideo          uint64        `json:"nonVideo"`
	Running           bool          `json:"running"`
	Diff              time.Duration `json:"timeDiff"`
}
