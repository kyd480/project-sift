import { useState } from 'react';
import type { Batch, KeyFormat, PayloadExtract } from '../api/types.ts';
import type { StreamTransportMode } from '../hooks/useBatchStream.ts';
import { formatBytes, formatTimestamp } from '../utils/hex.ts';
import { statusBadgeClasses } from '../utils/status.ts';
import { DiagnosticViewer, type ScopedDiagnostic } from './DiagnosticViewer.tsx';
import { KeyBrowser, type ScopedDocument } from './KeyBrowser.tsx';

export interface BatchDetailProps {
  batch: Batch | null;
  loading: boolean;
  error: string | null;
  transportMode: StreamTransportMode;
  keyFormat: KeyFormat;
  onKeyFormatChange: (format: KeyFormat) => void;
  onRefresh: () => void;
}

function collectBatchKeys(extracts: readonly PayloadExtract[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const ex of extracts) {
    for (const k of ex.keys) {
      if (!seen.has(k)) {
        seen.add(k);
        out.push(k);
      }
    }
  }
  return out;
}

export function BatchDetail({
  batch,
  loading,
  error,
  transportMode,
  keyFormat,
  onKeyFormatChange,
  onRefresh,
}: BatchDetailProps) {
  const [selectedPayloadState, setSelectedPayloadState] = useState<{
    batchId: string;
    payloadIndex: number | 'all';
  } | null>(null);

  if (loading && !batch) {
    return (
      <section className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-8 text-center text-xs text-[var(--muted-foreground)]">
        Loading batch telemetry…
      </section>
    );
  }

  if (!batch) {
    return (
      <section className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-8 text-center space-y-2">
        <h2 className="text-sm font-semibold m-0">No Batch Selected</h2>
        <p className="text-xs text-[var(--muted-foreground)] m-0 max-w-md mx-auto">
          Upload one or more binary files, paste raw hex bytes on the left, or select an existing
          batch from history to inspect extracted schema keys and diagnostics.
        </p>
        {error !== null && (
          <p role="alert" className="text-xs text-[var(--destructive)] m-0">
            {error}
          </p>
        )}
      </section>
    );
  }

  const selectedPayloadIndex =
    selectedPayloadState?.batchId === batch.batchId ? selectedPayloadState.payloadIndex : 'all';

  const activeExtract =
    selectedPayloadIndex === 'all'
      ? undefined
      : batch.extracts.find((ex) => ex.payloadIndex === selectedPayloadIndex);

  const scopedExtracts = activeExtract ? [activeExtract] : batch.extracts;
  const scopedKeys = activeExtract ? activeExtract.keys : collectBatchKeys(batch.extracts);
  const scopedDocuments: ScopedDocument[] = scopedExtracts.flatMap((ex) =>
    ex.documents.map((doc) => ({
      payloadIndex: ex.payloadIndex,
      filename: ex.filename,
      document: doc,
    })),
  );
  const totalDocumentsFound = scopedExtracts.reduce(
    (sum, ex) => sum + Math.max(ex.stats.documentsFound, ex.documents.length),
    0,
  );
  const suppressedDocuments = scopedExtracts.reduce(
    (sum, ex) => sum + (ex.stats.suppressedDocuments ?? 0),
    0,
  );
  const scopedDiagnostics: ScopedDiagnostic[] = scopedExtracts.flatMap((ex) =>
    ex.diagnostics.map((d) => ({
      payloadIndex: ex.payloadIndex,
      filename: ex.filename,
      diagnostic: d,
    })),
  );

  const progressPct =
    batch.progress.totalBytes > 0
      ? Math.min(100, Math.round((batch.progress.bytesProcessed / batch.progress.totalBytes) * 100))
      : batch.status === 'completed'
        ? 100
        : 0;

  return (
    <div className="space-y-4">
      {/* Batch Summary Header */}
      <section
        aria-label="Batch Details"
        className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-4 space-y-3"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            <h2 className="text-sm font-semibold font-mono m-0 truncate">{batch.batchId}</h2>
            <span
              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium border ${statusBadgeClasses(batch.status)}`}
            >
              {batch.status === 'busy' && (
                <span className="w-1.5 h-1.5 rounded-full bg-current animate-pulse" />
              )}
              {batch.status}
            </span>
            {batch.status === 'busy' && (
              <span className="text-xs px-2 py-0.5 rounded-full border border-[var(--border)] bg-[var(--background)] text-[var(--muted-foreground)] font-mono">
                {transportMode === 'polling' ? 'Polling fallback' : 'Live SSE'}
              </span>
            )}
          </div>

          <div className="flex items-center gap-2 text-xs text-[var(--muted-foreground)] font-mono">
            <span>Created {formatTimestamp(batch.createdAt)}</span>
            {batch.completedAt && <span>· Done {formatTimestamp(batch.completedAt)}</span>}
            <button
              type="button"
              onClick={onRefresh}
              className="px-2 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] text-[var(--foreground)] cursor-pointer font-sans"
            >
              Reload
            </button>
          </div>
        </div>

        <div aria-live="polite" className="space-y-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs font-mono tabular-nums">
            <span>
              {String(batch.progress.processedPayloads)} / {String(batch.progress.totalPayloads)}{' '}
              payloads processed
            </span>
            <span>
              {formatBytes(batch.progress.bytesProcessed)} /{' '}
              {formatBytes(batch.progress.totalBytes)} ({String(progressPct)}%)
            </span>
          </div>
          <div className="w-full h-2 rounded-full bg-[var(--muted)] overflow-hidden">
            <div
              className={`h-full transition-all ${
                batch.status === 'failed'
                  ? 'bg-[var(--destructive)]'
                  : batch.status === 'completed'
                    ? 'bg-[var(--success)]'
                    : 'bg-[var(--primary)]'
              }`}
              style={{ width: `${String(progressPct)}%` }}
            />
          </div>
        </div>

        {batch.errorMessage && (
          <div
            role="alert"
            className="px-3 py-2 rounded-lg border border-[var(--destructive)]/40 bg-[var(--destructive)]/10 text-xs text-[var(--destructive)]"
          >
            {batch.errorMessage}
          </div>
        )}

        {error !== null && (
          <div
            role="alert"
            className="px-3 py-2 rounded-lg border border-amber-500/40 bg-amber-500/10 text-xs text-amber-800 dark:text-amber-200"
          >
            Stream notice: {error}
          </div>
        )}
      </section>

      {/* Payload Selector Strip */}
      <section
        aria-label="Payloads in Batch"
        className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-3 space-y-2"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
          <span className="font-semibold">Payloads in Batch</span>
          {activeExtract && (
            <span className="font-mono text-[var(--muted-foreground)] tabular-nums">
              docs {String(activeExtract.stats.documentsFound)} · false starts{' '}
              {String(activeExtract.stats.falseStartsSkipped)} · rewinds{' '}
              {String(activeExtract.stats.rewindsPerformed)} ·{' '}
              {formatBytes(activeExtract.stats.bytesProcessed)}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 overflow-x-auto whitespace-nowrap pb-0.5">
          <button
            type="button"
            onClick={() => setSelectedPayloadState({ batchId: batch.batchId, payloadIndex: 'all' })}
            className={`px-2.5 py-1 rounded-lg text-xs font-medium cursor-pointer ${
              selectedPayloadIndex === 'all'
                ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                : 'border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)]'
            }`}
          >
            All Payloads ({String(batch.extracts.length)})
          </button>

          {batch.extracts.map((ex) => {
            const active = selectedPayloadIndex === ex.payloadIndex;
            const label = ex.filename
              ? `#${String(ex.payloadIndex)} ${ex.filename}`
              : `Payload #${String(ex.payloadIndex)}`;
            return (
              <button
                key={ex.payloadIndex}
                type="button"
                onClick={() =>
                  setSelectedPayloadState({ batchId: batch.batchId, payloadIndex: ex.payloadIndex })
                }
                className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs font-mono cursor-pointer ${
                  active
                    ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                    : 'border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)]'
                }`}
              >
                <span>{label}</span>
                {ex.diagnostics.length > 0 && (
                  <span className="px-1 rounded bg-amber-500/20 text-amber-700 dark:text-amber-300">
                    ⚠{String(ex.diagnostics.length)}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </section>

      <KeyBrowser
        batchId={batch.batchId}
        scopeLabel={
          activeExtract ? `payload-${String(activeExtract.payloadIndex)}` : 'all-payloads'
        }
        keyFormat={keyFormat}
        keys={scopedKeys}
        documents={scopedDocuments}
        totalDocumentsFound={totalDocumentsFound}
        suppressedDocuments={suppressedDocuments}
        extracts={scopedExtracts}
        onKeyFormatChange={onKeyFormatChange}
      />

      <DiagnosticViewer diagnostics={scopedDiagnostics} />
    </div>
  );
}
