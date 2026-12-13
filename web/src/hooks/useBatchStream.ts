import { useEffect, useRef, useState } from 'react';
import { batchEventsUrl, formatApiErrorMessage, getBatch } from '../api/client.ts';
import { isBatchEvent, type Batch, type BatchStatus, type KeyFormat } from '../api/types.ts';

export type StreamTransportMode = 'idle' | 'sse' | 'polling';

export interface UseBatchStreamOptions {
  knownStatus?: BatchStatus | undefined;
  onTerminal?: ((batch: Batch) => void) | undefined;
}

export interface UseBatchStreamResult {
  batch: Batch | null;
  loading: boolean;
  mode: StreamTransportMode;
  error: string | null;
  refresh: () => void;
}

interface InternalStreamState {
  targetKey: string | null;
  batch: Batch | null;
  mode: StreamTransportMode;
  loading: boolean;
  error: string | null;
}

const INITIAL_STATE: InternalStreamState = {
  targetKey: null,
  batch: null,
  mode: 'idle',
  loading: false,
  error: null,
};

function parseEventPayload(rawData: string): unknown {
  try {
    return JSON.parse(rawData) as unknown;
  } catch {
    return null;
  }
}

export function useBatchStream(
  batchId: string | null,
  keyFormat: KeyFormat,
  options?: UseBatchStreamOptions,
): UseBatchStreamResult {
  const [state, setState] = useState<InternalStreamState>(INITIAL_STATE);
  const [refreshNonce, setRefreshNonce] = useState(0);

  const knownStatus = options?.knownStatus;
  const onTerminal = options?.onTerminal;

  const knownStatusRef = useRef<BatchStatus | undefined>(knownStatus);
  useEffect(() => {
    knownStatusRef.current = knownStatus;
  }, [knownStatus]);

  const onTerminalRef = useRef(onTerminal);
  useEffect(() => {
    onTerminalRef.current = onTerminal;
  }, [onTerminal]);

  const targetKey = batchId ? `${batchId}:${keyFormat}:${String(refreshNonce)}` : null;

  useEffect(() => {
    if (!batchId || !targetKey) {
      return;
    }

    const abortController = new AbortController();
    let active = true;
    let pollTimer: number | undefined;
    let eventSource: EventSource | null = null;

    const initialStatus = knownStatusRef.current;
    const isInitiallyTerminal = initialStatus === 'completed' || initialStatus === 'failed';
    let lastStatus: BatchStatus = initialStatus ?? 'busy';
    let shouldNotifyTerminal = !isInitiallyTerminal;

    const stopTimersAndStream = () => {
      if (eventSource) {
        eventSource.close();
        eventSource = null;
      }
      if (pollTimer !== undefined) {
        window.clearInterval(pollTimer);
        pollTimer = undefined;
      }
    };

    const handleTerminal = (terminalBatch: Batch) => {
      lastStatus = terminalBatch.status;
      stopTimersAndStream();
      setState({
        targetKey,
        batch: terminalBatch,
        mode: 'idle',
        loading: false,
        error: null,
      });
      if (shouldNotifyTerminal) {
        shouldNotifyTerminal = false;
        onTerminalRef.current?.(terminalBatch);
      }
    };

    const fetchOnce = async (nextMode: StreamTransportMode) => {
      try {
        const fetched = await getBatch(batchId, keyFormat, abortController.signal);
        if (!active) {
          return;
        }
        lastStatus = fetched.status;
        if (fetched.status === 'completed' || fetched.status === 'failed') {
          handleTerminal(fetched);
          return;
        }
        shouldNotifyTerminal = true;
        setState({
          targetKey,
          batch: fetched,
          mode: nextMode,
          loading: false,
          error: null,
        });
      } catch (err) {
        if (!active || abortController.signal.aborted) {
          return;
        }
        setState((prev) => ({
          targetKey,
          batch: prev.targetKey === targetKey ? prev.batch : null,
          mode: nextMode,
          loading: false,
          error: formatApiErrorMessage(err),
        }));
      }
    };

    const startPollingFallback = () => {
      if (!active || pollTimer !== undefined) {
        return;
      }
      if (eventSource) {
        eventSource.close();
        eventSource = null;
      }
      void fetchOnce('polling');
      pollTimer = window.setInterval(() => {
        if (!active || lastStatus !== 'busy') {
          stopTimersAndStream();
          return;
        }
        void fetchOnce('polling');
      }, 1500);
    };

    if (isInitiallyTerminal) {
      // Completed/failed batches never change; fetch once via REST instead of opening SSE.
      void fetchOnce('idle');
    } else if (typeof EventSource === 'undefined') {
      startPollingFallback();
    } else {
      eventSource = new EventSource(batchEventsUrl(batchId, keyFormat));

      eventSource.addEventListener('snapshot', (evt) => {
        if (!active) {
          return;
        }
        const parsed = parseEventPayload((evt as MessageEvent<string>).data);
        if (!isBatchEvent(parsed) || !parsed.batch) {
          return;
        }
        lastStatus = parsed.batch.status;
        if (parsed.batch.status === 'busy') {
          shouldNotifyTerminal = true;
        } else if (initialStatus === undefined) {
          // Batch was already terminal when first opened; no list/metrics refresh needed.
          shouldNotifyTerminal = false;
        }
        setState({
          targetKey,
          batch: parsed.batch,
          mode: parsed.batch.status === 'busy' ? 'sse' : 'idle',
          loading: false,
          error: null,
        });
      });

      eventSource.addEventListener('progress', (evt) => {
        if (!active) {
          return;
        }
        const parsed = parseEventPayload((evt as MessageEvent<string>).data);
        if (!isBatchEvent(parsed)) {
          return;
        }
        lastStatus = parsed.status;
        if (parsed.status === 'busy') {
          shouldNotifyTerminal = true;
        }
        setState((prev) => {
          const base = prev.targetKey === targetKey ? prev.batch : null;
          if (!base) {
            return prev;
          }
          return {
            targetKey,
            batch: {
              ...base,
              status: parsed.status,
              progress: parsed.progress,
              diagnosticsCount: parsed.diagnosticsCount,
              payloadsWithDiagnostics: parsed.payloadsWithDiagnostics,
              updatedAt: parsed.timestamp,
            },
            mode: 'sse',
            loading: false,
            error: null,
          };
        });
      });

      eventSource.addEventListener('payload_completed', (evt) => {
        if (!active) {
          return;
        }
        const parsed = parseEventPayload((evt as MessageEvent<string>).data);
        if (!isBatchEvent(parsed)) {
          return;
        }
        if (parsed.batch) {
          lastStatus = parsed.batch.status;
          setState({
            targetKey,
            batch: parsed.batch,
            mode: 'sse',
            loading: false,
            error: null,
          });
        } else if (parsed.progress.processedPayloads < parsed.progress.totalPayloads) {
          void fetchOnce('sse');
        }
      });

      const onTerminalEvent = (evt: Event) => {
        if (!active) {
          return;
        }
        const parsed = parseEventPayload((evt as MessageEvent<string>).data);
        if (isBatchEvent(parsed) && parsed.batch) {
          handleTerminal(parsed.batch);
        } else {
          void fetchOnce('idle');
        }
      };

      eventSource.addEventListener('batch_completed', onTerminalEvent);
      eventSource.addEventListener('batch_failed', onTerminalEvent);

      eventSource.onerror = () => {
        if (!active) {
          return;
        }
        if (lastStatus === 'completed' || lastStatus === 'failed') {
          stopTimersAndStream();
          return;
        }
        startPollingFallback();
      };
    }

    return () => {
      active = false;
      abortController.abort();
      stopTimersAndStream();
    };
  }, [batchId, keyFormat, targetKey]);

  const refresh = () => {
    setRefreshNonce((n) => n + 1);
  };

  if (!targetKey) {
    return {
      batch: null,
      loading: false,
      mode: 'idle',
      error: null,
      refresh,
    };
  }

  if (state.targetKey !== targetKey) {
    const keepSameBatch = state.batch !== null && state.batch.batchId === batchId;
    return {
      batch: keepSameBatch ? state.batch : null,
      loading: true,
      mode: keepSameBatch ? state.mode : 'sse',
      error: null,
      refresh,
    };
  }

  return {
    batch: state.batch,
    loading: state.loading,
    mode: state.mode,
    error: state.error,
    refresh,
  };
}
