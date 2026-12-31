---
name: checkrr
description: Monitor read-only media integrity scans, poll new findings, inspect corruption details, and optionally trigger scoped scans via checkrr's /api/v1 REST API or MCP endpoint.
---

# checkrr OpenClaw Skill

checkrr runs in **strictly read-only mode** (`checkrr.readonly: true`): it never modifies or deletes media files and does not initiate `*arr` requests unless explicitly enabled.

## Environment Variables

- `CHECKRR_URL`: Base URL of checkrr (e.g. `http://checkrr:8585`, no trailing slash)
- `CHECKRR_API_KEY`: Read-only key (`webserver.apikey_readonly`) for monitoring, or full key (`webserver.apikey`) to allow starting/cancelling scans and updating finding statuses.

Always pass `-H "X-Api-Key: $CHECKRR_API_KEY"`. Never pass API keys in query strings.

## Quick Status (Single Call)

Use `/api/v1/summary` to answer *"how is checkrr doing?"* in one request:

```bash
curl -fsS -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/summary?includeFindings=5"
```

Key fields returned:
- `headline`: human-readable one-line status ready to relay directly
- `state`: `idle | starting | inventorying | scanning | cancelling | finishing`
- `readonly`: confirms checkrr is not modifying files
- `progress`: `{ percent, bytesPercent, processed, total, etaSec, currentRoot }`
- `current`: active file(s), stage (`hash-compare`, `detect`, `ffprobe`, `ffmpeg-quick`, `ffmpeg-full`, `hwaccel-verify`), `stageDetail`, and `stagePercent`
- `openFindings`: `{ total, corrupt, suspect, policy, unrecognized, permission }`
- `recentFindings`: latest open findings
- `attention`: actionable warnings (failed run, unreachable `*arr` if enabled)

## Scheduled Polling Loop (Durable Events)

Store the numeric cursor (`nextCursor`) between runs:

```bash
curl -fsS -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/events?since=${LAST_CURSOR:-0}&types=finding.created,finding.resolved,run.finished,run.cancelled"
```

1. Save `nextCursor` from the response.
2. If `events` is non-empty, summarize the new items (or fetch `/api/v1/summary` for the latest headline).
3. If the server returns **HTTP `410 Gone`** (`cursor_expired`), call `/api/v1/summary` once, reset `LAST_CURSOR` to `currentCursor` from the error body, and alert only if open findings exist.
4. Keep polling `hasMore: true` until `hasMore` is `false`.

## Inspecting Findings

List open findings (filterable by `status`, `category`, `root`, `q`, `limit`, `offset`):

```bash
curl -fsS -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/findings?status=open&category=corrupt&limit=20"
```

Fetch full untruncated `ffprobe`/`ffmpeg` error details for one finding:

```bash
curl -fsS -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/findings/<id>"
```

## Write Actions (Requires Full `apikey`)

Start a full scan or a scoped scan inside configured `checkpath` roots:

```bash
curl -fsS -X POST -H "X-Api-Key: $CHECKRR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"paths":["/tv/SomeShow"]}' \
  "$CHECKRR_URL/api/v1/scans"
```

Cancel the active scan:

```bash
curl -fsS -X DELETE -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/scans/current"
```

Acknowledge or ignore a finding (never deletes media on disk):

```bash
curl -fsS -X PATCH -H "X-Api-Key: $CHECKRR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"status":"acknowledged"}' \
  "$CHECKRR_URL/api/v1/findings/<id>"
```

Recheck a single finding's file (if missing, resolves immediately as `removed` even during an active scan):

```bash
curl -fsS -X POST -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/findings/<id>/recheck"
```

Close all open/acknowledged findings whose files were deleted or re-encoded to a new extension (safe while a scan is running):

```bash
curl -fsS -X POST -H "X-Api-Key: $CHECKRR_API_KEY" \
  "$CHECKRR_URL/api/v1/findings/prune-missing"
```

## Optional MCP Configuration

If `webserver.mcp.enabled: true` is set in `checkrr.yaml`, OpenClaw can connect natively:

```json
{
  "mcp": {
    "servers": {
      "checkrr": {
        "url": "http://checkrr:8585/mcp",
        "headers": {
          "X-Api-Key": "${CHECKRR_API_KEY}"
        }
      }
    }
  }
}
```

With `webserver.mcp.allowwrite: false` (default) or a read-only API key, only read tools (`get_summary`, `get_status`, `list_findings`, `get_finding`, `list_runs`, `get_events_since`, `get_library_stats`, `get_system_info`) are available.
