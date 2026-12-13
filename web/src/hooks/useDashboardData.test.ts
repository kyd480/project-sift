import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BatchStatus, MetricsSnapshot } from '../api/types.ts';
import { useDashboardData } from './useDashboardData.ts';

function jsonResponse(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeMetrics(activeWorkers: number, queueDepth: number): MetricsSnapshot {
  return {
    uptimeSeconds: 10,
    activeWorkers,
    queueDepth,
    queueCapacity: 64,
    batchesSubmitted: 1,
    batchesRejectedQueueFull: 0,
    batchesCompleted: activeWorkers === 0 ? 1 : 0,
    batchesFailed: 0,
    payloadsProcessed: activeWorkers === 0 ? 1 : 0,
    payloadsFailed: 0,
    bytesProcessed: 100,
    documentsExtracted: 1,
    diagnosticsTotal: 0,
    diagnosticsByCode: {},
    extractionLatencyMs: { count: 1, minMs: 1, maxMs: 1, avgMs: 1 },
  };
}

function makeBatchList(status: BatchStatus) {
  return {
    batches: [
      {
        batchId: 'b_1',
        status,
        progress: {
          totalPayloads: 1,
          processedPayloads: status === 'busy' ? 0 : 1,
          totalBytes: 100,
          bytesProcessed: status === 'busy' ? 50 : 100,
        },
        diagnosticsCount: 0,
        payloadsWithDiagnostics: 0,
        createdAt: '2026-12-12T20:00:00Z',
        updatedAt: '2026-12-12T20:00:01Z',
      },
    ],
    total: 1,
    limit: 20,
    offset: 0,
  };
}

function countUrlCalls(urls: readonly string[], prefix: string): number {
  return urls.filter((url) => url.startsWith(prefix)).length;
}

describe('useDashboardData', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('skips periodic /v1/batches polling when no batches are busy', async () => {
    const urls: string[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = typeof input === 'string' ? input : '';
      urls.push(url);
      if (url === '/healthz') {
        return Promise.resolve(jsonResponse({ status: 'ok' }));
      }
      if (url === '/metrics') {
        return Promise.resolve(jsonResponse(makeMetrics(0, 0)));
      }
      if (url.startsWith('/v1/batches')) {
        return Promise.resolve(jsonResponse(makeBatchList('completed')));
      }
      return Promise.reject(new Error(`Unexpected URL: ${url}`));
    });

    const { result } = renderHook(() => useDashboardData());

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(result.current.connectionState).toBe('healthy');
    expect(result.current.batches[0]?.status).toBe('completed');
    expect(countUrlCalls(urls, '/v1/batches')).toBe(1);
    expect(countUrlCalls(urls, '/healthz')).toBe(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    expect(countUrlCalls(urls, '/healthz')).toBe(2);
    expect(countUrlCalls(urls, '/metrics')).toBe(2);
    expect(countUrlCalls(urls, '/v1/batches')).toBe(1);
  });

  it('polls /v1/batches on the 10s cadence while busy, then stops once completed', async () => {
    let phase: 'busy' | 'completed' = 'busy';
    const urls: string[] = [];

    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = typeof input === 'string' ? input : '';
      urls.push(url);
      if (url === '/healthz') {
        return Promise.resolve(jsonResponse({ status: 'ok' }));
      }
      if (url === '/metrics') {
        return Promise.resolve(jsonResponse(makeMetrics(phase === 'busy' ? 1 : 0, 0)));
      }
      if (url.startsWith('/v1/batches')) {
        return Promise.resolve(jsonResponse(makeBatchList(phase)));
      }
      return Promise.reject(new Error(`Unexpected URL: ${url}`));
    });

    const { result } = renderHook(() => useDashboardData());

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(result.current.batches[0]?.status).toBe('busy');
    expect(countUrlCalls(urls, '/v1/batches')).toBe(1);

    // Tick 1: another batch is busy -> refreshes /healthz, /metrics, AND /v1/batches.
    phase = 'completed';
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    expect(result.current.batches[0]?.status).toBe('completed');
    expect(countUrlCalls(urls, '/healthz')).toBe(2);
    expect(countUrlCalls(urls, '/metrics')).toBe(2);
    expect(countUrlCalls(urls, '/v1/batches')).toBe(2);

    // Tick 2: everything is now terminal -> only /healthz and /metrics run.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    expect(countUrlCalls(urls, '/healthz')).toBe(3);
    expect(countUrlCalls(urls, '/metrics')).toBe(3);
    expect(countUrlCalls(urls, '/v1/batches')).toBe(2);
  });
});
