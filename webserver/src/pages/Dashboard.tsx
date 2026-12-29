import { ArrowRight, CheckCircle2, AlertTriangle, XCircle, FileSearch, ShieldAlert, Hash } from 'lucide-react';
import type { FindingCounts, LogEntry, StatusSnapshot } from '../api/types';
import { formatNumber } from '../lib/format';
import { ProgressCard } from '../components/ProgressCard';
import { LiveDetailsBox } from '../components/LiveDetailsBox';

interface DashboardProps {
  status: StatusSnapshot | null;
  logs: LogEntry[];
  openFindings: FindingCounts;
  onGoToFindings: (category?: string) => void;
}

export function Dashboard({ status, logs, openFindings, onGoToFindings }: DashboardProps) {
  const isActive = status && status.state !== 'idle';
  const counters = isActive
    ? status.counters
    : status?.lastRun?.counters ?? {
        filesChecked: 0,
        hashMatches: 0,
        hashMismatches: 0,
        videoFiles: 0,
        audioFiles: 0,
        nonVideo: 0,
        unknownFileCount: 0,
        corrupt: 0,
        suspect: 0,
        policy: 0,
        permission: 0,
        vanished: 0,
        errors: 0,
        sonarrSubmissions: 0,
        radarrSubmissions: 0,
        lidarrSubmissions: 0,
      };

  const deepChecked = counters.videoFiles + counters.audioFiles;

  return (
    <div className="space-y-6">
      <ProgressCard status={status} />

      <LiveDetailsBox
        current={status?.current ?? []}
        recent={status?.recent ?? []}
        logs={logs}
        state={status?.state ?? 'idle'}
        currentDir={status?.inventory.currentDir}
      />

      {/* KPI Row */}
      <section className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-3">
        <KpiCard label="Checked" value={counters.filesChecked} icon={<FileSearch className="w-4 h-4 text-slate-400" />} />
        <KpiCard
          label="Hash OK"
          value={counters.hashMatches}
          icon={<Hash className="w-4 h-4 text-emerald-500" />}
          accent="text-emerald-600 dark:text-emerald-400"
        />
        <KpiCard
          label="Deep Checked"
          value={deepChecked}
          icon={<CheckCircle2 className="w-4 h-4 text-sky-500" />}
          accent="text-sky-600 dark:text-sky-400"
        />
        <KpiCard
          label="Corrupt"
          value={counters.corrupt}
          icon={<XCircle className="w-4 h-4 text-rose-500" />}
          accent={counters.corrupt > 0 ? 'text-rose-600 dark:text-rose-400' : undefined}
          onClick={() => onGoToFindings('corrupt')}
        />
        <KpiCard
          label="Suspect"
          value={counters.suspect}
          icon={<AlertTriangle className="w-4 h-4 text-amber-500" />}
          accent={counters.suspect > 0 ? 'text-amber-600 dark:text-amber-400' : undefined}
          onClick={() => onGoToFindings('suspect')}
        />
        <KpiCard
          label="Policy / Other"
          value={counters.policy + counters.permission + counters.unknownFileCount}
          icon={<ShieldAlert className="w-4 h-4 text-violet-500" />}
          onClick={() => onGoToFindings()}
        />
      </section>

      {/* Open findings banner */}
      <section className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-4 flex flex-wrap items-center justify-between gap-4 shadow-sm">
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <span className="font-semibold text-slate-900 dark:text-white">
            Open findings: {formatNumber(openFindings.total)}
          </span>
          <span className="text-xs px-2 py-0.5 rounded-full bg-rose-500/10 text-rose-600 dark:text-rose-400">
            {openFindings.corrupt} corrupt
          </span>
          <span className="text-xs px-2 py-0.5 rounded-full bg-amber-500/10 text-amber-600 dark:text-amber-400">
            {openFindings.suspect} suspect
          </span>
          <span className="text-xs px-2 py-0.5 rounded-full bg-violet-500/10 text-violet-600 dark:text-violet-400">
            {openFindings.policy} policy
          </span>
          {openFindings.permission > 0 && (
            <span className="text-xs px-2 py-0.5 rounded-full bg-rose-500/10 text-rose-600 dark:text-rose-400">
              {openFindings.permission} permission
            </span>
          )}
        </div>
        <button
          onClick={() => onGoToFindings()}
          className="inline-flex items-center gap-1.5 text-sm font-medium text-indigo-600 dark:text-indigo-400 hover:underline"
        >
          View all findings
          <ArrowRight className="w-4 h-4" />
        </button>
      </section>
    </div>
  );
}

function KpiCard({
  label,
  value,
  icon,
  accent,
  onClick,
}: {
  label: string;
  value: number;
  icon: React.ReactNode;
  accent?: string;
  onClick?: () => void;
}) {
  const Tag = onClick ? 'button' : 'div';
  return (
    <Tag
      onClick={onClick}
      className={`rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-4 text-left shadow-sm ${
        onClick ? 'hover:border-indigo-400 dark:hover:border-indigo-500 transition cursor-pointer' : ''
      }`}
    >
      <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400 mb-1">
        <span>{label}</span>
        {icon}
      </div>
      <div className={`text-2xl font-bold font-mono ${accent ?? 'text-slate-900 dark:text-white'}`}>
        {formatNumber(value)}
      </div>
    </Tag>
  );
}
