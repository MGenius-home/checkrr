import { useEffect, useState } from 'react';
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { Check, Copy, Database, ShieldCheck, Plug } from 'lucide-react';
import { api } from '../api/client';
import type { LibraryStats, RunRecord, SystemInfo } from '../api/types';
import { formatBytes, formatDateTime, formatDurationMs, formatNumber, formatSeconds } from '../lib/format';

interface HistorySystemProps {
  refreshSignal: number;
}

export function HistorySystem({ refreshSignal }: HistorySystemProps) {
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [lib, setLib] = useState<LibraryStats | null>(null);
  const [sys, setSys] = useState<SystemInfo | null>(null);
  const [copied, setCopied] = useState<string | null>(null);

  useEffect(() => {
    api.listRuns(30).then((r) => setRuns(r.items)).catch(() => {});
    api.getLibraryStats().then(setLib).catch(() => {});
    api.getSystem().then(setSys).catch(() => {});
  }, [refreshSignal]);

  const chartData = [...runs]
    .reverse()
    .map((r) => ({
      name: new Date(r.startedAt).toLocaleDateString(undefined, { month: 'short', day: 'numeric' }),
      durationMin: Number((r.durationMs / 60000).toFixed(2)),
      findings: r.counters.corrupt + r.counters.suspect + r.counters.policy + r.counters.permission,
    }));

  const origin = window.location.origin;
  const curlSnippet = `curl -fsS -H "X-Api-Key: \$CHECKRR_API_KEY" "${origin}/api/v1/summary?includeFindings=5"`;
  const mcpSnippet = JSON.stringify(
    {
      mcp: {
        servers: {
          checkrr: {
            url: `${origin}/mcp`,
            headers: { 'X-Api-Key': '${CHECKRR_API_KEY}' },
          },
        },
      },
    },
    null,
    2
  );

  const copyText = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(key);
      window.setTimeout(() => setCopied(null), 1500);
    } catch {
      // ignore
    }
  };

  return (
    <div className="space-y-6">
      {/* Charts */}
      <section className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 shadow-sm">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300 mb-4">
            Scan Duration (minutes)
          </h3>
          <div className="h-52">
            {chartData.length > 0 ? (
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={chartData}>
                  <CartesianGrid strokeDasharray="3 3" strokeOpacity={0.15} />
                  <XAxis dataKey="name" tick={{ fontSize: 11 }} />
                  <YAxis tick={{ fontSize: 11 }} />
                  <Tooltip
                    contentStyle={{
                      backgroundColor: '#0f172a',
                      borderColor: '#334155',
                      borderRadius: 8,
                      fontSize: 12,
                      color: '#f8fafc',
                    }}
                  />
                  <Bar dataKey="durationMin" name="Minutes" fill="#6366f1" radius={[4, 4, 0, 0]} />
                </BarChart>
              </ResponsiveContainer>
            ) : (
              <div className="h-full flex items-center justify-center text-sm text-slate-500">No completed scans yet.</div>
            )}
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 shadow-sm">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300 mb-4">
            Findings per Run
          </h3>
          <div className="h-52">
            {chartData.length > 0 ? (
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={chartData}>
                  <CartesianGrid strokeDasharray="3 3" strokeOpacity={0.15} />
                  <XAxis dataKey="name" tick={{ fontSize: 11 }} />
                  <YAxis allowDecimals={false} tick={{ fontSize: 11 }} />
                  <Tooltip
                    contentStyle={{
                      backgroundColor: '#0f172a',
                      borderColor: '#334155',
                      borderRadius: 8,
                      fontSize: 12,
                      color: '#f8fafc',
                    }}
                  />
                  <Bar dataKey="findings" name="Findings" fill="#f43f5e" radius={[4, 4, 0, 0]} />
                </BarChart>
              </ResponsiveContainer>
            ) : (
              <div className="h-full flex items-center justify-center text-sm text-slate-500">No completed scans yet.</div>
            )}
          </div>
        </div>
      </section>

      {/* Run History Table */}
      <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden shadow-sm">
        <div className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300">
            Scan Run History
          </h3>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 dark:bg-slate-950/60 border-b border-slate-200 dark:border-slate-800 text-slate-500 uppercase tracking-wide">
              <tr>
                <th className="py-2.5 px-4">Started</th>
                <th className="py-2.5 px-3">Trigger</th>
                <th className="py-2.5 px-3">Status</th>
                <th className="py-2.5 px-3 text-right">Duration</th>
                <th className="py-2.5 px-3 text-right">Checked</th>
                <th className="py-2.5 px-3 text-right">Corrupt</th>
                <th className="py-2.5 px-4 text-right">Suspect</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
              {runs.length === 0 ? (
                <tr>
                  <td colSpan={7} className="py-8 text-center text-slate-500">
                    No runs recorded yet.
                  </td>
                </tr>
              ) : (
                runs.map((r) => (
                  <tr key={r.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/40">
                    <td className="py-2.5 px-4 whitespace-nowrap">{formatDateTime(r.startedAt)}</td>
                    <td className="py-2.5 px-3 capitalize text-slate-500 dark:text-slate-400">{r.trigger}</td>
                    <td className="py-2.5 px-3">
                      <span
                        className={`px-2 py-0.5 rounded-full text-[11px] font-semibold capitalize ${
                          r.status === 'completed'
                            ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
                            : r.status === 'running'
                            ? 'bg-indigo-500/15 text-indigo-700 dark:text-indigo-300'
                            : 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
                        }`}
                      >
                        {r.status}
                      </span>
                    </td>
                    <td className="py-2.5 px-3 text-right font-mono">{formatDurationMs(r.durationMs)}</td>
                    <td className="py-2.5 px-3 text-right font-mono">{formatNumber(r.counters.filesChecked)}</td>
                    <td className="py-2.5 px-3 text-right font-mono text-rose-600 dark:text-rose-400">
                      {r.counters.corrupt}
                    </td>
                    <td className="py-2.5 px-4 text-right font-mono text-amber-600 dark:text-amber-400">
                      {r.counters.suspect}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* Library Health + System Info */}
      <section className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-sm">
          <div className="flex items-center gap-2">
            <Database className="w-4 h-4 text-indigo-500" />
            <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300">
              Library Health Inventory
            </h3>
          </div>
          {lib ? (
            <div className="space-y-4 text-xs">
              <div className="flex gap-6">
                <div>
                  <div className="text-slate-500 dark:text-slate-400">Indexed Files</div>
                  <div className="text-lg font-bold font-mono">{formatNumber(lib.totalFiles)}</div>
                </div>
                <div>
                  <div className="text-slate-500 dark:text-slate-400">Total Size</div>
                  <div className="text-lg font-bold font-mono">{formatBytes(lib.totalBytes)}</div>
                </div>
              </div>
              <ChipGroup title="Video Codecs" items={lib.byVideoCodec} />
              <ChipGroup title="Audio Codecs" items={lib.byAudioCodec} />
              <ChipGroup title="Resolutions" items={lib.byResolution} />
            </div>
          ) : (
            <div className="text-xs text-slate-500">Loading library stats…</div>
          )}
        </div>

        <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-sm">
          <div className="flex items-center gap-2">
            <ShieldCheck className="w-4 h-4 text-emerald-500" />
            <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300">
              System &amp; Safety
            </h3>
          </div>
          {sys ? (
            <div className="grid grid-cols-2 gap-2.5 text-xs">
              <KV label="Version" value={sys.version} />
              <KV label="Uptime" value={formatSeconds(sys.uptimeSec)} />
              <KV label="Mode" value={sys.readonly ? 'Read-Only (strict)' : 'Read-Write'} />
              <KV label="Workers" value={`${sys.config.workers ?? 1}`} />
              <KV label="*arr Actions" value={sys.arrEnabled ? 'Enabled' : 'Disabled'} />
              <KV label="API Auth" value={sys.auth.enabled ? 'API Key Required' : 'Open (no key set)'} />
              <KV label="MCP Endpoint" value={sys.mcp.enabled ? (sys.mcp.allowWrite ? 'Enabled (R/W)' : 'Enabled (Read-Only)') : 'Disabled'} />
              <KV label="ffprobe" value={sys.config.ffprobe ? 'On' : 'Off'} />
              <KV label="ffmpeg-quick / full" value={`${sys.config.ffmpegQuick ? 'On' : 'Off'} / ${sys.config.ffmpegFull ? 'On' : 'Off'}`} />
            </div>
          ) : (
            <div className="text-xs text-slate-500">Loading system info…</div>
          )}
        </div>
      </section>

      {/* OpenClaw Integration Snippets */}
      <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-sm">
        <div className="flex items-center gap-2">
          <Plug className="w-4 h-4 text-indigo-500" />
          <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300">
            OpenClaw &amp; Automation Connectors
          </h3>
        </div>

        <SnippetBlock
          title="REST Summary Polling (/api/v1/summary)"
          code={curlSnippet}
          copied={copied === 'curl'}
          onCopy={() => copyText('curl', curlSnippet)}
        />
        <SnippetBlock
          title="MCP Server Configuration"
          code={mcpSnippet}
          copied={copied === 'mcp'}
          onCopy={() => copyText('mcp', mcpSnippet)}
        />
      </section>
    </div>
  );
}

function ChipGroup({ title, items }: { title: string; items: Array<{ name: string; count: number }> }) {
  if (!items || items.length === 0) return null;
  return (
    <div className="space-y-1.5">
      <div className="text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
        {title}
      </div>
      <div className="flex flex-wrap gap-1.5">
        {items.map((item) => (
          <span
            key={item.name}
            className="px-2 py-0.5 rounded-full bg-slate-100 dark:bg-slate-800 font-mono text-[11px] text-slate-700 dark:text-slate-300"
          >
            {item.name}: {formatNumber(item.count)}
          </span>
        ))}
      </div>
    </div>
  );
}

function KV({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg bg-slate-50 dark:bg-slate-950/60 border border-slate-100 dark:border-slate-800 p-2.5">
      <div className="text-[11px] text-slate-500 dark:text-slate-400">{label}</div>
      <div className="font-semibold text-slate-900 dark:text-slate-100 truncate">{value}</div>
    </div>
  );
}

function SnippetBlock({
  title,
  code,
  copied,
  onCopy,
}: {
  title: string;
  code: string;
  copied: boolean;
  onCopy: () => void;
}) {
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between text-xs">
        <span className="font-medium text-slate-700 dark:text-slate-300">{title}</span>
        <button
          onClick={onCopy}
          className="inline-flex items-center gap-1 text-indigo-600 dark:text-indigo-400 hover:underline"
        >
          {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre className="p-3 rounded-lg bg-slate-950 text-slate-100 border border-slate-800 font-mono text-xs overflow-x-auto">
        {code}
      </pre>
    </div>
  );
}
