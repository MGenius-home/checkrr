package store

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type boltHash struct {
	Path string
	Hash string
}

type boltFinding struct {
	Path string
	Bad  LegacyBadFile
}

type boltRun struct {
	Timestamp string
	Stats     LegacyStats
}

func migrateFromBolt(path string) (*Store, error) {
	bdb, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true, Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open legacy bolt db: %w", err)
	}

	var hashes []boltHash
	var badFiles []boltFinding
	var histRuns []boltRun

	err = bdb.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte("Checkrr")); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				hashes = append(hashes, boltHash{
					Path: string(k),
					Hash: hex.EncodeToString(v),
				})
				return nil
			}); err != nil {
				return err
			}
		}

		if b := tx.Bucket([]byte("Checkrr-files")); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				var bad LegacyBadFile
				if err := json.Unmarshal(v, &bad); err != nil {
					return nil
				}
				badFiles = append(badFiles, boltFinding{
					Path: string(k),
					Bad:  bad,
				})
				return nil
			}); err != nil {
				return err
			}
		}

		if b := tx.Bucket([]byte("Checkrr-stats")); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				key := string(k)
				if key == "current-stats" {
					return nil
				}
				var st LegacyStats
				if err := json.Unmarshal(v, &st); err != nil {
					return nil
				}
				histRuns = append(histRuns, boltRun{
					Timestamp: key,
					Stats:     st,
				})
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	_ = bdb.Close()
	if err != nil {
		return nil, fmt.Errorf("read legacy bolt db: %w", err)
	}

	backupPath := path + ".bolt.bak"
	if err := os.Rename(path, backupPath); err != nil {
		return nil, fmt.Errorf("backup legacy bolt db to %s: %w", backupPath, err)
	}

	st, err := openSQLite(path)
	if err != nil {
		// Attempt to restore original file if SQLite init fails.
		_ = os.Rename(backupPath, path)
		return nil, err
	}

	now := time.Now().UTC()
	nowStr := formatTime(now)

	tx, err := st.db.Begin()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	fileStmt, err := tx.Prepare(
		`INSERT OR IGNORE INTO files (path, root, hash, last_checked_at, last_run_id) VALUES (?, '', ?, ?, 'migrated')`,
	)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	defer fileStmt.Close()
	for _, h := range hashes {
		if _, err := fileStmt.Exec(h.Path, h.Hash, nowStr); err != nil {
			_ = st.Close()
			return nil, err
		}
	}

	findStmt, err := tx.Prepare(
		`INSERT OR IGNORE INTO findings (
			id, path, root, category, severity, status, summary, details,
			file_ext, size_bytes, duration_sec, first_seen_at, last_seen_at, last_run_id
		) VALUES (?, ?, '', ?, ?, 'open', ?, ?, ?, ?, ?, ?, ?, 'migrated')`,
	)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	defer findStmt.Close()
	for _, bf := range badFiles {
		seen := now
		if bf.Bad.Date > 0 {
			seen = time.Unix(bf.Bad.Date, 0).UTC()
		}
		category, severity := classifyLegacyReason(bf.Bad.Reason)
		summary, _, _ := strings.Cut(strings.TrimSpace(bf.Bad.Reason), "\n")
		ext := bf.Bad.FileExt
		if ext == "" {
			ext = filepath.Ext(bf.Path)
		}
		if _, err := findStmt.Exec(
			FindingID(bf.Path), bf.Path, category, severity,
			summary, bf.Bad.Reason, ext, bf.Bad.Size, bf.Bad.Runtime,
			formatTime(seen), formatTime(seen),
		); err != nil {
			_ = st.Close()
			return nil, err
		}
	}

	runStmt, err := tx.Prepare(
		`INSERT OR IGNORE INTO runs (
			id, trigger, status, readonly, paths_json, started_at, finished_at,
			duration_ms, inventory_json, counters_json, roots_json, error
		) VALUES (?, 'legacy', 'completed', 1, '[]', ?, ?, ?, '{}', ?, '[]', '')`,
	)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	defer runStmt.Close()
	for _, hr := range histRuns {
		ts, err := time.Parse(time.RFC3339, hr.Timestamp)
		if err != nil {
			ts = now
		}
		ts = ts.UTC()
		durMs := hr.Stats.Diff.Milliseconds()
		started := ts.Add(-hr.Stats.Diff)
		cntJSON, _ := json.Marshal(RunCounters{
			FilesChecked:      hr.Stats.FilesChecked,
			HashMatches:       hr.Stats.HashMatches,
			HashMismatches:    hr.Stats.HashMismatches,
			VideoFiles:        hr.Stats.VideoFiles,
			AudioFiles:        hr.Stats.AudioFiles,
			NonVideo:          hr.Stats.NonVideo,
			UnknownFileCount:  hr.Stats.UnknownFileCount,
			SonarrSubmissions: hr.Stats.SonarrSubmissions,
			RadarrSubmissions: hr.Stats.RadarrSubmissions,
			LidarrSubmissions: hr.Stats.LidarrSubmissions,
		})
		if _, err := runStmt.Exec(
			NewULID(started), formatTime(started), formatTime(ts), durMs, string(cntJSON),
		); err != nil {
			_ = st.Close()
			return nil, err
		}
	}

	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO meta (key, value) VALUES ('migrated_from_bolt_at', ?)`,
		nowStr,
	); err != nil {
		_ = st.Close()
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		_ = st.Close()
		return nil, err
	}

	return st, nil
}

func classifyLegacyReason(reason string) (category, severity string) {
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "permission denied"):
		return FindingCategoryPermission, FindingSeverityError
	case strings.Contains(lower, "suspect") || strings.Contains(lower, "could be decoded"):
		return FindingCategorySuspect, FindingSeverityWarning
	case strings.Contains(lower, "not recognized"):
		return FindingCategoryUnrecognized, FindingSeverityWarning
	case strings.Contains(lower, "codec") || strings.Contains(lower, "audio lang") || strings.Contains(lower, "no audio"):
		return FindingCategoryPolicy, FindingSeverityWarning
	default:
		return FindingCategoryCorrupt, FindingSeverityError
	}
}
