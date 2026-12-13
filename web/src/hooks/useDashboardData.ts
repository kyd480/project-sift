import { useEffect, useRef, useState } from 'react';
import { formatApiErrorMessage, getHealth, getMetrics, listBatches } from '../api/client.ts';
import type { BatchStatus, BatchSummary, MetricsSnapshot } from '../api/types.ts';

export type ConnectionState = 'connecting' | 'healthy' | 'reconnecting';

export interface UseDashboardDataResult {
  connectionState: ConnectionState;
  metrics: MetricsSnapshot | null;
  batches: BatchSummary[];
  totalBatches: number;
  statusFilter: BatchStatus | 'all';
  offset: number;
  limit: number;
  loadingBatches: boolean;
  batchesError: string | null;
  setStatusFilter: (status: BatchStatus | 'all') => void;
  setOffset: (offset: number) => void;
  refreshAll: () => void;
}

const PAGE_LIMIT = 20;
const POLL_INTERVAL_MS = 10_000;

export function useDashboardData(): UseDashboardDataResult {
  const [connectionState, setConnectionState] = useState<ConnectionState>('connecting');
  const [metrics, setMetrics] = useState<MetricsSnapshot | null>(null);
  const [batches, setBatches] = useState<BatchSummary[]>([]);
  const [totalBatches, setTotalBatches] = useState(0);
  const [statusFilter, setStatusFilterState] = useState<BatchStatus | 'all'>('all');
  const [offset, setOffset] = useState(0);
  const [loadingBatches, setLoadingBatches] = useState(true);
  const [batchesError, setBatchesError] = useState<string | null>(null);
  const [refreshNonce, setRefreshNonce] = useState(0);

  const hasBusyBatches = batches.some((b) => b.status === 'busy');
  const hasBusyBatchesRef = useRef(hasBusyBatches);
  useEffect(() => {
    hasBusyBatchesRef.current = hasBusyBatches;
  }, [hasBusyBatches]);

  const queryRef = useRef<{ offset: number; statusFilter: BatchStatus | 'all' }>({
    offset,
    statusFilter,
  });
  useEffect(() => {
    queryRef.current = { offset, statusFilter };
  }, [offset, statusFilter]);

  // Poll /healthz and /metrics on a 10s cadence; also refresh /v1/batches on interval ticks only when batches are busy.
  useEffect(() => {
    const ac = new AbortController();
    const isAborted = (): boolean => ac.signal.aborted;

    const loadOps = async (isIntervalTick: boolean) => {
      let snap: MetricsSnapshot;
      try {
        await getHealth(ac.signal);
        snap = await getMetrics(ac.signal);
        if (isAborted()) {
          return;
        }
        setConnectionState('healthy');
        setMetrics(snap);
      } catch {
        if (isAborted()) {
          return;
        }
        setConnectionState('reconnecting');
        return;
      }

      const shouldRefreshBatches =
        isIntervalTick &&
        (hasBusyBatchesRef.current || snap.activeWorkers > 0 || snap.queueDepth > 0);
      if (!shouldRefreshBatches) {
        return;
      }

      const { offset: reqOffset, statusFilter: reqStatus } = queryRef.current;
      try {
        const res = await listBatches(
          { limit: PAGE_LIMIT, offset: reqOffset, status: reqStatus },
          ac.signal,
        );
        if (
          isAborted() ||
          queryRef.current.offset !== reqOffset ||
          queryRef.current.statusFilter !== reqStatus
        ) {
          return;
        }
        setBatches(res.batches);
        setTotalBatches(res.total);
        setLoadingBatches(false);
        setBatchesError(null);
      } catch (err) {
        if (isAborted()) {
          return;
        }
        setBatchesError(formatApiErrorMessage(err));
      }
    };

    void loadOps(false);
    const timer = window.setInterval(() => {
      void loadOps(true);
    }, POLL_INTERVAL_MS);

    return () => {
      ac.abort();
      window.clearInterval(timer);
    };
  }, [refreshNonce]);

  // Fetch paginated batch summaries whenever filter, page, or refreshNonce changes.
  useEffect(() => {
    const ac = new AbortController();
    const isAborted = (): boolean => ac.signal.aborted;

    const loadList = async () => {
      try {
        const res = await listBatches(
          { limit: PAGE_LIMIT, offset, status: statusFilter },
          ac.signal,
        );
        if (isAborted()) {
          return;
        }
        setBatches(res.batches);
        setTotalBatches(res.total);
        setLoadingBatches(false);
        setBatchesError(null);
      } catch (err) {
        if (isAborted()) {
          return;
        }
        setLoadingBatches(false);
        setBatchesError(formatApiErrorMessage(err));
      }
    };

    void loadList();
    return () => {
      ac.abort();
    };
  }, [offset, statusFilter, refreshNonce]);

  const setStatusFilter = (next: BatchStatus | 'all') => {
    setLoadingBatches(true);
    setStatusFilterState(next);
    setOffset(0);
  };

  const refreshAll = () => {
    setRefreshNonce((n) => n + 1);
  };

  return {
    connectionState,
    metrics,
    batches,
    totalBatches,
    statusFilter,
    offset,
    limit: PAGE_LIMIT,
    loadingBatches,
    batchesError,
    setStatusFilter,
    setOffset,
    refreshAll,
  };
}
