import { useState } from 'react';
import type { DocumentExtract, KeyFormat, PayloadExtract } from '../api/types.ts';
import {
  buildKeyTree,
  buildKeysCsvExport,
  buildKeysJsonExport,
  triggerFileDownload,
  type KeyTreeNode,
} from '../utils/keys.ts';

export interface ScopedDocument {
  payloadIndex: number;
  filename?: string | undefined;
  document: DocumentExtract;
}

export interface KeyBrowserProps {
  batchId: string;
  scopeLabel: string;
  keyFormat: KeyFormat;
  keys: readonly string[];
  documents: readonly ScopedDocument[];
  totalDocumentsFound: number;
  suppressedDocuments: number;
  extracts: readonly PayloadExtract[];
  onKeyFormatChange: (format: KeyFormat) => void;
}

type ViewMode = 'list' | 'tree';

const DOC_PREVIEW_LIMIT = 12;

function TreeBranch({ nodes, depth }: { nodes: readonly KeyTreeNode[]; depth: number }) {
  return (
    <ul
      className={`m-0 list-none space-y-1 ${depth > 0 ? 'pl-4 border-l border-[var(--border)] ml-2' : 'p-0'}`}
    >
      {nodes.map((node) => (
        <li key={node.id} className="space-y-1">
          <div className="flex items-center gap-2 py-0.5 text-xs font-mono">
            <span className="font-medium text-[var(--foreground)]">{node.label}</span>
            {node.isExtracted && (
              <span className="px-1.5 py-0.5 rounded bg-[var(--muted)] text-[var(--muted-foreground)] text-[11px]">
                {node.fullPath}
              </span>
            )}
          </div>
          {node.children.length > 0 && <TreeBranch nodes={node.children} depth={depth + 1} />}
        </li>
      ))}
    </ul>
  );
}

export function KeyBrowser({
  batchId,
  scopeLabel,
  keyFormat,
  keys,
  documents,
  totalDocumentsFound,
  suppressedDocuments,
  extracts,
  onKeyFormatChange,
}: KeyBrowserProps) {
  const [viewMode, setViewMode] = useState<ViewMode>('list');
  const [search, setSearch] = useState('');
  const [copied, setCopied] = useState(false);
  const [docsExpandState, setDocsExpandState] = useState<{
    scopeKey: string;
    expanded: boolean;
  } | null>(null);

  const normalizedQuery = search.trim().toLowerCase();
  const filteredKeys =
    normalizedQuery === '' ? keys : keys.filter((k) => k.toLowerCase().includes(normalizedQuery));

  const effectiveViewMode: ViewMode = keyFormat === 'flat' ? 'list' : viewMode;
  const treeNodes = effectiveViewMode === 'tree' ? buildKeyTree(filteredKeys) : [];

  const scopeKey = `${batchId}:${scopeLabel}`;
  const showAllDocs = docsExpandState?.scopeKey === scopeKey && docsExpandState.expanded;
  const visibleDocuments = showAllDocs ? documents : documents.slice(0, DOC_PREVIEW_LIMIT);
  const hiddenStoredCount = documents.length - visibleDocuments.length;

  const docCountByPayload = new Map<number, number>();
  for (const item of documents) {
    docCountByPayload.set(item.payloadIndex, (docCountByPayload.get(item.payloadIndex) ?? 0) + 1);
  }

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
    const content = buildKeysJsonExport(batchId, keyFormat, scopeLabel, filteredKeys, extracts);
    triggerFileDownload(`${batchId}-${keyFormat}.json`, content, 'application/json');
  };

  const handleExportCsv = () => {
    const content = buildKeysCsvExport(keyFormat, filteredKeys, extracts);
    triggerFileDownload(`${batchId}-${keyFormat}.csv`, content, 'text/csv;charset=utf-8');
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
            {normalizedQuery !== '' ? ` / ${String(keys.length)}` : ''} unique{' '}
            {keyFormat === 'flat' ? 'flat leaf keys' : 'canonical dot-bracket paths'}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {/* Canonical Paths vs Flat Toggle */}
          <div
            role="group"
            aria-label="Key format"
            className="inline-flex rounded-lg border border-[var(--border)] bg-[var(--background)] p-0.5 text-xs"
          >
            <button
              type="button"
              aria-pressed={keyFormat === 'paths'}
              onClick={() => onKeyFormatChange('paths')}
              className={`px-2.5 py-1 rounded-md font-medium cursor-pointer ${
                keyFormat === 'paths'
                  ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                  : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
              }`}
            >
              Paths
            </button>
            <button
              type="button"
              aria-pressed={keyFormat === 'flat'}
              onClick={() => onKeyFormatChange('flat')}
              className={`px-2.5 py-1 rounded-md font-medium cursor-pointer ${
                keyFormat === 'flat'
                  ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                  : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
              }`}
            >
              Flat
            </button>
          </div>

          {/* List vs Tree Toggle */}
          <div
            role="group"
            aria-label="Key view mode"
            className="inline-flex rounded-lg border border-[var(--border)] bg-[var(--background)] p-0.5 text-xs"
          >
            <button
              type="button"
              aria-pressed={effectiveViewMode === 'list'}
              onClick={() => setViewMode('list')}
              className={`px-2.5 py-1 rounded-md font-medium cursor-pointer ${
                effectiveViewMode === 'list'
                  ? 'bg-[var(--secondary)] text-[var(--secondary-foreground)]'
                  : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
              }`}
            >
              List
            </button>
            <button
              type="button"
              disabled={keyFormat === 'flat'}
              aria-pressed={effectiveViewMode === 'tree'}
              onClick={() => setViewMode('tree')}
              title={keyFormat === 'flat' ? 'Tree view requires Canonical Paths format' : undefined}
              className={`px-2.5 py-1 rounded-md font-medium cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed ${
                effectiveViewMode === 'tree'
                  ? 'bg-[var(--secondary)] text-[var(--secondary-foreground)]'
                  : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
              }`}
            >
              Tree
            </button>
          </div>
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
            placeholder="Filter keys (e.g. warehouse.zone)…"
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

      {/* Carved JSON Docs Bar */}
      <div
        aria-label="Carved JSON documents"
        className="flex flex-wrap items-center gap-1.5 text-xs"
      >
        <span className="text-[var(--muted-foreground)] font-medium">Carved JSON Docs:</span>
        {documents.length > 0 ? (
          <>
            {visibleDocuments.map((item) => {
              const name = item.filename ?? `Payload #${String(item.payloadIndex)}`;
              const multiDoc = (docCountByPayload.get(item.payloadIndex) ?? 0) > 1;
              return (
                <span
                  key={`${String(item.payloadIndex)}-${String(item.document.index)}`}
                  className="px-2 py-0.5 rounded-md bg-[var(--background)] border border-[var(--border)] font-mono text-xs tabular-nums"
                >
                  {name}
                  {multiDoc ? ` #${String(item.document.index)}` : ''} [
                  {String(item.document.startOffset)}..{String(item.document.endOffset)})
                </span>
              );
            })}
            {documents.length > DOC_PREVIEW_LIMIT && (
              <button
                type="button"
                onClick={() => setDocsExpandState({ scopeKey, expanded: !showAllDocs })}
                className="px-2 py-0.5 rounded-md border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] text-[var(--muted-foreground)] font-mono text-xs cursor-pointer"
              >
                {showAllDocs ? 'Show fewer' : `+${String(hiddenStoredCount)} more stored`}
              </button>
            )}
            {suppressedDocuments > 0 && (
              <span className="px-2 py-0.5 rounded-md bg-[var(--muted)] text-[var(--muted-foreground)] font-mono text-xs tabular-nums">
                +{suppressedDocuments.toLocaleString()} more carved (
                {totalDocumentsFound.toLocaleString()} total)
              </span>
            )}
          </>
        ) : (
          <span className="text-[var(--muted-foreground)]">
            No valid JSON documents committed for this selection.
          </span>
        )}
      </div>

      {/* Key Results */}
      <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 max-h-80 overflow-y-auto">
        {filteredKeys.length === 0 ? (
          <div className="py-3 text-center text-xs text-[var(--muted-foreground)]">
            {keys.length === 0
              ? 'No keys extracted for this selection.'
              : 'No extracted keys match the current filter.'}
          </div>
        ) : effectiveViewMode === 'tree' ? (
          <TreeBranch nodes={treeNodes} depth={0} />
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
