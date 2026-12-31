import { useCallback, useEffect, useState } from 'react';
import { ChevronLeft, ChevronRight, RefreshCw, Search } from 'lucide-react';
import { api } from '../api/client';
import type { Finding, FindingPage, FindingStatus } from '../api/types';
import { formatBytes, formatRelative, splitFilePath } from '../lib/format';
import { FindingDrawer } from '../components/FindingDrawer';

interface FindingsProps {
  initialCategory?: string;
  roots: string[];
  refreshSignal: number;
  onNotify: (msg: string, kind?: 'info' | 'error') => void;
  onChanged: () => void;
}

const STATUS_TABS: Array<{ key: string; label: string }> = [
  { key: 'open', label: 'Open' },
  { key: 'acknowledged', label: 'Acknowledged' },
  { key: 'ignored', label: 'Ignored' },
  { key: 'resolved', label: 'Resolved' },
  { key: 'all', label: 'All' },
];

const CATEGORIES = ['all', 'corrupt', 'suspect', 'policy', 'unrecognized', 'permission'];
const PAGE_SIZE = 25;

export function Findings({ initialCategory, roots, refreshSignal, onNotify, onChanged }: FindingsProps) {
  const [statusFilter, setStatusFilter] = useState('open');
  const [category, setCategory] = useState(initialCategory || 'all');
  const [root, setRoot] = useState('');
  const [query, setQuery] = useState('');
  const [debouncedQ, setDebouncedQ] = useState('');
  const [offset, setOffset] = useState(0);
  const [page, setPage] = useState<FindingPage>({ items: [], total: 0, limit: PAGE_SIZE, offset: 0 });
  const [loading, setLoading] = useState(true);
  const [pruning, setPruning] = useState(false);
  const [selected, setSelected] = useState<Finding | null>(null);

  useEffect(() => {
    if (initialCategory) {
      setCategory(initialCategory);
      setOffset(0);
    }
  }, [initialCategory]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      setDebouncedQ(query);
      setOffset(0);
    }, 250);
    return () => window.clearTimeout(t);
  }, [query]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listFindings({
        status: statusFilter,
        category,
        root: root || undefined,
        q: debouncedQ || undefined,
        sort: '-lastSeenAt',
        limit: PAGE_SIZE,
        offset,
      });
      setPage(res);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : 'Failed to load findings', 'error');
    } finally {
      setLoading(false);
    }
  }, [statusFilter, category, root, debouncedQ, offset, onNotify]);

  useEffect(() => {
    load();
  }, [load, refreshSignal]);

  const handleStatusChange = async (id: string, next: FindingStatus) => {
    try {
      const updated = await api.updateFindingStatus(id, next);
      setSelected(updated);
      onNotify(`Finding marked ${next}`);
      await load();
      onChanged();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : 'Update failed', 'error');
    }
  };

  const handleRecheck = async (id: string) => {
    try {
      const res = await api.recheckFinding(id);
      if (res.resolved) {
        onNotify(`Recheck passed (${res.outcome}) — finding resolved`);
      } else {
        onNotify(`Recheck finished: ${res.outcome}`);
      }
      if (res.finding) setSelected(res.finding);
      else setSelected(null);
      await load();
      onChanged();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : 'Recheck failed', 'error');
    }
  };

  const handleDelete = async (id: string) => {
    try {
      await api.deleteFinding(id);
      setSelected(null);
      onNotify('Finding record dismissed (file on disk untouched)');
      await load();
      onChanged();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : 'Delete failed', 'error');
    }
  };

  const handlePruneMissing = async () => {
    setPruning(true);
    try {
      const res = await api.pruneMissingFindings();
      if (res.resolvedCount > 0) {
        onNotify(`Closed ${res.resolvedCount} missing/deleted ${res.resolvedCount === 1 ? 'finding' : 'findings'}`);
      } else {
        onNotify('No missing/deleted findings found');
      }
      await load();
      onChanged();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : 'Prune missing failed', 'error');
    } finally {
      setPruning(false);
    }
  };

  const totalPages = Math.max(1, Math.ceil(page.total / PAGE_SIZE));
  const currentPage = Math.floor(offset / PAGE_SIZE) + 1;

  return (
    <div className="space-y-4">
      {/* Status tabs & search */}
      <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-4 space-y-3 shadow-sm">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="inline-flex flex-wrap gap-1 bg-slate-100 dark:bg-slate-800 p-1 rounded-lg">
            {STATUS_TABS.map((t) => (
              <button
                key={t.key}
                onClick={() => {
                  setStatusFilter(t.key);
                  setOffset(0);
                }}
                className={`px-3 py-1 rounded-md text-xs font-medium transition ${
                  statusFilter === t.key
                    ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                    : 'text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200'
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <div className="relative">
              <Search className="w-4 h-4 text-slate-400 absolute left-2.5 top-1/2 -translate-y-1/2" />
              <input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Search path or error…"
                className="pl-8 pr-3 py-1.5 rounded-lg text-xs border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 focus:outline-none focus:ring-2 focus:ring-indigo-500 w-56"
              />
            </div>

            {roots.length > 0 && (
              <select
                value={root}
                onChange={(e) => {
                  setRoot(e.target.value);
                  setOffset(0);
                }}
                className="px-2.5 py-1.5 rounded-lg text-xs border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 focus:outline-none focus:ring-2 focus:ring-indigo-500"
              >
                <option value="">All roots</option>
                {roots.map((r) => (
                  <option key={r} value={r}>
                    {r}
                  </option>
                ))}
              </select>
            )}

            <button
              onClick={handlePruneMissing}
              disabled={pruning}
              title="Close open/acknowledged findings whose file no longer exists on disk (e.g. deleted or re-encoded to a new extension). Safe while scanning."
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs font-medium border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-50 transition"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${pruning ? 'animate-spin' : ''}`} />
              {pruning ? 'Checking…' : 'Prune Missing'}
            </button>
          </div>
        </div>

        {/* Category chips */}
        <div className="flex flex-wrap gap-1.5">
          {CATEGORIES.map((c) => (
            <button
              key={c}
              onClick={() => {
                setCategory(c);
                setOffset(0);
              }}
              className={`px-2.5 py-0.5 rounded-full text-xs font-medium capitalize border transition ${
                category === c
                  ? 'bg-indigo-600 text-white border-indigo-600'
                  : 'bg-transparent border-slate-300 dark:border-slate-700 text-slate-600 dark:text-slate-400 hover:border-slate-400'
              }`}
            >
              {c}
            </button>
          ))}
        </div>
      </div>

      {/* Table */}
      <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 overflow-hidden shadow-sm">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 dark:bg-slate-950/60 border-b border-slate-200 dark:border-slate-800 text-slate-500 dark:text-slate-400 uppercase tracking-wide">
              <tr>
                <th className="py-3 px-4 font-semibold">File</th>
                <th className="py-3 px-3 font-semibold">Category</th>
                <th className="py-3 px-3 font-semibold">Reason</th>
                <th className="py-3 px-3 font-semibold text-right">Size</th>
                <th className="py-3 px-3 font-semibold">Last Seen</th>
                <th className="py-3 px-4 font-semibold">Status</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
              {loading && page.items.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-10 text-center text-slate-500 dark:text-slate-400">
                    Loading findings…
                  </td>
                </tr>
              ) : page.items.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-10 text-center text-slate-500 dark:text-slate-400">
                    No findings match the current filters.
                  </td>
                </tr>
              ) : (
                page.items.map((f) => {
                  const { dir, base } = splitFilePath(f.path);
                  return (
                    <tr
                      key={f.id}
                      onClick={() => setSelected(f)}
                      className="cursor-pointer hover:bg-slate-50 dark:hover:bg-slate-800/60 transition"
                    >
                      <td className="py-3 px-4 max-w-xs">
                        <div className="font-medium text-slate-900 dark:text-slate-100 truncate" title={base}>
                          {base}
                        </div>
                        <div className="font-mono text-[11px] text-slate-500 dark:text-slate-400 truncate" title={dir}>
                          {dir}
                        </div>
                      </td>
                      <td className="py-3 px-3">
                        <CategoryBadge category={f.category} />
                      </td>
                      <td className="py-3 px-3 max-w-sm">
                        <span className="font-mono text-slate-700 dark:text-slate-300 line-clamp-2">{f.summary}</span>
                      </td>
                      <td className="py-3 px-3 text-right font-mono text-slate-600 dark:text-slate-300 whitespace-nowrap">
                        {formatBytes(f.sizeBytes)}
                      </td>
                      <td className="py-3 px-3 text-slate-500 dark:text-slate-400 whitespace-nowrap">
                        {formatRelative(f.lastSeenAt)}
                      </td>
                      <td className="py-3 px-4 capitalize text-slate-600 dark:text-slate-300">{f.status}</td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>

        {/* Pagination */}
        <div className="flex items-center justify-between px-4 py-3 border-t border-slate-100 dark:border-slate-800 text-xs text-slate-500 dark:text-slate-400">
          <span>
            {page.total === 0
              ? '0 results'
              : `${offset + 1}–${Math.min(offset + PAGE_SIZE, page.total)} of ${page.total}`}
          </span>
          <div className="inline-flex items-center gap-2">
            <button
              disabled={offset === 0}
              onClick={() => setOffset(Math.max(0, offset - PAGE_SIZE))}
              className="p-1 rounded border border-slate-300 dark:border-slate-700 disabled:opacity-40 hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              <ChevronLeft className="w-4 h-4" />
            </button>
            <span>
              Page {currentPage} / {totalPages}
            </span>
            <button
              disabled={offset + PAGE_SIZE >= page.total}
              onClick={() => setOffset(offset + PAGE_SIZE)}
              className="p-1 rounded border border-slate-300 dark:border-slate-700 disabled:opacity-40 hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              <ChevronRight className="w-4 h-4" />
            </button>
          </div>
        </div>
      </div>

      <FindingDrawer
        finding={selected}
        onClose={() => setSelected(null)}
        onStatusChange={handleStatusChange}
        onRecheck={handleRecheck}
        onDelete={handleDelete}
      />
    </div>
  );
}

function CategoryBadge({ category }: { category: string }) {
  const styles: Record<string, string> = {
    corrupt: 'bg-rose-500/15 text-rose-700 dark:text-rose-300',
    permission: 'bg-rose-500/15 text-rose-700 dark:text-rose-300',
    suspect: 'bg-amber-500/15 text-amber-700 dark:text-amber-300',
    policy: 'bg-violet-500/15 text-violet-700 dark:text-violet-300',
    unrecognized: 'bg-slate-500/15 text-slate-700 dark:text-slate-300',
  };
  return (
    <span className={`px-2 py-0.5 rounded-full text-[11px] font-semibold capitalize ${styles[category] ?? styles.unrecognized}`}>
      {category}
    </span>
  );
}
