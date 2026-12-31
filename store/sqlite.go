package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

const (
	sqliteHeader    = "SQLite format 3\x00"
	maxEventsStored = 5000
	eventPruneEvery = 100
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db          *sql.DB
	path        string
	eventWrites atomic.Int64
}

// Open opens (or initializes) a SQLite database at path. If path contains a
// legacy BoltDB file, it is automatically backed up to path+".bolt.bak" and
// migrated into a new SQLite database at path.
func Open(path string) (*Store, bool, error) {
	if path == "" {
		return nil, false, errors.New("database path is empty")
	}

	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, false, fmt.Errorf("create db directory: %w", err)
		}
	}

	migrated := false
	if isLegacyBoltDB(path) {
		st, err := migrateFromBolt(path)
		if err != nil {
			return nil, false, fmt.Errorf("migrate legacy BoltDB: %w", err)
		}
		return st, true, nil
	}

	st, err := openSQLite(path)
	if err != nil {
		return nil, migrated, err
	}
	return st, migrated, nil
}

func isLegacyBoltDB(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(sqliteHeader))
	n, err := f.Read(buf)
	if err != nil || n < len(sqliteHeader) {
		// Non-empty file that does not have the SQLite header.
		return true
	}
	return !bytes.Equal(buf, []byte(sqliteHeader))
}

func openSQLite(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec %s: %w", p, err)
		}
	}

	s := &Store{db: db, path: path}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	if err := s.recoverInterruptedRuns(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("recover interrupted runs: %w", err)
	}

	return s, nil
}

func (s *Store) initSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS files (
			path            TEXT PRIMARY KEY,
			root            TEXT NOT NULL DEFAULT '',
			hash            TEXT NOT NULL DEFAULT '',
			size_bytes      INTEGER NOT NULL DEFAULT 0,
			media_type      TEXT NOT NULL DEFAULT '',
			container       TEXT NOT NULL DEFAULT '',
			video_codec     TEXT NOT NULL DEFAULT '',
			audio_codec     TEXT NOT NULL DEFAULT '',
			width           INTEGER NOT NULL DEFAULT 0,
			height          INTEGER NOT NULL DEFAULT 0,
			duration_sec    INTEGER NOT NULL DEFAULT 0,
			last_checked_at TEXT NOT NULL,
			last_run_id     TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_files_root ON files(root);`,
		`CREATE TABLE IF NOT EXISTS runs (
			id                TEXT PRIMARY KEY,
			trigger           TEXT NOT NULL DEFAULT '',
			status            TEXT NOT NULL,
			readonly          INTEGER NOT NULL DEFAULT 1,
			paths_json        TEXT NOT NULL DEFAULT '[]',
			started_at        TEXT NOT NULL,
			inventory_done_at TEXT,
			finished_at       TEXT,
			duration_ms       INTEGER NOT NULL DEFAULT 0,
			inventory_json    TEXT NOT NULL DEFAULT '{}',
			counters_json     TEXT NOT NULL DEFAULT '{}',
			roots_json        TEXT NOT NULL DEFAULT '[]',
			error             TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS findings (
			id              TEXT PRIMARY KEY,
			path            TEXT NOT NULL UNIQUE,
			root            TEXT NOT NULL DEFAULT '',
			category        TEXT NOT NULL,
			severity        TEXT NOT NULL,
			status          TEXT NOT NULL DEFAULT 'open',
			summary         TEXT NOT NULL DEFAULT '',
			details         TEXT NOT NULL DEFAULT '',
			file_ext        TEXT NOT NULL DEFAULT '',
			size_bytes      INTEGER NOT NULL DEFAULT 0,
			duration_sec    INTEGER NOT NULL DEFAULT 0,
			video_codec     TEXT NOT NULL DEFAULT '',
			audio_codec     TEXT NOT NULL DEFAULT '',
			first_seen_at   TEXT NOT NULL,
			last_seen_at    TEXT NOT NULL,
			last_run_id     TEXT NOT NULL DEFAULT '',
			resolved_at     TEXT,
			resolved_reason TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_findings_status ON findings(status);`,
		`CREATE INDEX IF NOT EXISTS idx_findings_category ON findings(category);`,
		`CREATE INDEX IF NOT EXISTS idx_findings_root ON findings(root);`,
		`CREATE INDEX IF NOT EXISTS idx_findings_last_seen_at ON findings(last_seen_at DESC);`,
		`CREATE TABLE IF NOT EXISTS events (
			seq       INTEGER PRIMARY KEY AUTOINCREMENT,
			type      TEXT NOT NULL,
			run_id    TEXT NOT NULL DEFAULT '',
			timestamp TEXT NOT NULL,
			payload   TEXT NOT NULL DEFAULT '{}'
		);`,
		`CREATE INDEX IF NOT EXISTS idx_events_type ON events(type);`,
	}

	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) recoverInterruptedRuns() error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.Exec(
		`UPDATE runs SET status = ?, finished_at = ? WHERE status = ?`,
		RunStatusInterrupted, now, RunStatusRunning,
	)
	return err
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) KnownHashesBatch(paths []string) (map[string]string, error) {
	result := make(map[string]string, len(paths))
	if len(paths) == 0 {
		return result, nil
	}

	const chunkSize = 500
	for start := 0; start < len(paths); start += chunkSize {
		end := start + chunkSize
		if end > len(paths) {
			end = len(paths)
		}
		chunk := paths[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(chunk))
		for i, p := range chunk {
			args[i] = p
		}
		rows, err := s.db.Query(
			`SELECT path, hash FROM files WHERE path IN (`+placeholders+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p, h string
			if err := rows.Scan(&p, &h); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if h != "" {
				result[p] = h
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return result, nil
}

func (s *Store) GetFileHash(path string) (string, bool, error) {
	var h string
	err := s.db.QueryRow(`SELECT hash FROM files WHERE path = ?`, path).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if h == "" {
		return "", false, nil
	}
	return h, true, nil
}

func (s *Store) UpsertFile(f FileRecord) error {
	if f.LastCheckedAt.IsZero() {
		f.LastCheckedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(
		`INSERT INTO files (
			path, root, hash, size_bytes, media_type, container,
			video_codec, audio_codec, width, height, duration_sec,
			last_checked_at, last_run_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			root = excluded.root,
			hash = excluded.hash,
			size_bytes = excluded.size_bytes,
			media_type = CASE WHEN excluded.media_type != '' THEN excluded.media_type ELSE files.media_type END,
			container = CASE WHEN excluded.container != '' THEN excluded.container ELSE files.container END,
			video_codec = CASE WHEN excluded.video_codec != '' THEN excluded.video_codec ELSE files.video_codec END,
			audio_codec = CASE WHEN excluded.audio_codec != '' THEN excluded.audio_codec ELSE files.audio_codec END,
			width = CASE WHEN excluded.width > 0 THEN excluded.width ELSE files.width END,
			height = CASE WHEN excluded.height > 0 THEN excluded.height ELSE files.height END,
			duration_sec = CASE WHEN excluded.duration_sec > 0 THEN excluded.duration_sec ELSE files.duration_sec END,
			last_checked_at = excluded.last_checked_at,
			last_run_id = excluded.last_run_id`,
		f.Path, f.Root, f.Hash, f.SizeBytes, f.MediaType, f.Container,
		f.VideoCodec, f.AudioCodec, f.Width, f.Height, f.DurationSec,
		formatTime(f.LastCheckedAt), f.LastRunID,
	)
	return err
}

func (s *Store) TouchFile(path, root string, sizeBytes int64, runID string, checkedAt time.Time) error {
	if checkedAt.IsZero() {
		checkedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(
		`UPDATE files SET root = ?, size_bytes = ?, last_checked_at = ?, last_run_id = ? WHERE path = ?`,
		root, sizeBytes, formatTime(checkedAt), runID, path,
	)
	return err
}

func (s *Store) PruneStaleFiles(roots []string, activeRunID string) (int64, error) {
	if len(roots) == 0 || activeRunID == "" {
		return 0, nil
	}
	var total int64
	for _, root := range roots {
		res, err := s.db.Exec(
			`DELETE FROM files WHERE root = ? AND last_run_id != ?`,
			root, activeRunID,
		)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

func (s *Store) CreateRun(r RunRecord) error {
	if r.ID == "" {
		r.ID = NewULID(time.Now().UTC())
	}
	if r.StartedAt.IsZero() {
		r.StartedAt = time.Now().UTC()
	}
	pathsJSON, _ := json.Marshal(nonNilStrings(r.Paths))
	invJSON, _ := json.Marshal(r.Inventory)
	cntJSON, _ := json.Marshal(r.Counters)
	rootsJSON, _ := json.Marshal(nonNilRoots(r.Roots))

	_, err := s.db.Exec(
		`INSERT INTO runs (
			id, trigger, status, readonly, paths_json, started_at,
			inventory_done_at, finished_at, duration_ms,
			inventory_json, counters_json, roots_json, error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Trigger, r.Status, boolToInt(r.ReadOnly), string(pathsJSON),
		formatTime(r.StartedAt), formatNullTime(r.InventoryDoneAt), formatNullTime(r.FinishedAt),
		r.DurationMs, string(invJSON), string(cntJSON), string(rootsJSON), r.Error,
	)
	return err
}

func (s *Store) UpdateRun(r RunRecord) error {
	pathsJSON, _ := json.Marshal(nonNilStrings(r.Paths))
	invJSON, _ := json.Marshal(r.Inventory)
	cntJSON, _ := json.Marshal(r.Counters)
	rootsJSON, _ := json.Marshal(nonNilRoots(r.Roots))

	_, err := s.db.Exec(
		`UPDATE runs SET
			trigger = ?, status = ?, readonly = ?, paths_json = ?,
			started_at = ?, inventory_done_at = ?, finished_at = ?,
			duration_ms = ?, inventory_json = ?, counters_json = ?,
			roots_json = ?, error = ?
		WHERE id = ?`,
		r.Trigger, r.Status, boolToInt(r.ReadOnly), string(pathsJSON),
		formatTime(r.StartedAt), formatNullTime(r.InventoryDoneAt), formatNullTime(r.FinishedAt),
		r.DurationMs, string(invJSON), string(cntJSON), string(rootsJSON), r.Error, r.ID,
	)
	return err
}

func (s *Store) GetRun(id string) (*RunRecord, error) {
	row := s.db.QueryRow(
		`SELECT id, trigger, status, readonly, paths_json, started_at,
		        inventory_done_at, finished_at, duration_ms,
		        inventory_json, counters_json, roots_json, error
		 FROM runs WHERE id = ?`,
		id,
	)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Store) ListRuns(limit int, beforeID string) ([]RunRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	if beforeID != "" {
		rows, err = s.db.Query(
			`SELECT id, trigger, status, readonly, paths_json, started_at,
			        inventory_done_at, finished_at, duration_ms,
			        inventory_json, counters_json, roots_json, error
			 FROM runs WHERE id < ? ORDER BY id DESC LIMIT ?`,
			beforeID, limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT id, trigger, status, readonly, paths_json, started_at,
			        inventory_done_at, finished_at, duration_ms,
			        inventory_json, counters_json, roots_json, error
			 FROM runs ORDER BY id DESC LIMIT ?`,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	runs := make([]RunRecord, 0)
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, *r)
	}
	return runs, rows.Err()
}

func (s *Store) GetLastCompletedRun() (*RunRecord, error) {
	row := s.db.QueryRow(
		`SELECT id, trigger, status, readonly, paths_json, started_at,
		        inventory_done_at, finished_at, duration_ms,
		        inventory_json, counters_json, roots_json, error
		 FROM runs WHERE status IN (?, ?, ?) ORDER BY id DESC LIMIT 1`,
		RunStatusCompleted, RunStatusCancelled, RunStatusFailed,
	)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Store) PruneRuns(keep int) error {
	if keep <= 0 {
		return nil
	}
	_, err := s.db.Exec(
		`DELETE FROM runs WHERE id NOT IN (SELECT id FROM runs ORDER BY id DESC LIMIT ?)`,
		keep,
	)
	return err
}

func (s *Store) UpsertFinding(f Finding) (bool, Finding, error) {
	if f.ID == "" {
		f.ID = FindingID(f.Path)
	}
	now := time.Now().UTC()
	if f.FirstSeenAt.IsZero() {
		f.FirstSeenAt = now
	}
	if f.LastSeenAt.IsZero() {
		f.LastSeenAt = now
	}
	if f.Status == "" {
		f.Status = FindingStatusOpen
	}
	if f.Severity == "" {
		if f.Category == FindingCategoryCorrupt || f.Category == FindingCategoryPermission {
			f.Severity = FindingSeverityError
		} else {
			f.Severity = FindingSeverityWarning
		}
	}

	existing, err := s.GetFinding(f.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, Finding{}, err
	}

	if existing == nil {
		_, err = s.db.Exec(
			`INSERT INTO findings (
				id, path, root, category, severity, status, summary, details,
				file_ext, size_bytes, duration_sec, video_codec, audio_codec,
				first_seen_at, last_seen_at, last_run_id, resolved_at, resolved_reason
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			f.ID, f.Path, f.Root, f.Category, f.Severity, f.Status, f.Summary, f.Details,
			f.FileExt, f.SizeBytes, f.DurationSec, f.VideoCodec, f.AudioCodec,
			formatTime(f.FirstSeenAt), formatTime(f.LastSeenAt), f.LastRunID,
			formatNullTime(f.ResolvedAt), f.ResolvedReason,
		)
		if err != nil {
			return false, Finding{}, err
		}
		return true, f, nil
	}

	nextStatus := existing.Status
	nextResolvedAt := existing.ResolvedAt
	nextResolvedReason := existing.ResolvedReason
	created := false

	switch existing.Status {
	case FindingStatusIgnored:
		nextStatus = FindingStatusIgnored
	case FindingStatusResolved:
		nextStatus = FindingStatusOpen
		nextResolvedAt = nil
		nextResolvedReason = ""
		created = true
	case FindingStatusAcknowledged:
		if existing.Category != f.Category || existing.Summary != f.Summary {
			nextStatus = FindingStatusOpen
			created = true
		}
	default:
		nextStatus = FindingStatusOpen
		nextResolvedAt = nil
		nextResolvedReason = ""
	}

	f.Status = nextStatus
	f.FirstSeenAt = existing.FirstSeenAt
	f.ResolvedAt = nextResolvedAt
	f.ResolvedReason = nextResolvedReason

	_, err = s.db.Exec(
		`UPDATE findings SET
			root = ?, category = ?, severity = ?, status = ?, summary = ?, details = ?,
			file_ext = ?, size_bytes = ?, duration_sec = ?, video_codec = ?, audio_codec = ?,
			last_seen_at = ?, last_run_id = ?, resolved_at = ?, resolved_reason = ?
		WHERE id = ?`,
		f.Root, f.Category, f.Severity, f.Status, f.Summary, f.Details,
		f.FileExt, f.SizeBytes, f.DurationSec, f.VideoCodec, f.AudioCodec,
		formatTime(f.LastSeenAt), f.LastRunID, formatNullTime(f.ResolvedAt), f.ResolvedReason,
		f.ID,
	)
	if err != nil {
		return false, Finding{}, err
	}
	return created, f, nil
}

func (s *Store) ResolveFindingByPath(path, reason string) (bool, *Finding, error) {
	id := FindingID(path)
	existing, err := s.GetFinding(id)
	if errors.Is(err, ErrNotFound) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if existing.Status != FindingStatusOpen && existing.Status != FindingStatusAcknowledged {
		return false, existing, nil
	}
	now := time.Now().UTC()
	_, err = s.db.Exec(
		`UPDATE findings SET status = ?, resolved_at = ?, resolved_reason = ? WHERE id = ?`,
		FindingStatusResolved, formatTime(now), reason, id,
	)
	if err != nil {
		return false, nil, err
	}
	existing.Status = FindingStatusResolved
	existing.ResolvedAt = &now
	existing.ResolvedReason = reason
	return true, existing, nil
}

func (s *Store) ListOpenAndAcknowledgedFindings() ([]Finding, error) {
	rows, err := s.db.Query(
		`SELECT id, path, root, category, severity, status, summary, details,
		        file_ext, size_bytes, duration_sec, video_codec, audio_codec,
		        first_seen_at, last_seen_at, last_run_id, resolved_at, resolved_reason
		 FROM findings
		 WHERE status IN (?, ?)`,
		FindingStatusOpen, FindingStatusAcknowledged,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

func pathMatchesScope(filePath, scope string) bool {
	cleanFile := filepath.Clean(filePath)
	cleanScope := filepath.Clean(scope)
	if cleanFile == cleanScope {
		return true
	}
	sep := string(filepath.Separator)
	if cleanScope == sep {
		return strings.HasPrefix(cleanFile, sep)
	}
	return strings.HasPrefix(cleanFile, cleanScope+sep)
}

func (s *Store) ResolveMissingFindings(scannedPaths []string, existingPaths map[string]struct{}) ([]Finding, error) {
	if len(scannedPaths) == 0 {
		return nil, nil
	}

	active, err := s.ListOpenAndAcknowledgedFindings()
	if err != nil {
		return nil, err
	}

	var missing []Finding
	for _, f := range active {
		if _, ok := existingPaths[f.Path]; ok {
			continue
		}
		inScope := false
		for _, sp := range scannedPaths {
			if pathMatchesScope(f.Path, sp) {
				inScope = true
				break
			}
		}
		if inScope {
			missing = append(missing, f)
		}
	}

	if len(missing) == 0 {
		return nil, nil
	}

	now := time.Now().UTC()
	nowStr := formatTime(now)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	for i := range missing {
		if _, err := tx.Exec(
			`UPDATE findings SET status = ?, resolved_at = ?, resolved_reason = 'removed' WHERE id = ?`,
			FindingStatusResolved, nowStr, missing[i].ID,
		); err != nil {
			return nil, err
		}
		missing[i].Status = FindingStatusResolved
		missing[i].ResolvedAt = &now
		missing[i].ResolvedReason = "removed"
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return missing, nil
}

func (s *Store) ListFindings(filter FindingFilter) (FindingPage, error) {
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 50
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}

	var clauses []string
	var args []any

	if filter.Status != "" && filter.Status != "all" {
		clauses = append(clauses, "status = ?")
		args = append(args, filter.Status)
	}
	if filter.Category != "" && filter.Category != "all" {
		clauses = append(clauses, "category = ?")
		args = append(args, filter.Category)
	}
	if filter.Root != "" {
		clauses = append(clauses, "root = ?")
		args = append(args, filter.Root)
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(path LIKE ? OR summary LIKE ? OR details LIKE ?)")
		args = append(args, like, like, like)
	}

	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}

	orderBy := "last_seen_at DESC"
	switch filter.Sort {
	case "lastSeenAt":
		orderBy = "last_seen_at ASC"
	case "-lastSeenAt":
		orderBy = "last_seen_at DESC"
	case "firstSeenAt":
		orderBy = "first_seen_at ASC"
	case "-firstSeenAt":
		orderBy = "first_seen_at DESC"
	case "path":
		orderBy = "path ASC"
	case "-path":
		orderBy = "path DESC"
	case "sizeBytes":
		orderBy = "size_bytes ASC"
	case "-sizeBytes":
		orderBy = "size_bytes DESC"
	case "category":
		orderBy = "category ASC, last_seen_at DESC"
	}

	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM findings `+where, args...).Scan(&total); err != nil {
		return FindingPage{}, err
	}

	queryArgs := append(append([]any{}, args...), filter.Limit, filter.Offset)
	rows, err := s.db.Query(
		`SELECT id, path, root, category, severity, status, summary, details,
		        file_ext, size_bytes, duration_sec, video_codec, audio_codec,
		        first_seen_at, last_seen_at, last_run_id, resolved_at, resolved_reason
		 FROM findings `+where+` ORDER BY `+orderBy+` LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return FindingPage{}, err
	}
	defer rows.Close()

	items := make([]Finding, 0)
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return FindingPage{}, err
		}
		items = append(items, *f)
	}
	if err := rows.Err(); err != nil {
		return FindingPage{}, err
	}
	return FindingPage{
		Items:  items,
		Total:  total,
		Limit:  filter.Limit,
		Offset: filter.Offset,
	}, nil
}

func (s *Store) GetFinding(id string) (*Finding, error) {
	row := s.db.QueryRow(
		`SELECT id, path, root, category, severity, status, summary, details,
		        file_ext, size_bytes, duration_sec, video_codec, audio_codec,
		        first_seen_at, last_seen_at, last_run_id, resolved_at, resolved_reason
		 FROM findings WHERE id = ?`,
		id,
	)
	f, err := scanFinding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s *Store) UpdateFindingStatus(id, status string) (*Finding, error) {
	switch status {
	case FindingStatusOpen, FindingStatusAcknowledged, FindingStatusIgnored, FindingStatusResolved:
	default:
		return nil, fmt.Errorf("invalid finding status: %s", status)
	}

	var res sql.Result
	var err error
	if status == FindingStatusResolved {
		now := formatTime(time.Now().UTC())
		res, err = s.db.Exec(
			`UPDATE findings SET status = ?, resolved_at = ?, resolved_reason = 'manual' WHERE id = ?`,
			status, now, id,
		)
	} else {
		res, err = s.db.Exec(
			`UPDATE findings SET status = ?, resolved_at = NULL, resolved_reason = '' WHERE id = ?`,
			status, id,
		)
	}
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, ErrNotFound
	}
	return s.GetFinding(id)
}

func (s *Store) DeleteFinding(id string) error {
	res, err := s.db.Exec(`DELETE FROM findings WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CountOpenFindings() (FindingCounts, error) {
	var counts FindingCounts
	rows, err := s.db.Query(
		`SELECT category, COUNT(*) FROM findings WHERE status = ? GROUP BY category`,
		FindingStatusOpen,
	)
	if err != nil {
		return counts, err
	}
	defer rows.Close()
	for rows.Next() {
		var cat string
		var cnt int64
		if err := rows.Scan(&cat, &cnt); err != nil {
			return counts, err
		}
		counts.Total += cnt
		switch cat {
		case FindingCategoryCorrupt:
			counts.Corrupt = cnt
		case FindingCategorySuspect:
			counts.Suspect = cnt
		case FindingCategoryPolicy:
			counts.Policy = cnt
		case FindingCategoryUnrecognized:
			counts.Unrecognized = cnt
		case FindingCategoryPermission:
			counts.Permission = cnt
		}
	}
	return counts, rows.Err()
}

func (s *Store) AppendEvent(evtType, runID string, payload any) (EventRecord, error) {
	now := time.Now().UTC()
	var raw []byte
	var err error
	if payload == nil {
		raw = []byte("{}")
	} else {
		raw, err = json.Marshal(payload)
		if err != nil {
			return EventRecord{}, err
		}
	}
	res, err := s.db.Exec(
		`INSERT INTO events (type, run_id, timestamp, payload) VALUES (?, ?, ?, ?)`,
		evtType, runID, formatTime(now), string(raw),
	)
	if err != nil {
		return EventRecord{}, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return EventRecord{}, err
	}
	if s.eventWrites.Add(1)%eventPruneEvery == 0 {
		_, _ = s.db.Exec(
			`DELETE FROM events WHERE seq NOT IN (SELECT seq FROM events ORDER BY seq DESC LIMIT ?)`,
			maxEventsStored,
		)
	}
	return EventRecord{
		Seq:       seq,
		Type:      evtType,
		RunID:     runID,
		Timestamp: now,
		Payload:   json.RawMessage(raw),
	}, nil
}

func (s *Store) ListEventsSince(sinceSeq int64, limit int, types []string) ([]EventRecord, int64, bool, int64, int64, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}

	var minNull, maxNull sql.NullInt64
	if err := s.db.QueryRow(`SELECT MIN(seq), MAX(seq) FROM events`).Scan(&minNull, &maxNull); err != nil {
		return nil, sinceSeq, false, 0, 0, err
	}
	oldestSeq := minNull.Int64
	latestSeq := maxNull.Int64

	if !maxNull.Valid {
		return []EventRecord{}, 0, false, 0, 0, nil
	}

	args := []any{sinceSeq}
	query := `SELECT seq, type, run_id, timestamp, payload FROM events WHERE seq > ?`
	if len(types) > 0 {
		placeholders := strings.Repeat("?,", len(types))
		placeholders = placeholders[:len(placeholders)-1]
		query += ` AND type IN (` + placeholders + `)`
		for _, t := range types {
			args = append(args, t)
		}
	}
	query += ` ORDER BY seq ASC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, sinceSeq, false, oldestSeq, latestSeq, err
	}
	defer rows.Close()

	items := make([]EventRecord, 0)
	for rows.Next() {
		var e EventRecord
		var ts, payloadStr string
		if err := rows.Scan(&e.Seq, &e.Type, &e.RunID, &ts, &payloadStr); err != nil {
			return nil, sinceSeq, false, oldestSeq, latestSeq, err
		}
		e.Timestamp = parseTime(ts)
		e.Payload = json.RawMessage(payloadStr)
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		return nil, sinceSeq, false, oldestSeq, latestSeq, err
	}

	hasMore := false
	if len(items) > limit {
		hasMore = true
		items = items[:limit]
	}

	nextCursor := sinceSeq
	if len(items) > 0 {
		nextCursor = items[len(items)-1].Seq
	} else if !hasMore && latestSeq > nextCursor {
		// Filtered out intermediate events; advance cursor to latest observed seq.
		nextCursor = latestSeq
	}

	return items, nextCursor, hasMore, oldestSeq, latestSeq, nil
}

func (s *Store) GetLibraryStats() (*LibraryStats, error) {
	stats := &LibraryStats{
		ByRoot:       []RootStat{},
		ByMediaType:  []NameCount{},
		ByVideoCodec: []NameCount{},
		ByAudioCodec: []NameCount{},
		ByResolution: []NameCount{},
	}

	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM files`).Scan(&stats.TotalFiles, &stats.TotalBytes); err != nil {
		return nil, err
	}

	// Open findings per root
	openByRoot := map[string]int64{}
	fRows, err := s.db.Query(`SELECT root, COUNT(*) FROM findings WHERE status = ? GROUP BY root`, FindingStatusOpen)
	if err != nil {
		return nil, err
	}
	for fRows.Next() {
		var root string
		var cnt int64
		if err := fRows.Scan(&root, &cnt); err != nil {
			_ = fRows.Close()
			return nil, err
		}
		openByRoot[root] = cnt
	}
	_ = fRows.Close()

	// Files per root
	rRows, err := s.db.Query(`SELECT root, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM files GROUP BY root ORDER BY COUNT(*) DESC`)
	if err != nil {
		return nil, err
	}
	seenRoots := map[string]bool{}
	for rRows.Next() {
		var rs RootStat
		if err := rRows.Scan(&rs.Root, &rs.Files, &rs.Bytes); err != nil {
			_ = rRows.Close()
			return nil, err
		}
		rs.OpenFindings = openByRoot[rs.Root]
		seenRoots[rs.Root] = true
		stats.ByRoot = append(stats.ByRoot, rs)
	}
	_ = rRows.Close()
	for root, cnt := range openByRoot {
		if !seenRoots[root] {
			stats.ByRoot = append(stats.ByRoot, RootStat{Root: root, OpenFindings: cnt})
		}
	}

	var queryErr error
	stats.ByMediaType, queryErr = s.groupCounts(
		`SELECT CASE WHEN media_type = '' THEN 'unknown' ELSE media_type END, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM files GROUP BY 1 ORDER BY 2 DESC LIMIT 12`,
	)
	if queryErr != nil {
		return nil, queryErr
	}
	stats.ByVideoCodec, queryErr = s.groupCounts(
		`SELECT video_codec, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM files WHERE video_codec != '' GROUP BY video_codec ORDER BY 2 DESC LIMIT 12`,
	)
	if queryErr != nil {
		return nil, queryErr
	}
	stats.ByAudioCodec, queryErr = s.groupCounts(
		`SELECT audio_codec, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM files WHERE audio_codec != '' GROUP BY audio_codec ORDER BY 2 DESC LIMIT 12`,
	)
	if queryErr != nil {
		return nil, queryErr
	}
	stats.ByResolution, queryErr = s.groupCounts(
		`SELECT CASE
			WHEN height >= 2000 THEN '4K'
			WHEN height >= 1000 THEN '1080p'
			WHEN height >= 700 THEN '720p'
			WHEN height >= 400 THEN '480p'
			WHEN height > 0 THEN 'SD'
			ELSE 'none'
		END AS res, COUNT(*), COALESCE(SUM(size_bytes), 0)
		FROM files WHERE media_type = 'Video' GROUP BY res ORDER BY 2 DESC`,
	)
	if queryErr != nil {
		return nil, queryErr
	}

	return stats, nil
}

func (s *Store) groupCounts(query string) ([]NameCount, error) {
	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]NameCount, 0)
	for rows.Next() {
		var nc NameCount
		if err := rows.Scan(&nc.Name, &nc.Count, &nc.Bytes); err != nil {
			return nil, err
		}
		out = append(out, nc)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanRun(row scanner) (*RunRecord, error) {
	var r RunRecord
	var readonlyInt int
	var pathsJSON, invJSON, cntJSON, rootsJSON string
	var startedStr string
	var invDoneNull, finishedNull sql.NullString

	if err := row.Scan(
		&r.ID, &r.Trigger, &r.Status, &readonlyInt, &pathsJSON, &startedStr,
		&invDoneNull, &finishedNull, &r.DurationMs,
		&invJSON, &cntJSON, &rootsJSON, &r.Error,
	); err != nil {
		return nil, err
	}

	r.ReadOnly = readonlyInt != 0
	r.StartedAt = parseTime(startedStr)
	r.InventoryDoneAt = parseNullTime(invDoneNull)
	r.FinishedAt = parseNullTime(finishedNull)
	_ = json.Unmarshal([]byte(pathsJSON), &r.Paths)
	_ = json.Unmarshal([]byte(invJSON), &r.Inventory)
	_ = json.Unmarshal([]byte(cntJSON), &r.Counters)
	_ = json.Unmarshal([]byte(rootsJSON), &r.Roots)
	if r.Paths == nil {
		r.Paths = []string{}
	}
	if r.Roots == nil {
		r.Roots = []RootSummary{}
	}
	return &r, nil
}

func scanFinding(row scanner) (*Finding, error) {
	var f Finding
	var firstStr, lastStr string
	var resolvedNull sql.NullString

	if err := row.Scan(
		&f.ID, &f.Path, &f.Root, &f.Category, &f.Severity, &f.Status,
		&f.Summary, &f.Details, &f.FileExt, &f.SizeBytes, &f.DurationSec,
		&f.VideoCodec, &f.AudioCodec, &firstStr, &lastStr, &f.LastRunID,
		&resolvedNull, &f.ResolvedReason,
	); err != nil {
		return nil, err
	}
	f.FirstSeenAt = parseTime(firstStr)
	f.LastSeenAt = parseTime(lastStr)
	f.ResolvedAt = parseNullTime(resolvedNull)
	return &f, nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func formatNullTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return formatTime(*t)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func parseNullTime(n sql.NullString) *time.Time {
	if !n.Valid || n.String == "" {
		return nil
	}
	t := parseTime(n.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilRoots(r []RootSummary) []RootSummary {
	if r == nil {
		return []RootSummary{}
	}
	return r
}
