export type BatchStatus = 'busy' | 'completed' | 'failed';

export type PayloadStatus = 'queued' | 'processing' | 'completed' | 'failed';

export type KeyFormat = 'paths' | 'flat';

export interface UploadBatchResponse {
  batchId: string;
  status: BatchStatus;
  payloadCount: number;
  totalBytes: number;
  createdAt: string;
}

export interface BatchProgress {
  totalPayloads: number;
  processedPayloads: number;
  totalBytes: number;
  bytesProcessed: number;
}

export interface BatchSummary {
  batchId: string;
  status: BatchStatus;
  progress: BatchProgress;
  diagnosticsCount: number;
  payloadsWithDiagnostics: number;
  errorMessage?: string;
  createdAt: string;
  updatedAt: string;
  completedAt?: string;
}

export interface ListBatchesResponse {
  batches: BatchSummary[];
  total: number;
  limit: number;
  offset: number;
}

export interface DocumentExtract {
  index: number;
  startOffset: number;
  endOffset: number;
  keys: string[];
}

export interface HexContext {
  startOffset: number;
  focusOffset: number;
  hex: string;
  ascii: string;
}

export interface PayloadDiagnostic {
  code: string;
  offset: number;
  candidateStart: number;
  message: string;
  context?: HexContext;
}

export interface ExtractionStats {
  bytesProcessed: number;
  documentsFound: number;
  falseStartsSkipped: number;
  diagnosticsCount: number;
  suppressedDiagnostics: number;
  suppressedDocuments?: number;
  rewindsPerformed: number;
}

export interface PayloadExtract {
  payloadIndex: number;
  filename?: string;
  status: PayloadStatus;
  sizeBytes: number;
  bytesProcessed: number;
  keys: string[];
  documents: DocumentExtract[];
  diagnostics: PayloadDiagnostic[];
  stats: ExtractionStats;
  errorMessage?: string;
  completedAt?: string;
}

export interface Batch extends BatchSummary {
  extracts: PayloadExtract[];
}

export type BatchEventType =
  'snapshot' | 'progress' | 'payload_completed' | 'batch_completed' | 'batch_failed';

export interface BatchEvent {
  type: BatchEventType;
  batchId: string;
  status: BatchStatus;
  progress: BatchProgress;
  diagnosticsCount: number;
  payloadsWithDiagnostics: number;
  payloadIndex?: number;
  payloadStatus?: PayloadStatus;
  errorMessage?: string;
  timestamp: string;
  batch?: Batch;
}

export interface LatencySummary {
  count: number;
  minMs: number;
  maxMs: number;
  avgMs: number;
}

export interface MetricsSnapshot {
  uptimeSeconds: number;
  activeWorkers: number;
  queueDepth: number;
  queueCapacity: number;
  batchesSubmitted: number;
  batchesRejectedQueueFull: number;
  batchesCompleted: number;
  batchesFailed: number;
  payloadsProcessed: number;
  payloadsFailed: number;
  bytesProcessed: number;
  documentsExtracted: number;
  diagnosticsTotal: number;
  diagnosticsByCode: Record<string, number>;
  extractionLatencyMs: LatencySummary;
}

export interface ErrorEnvelope {
  error: {
    code: string;
    message: string;
  };
}

export interface HealthResponse {
  status: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

export function isErrorEnvelope(value: unknown): value is ErrorEnvelope {
  if (!isRecord(value)) {
    return false;
  }
  const err = value.error;
  if (!isRecord(err)) {
    return false;
  }
  return typeof err.code === 'string' && typeof err.message === 'string';
}

export function isBatchEvent(value: unknown): value is BatchEvent {
  if (!isRecord(value)) {
    return false;
  }
  return (
    typeof value.type === 'string' &&
    typeof value.batchId === 'string' &&
    typeof value.status === 'string' &&
    isRecord(value.progress)
  );
}
