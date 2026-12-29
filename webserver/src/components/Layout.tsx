import { useState, type ReactNode } from 'react';
import {
  Activity,
  AlertTriangle,
  History,
  KeyRound,
  Moon,
  Play,
  ShieldCheck,
  Square,
  Sun,
  ChevronDown,
} from 'lucide-react';
import type { StatusSnapshot } from '../api/types';
import { formatRelative } from '../lib/format';

export type NavTab = 'dashboard' | 'findings' | 'history';

interface LayoutProps {
  tab: NavTab;
  onTabChange: (t: NavTab) => void;
  status: StatusSnapshot | null;
  openFindingCount: number;
  checkPaths: string[];
  connected: boolean;
  dark: boolean;
  onToggleTheme: () => void;
  onStartScan: (paths?: string[]) => void;
  onCancelScan: () => void;
  onOpenApiKey: () => void;
  busyAction: boolean;
  children: ReactNode;
}

const STATE_BADGE: Record<string, { label: string; dot: string; text: string }> = {
  idle: { label: 'Idle', dot: 'bg-emerald-500', text: 'text-emerald-600 dark:text-emerald-400' },
  starting: { label: 'Starting', dot: 'bg-sky-500 animate-pulse', text: 'text-sky-600 dark:text-sky-400' },
  inventorying: { label: 'Inventorying', dot: 'bg-sky-500 animate-pulse', text: 'text-sky-600 dark:text-sky-400' },
  scanning: { label: 'Scanning', dot: 'bg-indigo-500 animate-pulse', text: 'text-indigo-600 dark:text-indigo-400' },
  cancelling: { label: 'Cancelling', dot: 'bg-amber-500 animate-pulse', text: 'text-amber-600 dark:text-amber-400' },
  finishing: { label: 'Finishing', dot: 'bg-indigo-500 animate-pulse', text: 'text-indigo-600 dark:text-indigo-400' },
};

export function Layout({
  tab,
  onTabChange,
  status,
  openFindingCount,
  checkPaths,
  connected,
  dark,
  onToggleTheme,
  onStartScan,
  onCancelScan,
  onOpenApiKey,
  busyAction,
  children,
}: LayoutProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const state = status?.state ?? 'idle';
  const running = state !== 'idle';
  const badge = STATE_BADGE[state] ?? STATE_BADGE.idle;
  const readOnly = status?.readonly ?? true;

  return (
    <div className="min-h-screen flex flex-col">
      <header className="sticky top-0 z-30 border-b border-slate-200 dark:border-slate-800 bg-white/90 dark:bg-slate-950/90 backdrop-blur">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 h-16 flex items-center justify-between gap-4">
          {/* Left: Brand & status */}
          <div className="flex items-center gap-3 min-w-0">
            <span className="font-mono font-bold text-lg tracking-wider text-slate-900 dark:text-white">
              checkrr
            </span>
            <span className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-xs font-medium bg-slate-100 dark:bg-slate-800/90 border border-slate-200 dark:border-slate-700">
              <span className={`w-2 h-2 rounded-full ${badge.dot}`} />
              <span className={badge.text}>{badge.label}</span>
            </span>
            {readOnly && (
              <span
                title="Strictly read-only: files are never modified or deleted and *arr actions are disabled"
                className="hidden sm:inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 border border-emerald-500/20"
              >
                <ShieldCheck className="w-3.5 h-3.5" />
                Read-Only
              </span>
            )}
          </div>

          {/* Right: Schedule + Actions */}
          <div className="flex items-center gap-2 sm:gap-3">
            {status?.nextRunAt && !running && (
              <span className="hidden lg:inline text-xs text-slate-500 dark:text-slate-400">
                Next run {formatRelative(status.nextRunAt)}
              </span>
            )}
            <span
              className={`hidden md:inline-block w-2 h-2 rounded-full ${connected ? 'bg-emerald-500' : 'bg-amber-500'}`}
              title={connected ? 'Live stream connected' : 'Using polling fallback'}
            />

            {running ? (
              <button
                onClick={onCancelScan}
                disabled={busyAction || state === 'cancelling'}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold bg-amber-600 hover:bg-amber-500 disabled:opacity-50 text-white transition"
              >
                <Square className="w-3.5 h-3.5 fill-current" />
                {state === 'cancelling' ? 'Cancelling…' : 'Cancel'}
              </button>
            ) : (
              <div className="relative inline-flex">
                <button
                  onClick={() => onStartScan()}
                  disabled={busyAction}
                  className={`inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 text-white transition ${
                    checkPaths.length > 1 ? 'rounded-l-lg' : 'rounded-lg'
                  }`}
                >
                  <Play className="w-3.5 h-3.5 fill-current" />
                  Run Scan
                </button>
                {checkPaths.length > 1 && (
                  <button
                    onClick={() => setMenuOpen((o) => !o)}
                    disabled={busyAction}
                    aria-label="Scan specific root"
                    className="px-1.5 py-1.5 rounded-r-lg border-l border-indigo-500 bg-indigo-600 hover:bg-indigo-500 text-white transition"
                  >
                    <ChevronDown className="w-3.5 h-3.5" />
                  </button>
                )}
                {menuOpen && (
                  <div
                    onMouseLeave={() => setMenuOpen(false)}
                    className="absolute right-0 top-full mt-1 w-64 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 shadow-xl py-1 z-50"
                  >
                    <div className="px-3 py-1.5 text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-slate-400">
                      Scan single root
                    </div>
                    {checkPaths.map((p) => (
                      <button
                        key={p}
                        onClick={() => {
                          setMenuOpen(false);
                          onStartScan([p]);
                        }}
                        className="w-full text-left px-3 py-1.5 text-xs font-mono truncate hover:bg-slate-100 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200"
                      >
                        {p}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}

            <button
              onClick={onOpenApiKey}
              title="API key settings"
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white hover:bg-slate-100 dark:hover:bg-slate-800 transition"
            >
              <KeyRound className="w-4 h-4" />
            </button>
            <button
              onClick={onToggleTheme}
              title="Toggle theme"
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white hover:bg-slate-100 dark:hover:bg-slate-800 transition"
            >
              {dark ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
          </div>
        </div>

        {/* Nav tabs */}
        <nav className="max-w-7xl mx-auto px-4 sm:px-6 flex gap-6 border-t border-slate-100 dark:border-slate-800/80">
          <NavItem active={tab === 'dashboard'} onClick={() => onTabChange('dashboard')}>
            <Activity className="w-4 h-4" />
            Dashboard
          </NavItem>
          <NavItem active={tab === 'findings'} onClick={() => onTabChange('findings')}>
            <AlertTriangle className="w-4 h-4" />
            Findings
            {openFindingCount > 0 && (
              <span className="ml-1 px-1.5 py-0.5 text-[10px] font-semibold rounded-full bg-rose-500/15 text-rose-600 dark:text-rose-400">
                {openFindingCount}
              </span>
            )}
          </NavItem>
          <NavItem active={tab === 'history'} onClick={() => onTabChange('history')}>
            <History className="w-4 h-4" />
            History &amp; System
          </NavItem>
        </nav>
      </header>

      <main className="flex-1 max-w-7xl w-full mx-auto px-4 sm:px-6 py-6">{children}</main>
    </div>
  );
}

function NavItem({ active, onClick, children }: { active: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      onClick={onClick}
      className={`inline-flex items-center gap-2 py-3 text-sm font-medium border-b-2 transition ${
        active
          ? 'border-indigo-500 text-indigo-600 dark:text-indigo-400'
          : 'border-transparent text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200'
      }`}
    >
      {children}
    </button>
  );
}
