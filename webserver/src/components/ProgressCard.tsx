import { useState } from 'react';
import { ChevronDown, ChevronUp, FolderSearch, CheckCircle2, XCircle, Clock } from 'lucide-react';
import type { StatusSnapshot } from '../api/types';
import { formatBytes, formatDurationMs, formatNumber, formatRelative, formatSeconds } from '../lib/format';

interface ProgressCardProps {
  status: StatusSnapshot | null;
}

export function ProgressCard({ status }: ProgressCardProps) {
  const [showRoots, setShowRoots] = useState(true);
  const state = status?.state ?? 'idle';
  const lastRun = status?.lastRun;

  if (state === 'idle') {
    return (
      <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 shadow-sm">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="space-y-1">
            <div className="text-xs font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
              Last Scan Summary
            </div>
            {lastRun ? (
              <div className="flex flex-wrap items-center gap-2.5">
                {lastRun.status === 'completed' ? (
                  <CheckCircle2 className="w-5 h-5 text-emerald-500" />
                ) : (
                  <XCircle className="w-5 h-5 text-amber-500" />
                )}
                <span className="text-lg font-semibold capitalize text-slate-900 dark:text-white">
                  {lastRun.status}
                </span>
                <span className="text-sm text-slate-500 dark:text-slate-400">
                  {formatRelative(lastRun.finishedAt ?? lastRun.startedAt)} · took {formatDurationMs(lastRun.durationMs)} ·{' '}
                  {formatNumber(lastRun.counters.filesChecked)} files checked
                </span>
              </div>
            ) : (
              <div className="flex items-center gap-2 text-slate-600 dark:text-slate-300">
                <Clock className="w-5 h-5 text-slate-400" />
                <span className="text-base font-medium">No scans completed yet. Click Run Scan to start.</span>
              </div>
            )}
          </div>
          {status?.nextRunAt && (
            <div className="text-right text-xs text-slate-500 dark:text-slate-400">
              <div>Next scheduled scan</div>
              <div className="font-medium text-slate-700 dark:text-slate-200">{formatRelative(status.nextRunAt)}</div>
            </div>
          )}
        </div>
      </section>
    );
  }

  const isInventorying = state === 'starting' || state === 'inventorying';
  const inv = status!.inventory;
  const scan = status!.scan;
  const roots = status!.roots ?? [];

  return (
    <section className="rounded-xl border border-indigo-200 dark:border-indigo-500/30 bg-white dark:bg-slate-900 p-5 shadow-sm space-y-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <div className="flex items-center gap-2">
          {isInventorying && <FolderSearch className="w-5 h-5 text-sky-500 animate-pulse" />}
          <h2 className="text-sm font-semibold uppercase tracking-wide text-slate-700 dark:text-slate-200">
            {isInventorying
              ? 'Phase 1 · Inventorying Files'
              : state === 'cancelling'
              ? 'Cancelling Scan…'
              : state === 'finishing'
              ? 'Finishing Scan…'
              : 'Phase 2 · Scanning Progress'}
          </h2>
        </div>
        <div className="flex items-baseline gap-3 font-mono">
          {isInventorying ? (
            <span className="text-lg font-bold text-sky-600 dark:text-sky-400">
              {formatNumber(inv.filesFound)} files
            </span>
          ) : (
            <>
              <span className="text-2xl font-bold text-indigo-600 dark:text-indigo-400">
                {scan.percent.toFixed(1)}%
              </span>
              <span className="text-sm text-slate-500 dark:text-slate-400">
                {formatNumber(scan.processed)} / {formatNumber(scan.total)} files
              </span>
            </>
          )}
        </div>
      </div>

      {/* Progress bar */}
      <div className="h-3.5 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden relative">
        {isInventorying ? (
          <div className="h-full w-1/3 rounded-full bg-gradient-to-r from-sky-500 via-indigo-500 to-sky-500 animate-indeterminate" />
        ) : (
          <div
            className="h-full rounded-full bg-gradient-to-r from-indigo-500 to-sky-500 transition-all duration-300"
            style={{ width: `${Math.min(100, Math.max(0, scan.percent))}%` }}
          />
        )}
      </div>

      {/* Secondary metrics */}
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-slate-600 dark:text-slate-400">
        {isInventorying ? (
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 min-w-0">
            <span>{formatBytes(inv.bytesFound)} discovered</span>
            <span>{formatNumber(inv.dirsWalked)} folders walked</span>
            {inv.currentDir && (
              <span className="font-mono truncate max-w-md text-slate-500 dark:text-slate-400" title={inv.currentDir}>
                {inv.currentDir}
              </span>
            )}
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span>
              {formatBytes(scan.bytesProcessed)} / {formatBytes(scan.totalBytes)} ({scan.bytesPercent.toFixed(1)}%)
            </span>
            <span>{scan.filesPerSec.toFixed(1)} files/s</span>
            <span>{formatBytes(scan.bytesPerSec)}/s</span>
            <span>
              ETA:{' '}
              <strong className="text-slate-900 dark:text-slate-100">
                {scan.etaSec !== undefined ? formatSeconds(scan.etaSec) : 'calculating…'}
              </strong>
            </span>
            <span>Elapsed: {formatDurationMs(status!.elapsedMs)}</span>
          </div>
        )}

        {roots.length > 0 && (
          <button
            onClick={() => setShowRoots((s) => !s)}
            className="inline-flex items-center gap-1 text-xs font-medium text-indigo-600 dark:text-indigo-400 hover:underline"
          >
            {roots.length} {roots.length === 1 ? 'root' : 'roots'}
            {showRoots ? <ChevronUp className="w-3.5 h-3.5" /> : <ChevronDown className="w-3.5 h-3.5" />}
          </button>
        )}
      </div>

      {/* Per-root breakdown */}
      {showRoots && roots.length > 0 && (
        <div className="pt-3 border-t border-slate-100 dark:border-slate-800 grid grid-cols-1 md:grid-cols-2 gap-3">
          {roots.map((r) => (
            <div key={r.path} className="space-y-1">
              <div className="flex items-center justify-between text-xs gap-2">
                <span className="font-mono truncate text-slate-700 dark:text-slate-300" title={r.path}>
                  {r.path}
                </span>
                <span className="shrink-0 text-slate-500 dark:text-slate-400 font-mono">
                  {isInventorying
                    ? `${formatNumber(r.total)} files`
                    : `${formatNumber(r.processed)}/${formatNumber(r.total)} (${r.percent.toFixed(0)}%)`}
                </span>
              </div>
              {!isInventorying && (
                <div className="h-1.5 rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
                  <div
                    className="h-full rounded-full bg-indigo-500/80 transition-all duration-300"
                    style={{ width: `${Math.min(100, Math.max(0, r.percent))}%` }}
                  />
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
