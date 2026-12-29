import { useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Cpu,
  FileCheck2,
  Loader2,
  MinusCircle,
  Terminal,
  XCircle,
} from 'lucide-react';
import type { ActiveJob, LogEntry, RecentOutcome } from '../api/types';
import { formatBytes, formatDurationMs, splitFilePath } from '../lib/format';

interface LiveDetailsBoxProps {
  current: ActiveJob[];
  recent: RecentOutcome[];
  logs: LogEntry[];
  state: string;
  currentDir?: string;
}

const STAGE_STYLE: Record<string, string> = {
  'hash-compare': 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 border-emerald-500/20',
  detect: 'bg-sky-500/10 text-sky-700 dark:text-sky-300 border-sky-500/20',
  ffprobe: 'bg-cyan-500/10 text-cyan-700 dark:text-cyan-300 border-cyan-500/20',
  'ffmpeg-quick': 'bg-indigo-500/10 text-indigo-700 dark:text-indigo-300 border-indigo-500/20',
  'ffmpeg-full': 'bg-violet-500/10 text-violet-700 dark:text-violet-300 border-violet-500/20',
  'hwaccel-verify': 'bg-amber-500/10 text-amber-700 dark:text-amber-300 border-amber-500/20',
};

export function LiveDetailsBox({ current, recent, logs, state, currentDir }: LiveDetailsBoxProps) {
  const [rightTab, setRightTab] = useState<'recent' | 'logs'>('recent');

  return (
    <section className="grid grid-cols-1 lg:grid-cols-2 gap-4">
      {/* Left: Currently doing */}
      <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 shadow-sm flex flex-col">
        <div className="flex items-center justify-between gap-2 mb-3">
          <div className="flex items-center gap-2">
            <Cpu className="w-4 h-4 text-indigo-500" />
            <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300">
              Currently Doing
            </h3>
          </div>
          {current.length > 0 && (
            <span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-indigo-500/10 text-indigo-600 dark:text-indigo-400">
              {current.length} active
            </span>
          )}
        </div>

        {current.length > 0 ? (
          <div className="space-y-2.5 max-h-72 overflow-y-auto pr-1">
            {current.map((job) => {
              const { dir, base } = splitFilePath(job.path);
              const badgeCls =
                STAGE_STYLE[job.stage] ?? 'bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20';
              const elapsedMs = Math.max(0, Date.now() - new Date(job.startedAt).getTime());
              return (
                <div
                  key={job.path}
                  className={`rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950/60 ${
                    current.length > 1 ? 'p-3 space-y-2' : 'p-4 space-y-2.5'
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className={`inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-xs font-mono border ${badgeCls}`}>
                      <Loader2 className="w-3 h-3 animate-spin" />
                      {job.stage}
                    </span>
                    <span className="text-xs font-mono text-slate-500 dark:text-slate-400">
                      {formatBytes(job.sizeBytes)} · {formatDurationMs(elapsedMs)}
                    </span>
                  </div>

                  <div className="min-w-0">
                    <div className="text-sm font-semibold text-slate-900 dark:text-white break-all">{base}</div>
                    <div className="text-xs font-mono text-slate-500 dark:text-slate-400 truncate" title={dir}>
                      {dir}
                    </div>
                  </div>

                  {job.stagePercent !== undefined && (
                    <div className="space-y-1">
                      <div className="h-2 rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
                        <div
                          className="h-full rounded-full bg-violet-500 transition-all duration-300"
                          style={{ width: `${Math.min(100, Math.max(0, job.stagePercent))}%` }}
                        />
                      </div>
                      <div className="flex justify-between text-xs font-mono text-slate-500 dark:text-slate-400">
                        <span>{job.stageDetail ?? 'working…'}</span>
                        <span>{job.stagePercent.toFixed(1)}%</span>
                      </div>
                    </div>
                  )}

                  {job.stagePercent === undefined && job.stageDetail && (
                    <div className="text-xs font-mono text-slate-600 dark:text-slate-300">{job.stageDetail}</div>
                  )}
                </div>
              );
            })}
          </div>
        ) : state === 'inventorying' ? (
          <div className="flex-1 rounded-lg border border-dashed border-slate-200 dark:border-slate-700 p-5 flex flex-col justify-center gap-2 text-sm text-slate-600 dark:text-slate-300">
            <div className="flex items-center gap-2 font-medium">
              <Loader2 className="w-4 h-4 text-sky-500 animate-spin" />
              Building file inventory across configured roots…
            </div>
            {currentDir && <div className="font-mono text-xs text-slate-500 dark:text-slate-400 break-all">{currentDir}</div>}
          </div>
        ) : (
          <div className="flex-1 rounded-lg border border-dashed border-slate-200 dark:border-slate-700 p-6 flex items-center justify-center text-sm text-slate-500 dark:text-slate-400">
            No active job right now.
          </div>
        )}
      </div>

      {/* Right: Recent files / live logs */}
      <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 shadow-sm flex flex-col min-h-[260px]">
        <div className="flex items-center justify-between gap-2 mb-3">
          <div className="inline-flex rounded-lg bg-slate-100 dark:bg-slate-800 p-0.5 text-xs font-medium">
            <button
              onClick={() => setRightTab('recent')}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md transition ${
                rightTab === 'recent'
                  ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                  : 'text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200'
              }`}
            >
              <FileCheck2 className="w-3.5 h-3.5" />
              Recent ({recent.length})
            </button>
            <button
              onClick={() => setRightTab('logs')}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md transition ${
                rightTab === 'logs'
                  ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                  : 'text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200'
              }`}
            >
              <Terminal className="w-3.5 h-3.5" />
              Logs ({logs.length})
            </button>
          </div>
        </div>

        <div className="flex-1 overflow-y-auto max-h-64 space-y-1.5 pr-1">
          {rightTab === 'recent' ? (
            recent.length > 0 ? (
              recent.map((item, idx) => <RecentRow key={`${item.path}-${item.finishedAt}-${idx}`} item={item} />)
            ) : (
              <div className="h-full flex items-center justify-center text-sm text-slate-500 dark:text-slate-400 py-8">
                Checked files will appear here during a scan.
              </div>
            )
          ) : logs.length > 0 ? (
            logs.map((entry, idx) => (
              <div
                key={`${entry.timestamp}-${idx}`}
                className="text-xs font-mono rounded-md px-2.5 py-1.5 bg-slate-50 dark:bg-slate-950/60 border border-slate-100 dark:border-slate-800"
              >
                <span className={entry.level === 'error' || entry.level === 'fatal' ? 'text-rose-500 font-semibold' : 'text-amber-500 font-semibold'}>
                  [{entry.level.toUpperCase()}]
                </span>{' '}
                <span className="text-slate-700 dark:text-slate-300 break-words">{entry.message}</span>
              </div>
            ))
          ) : (
            <div className="h-full flex items-center justify-center text-sm text-slate-500 dark:text-slate-400 py-8">
              No warnings or errors logged.
            </div>
          )}
        </div>
      </div>
    </section>
  );
}

function RecentRow({ item }: { item: RecentOutcome }) {
  const { base } = splitFilePath(item.path);
  let icon = <CheckCircle2 className="w-4 h-4 text-emerald-500 shrink-0" />;
  if (item.outcome === 'finding') {
    icon =
      item.category === 'corrupt' || item.category === 'permission' ? (
        <XCircle className="w-4 h-4 text-rose-500 shrink-0" />
      ) : (
        <AlertTriangle className="w-4 h-4 text-amber-500 shrink-0" />
      );
  } else if (item.outcome === 'skipped' || item.outcome === 'vanished') {
    icon = <MinusCircle className="w-4 h-4 text-slate-400 shrink-0" />;
  }

  return (
    <div className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg hover:bg-slate-50 dark:hover:bg-slate-800/60 text-xs">
      <div className="flex items-center gap-2 min-w-0">
        {icon}
        <span className="font-medium text-slate-800 dark:text-slate-200 truncate" title={item.path}>
          {base}
        </span>
      </div>
      <div className="flex items-center gap-2 shrink-0 text-slate-500 dark:text-slate-400 font-mono">
        <span className="hidden sm:inline truncate max-w-[160px]" title={item.reason}>
          {item.reason}
        </span>
        <span>{formatDurationMs(item.durationMs)}</span>
      </div>
    </div>
  );
}
