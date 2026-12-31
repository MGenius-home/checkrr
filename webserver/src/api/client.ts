import type {
  Finding,
  FindingPage,
  FindingStatus,
  LibraryStats,
  RecheckResult,
  RunRecord,
  StatusSnapshot,
  SummaryResponse,
  SystemInfo,
} from './types';

const API_KEY_STORAGE = 'checkrr_api_key';

export function getStoredApiKey(): string {
  try {
    return localStorage.getItem(API_KEY_STORAGE) ?? '';
  } catch {
    return '';
  }
}

export function setStoredApiKey(key: string): void {
  try {
    if (key.trim()) {
      localStorage.setItem(API_KEY_STORAGE, key.trim());
    } else {
      localStorage.removeItem(API_KEY_STORAGE);
    }
  } catch {
    // ignore storage errors
  }
}

export function authHeaders(): Record<string, string> {
  const key = getStoredApiKey();
  return key ? { 'X-Api-Key': key } : {};
}

export class ApiError extends Error {
  status: number;
  code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

let unauthorizedHandler: (() => void) | null = null;
export function onUnauthorized(cb: () => void): void {
  unauthorizedHandler = cb;
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...authHeaders(),
    ...(init.headers as Record<string, string> | undefined),
  };
  if (init.body && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json';
  }
  const resp = await fetch(path, { ...init, headers });
  if (resp.status === 401) {
    unauthorizedHandler?.();
  }
  if (!resp.ok) {
    let code = 'http_error';
    let msg = `Request failed (${resp.status})`;
    try {
      const data = (await resp.json()) as { error?: { code?: string; message?: string } };
      if (data?.error?.code) code = data.error.code;
      if (data?.error?.message) msg = data.error.message;
    } catch {
      // ignore non-json error body
    }
    throw new ApiError(resp.status, code, msg);
  }
  if (resp.status === 204) {
    return undefined as T;
  }
  return (await resp.json()) as T;
}

export const api = {
  getStatus: () => request<StatusSnapshot>('./api/v1/status'),
  getSummary: (includeFindings = 5) =>
    request<SummaryResponse>(`./api/v1/summary?includeFindings=${includeFindings}`),
  startScan: (paths?: string[]) =>
    request<{ runId: string; status: string }>('./api/v1/scans', {
      method: 'POST',
      body: paths && paths.length > 0 ? JSON.stringify({ paths }) : undefined,
    }),
  cancelScan: () => request<{ status: string }>('./api/v1/scans/current', { method: 'DELETE' }),
  listRuns: (limit = 30) => request<{ items: RunRecord[] }>(`./api/v1/runs?limit=${limit}`),
  listFindings: (params: {
    status?: string;
    category?: string;
    root?: string;
    q?: string;
    sort?: string;
    limit?: number;
    offset?: number;
  }) => {
    const qs = new URLSearchParams();
    if (params.status) qs.set('status', params.status);
    if (params.category) qs.set('category', params.category);
    if (params.root) qs.set('root', params.root);
    if (params.q) qs.set('q', params.q);
    if (params.sort) qs.set('sort', params.sort);
    if (params.limit) qs.set('limit', String(params.limit));
    if (params.offset !== undefined) qs.set('offset', String(params.offset));
    return request<FindingPage>(`./api/v1/findings?${qs.toString()}`);
  },
  getFinding: (id: string) => request<Finding>(`./api/v1/findings/${encodeURIComponent(id)}`),
  updateFindingStatus: (id: string, status: FindingStatus) =>
    request<Finding>(`./api/v1/findings/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify({ status }),
    }),
  deleteFinding: (id: string) =>
    request<{ deleted: boolean; id: string }>(`./api/v1/findings/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  recheckFinding: (id: string) =>
    request<RecheckResult>(`./api/v1/findings/${encodeURIComponent(id)}/recheck`, {
      method: 'POST',
    }),
  pruneMissingFindings: () =>
    request<{ resolvedCount: number; items: Finding[] }>('./api/v1/findings/prune-missing', {
      method: 'POST',
    }),
  getLibraryStats: () => request<LibraryStats>('./api/v1/library/stats'),
  getSystem: () => request<SystemInfo>('./api/v1/system'),
};
