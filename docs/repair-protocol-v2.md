# Media File Fixer Protocol (v2)

## 0. State, Staging & Safety Rules
- **Persistent Ledger:** Track all processed findings in `fixed_ledger.jsonl` (`finding_id`, `path`, `size`, `mtime`, `action`, `result`, `timestamp`). Skip any finding whose `path` + `size` + `mtime` is already marked `resolved` or `ignored`.
- **Isolated Staging:** Perform all temp work in `/home/michael/Working/staging/<finding_id>/`. Delete the staging folder immediately after successful install or aborted run.
- **No In-Place Edits:** Always write to a `.new` file (or staging path), verify completely, then atomically replace.
- **Extension Changes:** If a repair/replacement changes the container extension (e.g., `.avi` -> `.mkv`), verify the new file in place first, then delete the old file and log `extension_changed: true` for library rescan.
- **Verification Gate (Required before ANY install):**
  1. `ffprobe -v error` returns 0 errors.
  2. Full `ffmpeg -v error -i <file> -f null -` decode returns 0 errors.
  3. Zero-block scan passes (no large zero-filled holes).
  4. Duration is within ±3% (or ±120s) of the original/expected runtime, and expected video/audio/subtitle streams are present.

---

## 1. Intake & Pre-Filtering
1. Fetch open findings:

   `GET http://192.168.2.34:9135/api/v1/findings?status=open&limit=1000`

2. Filter out items already resolved/ignored in `fixed_ledger.jsonl`.
3. **Disc Structure Exclusion:** If the path is inside a `VIDEO_TS/` or `BDMV/` directory (e.g., `.VOB`, `.IFO`, `.BUP`, `.m2ts` disc structures), **do not triage or remux**. Log as `ignored_disc_structure` for manual MakeMKV/replacement review.

---

## 2. Triage
1. Confirm file exists. If missing -> jump to **Step 5 (Replace)**.
2. Run zero-block scan.
   - If zero-filled holes or truncation are found:
     - **Log the underlying DrivePool `PoolPart.*` volume** for hardware diagnostics.
     - Check other DrivePool duplicate copies (if any). If an intact copy passes the Verification Gate, copy it back and mark resolved.
     - Otherwise -> jump to **Step 5 (Replace)**.
3. Inspect with `ffprobe -v error` and `ffmpeg -v error -i <file> -f null -` to classify the failure:
   - **Container/Header/Metadata issue** -> Step 3
   - **Audio-only stream corruption** -> Step 4A
   - **Video bitstream corruption** -> Step 5 (fallback to Step 4B only if no clean source exists)

---

## 3. Lossless Container Repair (Try First)
- **Malformed MKV header / duplicate ghost tracks:**

  Remux with `-c copy`, explicitly mapping only valid video, audio, and subtitle streams (`-map 0:v:0 -map 0:a ... -map 0:s?`).
- **Bad QuickTime chapter references:**

  Remux with `-c copy -map_chapters -1`.
- **PPS-only initial sample warning (MP4):**

  Remux with `-c copy -movflags +faststart`.
- **Truncated/invalid SEI NALs (SDR H.264 ONLY):**

  Remux with `-c copy -bsf:v filter_units=remove_types=6`. *Never apply to HDR or HEVC streams.*
- **Bad RealMedia index (`.rmvb`):**

  Remux to `.mkv` copying video (`-c:v copy`) and re-encoding `cook` audio to AAC (`-c:a aac -b:a 192k`).
- Run **Verification Gate** (and compare video packet MD5 when stream copy is unmodified). If clean -> install atomically.

---

## 4. Local Stream Repair (When Container Remux Fails)

### 4A. Audio-Only Corruption (`mp3float`, AC3 exponent/out-of-range, corrupt AAC)
- Copy video and subtitles bit-for-bit (`-c:v copy -c:s copy`).
- Remux into `.mkv` (convert legacy `.avi` to `.mkv` rather than keeping AVI).
- Re-encode **only** the damaged audio stream to a clean, compatible lossy format (do **not** bloat to FLAC or PCM):
  - **5.1 / Surround:** `-c:a eac3 -b:a 640k` (or `ac3 -b:a 640k` for maximum legacy compatibility)
  - **2.0 / Stereo:** `-c:a aac -b:a 256k`
  - **1.0 / Mono:** `-c:a aac -b:a 128k`
- Run **Verification Gate** -> install atomically.

### 4B. Local Video Re-Encode (Last-Resort Fallback Only)
- Use **only** after Step 5 (clean replacement) fails across all indexers.
- If `ffmpeg` decode reports >50 video frame errors, **abort and flag for manual review** (do not bake severe visual glitches into a clean file).
- Otherwise, re-encode video to MKV with `libx264 -preset slow -crf 18` (1080p) or `-crf 19` (720p), copying clean audio/subtitles.
- Run **Verification Gate** -> install atomically.

---

## 5. Clean Replacement (Zero-Filled, Truncated, Missing, or H.264 Bitstream Errors)
1. Search Prowlarr for exact `Show + SxxEyy + Episode Title`.
2. Prefer releases matching the original quality/group (or a clean 1080p/720p WEB-DL / Blu-ray upgrade).
3. Download to staging and verify:
   - Filename, embedded metadata, and runtime match the intended episode.
   - Stream layout and subtitles are intact.
   - Passes full **Verification Gate**.
4. Install atomically to the library path (removing the old file if the extension changed), clean up staging, and log to `fixed_ledger.jsonl`.
