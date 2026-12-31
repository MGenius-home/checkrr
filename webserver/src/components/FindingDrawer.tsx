import { useState } from 'react';
import {
  CheckCircle,
  Copy,
  EyeOff,
  RefreshCw,
  RotateCcw,
  Trash2,
  X,
  Check,
  ShieldCheck,
} from 'lucide-react';
import type { Finding, FindingStatus } from '../api/types';
import { formatBytes, formatDateTime, formatSeconds } from '../lib/format';

interface FindingDrawerProps {
  finding: Finding | null;
  onClose: () => void;
  onStatusChange: (id: string, status: FindingStatus) => Promise<void>;
  onRecheck: (id: string) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
}

export function FindingDrawer({ finding, onClose, onStatusChange, onRecheck, onDelete }: FindingDrawerProps) {
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState<'path' | 'details' | null>(null);

  if (!finding) return null;

  const copy = async (text: string, which: 'path' | 'details') => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(which);
      window.setTimeout(() => setCopied(null), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const run = async (fn: () => Promise<void>) => {
    setBusy(true);
    try {
      await fn();
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex justify-end">
      <div className="fixed inset-0 bg-slate-950/60 backdrop-blur-sm" onClick={onClose} />
      <aside className="relative w-full max-w-2xl bg-white dark:bg-slate-900 border-l border-slate-200 dark:border-slate-800 h-full overflow-y-auto shadow-2xl flex flex-col">
        <div className="sticky top-0 z-10 flex items-center justify-between gap-4 px-6 py-4 border-b border-slate-200 dark:border-slate-800 bg-white/95 dark:bg-slate-900/95 backdrop-blur">
          <div className="flex items-center gap-2 min-w-0">
            <span className="px-2 py-0.5 rounded-full text-xs font-semibold uppercase tracking-wide bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200">
              {finding.category}
            </span>
            <span
              className={`px-2 py-0.5 rounded-full text-xs font-semibold capitalize ${
                finding.status === 'resolved'
                  ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
                  : finding.status === 'ignored'
                  ? 'bg-slate-500/15 text-slate-600 dark:text-slate-300'
                  : finding.status === 'acknowledged'
                  ? 'bg-sky-500/15 text-sky-700 dark:text-sky-300'
                  : 'bg-rose-500/15 text-rose-700 dark:text-rose-300'
              }`}
            >
              {finding.status}
            </span>
          </div>
          <button
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800"
          >
            <X className="w-5 h-5" />
          </button>
        </div>

        <div className="p-6 space-y-6 flex-1">
          {/* File path */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <span className="text-xs font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                File Path
              </span>
              <button
                onClick={() => copy(finding.path, 'path')}
                className="inline-flex items-center gap-1 text-xs text-indigo-600 dark:text-indigo-400 hover:underline"
              >
                {copied === 'path' ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                {copied === 'path' ? 'Copied' : 'Copy path'}
              </button>
            </div>
            <div className="p-3 rounded-lg bg-slate-50 dark:bg-slate-950 border border-slate-200 dark:border-slate-800 font-mono text-xs break-all text-slate-800 dark:text-slate-200">
              {finding.path}
            </div>
          </div>

          {/* Summary & Details */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <span className="text-xs font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                Full Diagnostic Output
              </span>
              <button
                onClick={() => copy(finding.details || finding.summary, 'details')}
                className="inline-flex items-center gap-1 text-xs text-indigo-600 dark:text-indigo-400 hover:underline"
              >
                {copied === 'details' ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                {copied === 'details' ? 'Copied' : 'Copy output'}
              </button>
            </div>
            <pre className="p-3 rounded-lg bg-slate-950 text-slate-100 border border-slate-800 font-mono text-xs whitespace-pre-wrap break-words max-h-80 overflow-y-auto">
              {finding.details || finding.summary || 'No additional details recorded.'}
            </pre>
          </div>

          {/* Metadata grid */}
          <div className="grid grid-cols-2 sm:grid-cols-3 gap-3 text-xs">
            <Meta label="Size" value={formatBytes(finding.sizeBytes)} />
            <Meta label="Duration" value={finding.durationSec > 0 ? formatSeconds(finding.durationSec) : '—'} />
            <Meta label="Extension" value={finding.fileExt || '—'} />
            <Meta label="Video Codec" value={finding.videoCodec || '—'} />
            <Meta label="Audio Codec" value={finding.audioCodec || '—'} />
            <Meta label="Root" value={finding.root || '—'} mono />
            <Meta label="First Seen" value={formatDateTime(finding.firstSeenAt)} />
            <Meta label="Last Seen" value={formatDateTime(finding.lastSeenAt)} />
            <Meta label="Finding ID" value={finding.id} mono />
          </div>

          {finding.resolvedAt && (
            <div className="rounded-lg border border-emerald-500/20 bg-emerald-500/10 p-3 text-xs text-emerald-700 dark:text-emerald-300">
              Resolved {formatDateTime(finding.resolvedAt)} (
              {finding.resolvedReason === 'removed'
                ? 'file deleted / missing'
                : finding.resolvedReason || 'manual'}
              ).
            </div>
          )}

          {/* Read-only note */}
          <div className="flex items-start gap-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950/60 p-3 text-xs text-slate-600 dark:text-slate-400">
            <ShieldCheck className="w-4 h-4 text-emerald-500 shrink-0 mt-0.5" />
            <span>
              checkrr is strictly read-only. Dismissing or ignoring a finding only updates the database record and never
              modifies or deletes the media file on disk.
            </span>
          </div>
        </div>

        {/* Actions footer */}
        <div className="sticky bottom-0 px-6 py-4 border-t border-slate-200 dark:border-slate-800 bg-white/95 dark:bg-slate-900/95 backdrop-blur flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <button
              disabled={busy}
              onClick={() => run(() => onRecheck(finding.id))}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 text-white"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${busy ? 'animate-spin' : ''}`} />
              Recheck File
            </button>
            {finding.status !== 'acknowledged' && finding.status !== 'resolved' && (
              <button
                disabled={busy}
                onClick={() => run(() => onStatusChange(finding.id, 'acknowledged'))}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <CheckCircle className="w-3.5 h-3.5" />
                Acknowledge
              </button>
            )}
            {finding.status !== 'ignored' ? (
              <button
                disabled={busy}
                onClick={() => run(() => onStatusChange(finding.id, 'ignored'))}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <EyeOff className="w-3.5 h-3.5" />
                Ignore File
              </button>
            ) : (
              <button
                disabled={busy}
                onClick={() => run(() => onStatusChange(finding.id, 'open'))}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <RotateCcw className="w-3.5 h-3.5" />
                Reopen
              </button>
            )}
          </div>
          <button
            disabled={busy}
            onClick={() => run(() => onDelete(finding.id))}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold text-rose-600 dark:text-rose-400 hover:bg-rose-500/10"
          >
            <Trash2 className="w-3.5 h-3.5" />
            Dismiss Record
          </button>
        </div>
      </aside>
    </div>
  );
}

function Meta({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="rounded-lg bg-slate-50 dark:bg-slate-950/60 border border-slate-100 dark:border-slate-800 p-2.5 min-w-0">
      <div className="text-[11px] text-slate-500 dark:text-slate-400">{label}</div>
      <div className={`text-slate-900 dark:text-slate-100 font-medium truncate ${mono ? 'font-mono text-[11px]' : ''}`} title={value}>
        {value}
      </div>
    </div>
  );
}
