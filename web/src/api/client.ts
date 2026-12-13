import {
  isErrorEnvelope,
  type Batch,
  type BatchStatus,
  type HealthResponse,
  type KeyFormat,
  type ListBatchesResponse,
  type MetricsSnapshot,
  type UploadBatchResponse,
} from './types.ts';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfterSeconds: number | undefined;

  constructor(status: number, code: string, message: string, retryAfterSeconds?: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.retryAfterSeconds = retryAfterSeconds;
  }
}

function apiBase(): string {
  const configured = import.meta.env.VITE_API_BASE_URL;
  if (typeof configured !== 'string' || configured.length === 0) {
    return '';
  }
  return configured.replace(/\/+$/, '');
}

function parseRetryAfter(headerValue: string | null): number | undefined {
  if (!headerValue) {
    return undefined;
  }
  const parsed = Number.parseInt(headerValue.trim(), 10);
  if (Number.isFinite(parsed) && parsed > 0) {
    return parsed;
  }
  return undefined;
}

async function parseErrorResponse(resp: Response): Promise<ApiError> {
  const retryAfter = parseRetryAfter(resp.headers.get('Retry-After'));
  try {
    const body: unknown = await resp.json();
    if (isErrorEnvelope(body)) {
      return new ApiError(resp.status, body.error.code, body.error.message, retryAfter);
    }
  } catch {
    // Non-JSON error body; fall back to HTTP status text.
  }
  const fallbackMsg = resp.statusText || `HTTP ${String(resp.status)}`;
  return new ApiError(resp.status, 'http_error', fallbackMsg, retryAfter);
}

async function requestJSON<T>(path: string, init: RequestInit): Promise<T> {
  const resp = await fetch(`${apiBase()}${path}`, init);
  if (!resp.ok) {
    throw await parseErrorResponse(resp);
  }
  return (await resp.json()) as T;
}

export async function uploadBatchFiles(
  files: readonly File[],
  signal?: AbortSignal,
): Promise<UploadBatchResponse> {
  const form = new FormData();
  for (const file of files) {
    form.append('files', file, file.name);
  }
  const init: RequestInit = {
    method: 'POST',
    body: form,
  };
  if (signal) {
    init.signal = signal;
  }
  return requestJSON<UploadBatchResponse>('/v1/batches', init);
}

export interface ListBatchesParams {
  limit?: number;
  offset?: number;
  status?: BatchStatus | 'all';
}

export async function listBatches(
  params: ListBatchesParams,
  signal?: AbortSignal,
): Promise<ListBatchesResponse> {
  const query = new URLSearchParams();
  if (params.limit !== undefined) {
    query.set('limit', String(params.limit));
  }
  if (params.offset !== undefined) {
    query.set('offset', String(params.offset));
  }
  if (params.status && params.status !== 'all') {
    query.set('status', params.status);
  }
  const qs = query.toString();
  const path = qs ? `/v1/batches?${qs}` : '/v1/batches';
  const init: RequestInit = { method: 'GET' };
  if (signal) {
    init.signal = signal;
  }
  return requestJSON<ListBatchesResponse>(path, init);
}

export async function getBatch(
  batchId: string,
  keyFormat: KeyFormat,
  signal?: AbortSignal,
): Promise<Batch> {
  const query = new URLSearchParams({ keyFormat });
  const path = `/v1/batches/${encodeURIComponent(batchId)}?${query.toString()}`;
  const init: RequestInit = { method: 'GET' };
  if (signal) {
    init.signal = signal;
  }
  return requestJSON<Batch>(path, init);
}

export async function getHealth(signal?: AbortSignal): Promise<HealthResponse> {
  const init: RequestInit = { method: 'GET', cache: 'no-store' };
  if (signal) {
    init.signal = signal;
  }
  return requestJSON<HealthResponse>('/healthz', init);
}

export async function getMetrics(signal?: AbortSignal): Promise<MetricsSnapshot> {
  const init: RequestInit = { method: 'GET', cache: 'no-store' };
  if (signal) {
    init.signal = signal;
  }
  return requestJSON<MetricsSnapshot>('/metrics', init);
}

export function batchEventsUrl(batchId: string, keyFormat: KeyFormat): string {
  const query = new URLSearchParams({ keyFormat });
  return `${apiBase()}/v1/batches/${encodeURIComponent(batchId)}/events?${query.toString()}`;
}

export function formatApiErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.retryAfterSeconds !== undefined) {
      return `${err.message} (retry after ${String(err.retryAfterSeconds)}s)`;
    }
    return err.message;
  }
  if (err instanceof Error) {
    return err.message;
  }
  return 'Unexpected request error';
}
