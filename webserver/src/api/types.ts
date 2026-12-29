export type ScanStateName =
  | 'idle'
  | 'starting'
  | 'inventorying'
  | 'scanning'
  | 'cancelling'
  | 'finishing';

export type FindingCategory = 'corrupt' | 'suspect' | 'policy' | 'unrecognized' | 'permission';
export type FindingSeverity = 'error' | 'warning';
export type FindingStatus = 'open' | 'acknowledged' | 'ignored' | 'resolved';

export interface RunInventory {
  files: number;
  bytes: number;
  known: number;
  new: number;
}

export interface RunCounters {
  filesChecked: number;
  hashMatches: number;
  hashMismatches: number;
  videoFiles: number;
  audioFiles: number;
  nonVideo: number;
  unknownFileCount: number;
  corrupt: number;
  suspect: number;
  policy: number;
  permission: number;
  vanished: number;
  errors: number;
  sonarrSubmissions: number;
  radarrSubmissions: number;
  lidarrSubmissions: number;
}

export interface InventoryProgress {
  filesFound: number;
  bytesFound: number;
  dirsWalked: number;
  currentRoot?: string;
  currentDir?: string;
  knownFiles: number;
  newFiles: number;
}

export interface ScanProgress {
  processed: number;
  total: number;
  percent: number;
  bytesProcessed: number;
  totalBytes: number;
  bytesPercent: number;
  filesPerSec: number;
  bytesPerSec: number;
  etaSec?: number;
  currentRoot?: string;
}

export interface RootProgress {
  path: string;
  total: number;
  processed: number;
  bytes: number;
  percent: number;
  corrupt: number;
  suspect: number;
  policy: number;
}

export interface ActiveJob {
  path: string;
  root: string;
  stage: string;
  stageDetail?: string;
  stagePercent?: number;
  sizeBytes: number;
  startedAt: string;
}

export interface RecentOutcome {
  path: string;
  root: string;
  outcome: string;
  category?: string;
  reason?: string;
  durationMs: number;
  finishedAt: string;
}

export interface RunRecord {
  id: string;
  trigger: string;
  status: string;
  readonly: boolean;
  paths: string[];
  startedAt: string;
  inventoryDoneAt?: string;
  finishedAt?: string;
  durationMs: number;
  inventory: RunInventory;
  counters: RunCounters;
  roots: RootProgress[];
  error?: string;
}

export interface StatusSnapshot {
  runId?: string;
  state: ScanStateName;
  trigger?: string;
  readonly: boolean;
  workers?: number;
  startedAt?: string;
  inventoryDoneAt?: string;
  elapsedMs: number;
  inventory: InventoryProgress;
  scan: ScanProgress;
  roots: RootProgress[];
  counters: RunCounters;
  current: ActiveJob[];
  recent: RecentOutcome[];
  version: number;
  nextRunAt?: string;
  lastRun?: RunRecord;
}

export interface FindingCounts {
  total: number;
  corrupt: number;
  suspect: number;
  policy: number;
  unrecognized: number;
  permission: number;
}

export interface Finding {
  id: string;
  path: string;
  root: string;
  category: FindingCategory;
  severity: FindingSeverity;
  status: FindingStatus;
  summary: string;
  details: string;
  fileExt: string;
  sizeBytes: number;
  durationSec: number;
  videoCodec?: string;
  audioCodec?: string;
  firstSeenAt: string;
  lastSeenAt: string;
  lastRunId: string;
  resolvedAt?: string;
  resolvedReason?: string;
}

export interface FindingPage {
  items: Finding[];
  total: number;
  limit: number;
  offset: number;
}

export interface RecheckResult {
  path: string;
  outcome: string;
  resolved: boolean;
  finding?: Finding;
  durationMs: number;
  readonly: boolean;
}

export interface SummaryResponse {
  state: ScanStateName;
  readonly: boolean;
  headline: string;
  progress: Record<string, unknown>;
  current: ActiveJob[];
  thisRun: Record<string, number>;
  openFindings: FindingCounts;
  recentFindings: Array<{
    id: string;
    category: FindingCategory;
    severity: FindingSeverity;
    path: string;
    summary: string;
  }>;
  lastCompletedRun?: {
    id: string;
    status: string;
    finishedAt: string;
    durationMs: number;
    filesChecked: number;
    newFindings: number;
  };
  nextRunAt?: string;
  attention: string[];
}

export interface LogEntry {
  timestamp: string;
  level: string;
  message: string;
  fields?: Record<string, unknown>;
}

export interface NameCount {
  name: string;
  count: number;
  bytes?: number;
}

export interface RootStat {
  root: string;
  files: number;
  bytes: number;
  openFindings: number;
}

export interface LibraryStats {
  totalFiles: number;
  totalBytes: number;
  byRoot: RootStat[];
  byMediaType: NameCount[];
  byVideoCodec: NameCount[];
  byAudioCodec: NameCount[];
  byResolution: NameCount[];
}

export interface ConnectionStatus {
  name: string;
  type: string;
  address?: string;
  enabled: boolean;
  reachable: boolean;
  mode: string;
  lastError?: string;
}

export interface SystemInfo {
  version: string;
  uptimeSec: number;
  readonly: boolean;
  arrEnabled: boolean;
  cron: string;
  nextRunAt?: string;
  config: {
    readonly: boolean;
    arrEnabled: boolean;
    workers?: number;
    checkPaths: string[];
    ignoreExts: string[];
    ignorePaths: string[];
    ignoreHidden: boolean;
    requireAudio: boolean;
    ffprobe: boolean;
    ffmpegQuick: boolean;
    ffmpegQuickSeconds: number;
    ffmpegQuickWindows: number;
    ffmpegQuickConfirm: boolean;
    ffmpegFull: boolean;
    ffmpegHwaccel: string;
    removeVideo: string[];
    removeAudio: string[];
    removeLang: string[];
    removeSubtitle: string[];
    progressLogPct: number;
    notifiers: string[];
  };
  connections: ConnectionStatus[];
  auth: {
    enabled: boolean;
    readOnlyKeySet: boolean;
    bypassCidrs: string[];
  };
  mcp: {
    enabled: boolean;
    allowWrite: boolean;
  };
}
