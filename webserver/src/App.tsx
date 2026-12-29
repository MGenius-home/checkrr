import { useCallback, useEffect, useState } from 'react';
import { KeyRound, X } from 'lucide-react';
import { api, getStoredApiKey, onUnauthorized, setStoredApiKey } from './api/client';
import type { FindingCounts } from './api/types';
import { useEventStream } from './hooks/useEventStream';
import { Layout, type NavTab } from './components/Layout';
import { Dashboard } from './pages/Dashboard';
import { Findings } from './pages/Findings';
import { HistorySystem } from './pages/HistorySystem';

const EMPTY_COUNTS: FindingCounts = {
  total: 0,
  corrupt: 0,
  suspect: 0,
  policy: 0,
  unrecognized: 0,
  permission: 0,
};

export default function App() {
  const [tab, setTab] = useState<NavTab>('dashboard');
  const [findingCategory, setFindingCategory] = useState<string | undefined>(undefined);
  const [dark, setDark] = useState(true);
  const [apiKeyOpen, setApiKeyOpen] = useState(false);
  const [apiKeyInput, setApiKeyInput] = useState(() => getStoredApiKey());
  const [apiKeyVersion, setApiKeyVersion] = useState(0);
  const [busyAction, setBusyAction] = useState(false);
  const [toast, setToast] = useState<{ msg: string; kind: 'info' | 'error' } | null>(null);
  const [openFindings, setOpenFindings] = useState<FindingCounts>(EMPTY_COUNTS);
  const [checkPaths, setCheckPaths] = useState<string[]>([]);
  const [manualTick, setManualTick] = useState(0);

  const notify = useCallback((msg: string, kind: 'info' | 'error' = 'info') => {
    setToast({ msg, kind });
    window.setTimeout(() => {
      setToast((cur) => (cur?.msg === msg ? null : cur));
    }, 4000);
  }, []);

  const handleUnauth = useCallback(() => {
    setApiKeyOpen(true);
  }, []);

  useEffect(() => {
    onUnauthorized(handleUnauth);
  }, [handleUnauth]);

  useEffect(() => {
    const root = document.documentElement;
    if (dark) root.classList.add('dark');
    else root.classList.remove('dark');
  }, [dark]);

  const { status, logs, connected, lastEventSeq, refresh } = useEventStream(true, handleUnauth, apiKeyVersion);

  const refreshCounts = useCallback(async () => {
    try {
      const sum = await api.getSummary(0);
      setOpenFindings(sum.openFindings);
    } catch {
      // handled by api client
    }
  }, []);

  useEffect(() => {
    refreshCounts();
  }, [refreshCounts, lastEventSeq, manualTick, apiKeyVersion]);

  useEffect(() => {
    api
      .getSystem()
      .then((sys) => setCheckPaths(sys.config.checkPaths ?? []))
      .catch(() => {});
  }, [apiKeyVersion]);

  const handleStartScan = async (paths?: string[]) => {
    setBusyAction(true);
    try {
      await api.startScan(paths);
      notify(paths?.length ? `Started scoped scan for ${paths[0]}` : 'Started full read-only scan');
      refresh();
    } catch (err) {
      notify(err instanceof Error ? err.message : 'Failed to start scan', 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const handleCancelScan = async () => {
    setBusyAction(true);
    try {
      await api.cancelScan();
      notify('Requested scan cancellation');
    } catch (err) {
      notify(err instanceof Error ? err.message : 'Failed to cancel scan', 'error');
    } finally {
      setBusyAction(false);
    }
  };

  const saveApiKey = () => {
    setStoredApiKey(apiKeyInput);
    setApiKeyOpen(false);
    setApiKeyVersion((v) => v + 1);
    notify(apiKeyInput.trim() ? 'API key saved' : 'API key cleared');
  };

  const combinedRefresh = lastEventSeq + manualTick;

  return (
    <Layout
      tab={tab}
      onTabChange={(t) => {
        setTab(t);
        if (t !== 'findings') setFindingCategory(undefined);
      }}
      status={status}
      openFindingCount={openFindings.total}
      checkPaths={checkPaths}
      connected={connected}
      dark={dark}
      onToggleTheme={() => setDark((d) => !d)}
      onStartScan={handleStartScan}
      onCancelScan={handleCancelScan}
      onOpenApiKey={() => setApiKeyOpen(true)}
      busyAction={busyAction}
    >
      {tab === 'dashboard' && (
        <Dashboard
          status={status}
          logs={logs}
          openFindings={openFindings}
          onGoToFindings={(cat) => {
            setFindingCategory(cat);
            setTab('findings');
          }}
        />
      )}
      {tab === 'findings' && (
        <Findings
          initialCategory={findingCategory}
          roots={checkPaths}
          refreshSignal={combinedRefresh}
          onNotify={notify}
          onChanged={() => setManualTick((t) => t + 1)}
        />
      )}
      {tab === 'history' && <HistorySystem refreshSignal={combinedRefresh} />}

      {/* API Key Modal */}
      {apiKeyOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
          <div className="fixed inset-0 bg-slate-950/60 backdrop-blur-sm" onClick={() => setApiKeyOpen(false)} />
          <div className="relative w-full max-w-md rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-6 shadow-2xl space-y-4">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2 font-semibold">
                <KeyRound className="w-4 h-4 text-indigo-500" />
                API Key Authentication
              </div>
              <button onClick={() => setApiKeyOpen(false)} className="text-slate-400 hover:text-slate-200">
                <X className="w-4 h-4" />
              </button>
            </div>
            <p className="text-xs text-slate-600 dark:text-slate-400">
              Enter your checkrr API key (`webserver.apikey` or `webserver.apikey_readonly`). It is stored locally in your
              browser and sent in the `X-Api-Key` header.
            </p>
            <input
              type="password"
              value={apiKeyInput}
              onChange={(e) => setApiKeyInput(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && saveApiKey()}
              placeholder="Paste API key…"
              className="w-full px-3 py-2 rounded-lg text-sm font-mono border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 focus:outline-none focus:ring-2 focus:ring-indigo-500"
            />
            <div className="flex justify-end gap-2">
              <button
                onClick={() => setApiKeyOpen(false)}
                className="px-3 py-1.5 rounded-lg text-xs font-medium border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                Cancel
              </button>
              <button
                onClick={saveApiKey}
                className="px-3 py-1.5 rounded-lg text-xs font-semibold bg-indigo-600 hover:bg-indigo-500 text-white"
              >
                Save Key
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Toast */}
      {toast && (
        <div
          className={`fixed bottom-5 right-5 z-50 px-4 py-2.5 rounded-lg shadow-lg text-xs font-medium text-white ${
            toast.kind === 'error' ? 'bg-rose-600' : 'bg-slate-900 dark:bg-indigo-600'
          }`}
        >
          {toast.msg}
        </div>
      )}
    </Layout>
  );
}
