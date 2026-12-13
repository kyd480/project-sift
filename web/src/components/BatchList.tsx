import type { BatchStatus, BatchSummary } from '../api/types.ts';
import { formatBytes, formatTimestamp } from '../utils/hex.ts';
import { statusBadgeClasses } from '../utils/status.ts';

export interface BatchListProps {
  batches: readonly BatchSummary[];
  total: number;
  limit: number;
  offset: number;
  statusFilter: BatchStatus | 'all';
  selectedBatchId: string | null;
  loading: boolean;
  error: string | null;
  onSelectBatch: (batchId: string) => void;
  onStatusFilterChange: (status: BatchStatus | 'all') => void;
  onPageChange: (nextOffset: number) => void;
  onRefresh: () => void;
}

const FILTER_OPTIONS: readonly { value: BatchStatus | 'all'; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'busy', label: 'Busy' },
  { value: 'completed', label: 'Completed' },
  { value: 'failed', label: 'Failed' },
];

export function BatchList({
  batches,
  total,
  limit,
  offset,
  statusFilter,
  selectedBatchId,
  loading,
  error,
  onSelectBatch,
  onStatusFilterChange,
  onPageChange,
  onRefresh,
}: BatchListProps) {
  const hasPrev = offset > 0;
  const hasNext = offset + batches.length < total;

  return (
    <section
      aria-label="Batches"
      className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-4 space-y-3"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-semibold m-0">Batches</h2>
          <span className="text-xs text-[var(--muted-foreground)] font-mono tabular-nums">
            {String(total)} total
          </span>
        </div>
        <button
          type="button"
          onClick={onRefresh}
          className="px-2 py-1 rounded-md text-xs border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] cursor-pointer"
        >
          Refresh
        </button>
      </div>

      <div
        role="tablist"
        aria-label="Filter batches by status"
        className="flex items-center gap-1 overflow-x-auto whitespace-nowrap pb-1"
      >
        {FILTER_OPTIONS.map((opt) => {
          const active = statusFilter === opt.value;
          return (
            <button
              key={opt.value}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => onStatusFilterChange(opt.value)}
              className={`px-2.5 py-1 rounded-lg text-xs font-medium cursor-pointer transition-colors ${
                active
                  ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                  : 'bg-[var(--background)] text-[var(--muted-foreground)] border border-[var(--border)] hover:bg-[var(--muted)]'
              }`}
            >
              {opt.label}
            </button>
          );
        })}
      </div>

      {error !== null && (
        <div
          role="alert"
          className="px-3 py-2 rounded-lg border border-[var(--destructive)]/40 bg-[var(--destructive)]/10 text-xs text-[var(--destructive)]"
        >
          {error}
        </div>
      )}

      {loading && batches.length === 0 ? (
        <div className="py-6 text-center text-xs text-[var(--muted-foreground)]">
          Loading batches…
        </div>
      ) : batches.length === 0 ? (
        <div className="py-6 text-center text-xs text-[var(--muted-foreground)] border border-dashed border-[var(--border)] rounded-lg">
          No batches found{statusFilter !== 'all' ? ` with status "${statusFilter}"` : ''}.
        </div>
      ) : (
        <div className="space-y-2">
          {batches.map((b) => {
            const selected = b.batchId === selectedBatchId;
            const pct =
              b.progress.totalBytes > 0
                ? Math.min(
                    100,
                    Math.round((b.progress.bytesProcessed / b.progress.totalBytes) * 100),
                  )
                : 0;
            return (
              <button
                key={b.batchId}
                type="button"
                onClick={() => onSelectBatch(b.batchId)}
                aria-current={selected ? 'true' : undefined}
                className={`w-full text-left p-3 rounded-xl border transition-colors cursor-pointer space-y-2 ${
                  selected
                    ? 'border-[var(--primary)] bg-[var(--primary)]/5'
                    : 'border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)]/60'
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="font-mono text-xs font-semibold truncate">{b.batchId}</span>
                  <span
                    className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium border shrink-0 ${statusBadgeClasses(b.status)}`}
                  >
                    {b.status === 'busy' && (
                      <span className="w-1.5 h-1.5 rounded-full bg-current animate-pulse" />
                    )}
                    {b.status}
                  </span>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--muted-foreground)] font-mono tabular-nums">
                  <span>
                    {String(b.progress.processedPayloads)}/{String(b.progress.totalPayloads)}{' '}
                    payloads · {formatBytes(b.progress.totalBytes)}
                  </span>
                  <span>{formatTimestamp(b.createdAt)}</span>
                </div>

                {b.status === 'busy' && (
                  <div className="w-full h-1.5 rounded-full bg-[var(--muted)] overflow-hidden">
                    <div
                      className="h-full bg-[var(--primary)] transition-all"
                      style={{ width: `${String(pct)}%` }}
                    />
                  </div>
                )}

                {b.diagnosticsCount > 0 && (
                  <div className="text-xs text-[var(--warning)] font-medium">
                    ⚠ {String(b.diagnosticsCount)} diagnostic
                    {b.diagnosticsCount === 1 ? '' : 's'}
                  </div>
                )}
              </button>
            );
          })}
        </div>
      )}

      {(hasPrev || hasNext) && (
        <div className="flex items-center justify-between pt-1 text-xs">
          <button
            type="button"
            disabled={!hasPrev}
            onClick={() => onPageChange(Math.max(0, offset - limit))}
            className="px-2.5 py-1 rounded-lg border border-[var(--border)] bg-[var(--background)] disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            Previous
          </button>
          <span className="text-[var(--muted-foreground)] font-mono tabular-nums">
            {String(offset + 1)}–{String(offset + batches.length)} of {String(total)}
          </span>
          <button
            type="button"
            disabled={!hasNext}
            onClick={() => onPageChange(offset + limit)}
            className="px-2.5 py-1 rounded-lg border border-[var(--border)] bg-[var(--background)] disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            Next
          </button>
        </div>
      )}
    </section>
  );
}
