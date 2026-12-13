import type { MetricsSnapshot } from '../api/types.ts';
import type { ConnectionState } from '../hooks/useDashboardData.ts';
import type { Theme } from '../hooks/useTheme.ts';
import { formatDurationMs } from '../utils/hex.ts';

export interface HeaderBarProps {
  connectionState: ConnectionState;
  metrics: MetricsSnapshot | null;
  theme: Theme;
  onToggleTheme: () => void;
}

export function HeaderBar({ connectionState, metrics, theme, onToggleTheme }: HeaderBarProps) {
  const statusConfig =
    connectionState === 'healthy'
      ? {
          dotClass: 'bg-[var(--success)]',
          label: 'siftd healthy',
          pillClass: 'border-[var(--border)] bg-[var(--background)] text-[var(--foreground)]',
        }
      : connectionState === 'reconnecting'
        ? {
            dotClass: 'bg-[var(--warning)] animate-pulse',
            label: 'Waking up / reconnecting…',
            pillClass: 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300',
          }
        : {
            dotClass: 'bg-[var(--muted-foreground)] animate-pulse',
            label: 'Connecting…',
            pillClass:
              'border-[var(--border)] bg-[var(--background)] text-[var(--muted-foreground)]',
          };

  const totalBatches = metrics ? metrics.batchesSubmitted : 0;
  const totalPayloads = metrics ? metrics.payloadsProcessed + metrics.payloadsFailed : 0;

  return (
    <header className="bg-[var(--card)] border border-[var(--border)] rounded-xl px-4 py-3 flex flex-wrap items-center justify-between gap-3">
      <div className="flex items-center gap-3 min-w-0">
        <div
          aria-hidden="true"
          className="w-9 h-9 rounded-lg bg-[var(--primary)] text-[var(--primary-foreground)] flex items-center justify-center font-mono font-bold text-sm shrink-0"
        >
          SF
        </div>
        <div className="min-w-0">
          <div className="flex items-center gap-2 flex-wrap">
            <h1 className="text-base font-semibold tracking-tight m-0">Project Sift</h1>
            <span
              role="status"
              aria-live="polite"
              className={`inline-flex items-center gap-1.5 text-xs px-2.5 py-0.5 rounded-full border ${statusConfig.pillClass}`}
            >
              <span className={`w-2 h-2 rounded-full ${statusConfig.dotClass}`} />
              <span>{statusConfig.label}</span>
            </span>
          </div>
          <p className="text-xs text-[var(--muted-foreground)] m-0">
            Binary Payload Key Extraction Pipeline · Operator Workbench
          </p>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2.5 text-xs">
        {metrics && (
          <div className="hidden md:flex items-center gap-4 px-3 py-1.5 rounded-lg bg-[var(--background)] border border-[var(--border)] font-mono tabular-nums">
            <div>
              <span className="text-[var(--muted-foreground)]">batches </span>
              <span className="font-semibold">{String(totalBatches)}</span>
            </div>
            <div>
              <span className="text-[var(--muted-foreground)]">payloads </span>
              <span className="font-semibold">{String(totalPayloads)}</span>
            </div>
            <div>
              <span className="text-[var(--muted-foreground)]">diags </span>
              <span
                className={`font-semibold ${metrics.diagnosticsTotal > 0 ? 'text-[var(--warning)]' : ''}`}
              >
                {String(metrics.diagnosticsTotal)}
              </span>
            </div>
            <div>
              <span className="text-[var(--muted-foreground)]">queue </span>
              <span className="font-semibold">
                {String(metrics.queueDepth)}/{String(metrics.queueCapacity)}
              </span>
            </div>
            <div>
              <span className="text-[var(--muted-foreground)]">avg </span>
              <span className="font-semibold">
                {formatDurationMs(metrics.extractionLatencyMs.avgMs)}
              </span>
            </div>
          </div>
        )}

        <a
          href="/docs"
          target="_blank"
          rel="noreferrer"
          className="px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] text-xs font-medium text-[var(--foreground)] no-underline transition-colors"
        >
          Swagger /docs ↗
        </a>

        <button
          type="button"
          onClick={onToggleTheme}
          aria-label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
          className="px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] text-xs font-medium cursor-pointer transition-colors"
        >
          {theme === 'dark' ? '☀ Light' : '☾ Dark'}
        </button>
      </div>
    </header>
  );
}
