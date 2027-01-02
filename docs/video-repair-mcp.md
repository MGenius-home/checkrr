# `video-repair` MCP — Design Spec & Orchestrator Guide (v2)

**Service:** `video-repair` (Docker container on VM 104 `Mediaserver`, `192.168.2.35`)
**MCP Endpoint (LAN-only):** `http://192.168.2.35:8120/mcp` (Streamable HTTP, fail-closed Bearer token auth)
**T3 Code Registration:** Registered as MCP server **`video-repair`** (enabled, 19 tools)
**Healthcheck:** `GET http://192.168.2.35:8120/health`

---

## 1. Architecture & Division of Responsibility

`Mediaserver` (VM 104), `Mediahound` (VM 105), and `MGSERVER19` (VM 101) share Proxmox bridge **`vmbr0`** (`queues=4` VirtIO, ~8.4 Gbps VM-to-VM in host RAM).

```text
CheckerV2 findings (http://192.168.2.34:9135/api/v1/findings)
  → T3 Orchestrator selects finding & recipe
  → video-repair MCP Phase 1: stage → repair → verify (+ bounded lossless TS norm if needed)
  → T3 reviews validation report, recommendation, reason_codes & requires_user_approval
  → commit_replace (archive original FIRST → atomic .new install) OR discard_job
  → if needs_replacement: T3 handles Prowlarr/SABnzbd download/install (& optional verify_file)
```

| Role | Owner | Responsibilities |
|---|---|---|
| **T3 Orchestrator** | Brain & Policy | Selects findings, picks recipes/overrides, reviews reports, enforces user approval boundaries, manages Prowlarr/SABnzbd replacements, keeps findings open until resolved. |
| **`video-repair` MCP** | Execution & Validation | Stages copies, runs recipes or DVD-to-MKV conversions, runs strict scanner-equivalent Verification Gate, reports structured recommendations, archives originals before install, atomically installs approved results. |
| **MCP Never Does** | Hard Boundary | Never downloads replacements, never marks failed findings resolved, never auto-escalates to destructive re-encodes, never commits non-scanner-clean output without explicit override. |

### Storage & Mount Topology

| Container Path | Host / Network Backing | Purpose |
|---|---|---|
| `/media/tvshows` | `//192.168.2.30/TV Shows` (RW) | TV library |
| `/media/movies` | `//192.168.2.30/Movies` (RW) | Movie library |
| `/media/emby-movies` | `//192.168.2.30/Company/emby/movies` (RW) | Emby movies |
| `/media/emby-tvshows` | `//192.168.2.30/Company/emby/tvshows` (RW) | Emby TV |
| `/media/moviesauto` | `//192.168.2.30/Movieauto` (RW) | Auto movies |
| `/media/homevideos` | `//192.168.2.30/Home Videos` (RW) | Home videos |
| `/media/livetv` | `//192.168.2.30/DVRFiles` (RW) | Live TV / DVR |
| `/media/music` | `//192.168.2.30/Music/Mymusic/Apple Lossless` (RW) | Music |
| `/staging` | `//192.168.2.34/share` → `repair-staging/` (`Mediahound` Working SSD, ~222 GB free) | Isolated per-job staging (`/staging/<job_id>/`) |
| `/archive` | `//192.168.2.30/Mediaworking/repair-archive` (`MGSERVER19`, ~33 TB free) | Quarantined originals + `meta.json` |
| `/data` | `/home/michael/docker/video-repair/data` (local SSD) | SQLite `jobs.db` + append-only `ledger.jsonl` |

> **Path Security:** Always pass logical **`/media/...`** paths. Realpaths (symlink-resolved), archive IDs, DVD output filenames, and `custom` recipe arguments are strictly confined to their allowed roots.

---

## 2. Clean-to-Scanner Gate & Bounded Timestamp Normalization

A file is eligible for `ready_to_commit` **only** when:
1. `ffprobe -v error` succeeds with 0 errors.
2. Full CPU software decode (`ffmpeg -v error -hwaccel none -i <output> -f null -`, matching CheckerV2) produces **0 total stderr lines** and decodes the full timeline without early stop.
3. 4 MiB zero-block scan passes (`zero_bytes == 0`).
4. Recipe-specific duration, per-stream audio drift, video packet MD5, and track property/metadata checks pass.

### Bounded Lossless Timestamp Normalization
If a candidate passes duration, per-stream audio drift, zero-block scan, stream preservation, video MD5, and has **0 real video/audio/unclassified decode errors** — failing **strictly** on `[null @ ...] non monotonically increasing dts` warnings — the worker automatically runs bounded lossless normalization passes:
0. **Plain `mkvmerge` (MKV targets):** Runs `mkvmerge [--no-chapters]` directly (cleanly handles HandBrake VFR/pulldown streams like 240fps `Maleficent` with 0 nudges).
1. **CFR streams** (`avg_frame_rate ≈ r_frame_rate` within 0.5%): `mkvmerge [--no-chapters] --default-duration <v_tid>:<fps>p` (remuxing back to `.mp4`/`.m4v` via `-f mp4` while copying original audio + subtitles straight from the staged source so QuickTime `mov_text` tracks are never dropped).
2. **VFR streams:** `mkvextract timestamps_v2` → surgically nudges *only* sub-threshold colliding frames (0.000s A/V drift across the rest of the movie) → `mkvmerge --timestamps` (remuxing back to `.mp4`/`.m4v` with `-f mp4` preserving original audio + subtitles).
3. **Automatic `.mkv` container fallback (MP4/M4V targets):** If CFR and VFR-nudge still leave MP4/M4V DTS warnings (e.g. 240fps HandBrake VFR pulldown), automatically runs direct `mkvmerge [--no-chapters]` into `.mkv` and verifies it through the full Verification Gate. Only promotes to `.mkv` (`extension_changed: true`, `container_switched_to: ".mkv"`) if scanner errors drop to **0**. *(Opt out with `overrides: {"disable_mkv_fallback": true}`.)*
4. Re-runs the full Verification Gate (exact video MD5 + scanner-equivalent decode). Promotes to `ready_to_commit` **only** if scanner errors drop to **0**. Otherwise returns `status: "failed_validation"`, `recommendation: "needs_timestamp_fix"`, `reason_codes: ["timestamp_warnings"]`. *(Disable all normalization via `overrides: {"disable_timestamp_normalization": true}`.)*

### Container-Aware Subtitle & Muxer Handling
- **`.m4v` / `.mp4` targets:** Always passes `-f mp4 -movflags +faststart` (never FFmpeg's legacy `ipod` muxer), preserving both `dvd_subtitle` and `mov_text` natively and converting Matroska text subtitles (`subrip`/`srt`/`ass`/`webvtt`) to `mov_text`.
- **`.mkv` targets:** Automatically converts `mov_text`/`tx3g` subtitles to `srt`, keeping `dvd_subtitle`, `hdmv_pgs_subtitle`, `ass`, and `subrip` as stream-copy (`-c:s copy`).

---

## 3. Source Baseline Reliability

Before validation, the worker captures fast source baseline measurements (`capture_source_baseline`): container duration, per-stream durations, `start_time`, `nb_frames`, file size, stream layout, chapters, and cover art (`attached_pic`).
- Automatically sets **`source_baseline_reliable: false`** if container duration is missing/0, per-stream durations contradict container duration by `> max(5s, 0.5%)`, an AVI's `mkvmerge`-recovered duration differs from the AVI header by `> max(5s, 0.5%)`, `ffprobe` emits non-chapter errors, or an optional full source pre-decode (`overrides: {"full_source_baseline": true}`) detects `early_demux_stop`.
- Whenever `source_baseline_reliable: false`, the worker **never** marks the job `auto_approvable: true` — it forces `recommendation: "manual_review"` and `requires_user_approval: true`.

---

## 4. Recipe-Specific Validation Profiles & Overrides (`submit_repair`)

| Recipe | Duration Tol (Default) | Audio Drift (Warn / Fail) | Chapters | Subtitles | Video MD5 | User Approval |
|---|---|---|---|---|---|---|
| `strip_chapters` | `±2.0s` / `0.2%` | `0.5s` / `2.0s` (`0.2%`) | Verified `== 0` | Strict (fail if lost) | Exact (fail) | Auto-approvable |
| `mp4_faststart` | `±2.0s` / `0.2%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict | Exact (fail) | Auto-approvable |
| `remux_streams` | `±2.0s` / `0.2%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict *(relaxed if custom `maps`)* | Exact (fail on same ext) | Auto-approvable |
| `avi_to_mkv` | `±5.0s` / `0.5%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict | Advisory (cross-container) | Auto-approvable |
| `strip_sei_sdr` | `±2.0s` / `0.2%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict | Skipped (SEI removed) | Auto-approvable *(auto-blocks HDR/non-H.264)* |
| `rmvb_to_mkv` | `±5.0s` / `0.5%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict | Advisory | Auto-approvable |
| `repair_audio` | `±2.0s` / `0.2%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict | Exact (fail) | Auto-approvable |
| `reencode_video` | `±5.0s` / `0.5%` | `0.5s` / `2.0s` (`0.2%`) | Preserved | Strict | N/A | **Required (`true`)** |
| `dvd_to_mkv` | `±5.0s` / `1.0%` | `1.0s` / `3.0s` (`0.5%`) | Preserved | Warn (lsdvd empty subp) | N/A | Auto-approvable |
| `custom` | `±5.0s` / `0.5%` | `0.5s` / `2.0s` (`0.2%`) | N/A | Strict | N/A | **Required (`true`)** |

### Recipe Mechanics & Key Overrides
- **`repair_audio`** (Protocol 4A): Copies video + subtitles losslessly into `.mkv`; preserves exact source channel counts (`-ac:a:{pos} <ch>`) — `1ch` → AAC 128k, `2ch` → AAC 256k, `3–6ch` (e.g. `5.0`, `5.1`) → EAC3 640k (or AC3 640k via `surround_codec: "ac3"`), `>6ch` (e.g. `7.1`) → AAC 768k unless `surround_codec` is overridden. Uses per-stream `-filter:a:{pos} aresample=async=1:first_pts=0` **only** on re-encoded tracks so selective repair (`damaged_audio_indices: [1]`) copies healthy tracks untouched. On `.avi` inputs, uses video-only `mkvmerge --no-audio` + separate audio recovery into `.mp4` intermediate to prevent silent audio shortening and DTS collisions.
- **`reencode_video`** (Protocol 4B): Always runs pre-encode zero-block check + CPU software decode (`-hwaccel none`). Aborts if `> 50` video decode errors unless `allow_best_effort: true` or `max_bad_frames` is raised. Default `libx264 -preset slow` (`crf 18` ≥1080p, `crf 19` <1080p); Arc A380 overrides: `video_encoder: "h264_qsv" | "hevc_qsv" | "av1_qsv" | "h264_vaapi" | "hevc_vaapi"`, `quality: 19`, `deinterlace: true`, `also_repair_audio: true`.
- **`custom`**: Confined to staging (`{input}` and `{output}` only; rejects `/media`, `/archive`, `/data`, `..`). Overrides: `tool: "ffmpeg" | "mkvmerge"`, `args: [...]`, `output_ext`.
- **Gate / Commit Overrides:** `duration_tolerance_sec`, `duration_tolerance_pct`, `audio_drift_tolerance_sec`, `audio_drift_tolerance_pct`, `allow_short_audio`, `allow_video_md5_mismatch`, `strict_subtitles`, `strict_chapters`, `full_source_baseline`, `pre_zero_scan`, `disable_timestamp_normalization`, `allow_disc_structure`, `force_if_changed`, `allow_failed_validation`, `archive_source`.

### Track Property & Metadata Preservation (Section 5)
Every Verification Gate run compares `source_probe` vs `output_probe` and records `property_diff` + `tool_versions`:
- **Video:** Codec, resolution (`width×height`), `pix_fmt`, HDR (`PQ`/`HLG`/`BT.2020`/10-bit), and Dolby Vision preservation (HDR/DV loss = **failure**).
- **Audio:** Channel counts (change = **failure**) and language tags (change = warning).
- **Subtitles:** Count (loss = **failure** by default) and language tags.
- **Cover Art (`attached_pic`):** Preserved on direct MP4 remuxes (`-map 0:v`), tracked separately from main video, non-fatal warning if dropped during MKV timestamp normalization.
- **Sidecars:** Sibling `.srt`/`.ass`/`.vtt` sidecars are automatically validated via `pysubs2` (`sidecars.subtitle_validations`).

---

## 5. Structured Orchestrator Response Contract

Every job returned by `job_status(job_id)` / `list_jobs()` exposes deterministic top-level fields:

```json
{
  "job_id": "rep-...",
  "finding_id": "948df2d6717c84bb",
  "source_path": "/media/...",
  "recipe": "repair_audio",
  "status": "failed_validation",
  "recommendation": "needs_replacement",
  "reason_codes": ["video_bitstream_errors"],
  "error_categories": ["video_bitstream"],
  "next_action": "download_replacement",
  "requires_user_approval": true,
  "auto_approvable": false,
  "source_baseline_reliable": true,
  "library_modified": false,
  "committed": false,
  "validation": {
    "passed": false,
    "failures": ["..."],
    "warnings": ["..."],
    "duration_delta_sec": 0.0,
    "per_stream_durations": {"container": 1773.2, "video": [1773.2], "audio": [1773.2]},
    "decode": {
      "ok": false,
      "video_error_lines": 5,
      "audio_error_lines": 0,
      "muxer_timestamp_warning_lines": 0,
      "total_unclassified_error_lines": 0,
      "total_error_lines": 5,
      "error_categories": ["video_bitstream"],
      "decoded_duration_sec": 1773.27,
      "decoded_frames": 42516,
      "early_demux_stop": false,
      "sample_errors": ["..."]
    },
    "zero_scan": {"ok": true, "zero_bytes": 0},
    "video_md5_match": true,
    "property_diff": {},
    "source_baseline": {},
    "tool_versions": {},
    "timestamp_normalization": {"attempted": false}
  }
}
```

- **`recommendation` values:** `ready_to_commit`, `needs_replacement`, `needs_timestamp_fix`, `repair_failed`, `manual_review`, `committed`
- **`reason_codes`:** `truncated_source`, `zero_blocks`, `duration_mismatch`, `early_decode_stop`, `video_bitstream_errors`, `audio_corruption`, `timestamp_warnings`, `stream_loss`, `metadata_loss`, `video_md5_mismatch`, `recipe_command_failed`
- **`error_categories` (7 centralized buckets in `errors.py`):** `container`, `timing`, `video_bitstream`, `audio_bitstream`, `truncation_zero`, `subtitle_metadata`, `storage_io`
- **`next_action`:** `commit_replace`, `download_replacement`, `manual_review`, `none`

### Decision Boundaries for T3 Orchestrator
- **Auto-commit allowed:** `status == "ready_to_commit"` AND `auto_approvable == true` AND `requires_user_approval == false` (covers clean chapter strip, lossless remux, timestamp-normalized clean output, and clean Protocol 4A audio-only repair).
- **Ask user first:** `requires_user_approval == true` (any `reencode_video`, `custom` recipe, `source_baseline_reliable == false`, content loss `> 5s` or `> 0.5%`, `allow_best_effort`, `allow_short_audio`, `allow_video_md5_mismatch`, or `needs_timestamp_fix`).
- **Route to replacement:** `recommendation == "needs_replacement"` (`next_action == "download_replacement"`). Call `discard_job(job_id)` to clear staging, keep the finding open, and handle Prowlarr/SABnzbd download in T3.

---

## 6. DVD Structure (`VIDEO_TS/` or `.iso`) → MKV Workflow

Regular `submit_repair` rejects `VIDEO_TS/` and `BDMV/` paths with `ignored_disc_structure`. Use the dedicated DVD tools instead:
1. `inspect_dvd(path)` — runs `lsdvd -x` on DVD folder, `VIDEO_TS/`, or `.iso` and returns all titles, durations, chapters, audio tracks, subtitles, `longest_title`, and `episodic_candidates_ge_15m`.
2. `submit_dvd_to_mkv(path, titles?, output_dir?, output_name_pattern?, finding_id?, overrides?)` — lossless `ffmpeg -f dvdvideo` remux by default (or optional `video_encoder` + `deinterlace: true`), runs Verification Gate per title (incl. expected audio/subtitle checks and timestamp normalization if needed).
3. `commit_replace(job_id, archive_source=true)` — re-checks DVD source size/mtime, **archives** `VIDEO_TS/` (and `AUDIO_TS/`) or `.iso` to `/archive` FIRST, installs all `.mkv` files atomically via `.new` (rolling back partial installs on error), and removes original `VIDEO_TS/` only after all MKVs pass.

---

## 7. Complete MCP Tool Reference (19 Tools)

| Category | Tool | Mode | Purpose |
|---|---|---|---|
| **Inspect** | `probe_media(path, include_mediainfo=false)` | Sync | `ffprobe` (incl. per-stream durations, HDR/DV, cover art) + `mkvmerge -J` + disc check + sidecars |
| | `check_file_timestamps(path, max_packets=25000)` | Sync | Fast packet DTS/PTS monotonicity & ghost-track check |
| | `find_media_sidecars(path)` | Sync | Sibling `.srt`/`.ass`/`.nfo` + `.recycle` scan |
| | `validate_subtitle(path)` | Sync | Validate `.srt`/`.ass`/`.vtt` encoding & events (`pysubs2`) |
| | `inspect_dvd(path)` | Sync | `lsdvd -x` title/track inspector |
| | `verify_file(path, expected_duration?, overrides?)` | Sync | Standalone Verification Gate (also useful on downloaded replacements) |
| **Jobs** | `scan_media(path, zero_scan=true, full_decode=true, deep_avi_scan=true, finding_id?)` | Async | Full CPU decode (+ AVI `mkvmerge` recovery scan if early stop) + zero-block scan |
| | `submit_repair(path, recipe, finding_id?, overrides?)` | Async | Phase 1: triage → stage → repair → Verification Gate (+ bounded TS norm) |
| | `submit_dvd_to_mkv(path, titles?, output_dir?, output_name_pattern?, finding_id?, overrides?)` | Async | Phase 1: DVD → MKV(s) → Verification Gate |
| | `job_status(job_id)` | Sync | Live state + structured orchestrator contract & full validation report |
| | `list_jobs(status?, limit=30)` | Sync | Recent jobs with structured contract fields |
| | `commit_replace(job_id, force_if_changed=false, allow_failed_validation=false, archive_source=true)` | Sync | Phase 2: source drift check → archive original FIRST → atomic `.new` install → clean staging |
| | `discard_job(job_id)` | Sync | Cancels active job (kills process group cleanly) or removes staged files |
| **Archive** | `archive_list(limit=50)` | Sync | Lists quarantined originals in `/archive` |
| | `archive_restore(archive_id, remove_repaired=false)` | Sync | 1-step rollback from `/archive` back to library |
| | `archive_delete(archive_id, confirm=false)` | Sync | Permanently deletes an archive entry (`confirm=true` required) |
| **Ops** | `disk_usage()` | Sync | Free/used space on `/staging`, `/archive`, and `/data` |
| | `cleanup_staging()` | Sync | Removes orphaned staging directories |
| | `gpu_status()` | Sync | Intel Arc A380 `vainfo`, `vpl-inspect`, FFmpeg encoders, `dvdvideo`, and tool versions |

---

## 8. Orchestrator Thread Handoff Prompt

Paste or reference this in your T3 media-repair thread:

> Use the **`video-repair`** MCP server (LAN `http://192.168.2.35:8120/mcp` on `Mediaserver`, Intel Arc A380 + FFmpeg 8 + MKVToolNix + lsdvd) following `docs/video-repair-mcp.md`:
> 1. Check `disk_usage()` before batches. Always pass logical `/media/...` paths.
> 2. Triage with `probe_media` / `check_file_timestamps` / `scan_media` (or `inspect_dvd` for `VIDEO_TS/` / `.iso`).
> 3. Run Phase 1 via `submit_repair(path, recipe, finding_id, overrides)` or `submit_dvd_to_mkv(...)` and poll `job_status(job_id)`.
> 4. Follow the structured decision fields returned by `job_status`:
>    - **`status == "ready_to_commit"` and `auto_approvable == true`:** call `commit_replace(job_id)` (archives original FIRST to `//192.168.2.30/Mediaworking/repair-archive`, then atomically installs `.new`).
>    - **`requires_user_approval == true`** (e.g. `reencode_video`, `source_baseline_reliable == false`, `needs_timestamp_fix`, or any override accepting loss): present the report to the user before calling `commit_replace` or `discard_job`.
>    - **`recommendation == "needs_replacement"`:** call `discard_job(job_id)`, leave the finding open, and handle Prowlarr/SABnzbd clean replacement from T3 (optionally calling `verify_file` on the replacement).
> 5. Never commit outputs with unresolved scanner errors.

---

## 9. Admin & Maintenance (`Mediaserver`)

- **Project directory:** `/home/michael/docker/video-repair/` (`Dockerfile`, `docker-compose.yml`, `app/{config,errors,media_tools,repair_engine,server,repairctl}.py`, `data/`, `.env` mode `600`).
- **Token mirror on `opencode`:** `/home/michael/.secrets/video_repair_mcp_token` (mode `600`).
- **Watchtower:** Excluded (`com.centurylinklabs.watchtower.enable=false`). Rebuild after edits:
  `ssh pve-104-mediaserver 'cd /home/michael/docker/video-repair && docker compose up -d --build'`
- **Admin CLI:** `ssh pve-104-mediaserver 'docker exec video-repair repairctl {gpu|disk|jobs|archives|probe|dvd-inspect}'`
