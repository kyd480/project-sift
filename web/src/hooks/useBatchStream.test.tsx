import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Batch, BatchEvent } from '../api/types.ts';
import { useBatchStream } from './useBatchStream.ts';

class MockEventSource {
  static instances: MockEventSource[] = [];
  readonly url: string;
  onerror: ((ev: Event) => void) | null = null;
  closed = false;
  private listeners = new Map<string, ((ev: MessageEvent<string>) => void)[]>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (ev: MessageEvent<string>) => void): void {
    const list = this.listeners.get(type) ?? [];
    list.push(listener);
    this.listeners.set(type, list);
  }

  emit(type: string, payload: BatchEvent): void {
    const msg = new MessageEvent<string>(type, { data: JSON.stringify(payload) });
    for (const fn of this.listeners.get(type) ?? []) {
      fn(msg);
    }
  }

  triggerError(): void {
    this.onerror?.(new Event('error'));
  }

  close(): void {
    this.closed = true;
  }
}

function makeBatch(
  status: Batch['status'],
  processedPayloads: number,
  bytesProcessed: number,
): Batch {
  return {
    batchId: 'b_stream',
    status,
    progress: {
      totalPayloads: 1,
      processedPayloads,
      totalBytes: 100,
      bytesProcessed,
    },
    diagnosticsCount: 0,
    payloadsWithDiagnostics: 0,
    createdAt: '2026-12-12T18:00:00Z',
    updatedAt: '2026-12-12T18:00:01Z',
    extracts: [
      {
        payloadIndex: 0,
        filename: 'a.bin',
        status: status === 'completed' ? 'completed' : 'processing',
        sizeBytes: 100,
        bytesProcessed,
        keys: status === 'completed' ? ['orderId'] : [],
        documents: [],
        diagnostics: [],
        stats: {
          bytesProcessed,
          documentsFound: status === 'completed' ? 1 : 0,
          falseStartsSkipped: 0,
          diagnosticsCount: 0,
          suppressedDiagnostics: 0,
          rewindsPerformed: 0,
        },
      },
    ],
  };
}

describe('useBatchStream', () => {
  beforeEach(() => {
    MockEventSource.instances = [];
    vi.stubGlobal('EventSource', MockEventSource);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('streams snapshot -> progress -> batch_completed events and closes cleanly on unmount', () => {
    const onTerminal = vi.fn();
    const { result, unmount } = renderHook(() =>
      useBatchStream('b_stream', 'paths', { knownStatus: 'busy', onTerminal }),
    );

    const es = MockEventSource.instances[0];
    expect(es).toBeDefined();
    expect(es?.url).toBe('/v1/batches/b_stream/events?keyFormat=paths');

    act(() => {
      es?.emit('snapshot', {
        type: 'snapshot',
        batchId: 'b_stream',
        status: 'busy',
        progress: { totalPayloads: 1, processedPayloads: 0, totalBytes: 100, bytesProcessed: 0 },
        diagnosticsCount: 0,
        payloadsWithDiagnostics: 0,
        timestamp: '2026-12-12T18:00:00Z',
        batch: makeBatch('busy', 0, 0),
      });
    });

    expect(result.current.batch?.status).toBe('busy');
    expect(result.current.mode).toBe('sse');

    act(() => {
      es?.emit('progress', {
        type: 'progress',
        batchId: 'b_stream',
        status: 'busy',
        progress: { totalPayloads: 1, processedPayloads: 0, totalBytes: 100, bytesProcessed: 50 },
        diagnosticsCount: 0,
        payloadsWithDiagnostics: 0,
        timestamp: '2026-12-12T18:00:01Z',
      });
    });
    expect(result.current.batch?.progress.bytesProcessed).toBe(50);

    act(() => {
      const done = makeBatch('completed', 1, 100);
      es?.emit('batch_completed', {
        type: 'batch_completed',
        batchId: 'b_stream',
        status: 'completed',
        progress: done.progress,
        diagnosticsCount: 0,
        payloadsWithDiagnostics: 0,
        timestamp: '2026-12-12T18:00:02Z',
        batch: done,
      });
    });

    expect(result.current.batch?.status).toBe('completed');
    expect(result.current.batch?.extracts[0]?.keys).toEqual(['orderId']);
    expect(onTerminal).toHaveBeenCalledTimes(1);
    expect(es?.closed).toBe(true);

    unmount();
  });

  it('falls back to HTTP polling on EventSource error until batch completes', async () => {
    const done = makeBatch('completed', 1, 100);
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(JSON.stringify(done), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    const onTerminal = vi.fn();
    const { result } = renderHook(() =>
      useBatchStream('b_stream', 'paths', { knownStatus: 'busy', onTerminal }),
    );

    const es = MockEventSource.instances[0];
    act(() => {
      es?.triggerError();
    });

    await waitFor(() => {
      expect(result.current.batch?.status).toBe('completed');
    });
    expect(es?.closed).toBe(true);
    expect(fetchSpy).toHaveBeenCalledWith(
      '/v1/batches/b_stream?keyFormat=paths',
      expect.any(Object),
    );
    expect(onTerminal).toHaveBeenCalledTimes(1);
  });

  it('uses single REST GET without EventSource or onTerminal for completed batches and keyFormat toggles', async () => {
    const pathsBatch = makeBatch('completed', 1, 100);
    const flatBatch: Batch = {
      ...pathsBatch,
      extracts: pathsBatch.extracts.map((ex) => ({ ...ex, keys: ['flatKey'] })),
    };

    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(JSON.stringify(pathsBatch), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify(flatBatch), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );

    const onTerminal = vi.fn();
    const { result, rerender } = renderHook(
      ({ format }: { format: 'paths' | 'flat' }) =>
        useBatchStream('b_stream', format, { knownStatus: 'completed', onTerminal }),
      { initialProps: { format: 'paths' as 'paths' | 'flat' } },
    );

    await waitFor(() => {
      expect(result.current.batch?.extracts[0]?.keys).toEqual(['orderId']);
    });
    expect(MockEventSource.instances).toHaveLength(0);
    expect(fetchSpy).toHaveBeenCalledWith(
      '/v1/batches/b_stream?keyFormat=paths',
      expect.any(Object),
    );
    expect(onTerminal).not.toHaveBeenCalled();

    // Switch keyFormat to flat: preserves existing batch without flicker and only fetches ?keyFormat=flat.
    rerender({ format: 'flat' });
    expect(result.current.batch?.batchId).toBe('b_stream');

    await waitFor(() => {
      expect(result.current.batch?.extracts[0]?.keys).toEqual(['flatKey']);
    });
    expect(MockEventSource.instances).toHaveLength(0);
    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(fetchSpy).toHaveBeenLastCalledWith(
      '/v1/batches/b_stream?keyFormat=flat',
      expect.any(Object),
    );
    expect(onTerminal).not.toHaveBeenCalled();
  });
});
