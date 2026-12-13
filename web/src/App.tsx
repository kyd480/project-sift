import { useState } from 'react';
import type { KeyFormat, UploadBatchResponse } from './api/types.ts';
import { BatchDetail } from './components/BatchDetail.tsx';
import { BatchList } from './components/BatchList.tsx';
import { ErrorBoundary } from './components/ErrorBoundary.tsx';
import { HeaderBar } from './components/HeaderBar.tsx';
import { UploadPanel } from './components/UploadPanel.tsx';
import { useBatchStream } from './hooks/useBatchStream.ts';
import { useDashboardData } from './hooks/useDashboardData.ts';
import { useTheme } from './hooks/useTheme.ts';

export function App() {
  const { theme, toggleTheme } = useTheme();
  const dashboard = useDashboardData();
  const [selectedBatchId, setSelectedBatchId] = useState<string | null>(null);
  const [keyFormat, setKeyFormat] = useState<KeyFormat>('paths');

  const activeBatchId = selectedBatchId ?? dashboard.batches[0]?.batchId ?? null;
  const activeBatchStatus = dashboard.batches.find((b) => b.batchId === activeBatchId)?.status;
  const stream = useBatchStream(activeBatchId, keyFormat, {
    knownStatus: activeBatchStatus,
    onTerminal: () => {
      dashboard.refreshAll();
    },
  });

  const handleUploaded = (res: UploadBatchResponse) => {
    setSelectedBatchId(res.batchId);
    dashboard.refreshAll();
  };

  return (
    <div className="min-h-screen bg-[var(--background)] text-[var(--foreground)]">
      <div className="max-w-7xl mx-auto px-4 sm:px-6 py-4 space-y-4">
        <HeaderBar
          connectionState={dashboard.connectionState}
          metrics={dashboard.metrics}
          theme={theme}
          onToggleTheme={toggleTheme}
        />

        {dashboard.connectionState === 'reconnecting' && (
          <div
            role="status"
            className="px-3 py-2 rounded-lg border border-amber-500/40 bg-amber-500/10 text-xs text-amber-800 dark:text-amber-200 flex items-center justify-between gap-2"
          >
            <span>
              Backend is waking up or reconnecting (Render free-tier cold start can take 30–60s).
              Retrying automatically…
            </span>
            <button
              type="button"
              onClick={dashboard.refreshAll}
              className="px-2 py-0.5 rounded border border-current cursor-pointer shrink-0"
            >
              Retry Now
            </button>
          </div>
        )}

        <ErrorBoundary>
          <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-start">
            <aside className="lg:col-span-4 space-y-4 min-w-0">
              <UploadPanel onUploaded={handleUploaded} />
              <BatchList
                batches={dashboard.batches}
                total={dashboard.totalBatches}
                limit={dashboard.limit}
                offset={dashboard.offset}
                statusFilter={dashboard.statusFilter}
                selectedBatchId={activeBatchId}
                loading={dashboard.loadingBatches}
                error={dashboard.batchesError}
                onSelectBatch={setSelectedBatchId}
                onStatusFilterChange={dashboard.setStatusFilter}
                onPageChange={dashboard.setOffset}
                onRefresh={dashboard.refreshAll}
              />
            </aside>

            <main className="lg:col-span-8 min-w-0">
              <BatchDetail
                batch={stream.batch}
                loading={stream.loading}
                error={stream.error}
                transportMode={stream.mode}
                keyFormat={keyFormat}
                onKeyFormatChange={setKeyFormat}
                onRefresh={stream.refresh}
              />
            </main>
          </div>
        </ErrorBoundary>
      </div>
    </div>
  );
}

export default App;
