# checkrr

Read-only media integrity checker with two-phase scan progress, live activity UI, SQLite storage, and OpenClaw/agent API + MCP connectors.

> **Strictly read-only by default:** checkrr inspects, records, and reports media issues. It **never deletes or modifies files on disk** and disables all `*arr` write actions unless you explicitly opt out (`checkrr.readonly: false` and `arr.enabled: true`). Media volumes can safely be mounted `:ro` in Docker.

## Highlights

- **Two-phase scan engine (Inventory → Scan):** discovers every file across configured `checkpath` roots up front so the UI and API report accurate progress %, byte progress, per-root progress, and dual-class ETA (separate rates for fast `imohash` matches vs. deep `ffprobe`/`ffmpeg` checks).
- **Live "Currently Doing" details box:** streams live `ffmpeg -progress pipe:1` output (decode speed, timecode, %) plus a recent-files feed and warn/error log stream over Server-Sent Events.
- **Structured Findings & auto-resolution:** classifies issues into `corrupt`, `suspect`, `policy`, `unrecognized`, and `permission` with lifecycle states (`open`, `acknowledged`, `ignored`, `resolved`). Fixed or removed files resolve automatically on recheck or the next scan.
- **Pure-Go SQLite storage (`modernc.org/sqlite`):** zero CGO, WAL mode, indexed filtering/pagination, durable monotonic event log for polling across restarts, and library codec/resolution inventory. Existing BoltDB `checkrr.db` files are automatically backed up (`*.bolt.bak`) and migrated on first startup.
- **Redesigned Web UI:** TypeScript + React + Tailwind SPA embedded into the single Go binary (`Dashboard`, `Findings` with full diagnostic detail drawer, `History & System`).
- **OpenClaw & automation connectors:**
  - Authenticated `/api/v1/*` REST API (`X-Api-Key` / `Authorization: Bearer`, optional `apikey_readonly`, explicit `auth.bypasscidrs`)
  - Single-call `/api/v1/summary?includeFindings=5` digest with human-readable `headline`
  - Durable cursor polling at `/api/v1/events?since=<seq>` (returns `410 Gone` on expired cursor)
  - Optional embedded Streamable HTTP MCP server at `/mcp` (`webserver.mcp.enabled: true`)
  - Ready-to-use OpenClaw skill at [integrations/openclaw/checkrr/SKILL.md](integrations/openclaw/checkrr/SKILL.md)
  - Prometheus metrics at `/metrics`

## Quick Start

1. Copy [checkrr.yaml.example](checkrr.yaml.example) to `checkrr.yaml` and configure `checkrr.checkpath`, `checkrr.database`, and `webserver.apikey` / `webserver.apikey_readonly`.
2. Build the UI and Go binary:

```bash
cd webserver && npm install && npm run build && cd ..
CGO_ENABLED=0 go build -o checkrr .
```

3. Run checkrr:

```bash
./checkrr -c checkrr.yaml
```

For a single scan without waiting on cron:

```bash
./checkrr -c checkrr.yaml --run-once
```

## Docker

Multi-arch images (`linux/amd64`, `linux/arm64`) are built and published automatically to GHCR on pushes to `main` and `v*` tags via [.github/workflows/ci-docker.yml](.github/workflows/ci-docker.yml).

Mount your media libraries read-only (`:ro`):

```bash
docker run -d \
  -p 8585:8585 \
  -v /path/to/checkrr.yaml:/etc/checkrr.yaml:ro \
  -v /path/to/data:/data \
  -v /path/to/media:/media:ro \
  ghcr.io/mgenius-home/checkrr:latest -c /etc/checkrr.yaml
```

To build locally with the multi-stage [Dockerfile](Dockerfile) (no local Go or Node required):

```bash
docker build -t checkrr:local .
```

## License

MIT — see [LICENSE](LICENSE).
