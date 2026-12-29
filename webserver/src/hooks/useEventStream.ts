import { useEffect, useRef, useState } from 'react';
import { api, authHeaders } from '../api/client';
import type { LogEntry, StatusSnapshot } from '../api/types';

interface StreamState {
  status: StatusSnapshot | null;
  logs: LogEntry[];
  connected: boolean;
  error: string | null;
  lastEventSeq: number;
  refresh: () => void;
}

export function useEventStream(enabled: boolean, onUnauthorized: () => void, apiKeyVersion: number): StreamState {
  const [status, setStatus] = useState<StatusSnapshot | null>(null);
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [connected, setConnected] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [lastEventSeq, setLastEventSeq] = useState(0);
  const [refreshTick, setRefreshTick] = useState(0);
  const statusRef = useRef<StatusSnapshot | null>(null);
  statusRef.current = status;

  useEffect(() => {
    if (!enabled) return;

    let cancelled = false;
    let retryTimer: number | undefined;
    let pollTimer: number | undefined;
    let abortCtrl = new AbortController();

    const startPollingFallback = () => {
      if (pollTimer !== undefined) return;
      const poll = async () => {
        if (cancelled) return;
        try {
          const snap = await api.getStatus();
          if (!cancelled) {
            setStatus(snap);
            setError(null);
          }
        } catch (err) {
          if (!cancelled) {
            const msg = err instanceof Error ? err.message : 'Connection error';
            setError(msg);
          }
        }
        const active = statusRef.current?.state && statusRef.current.state !== 'idle';
        pollTimer = window.setTimeout(poll, active ? 3000 : 15000);
      };
      poll();
    };

    const stopPollingFallback = () => {
      if (pollTimer !== undefined) {
        window.clearTimeout(pollTimer);
        pollTimer = undefined;
      }
    };

    const handleFrame = (eventName: string, rawData: string) => {
      if (!rawData) return;
      try {
        const parsed = JSON.parse(rawData);
        if (eventName === 'snapshot') {
          setStatus(parsed as StatusSnapshot);
        } else if (eventName === 'logs') {
          setLogs(Array.isArray(parsed) ? (parsed as LogEntry[]) : []);
        } else if (eventName === 'log') {
          const entry = parsed?.data as LogEntry | undefined;
          if (entry) {
            setLogs((prev) => [entry, ...prev].slice(0, 100));
          }
        } else if (
          eventName === 'finding.created' ||
          eventName === 'finding.updated' ||
          eventName === 'finding.resolved' ||
          eventName === 'run.started' ||
          eventName === 'run.finished' ||
          eventName === 'run.cancelled'
        ) {
          setLastEventSeq((prev) => (typeof parsed?.seq === 'number' && parsed.seq > 0 ? parsed.seq : prev + 1));
        }
      } catch {
        // ignore malformed frame
      }
    };

    const connect = async () => {
      if (cancelled) return;
      abortCtrl = new AbortController();
      try {
        const resp = await fetch('./api/v1/stream', {
          headers: authHeaders(),
          signal: abortCtrl.signal,
        });
        if (resp.status === 401) {
          setConnected(false);
          onUnauthorized();
          return;
        }
        if (!resp.ok || !resp.body) {
          throw new Error(`Stream HTTP ${resp.status}`);
        }
        setConnected(true);
        setError(null);
        stopPollingFallback();

        const reader = resp.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';

        while (!cancelled) {
          const { value, done } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });

          const blocks = buffer.split('\n\n');
          buffer = blocks.pop() ?? '';
          for (const block of blocks) {
            const lines = block.split('\n');
            let eventName = 'message';
            const dataLines: string[] = [];
            for (const line of lines) {
              if (line.startsWith(':')) continue;
              if (line.startsWith('event:')) {
                eventName = line.slice(6).trim();
              } else if (line.startsWith('data:')) {
                dataLines.push(line.slice(5).trim());
              }
            }
            if (dataLines.length > 0) {
              handleFrame(eventName, dataLines.join('\n'));
            }
          }
        }
      } catch (err) {
        if (!cancelled && !(err instanceof DOMException && err.name === 'AbortError')) {
          setConnected(false);
          setError(err instanceof Error ? err.message : 'Disconnected');
          startPollingFallback();
        }
      }
      if (!cancelled) {
        setConnected(false);
        startPollingFallback();
        retryTimer = window.setTimeout(connect, 3000);
      }
    };

    connect();

    return () => {
      cancelled = true;
      abortCtrl.abort();
      stopPollingFallback();
      if (retryTimer !== undefined) window.clearTimeout(retryTimer);
    };
  }, [enabled, apiKeyVersion, refreshTick, onUnauthorized]);

  return {
    status,
    logs,
    connected,
    error,
    lastEventSeq,
    refresh: () => setRefreshTick((t) => t + 1),
  };
}
