# checkrr fork — Architecture, UI, Scan Progress & OpenClaw API Spec

Status: **Revised proposal (v2)** · Target: MGenius-home/checkrr fork · Base commit: `c840ad7`

---

## 1. Core Principles & Goals

1. **Strictly a checker, never a do-er (read-only on media).**
   - checkrr **never** deletes, moves, renames, or modifies any media file on disk.
   - Direct `*arr` mutations (file deletion, blocklisting, re-search) are **disabled by default** via a hard safety gate (`checkrr.readonly: true`, `arr.enabled: false`). In Docker, media mounts can safely be `:ro`.
   - checkrr's job is to **inspect, classify, record, and report**. You—or OpenClaw—decide what action to take.
2. **Keep the battle-tested detection engine in Go.**
   - Preserve the core file-checking logic in `check/` (magic bytes + QuickTime/MPEG-TS matchers, `ffprobe`, `ffmpeg-quick` sampling, `ffmpeg-full` decode, hwaccel mismatch software fallback, timeout vs. corruption distinction, `imohash`).
3. **Two-phase scan with real progress & live details.**
   - Phase 1 inventories every file across configured `checkpath` roots so total counts and bytes are known up front.
   - Phase 2 scans files with accurate % progress, separate-rate ETA, per-root breakdown, live "currently doing" stage/sub-progress (including streaming `ffmpeg` progress), recent outcomes, and clean cancellation.
4. **Modern, focused UI.**
   - Replace the clunky charts/grid with a fast, live-updating dashboard focused on *"is it running, what is it doing right now, and what needs attention?"*
5. **First-class OpenClaw / agent integration.**
   - Versioned, API-key-authenticated `/api/v1/*` REST API with a single-call `/summary`, durable cursor-based `/events?since=<id>`, targeted scans, an in-repo OpenClaw `SKILL.md`, and optional embedded MCP endpoint.

---

## 2. Backend Fixes Incorporated from Code Review

Every issue found in the upstream codebase is addressed by design:

| # | Upstream issue | Fix in this spec |
|---|---|---|
| B1 | Single-pass `WalkDir` — no file total or % | Two-phase scan: Inventory → Scan |
| B2 | Unsynchronized `Running bool` race | Atomic/mutex run guard + single active run (`409 scan_running`) |
| B3 | `Stats.Write` fsyncs DB on every counter increment | In-memory `ScanState`, flushed periodically (every 5s) + on finish |
| B4 | `deleteBadFiles` deletes by slice index (`files[v-1]`) | Stable finding IDs (DB primary key / SHA-256 prefix) |
| B5 | HTTP handlers call `Logger.Fatal` on DB errors | Structured JSON errors (`500`/`4xx`), never crash the daemon |
| B6 | Zero auth on any endpoint (including `POST /api/run`) | `X-Api-Key` (full + read-only key) enforced across **all** `/api/*` and `/mcp` when set; separate `bypasscidrs` (not conflated with `trustedproxies`) |
| B7 | Webserver uses package globals + dead `fileInfo` channel | Dependency-injected `Server` struct, remove dead channels |
| B8 | `/api/schedule` returns Go `time.String()` | ISO-8601 UTC timestamps everywhere |
| B9 | No cancellation; `SIGTERM` calls `os.Exit(0)` immediately | Cancellable `context.Context` piped into walk, `ffprobe`, `ffmpeg`, and signal handler |
| B10 | Bad files never clear when fixed or removed | Auto-resolve findings when a file passes recheck/next scan or disappears |
| B11 | `runFFmpeg` buffers stdout until exit; `ffprobe` runs twice per file | Stream `-progress pipe:1` live via `StdoutPipe`; reuse probed duration |

---

## 3. Read-Only Safety & Findings Model

### 3.1 Safety guarantees
- `checkrr.readonly: true` (default `true`):
  - All `*arr` write operations (`RemoveFile`, `Blocklist`, `Rescan`, `Search`) are hard-blocked.
  - `arr.enabled: false` (default `false`): skips connecting to Sonarr/Radarr/Lidarr completely. (If a user ever opts into `arr.enabled: true` with `readonly: true`, checkrr could at most use `*arr` for read-only metadata/health, never mutations.)
  - No code path in checkrr ever deletes or alters files under `checkpath`.

### 3.2 Structured Findings (replacing flat "Bad Files")
Instead of funneling every failure through `deleteFile()` into one flat bucket, every detected problem becomes a **Finding** with clear classification and lifecycle:

- **Categories (`category`):**
  - `corrupt` — `ffprobe` or `ffmpeg` decode failure
  - `suspect` — `ffmpeg-quick` seek anomaly or decoded duration shorter than stated runtime
  - `policy` — codec / audio language / subtitle / missing-audio rule match (file isn't corrupt, just fails configured policy)
  - `unrecognized` — unknown binary/non-media file
  - `permission` — unreadable file or directory
- **Severity (`severity`):** `error` (`corrupt`, `permission`), `warning` (`suspect`, `policy`, `unrecognized`)
- **Lifecycle (`status`):**
  - `open` — active issue
  - `acknowledged` — seen by user/agent, kept for reference
  - `ignored` — permanently muted for this file path (no YAML edit required)
  - `resolved` — automatically set when a subsequent scan/recheck passes (`resolvedReason: "fixed"`) or the file is removed (`resolvedReason: "removed"`)
- **Metadata stored per finding:** `id`, `path`, `root`, `category`, `severity`, `status`, `summary` (1-line), `details` (full untruncated ffmpeg/ffprobe stderr), `fileExt`, `sizeBytes`, `durationSec`, `videoCodec`, `audioCodec`, `firstSeenAt`, `lastSeenAt`, `lastRunId`, `resolvedAt`, `resolvedReason`.

---

## 4. Two-Phase Scan Engine & Progress

### 4.1 Lifecycle state machine

```mermaid
stateDiagram-v2
    [*] --> idle
    idle --> starting: cron / UI / API trigger
    starting --> inventorying: config & connections ready
    inventorying --> scanning: file list built
    scanning --> finishing: inventory complete
    inventorying --> cancelling: cancel / SIGTERM
    scanning --> cancelling: cancel / SIGTERM
    cancelling --> finishing: active ffmpeg stopped
    finishing --> idle: run saved, notifications flushed
```

### 4.2 Phase 1 — Inventory
- Walk each configured `checkpath` root (or validated subset on a scoped scan) applying existing ignore rules (`ignoreexts`, `ignorehidden`, `ignorepaths`, permission reporting).
- Collect compact in-memory items: `{Path string, Root string, Size int64, Known bool}` (~100–120 bytes/file; 500k files ≈ 60 MB RAM; no BoltDB spilling complexity).
- Check `Known` (whether a stored `imohash` exists in DB) in batches (e.g., 1,000 paths per read transaction) rather than per-file transactions or one long-held walk transaction.
- Live progress during inventory: `filesFound`, `bytesFound`, `dirsWalked`, `currentRoot`, `currentDir`, plus per-root counts. UI renders an indeterminate progress bar with live counts.

### 4.3 Phase 2 — Scan
- Iterate the inventory and run the existing check pipeline (`processFile(ctx, item)`), reusing `item.Size` (no redundant `os.Stat`).
- Files that disappeared between inventory and scan are counted as `vanished` and skipped (not flagged as corrupt).
- Previously open findings whose files now pass (or vanished) are automatically transitioned to `resolved`.
- **Progress metrics:**
  - `percent` = `processed / total` (primary bar)
  - `bytesPercent` = `bytesProcessed / totalBytes` (secondary indicator)
  - Per-root progress breakdown (`roots: [{path, total, processed, bad, suspect}]`)
  - **Dual-class ETA:** maintain separate EWMA throughput rates for `known` files (fast `imohash` comparison, ~ms/file) and `deep` files (`ffprobe`/`ffmpeg`, bytes/sec). Show `"calculating"` until ≥10 samples exist for a class.
- **Per-file live stage tracking ("Currently Doing"):**

| Stage | Detail shown | Sub-progress |
|---|---|---|
| `hash-compare` | comparing `imohash` against DB | — |
| `detect` | file signature / `ffprobe` fallback | — |
| `ffprobe` | inspecting container & streams | — |
| `ffmpeg-quick` | window `i / n` at timecode `HH:MM:SS` | `i / n` |
| `ffmpeg-full` | decoding at `3.4x` (`00:24:10 / 01:42:00`) | `out_time / duration` via live `StdoutPipe` |
| `hwaccel-verify` | software re-decode after GPU error | `out_time / duration` |

- `current` is modeled as an array (`[]ActiveJob`) so future parallel workers (`checkrr.workers`, default `1`) fit with zero API changes.
- Reuse the duration already parsed by `ffprobe` when running `ffmpeg-quick` / `ffmpeg-full` instead of invoking `ffprobe` a second time.

### 4.4 Live State, Logs & Graceful Shutdown
- `progress.ScanState` lives in memory guarded by `sync.RWMutex` and served via `Snapshot()`.
- `Recent` ring buffer holds the last 50 completed files (`{path, outcome, category, reason, durationMs, finishedAt}`).
- Progress log line emitted every `checkrr.progresslog` % (default 5%) or every 60s.
- A lightweight `logrus.Hook` forwards `Warn`+ log entries to the SSE live stream without modifying existing `c.Logger` calls.
- `SIGINT`/`SIGTERM` cancels the active scan context (terminating any child `ffmpeg`/`ffprobe` immediately via `exec.CommandContext`), flushes final state, and exits cleanly. On startup, any run still marked `running` in DB (from `SIGKILL`/OOM) is marked `interrupted`.

---

## 5. Storage Layer

- **Recommended upgrade: Pure-Go SQLite (`modernc.org/sqlite`, WAL mode, zero CGO)** replacing BoltDB for all new data (with automatic one-time migration of hashes + bad files from an existing BoltDB `checkrr.db` if present).
  - Single static binary & Docker build stay intact.
  - Native indexed filtering/search/sorting/pagination for findings and run history.
  - **Durable, monotonic event log** (`events` table with `INTEGER PRIMARY KEY AUTOINCREMENT`)—solves OpenClaw polling across restarts with zero cursor loss.
  - Stores **media stream metadata** (codec, resolution, container, duration, size) captured for free during `ffprobe`, enabling library-health queries and real charts.
- *(Fallback if sticking with BoltDB: separate buckets `Checkrr-runs`, `Checkrr-findings`, `Checkrr-events` with persisted monotonic `seq`, and in-memory filtering.)*

---

## 6. OpenClaw & Automation Connectors (`/api/v1` + MCP)

### 6.1 Auth & Security
- Config:
  - `webserver.apikey`: full access (GET/POST/PATCH/DELETE).
  - `webserver.apikey_readonly`: GET-only access (ideal default for OpenClaw).
  - `webserver.auth.bypasscidrs`: explicit list of client CIDRs (e.g. `127.0.0.1/32`, `192.168.1.0/24`) exempt from API key checks after `trustedproxies` resolves `ClientIP()`. Never conflated with `trustedproxies`.
- When an API key is configured, it protects **all** `/api/*` and `/mcp` routes (no unauthenticated legacy backdoor). Only `GET /api/v1/health` is public.
- Auth header: `X-Api-Key: <key>` (or `Authorization: Bearer <key>`). Avoid `?apikey=` in query strings so keys aren't leaked into HTTP logs; the UI uses `fetch()` streaming with headers for SSE.

### 6.2 REST Endpoints (`/api/v1`)

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/v1/health` | `{status, version, uptimeSec, readonly}` (no auth) |
| `GET` | `/api/v1/status` | Full in-memory `ScanState` snapshot + `nextRunAt` + `lastRun` (supports `ETag` / `If-None-Match`) |
| `GET` | `/api/v1/summary?includeFindings=5` | **Single-call agent digest** (see 6.3) |
| `GET` | `/api/v1/events?since=<id>&limit=200&types=finding.created,run.finished` | **Durable cursor polling** of notable events (persisted; survives restarts). Returns `{events, nextCursor, hasMore}`. |
| `GET` | `/api/v1/stream` | Live SSE stream (2s progress snapshots while scanning + real-time stage/recent/log events for the UI) |
| `POST` | `/api/v1/scans` | Trigger scan → `202 {runId}` or `409 scan_running`. Optional `{paths:[...]}` strictly validated to be inside configured `checkpath` roots. |
| `DELETE` | `/api/v1/scans/current` | Cancel active scan → `202` |
| `GET` | `/api/v1/runs?limit=20&before=<id>` | Paginated scan run history |
| `GET` | `/api/v1/runs/{id}` | Single run details + counts + linked findings |
| `GET` | `/api/v1/findings?status=open&category=&root=&q=&sort=-lastSeenAt&limit=50&offset=0` | Filtered/paginated findings (replaces `/api/files/bad`) |
| `GET` | `/api/v1/findings/{id}` | Single finding with full untruncated `details` |
| `PATCH` | `/api/v1/findings/{id}` | Update status (`acknowledged`, `ignored`, `open`) |
| `DELETE` | `/api/v1/findings/{id}` | Dismiss record from DB (never touches file on disk) |
| `POST` | `/api/v1/findings/{id}/recheck` | Re-run check on this single file (`409 scan_running` if a scan is active; auto-resolves if it now passes) |
| `GET` | `/api/v1/library/stats` | *(with SQLite)* Codec, container, resolution, and per-root size/health breakdown |
| `GET` | `/api/v1/system` | Version, uptime, `readonly` flag, check settings (secrets masked), notifier & arr status (lazy-probed with 60s cache) |

*(Optional legacy compatibility: keep read-only `GET /api/stats/current` and `GET /api/schedule` behind the same auth if external widgets like Homepage/Homarr depend on them; otherwise clean break.)*

### 6.3 `/api/v1/summary` (designed for OpenClaw)
```json
{
  "state": "scanning",
  "readonly": true,
  "headline": "Scanning /media/tv: 42% (20,113 of 48,213 files), ETA 1h 12m. 2 corrupt, 1 suspect so far.",
  "progress": {
    "percent": 41.7,
    "bytesPercent": 43.8,
    "processed": 20113,
    "total": 48213,
    "etaSec": 4320,
    "currentRoot": "/media/tv"
  },
  "current": [
    {
      "path": "/media/tv/Show/S01E03.mkv",
      "stage": "ffmpeg-full",
      "stageDetail": "decoding 3.4x (00:24:10 / 00:42:00)",
      "stagePercent": 57.5
    }
  ],
  "thisRun": { "corrupt": 2, "suspect": 1, "policy": 0, "permission": 0, "vanished": 3 },
  "openFindings": { "total": 7, "corrupt": 3, "suspect": 2, "policy": 2, "permission": 0 },
  "recentFindings": [
    { "id": "a1b2c3d4e5f6", "category": "corrupt", "path": "/media/movies/Film.mkv", "summary": "ffmpeg: Invalid NAL unit size" }
  ],
  "lastCompletedRun": { "id": "01JH...", "status": "completed", "finishedAt": "2026-12-28T03:41:00Z", "durationMs": 4512000, "newFindings": 1 },
  "nextRunAt": "2026-12-30T03:00:00Z",
  "attention": []
}
```

### 6.4 OpenClaw Skill & Optional MCP
- **Phase 2 (`integrations/openclaw/checkrr/SKILL.md`):** Ships in-repo with exact `curl` commands and the recommended polling loop:
  1. Poll `GET /api/v1/events?since=<cursor>&types=finding.created,run.finished,run.cancelled` on schedule.
  2. Persist `nextCursor`. On new events (or when asked *"how is checkrr?"*), fetch `GET /api/v1/summary`.
- **Phase 4 (Optional MCP):** `webserver.mcp.enabled: true` serves Streamable HTTP MCP at `<baseurl>mcp` using thin wrappers over the same service layer (`get_summary`, `get_status`, `list_findings`, `get_finding`, `list_runs`, `get_events_since`, plus write tools gated by `webserver.mcp.allowwrite: false`).

---

## 7. UI Redesign (3 Focused Views)

- **Stack:** Vite + React + **TypeScript** + **Tailwind CSS** (lightweight primitives, dropping heavy MUI v5 / `@mui/x-data-grid`), embedded into the Go binary via `go:embed`. Dark mode default with light toggle.
- **Live transport:** Single `fetch()` SSE stream to `/api/v1/stream` while tab is visible (with `X-Api-Key` header), falling back to polling `/api/v1/status` every 3s while active / 30s while idle.
- **Views:**
  1. **Dashboard (`/`)**
     - Top status bar: state pill (`Idle` / `Inventorying` / `Scanning`), `Read-Only` badge, next scheduled run, `Run Now` (with optional root selector) / `Cancel`.
     - **Scan Progress card:** determinate bar (% + files + bytes + speed + ETA) during scan; indeterminate bar with live file/dir counter during inventory; Last Run summary when idle. Expandable per-root progress strip.
     - **Split Live Details box:**
       - *Currently doing:* active file path, stage badge, live sub-progress bar (e.g. `ffmpeg-full 57% · 3.4x`), file size, elapsed time.
       - *Recent activity:* scrolling feed of last 50 checked files with status icon, outcome, and duration (plus a tab toggle for live Warn/Error logs).
     - **KPI row:** Checked, Hash OK, Deep Checked, Corrupt, Suspect, Policy/Other.
  2. **Findings (`/findings`)**
     - Fast searchable/filterable table (status tabs: *Open*, *Acknowledged*, *Ignored*, *Resolved*; filter by category and root).
     - Clicking any row opens a **detail drawer**: full untruncated monospace `ffprobe`/`ffmpeg` error (with copy button), file metadata (size, codecs, duration, first/last seen), and actions: *Recheck Now*, *Acknowledge*, *Ignore File*, *Dismiss Record*, *Copy Path*.
  3. **History & System (`/history`, `/system` or tabbed)**
     - Run history table (trigger, status, duration, files checked, new findings) + clean dual charts (run duration & findings per run—no 10-series single-axis mess).
     - Library health overview (codec/root breakdown if SQLite is enabled).
     - System info: version, uptime, `Read-Only Mode` status, active check config (secrets masked), and copyable **OpenClaw API / MCP setup snippet**.

---

## 8. Config Additions

```yaml
checkrr:
  readonly: true             # hard safety lock: never delete files or trigger *arr writes
  workers: 1                 # reserved for future parallel deep checks
  progresslog: 5             # log progress every N% (0 = off)
  database: ./checkrr.db     # SQLite DB (auto-migrates legacy BoltDB on first run)

arr:
  enabled: false             # master switch to disable all *arr connections

webserver:
  apikey: ""                 # full access key (protects all /api/* and /mcp when set)
  apikey_readonly: ""        # GET-only key (recommended for OpenClaw)
  auth:
    bypasscidrs: []          # explicit client CIDRs exempt from key auth (e.g. ["127.0.0.1/32"])
  history:
    keep: 200
  mcp:
    enabled: false
    allowwrite: false
```

---

## 9. Phased Delivery Plan

| Phase | Scope | Usable milestone |
|---|---|---|
| **P1 Engine & Safety** | `readonly: true` / `arr.enabled: false`, split `check/` into inventory + scan, live `ffmpeg` progress streaming, `ScanState`, dual-class ETA, run lock, `SIGTERM` & cancel support, SQLite store + BoltDB migration, structured findings + auto-resolution | Safe read-only CLI/daemon with progress logging & rich DB |
| **P2 API & OpenClaw** | `/api/v1/*`, API key + `apikey_readonly` + `bypasscidrs`, `/summary`, durable `/events?since=`, SSE `/stream`, scoped scans, single-file `recheck`, `SKILL.md` | **OpenClaw can poll & query checkrr immediately** |
| **P3 Web UI** | TypeScript + React + Tailwind SPA (Dashboard with progress & details box, Findings + drawer, History & System) embedded in Go | Complete redesigned Web UI |
| **P4 Extras** | Embedded MCP endpoint (`/mcp`), optional webhook progress/summary events, `/metrics` | Native MCP & Prometheus support |
| **P5 Hardening** | Unit/integration tests (inventory, ETA, state machine, API auth, path confinement, SQLite migration), Dockerfile `:ro` docs | Production-ready fork |
