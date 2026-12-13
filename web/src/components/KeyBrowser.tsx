import { useState } from 'react';
import type { PayloadExtract } from '../api/types.ts';
import { buildKeysCsvExport, buildKeysJsonExport, triggerFileDownload } from '../utils/keys.ts';

export interface KeyBrowserProps {
  batchId: string;
  scopeLabel: string;
  keys: readonly string[];
  extracts: readonly PayloadExtract[];
}

export function KeyBrowser({ batchId, scopeLabel, keys, extracts }: KeyBrowserProps) {
  const [search, setSearch] = useState('');
  const [copied, setCopied] = useState(false);

  const normalizedQuery = search.trim().toLowerCase();
  const filteredKeys =
    normalizedQuery === '' ? keys : keys.filter((k) => k.toLowerCase().includes(normalizedQuery));

  const handleCopy = async () => {
    if (filteredKeys.length === 0) {
      return;
    }
    try {
      await navigator.clipboard.writeText(filteredKeys.join('\n'));
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      // Clipboard unavailable in insecure or restricted environment.
    }
  };

  const handleExportJson = () => {
    const content = buildKeysJsonExport(batchId, scopeLabel, filteredKeys, extracts);
    triggerFileDownload(`${batchId}-keys.json`, content, 'application/json');
  };

  const handleExportCsv = () => {
    const content = buildKeysCsvExport(filteredKeys, extracts);
    triggerFileDownload(`${batchId}-keys.csv`, content, 'text/csv;charset=utf-8');
  };

  return (
    <section
      aria-label="Extracted Schema Keys"
      className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-4 space-y-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold m-0">Extracted Keys</h3>
          <p className="text-xs text-[var(--muted-foreground)] m-0 font-mono tabular-nums">
            {String(filteredKeys.length)}
            {normalizedQuery !== '' ? ` / ${String(keys.length)}` : ''} unique extracted keys
          </p>
        </div>
      </div>

      {/* Search & Export Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="relative flex-1 min-w-48">
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            aria-label="Filter extracted keys"
            placeholder="Filter keys (e.g. warehouse, zone)…"
            className="w-full px-3 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-mono"
          />
        </div>
        <div className="flex items-center gap-1.5 text-xs">
          <button
            type="button"
            disabled={filteredKeys.length === 0}
            onClick={() => {
              void handleCopy();
            }}
            className="px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            {copied ? 'Copied!' : 'Copy'}
          </button>
          <button
            type="button"
            disabled={filteredKeys.length === 0}
            onClick={handleExportJson}
            className="px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            Export JSON
          </button>
          <button
            type="button"
            disabled={filteredKeys.length === 0}
            onClick={handleExportCsv}
            className="px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            Export CSV
          </button>
        </div>
      </div>

      {/* Key Results */}
      <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 max-h-80 overflow-y-auto">
        {filteredKeys.length === 0 ? (
          <div className="py-3 text-center text-xs text-[var(--muted-foreground)]">
            {keys.length === 0
              ? 'No keys extracted for this selection.'
              : 'No extracted keys match the current filter.'}
          </div>
        ) : (
          <ul className="flex flex-wrap gap-1.5 m-0 p-0 list-none">
            {filteredKeys.map((key) => (
              <li
                key={key}
                className="inline-flex items-center px-2.5 py-0.5 rounded-full border border-[var(--border)] bg-[var(--card)] font-mono text-xs text-[var(--foreground)] break-all"
              >
                {key}
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}
