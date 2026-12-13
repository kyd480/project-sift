import type { HexContext, PayloadDiagnostic } from '../api/types.ts';

export interface ScopedDiagnostic {
  payloadIndex: number;
  filename?: string | undefined;
  diagnostic: PayloadDiagnostic;
}

export interface DiagnosticViewerProps {
  diagnostics: readonly ScopedDiagnostic[];
}

interface DiagnosticGuide {
  title: string;
  impact: string;
}

const DIAGNOSTIC_META: Record<string, DiagnosticGuide> = {
  invalid_utf8: {
    title: 'Invalid UTF-8 Byte in JSON String',
    impact:
      'A non-UTF-8 byte appeared inside a JSON string. Keys staged from this candidate were discarded so extracted schemas stay clean, and scanning resumed from the next valid byte.',
  },
  malformed_json: {
    title: 'Malformed JSON Candidate',
    impact:
      'Unexpected syntax prevented this JSON object or array from closing cleanly. Staged keys from this fragment were discarded; scanning continued for any valid JSON later in the payload.',
  },
  truncated_json: {
    title: 'Truncated JSON at End of Stream',
    impact:
      'The payload ended before this JSON candidate closed. Partial keys were discarded so incomplete documents never pollute schema output.',
  },
  depth_limit_exceeded: {
    title: 'Nesting Depth Limit Exceeded',
    impact:
      'Container nesting exceeded the MaxDepth guardrail (64 levels). Outer partial keys were discarded and scanning resumed at the unconsumed inner container.',
  },
  key_too_large: {
    title: 'Object Key Exceeded Size Limit',
    impact:
      'A JSON key exceeded MaxKeyBytes (64 KiB). The candidate was aborted and its partial keys were discarded.',
  },
  string_too_large: {
    title: 'String Value Exceeded Size Limit',
    impact:
      'A JSON string exceeded MaxStringBytes (64 MiB). The candidate was aborted to keep streaming memory bounded.',
  },
  key_limit_exceeded: {
    title: 'Unique Key Cap Reached in Document',
    impact:
      'A single candidate exceeded MaxKeysPerDoc (100,000 keys) and was aborted to prevent unbounded map growth.',
  },
  rewind_budget_exhausted: {
    title: 'Rewind Window Exceeded After Stray Bracket',
    impact:
      "A stray '[' preceded an object larger than MaxRewindBytes (64 KiB) before failing, so Project Sift skipped rewinding to preserve O(1) memory.",
  },
  no_json_found: {
    title: 'No Valid JSON Documents Found',
    impact:
      'The stream finished scanning with zero complete RFC 8259 JSON objects committed (binary false starts such as {BB were ignored).',
  },
  empty_payload: {
    title: 'Empty Binary Payload',
    impact: 'The uploaded payload contained 0 bytes.',
  },
};

const FALLBACK_GUIDE: DiagnosticGuide = {
  title: 'Extraction Diagnostic',
  impact:
    'Project Sift recorded an anomaly during streaming extraction and isolated the candidate.',
};

const BYTES_PER_ROW = 16;

function formatHexOffset(offset: number): string {
  return `0x${offset.toString(16).toUpperCase().padStart(8, '0')}`;
}

function describeOffendingByte(bytes: readonly string[], focusRelative: number): string {
  if (focusRelative === bytes.length) {
    return 'EOF (end of stream)';
  }
  const hexByte = bytes[focusRelative];
  if (!hexByte) {
    return 'Unavailable';
  }
  const value = Number.parseInt(hexByte, 16);
  if (Number.isNaN(value)) {
    return `0x${hexByte}`;
  }
  if (value >= 0x20 && value <= 0x7e) {
    return `'${String.fromCharCode(value)}' (0x${hexByte})`;
  }
  return `0x${hexByte} (non-printable)`;
}

function InlineContextPreview({
  bytes,
  context,
  focusRelative,
  candidateRelative,
}: {
  bytes: readonly string[];
  context: HexContext;
  focusRelative: number;
  candidateRelative: number | null;
}) {
  const focusAtEof = focusRelative === bytes.length;
  const chars = Array.from({ length: bytes.length }, (_, idx) => {
    const ch = context.ascii[idx] ?? '.';
    return { idx, ch, hexByte: bytes[idx] ?? '??' };
  });

  return (
    <div className="space-y-1">
      <div className="text-[11px] font-medium text-[var(--muted-foreground)]">
        Stream snippet around failure byte
      </div>
      <div className="px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] font-mono text-xs overflow-x-auto whitespace-nowrap">
        {chars.map((item) => {
          const isFocus = item.idx === focusRelative;
          const isCandidateStart = candidateRelative !== null && item.idx === candidateRelative;
          if (isFocus) {
            const label = item.ch !== '.' || item.hexByte === '2E' ? item.ch : `0x${item.hexByte}`;
            return (
              <span
                key={item.idx}
                title={`Failure byte at offset ${String(context.focusOffset)}: 0x${item.hexByte}`}
                className="mx-0.5 px-1.5 py-0.5 rounded bg-amber-500/25 text-amber-900 dark:text-amber-100 ring-1 ring-amber-500 font-bold"
              >
                {label}
              </span>
            );
          }
          if (isCandidateStart) {
            return (
              <span
                key={item.idx}
                title={`Candidate started at offset ${String(context.startOffset + item.idx)}`}
                className="px-0.5 rounded bg-blue-500/20 text-blue-800 dark:text-blue-200 ring-1 ring-blue-500/60 font-semibold"
              >
                {item.ch}
              </span>
            );
          }
          return (
            <span key={item.idx} className="text-[var(--muted-foreground)]">
              {item.ch}
            </span>
          );
        })}
        {focusAtEof && (
          <span className="ml-1 px-1.5 py-0.5 rounded bg-amber-500/25 text-amber-900 dark:text-amber-100 ring-1 ring-amber-500 font-bold">
            EOF
          </span>
        )}
      </div>
    </div>
  );
}

function HexDump({
  bytes,
  context,
  focusRelative,
  candidateRelative,
}: {
  bytes: readonly string[];
  context: HexContext;
  focusRelative: number;
  candidateRelative: number | null;
}) {
  const rows: number[] = [];
  for (let i = 0; i < bytes.length; i += BYTES_PER_ROW) {
    rows.push(i);
  }
  const focusAtEof = focusRelative === bytes.length;

  return (
    <div
      aria-label="Hex and ASCII context around diagnostic offset"
      className="p-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] overflow-x-auto font-mono text-xs leading-6"
    >
      <div className="min-w-max space-y-1">
        <div className="flex items-center justify-between gap-4 pb-1 border-b border-[var(--border)] text-[11px] font-sans text-[var(--muted-foreground)]">
          <div className="flex items-center gap-4">
            <span className="w-[10ch] font-mono">Offset</span>
            <span>Hex Bytes (±32 B window) · ASCII</span>
          </div>
          <div className="flex items-center gap-3">
            {candidateRelative !== null && candidateRelative !== focusRelative && (
              <span className="inline-flex items-center gap-1">
                <span className="w-2 h-2 rounded-xs bg-blue-500/40 ring-1 ring-blue-500" />
                Candidate start
              </span>
            )}
            <span className="inline-flex items-center gap-1">
              <span className="w-2 h-2 rounded-xs bg-amber-500/40 ring-1 ring-amber-500" />
              Failure byte
            </span>
          </div>
        </div>

        <div className="space-y-0.5">
          {rows.map((rowStart) => {
            const rowBytes = bytes.slice(rowStart, rowStart + BYTES_PER_ROW);
            const rowAscii = context.ascii.slice(rowStart, rowStart + BYTES_PER_ROW);
            const isLastRow = rowStart + BYTES_PER_ROW >= bytes.length;
            return (
              <div key={rowStart} className="flex items-center gap-4">
                <span className="text-[var(--muted-foreground)] select-none tabular-nums">
                  {formatHexOffset(context.startOffset + rowStart)}
                </span>

                <span className="inline-flex items-center gap-1.5 min-w-[47ch]">
                  {rowBytes.map((hexByte, idx) => {
                    const absIdx = rowStart + idx;
                    const isFocus = absIdx === focusRelative;
                    const isCandidateStart =
                      candidateRelative !== null && absIdx === candidateRelative && !isFocus;
                    return (
                      <span
                        key={absIdx}
                        data-focus={isFocus ? 'true' : undefined}
                        data-candidate-start={isCandidateStart ? 'true' : undefined}
                        className={
                          isFocus
                            ? 'px-1 rounded bg-amber-500/25 text-amber-900 dark:text-amber-100 ring-1 ring-amber-500 font-bold'
                            : isCandidateStart
                              ? 'px-1 rounded bg-blue-500/20 text-blue-800 dark:text-blue-200 ring-1 ring-blue-500/60 font-semibold'
                              : ''
                        }
                      >
                        {hexByte}
                      </span>
                    );
                  })}
                  {isLastRow && focusAtEof && (
                    <span
                      data-focus="true"
                      className="px-1 rounded bg-amber-500/25 text-amber-900 dark:text-amber-100 ring-1 ring-amber-500 font-bold"
                    >
                      EOF
                    </span>
                  )}
                </span>

                <span className="inline-flex border-l border-[var(--border)] pl-3">
                  {rowBytes.map((_, idx) => {
                    const absIdx = rowStart + idx;
                    const ch = rowAscii[idx] ?? '.';
                    const isFocus = absIdx === focusRelative;
                    const isCandidateStart =
                      candidateRelative !== null && absIdx === candidateRelative && !isFocus;
                    return (
                      <span
                        key={absIdx}
                        className={
                          isFocus
                            ? 'bg-amber-500/25 text-amber-900 dark:text-amber-100 font-bold'
                            : isCandidateStart
                              ? 'bg-blue-500/20 text-blue-800 dark:text-blue-200 font-semibold'
                              : 'text-[var(--muted-foreground)]'
                        }
                      >
                        {ch}
                      </span>
                    );
                  })}
                </span>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

export function DiagnosticViewer({ diagnostics }: DiagnosticViewerProps) {
  return (
    <section
      aria-label="Diagnostics"
      className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-4 space-y-3"
    >
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-sm font-semibold m-0">Diagnostics</h3>
        <span
          className={`text-xs font-mono px-2 py-0.5 rounded-full ${
            diagnostics.length > 0
              ? 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
              : 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
          }`}
        >
          {String(diagnostics.length)} issue{diagnostics.length === 1 ? '' : 's'}
        </span>
      </div>

      {diagnostics.length === 0 ? (
        <div className="px-3 py-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--muted-foreground)]">
          0 diagnostics recorded — all candidate JSON streams parsed cleanly.
        </div>
      ) : (
        <div className="space-y-3">
          {diagnostics.map((item, idx) => {
            const d = item.diagnostic;
            const guide = DIAGNOSTIC_META[d.code] ?? FALLBACK_GUIDE;
            const context = d.context;
            const bytes = context
              ? context.hex
                  .trim()
                  .split(/\s+/)
                  .filter((b) => b.length > 0)
              : [];
            const focusRelative = context ? context.focusOffset - context.startOffset : -1;
            const rawCandRel =
              context && d.candidateStart >= 0 ? d.candidateStart - context.startOffset : -1;
            const candidateRelative =
              context && rawCandRel >= 0 && rawCandRel < bytes.length ? rawCandRel : null;
            const offsetIntoCandidate =
              d.candidateStart >= 0 && d.offset >= d.candidateStart
                ? d.offset - d.candidateStart
                : null;
            const offendingByteLabel = context ? describeOffendingByte(bytes, focusRelative) : null;

            return (
              <article
                key={`${String(item.payloadIndex)}-${d.code}-${String(d.offset)}-${String(idx)}`}
                className="p-3.5 rounded-xl border border-amber-500/30 bg-amber-500/5 space-y-3"
              >
                {/* Header & Human Summary */}
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-semibold text-[var(--foreground)]">
                        {guide.title}
                      </span>
                      <span className="px-2 py-0.5 rounded-md bg-amber-500/20 text-amber-800 dark:text-amber-200 font-mono font-semibold">
                        {d.code}
                      </span>
                    </div>
                    <span className="font-mono text-[var(--muted-foreground)]">
                      payload #{String(item.payloadIndex)}
                      {item.filename ? ` (${item.filename})` : ''}
                    </span>
                  </div>

                  <p className="text-xs m-0 font-mono text-[var(--foreground)]">{d.message}</p>
                  <p className="text-xs m-0 text-[var(--muted-foreground)]">{guide.impact}</p>
                </div>

                {/* Labeled Metadata Chips */}
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <span className="px-2 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] font-mono tabular-nums">
                    <span className="text-[var(--muted-foreground)] font-sans">
                      Failure offset:{' '}
                    </span>
                    {d.offset.toLocaleString()} ({formatHexOffset(d.offset)})
                  </span>

                  <span className="px-2 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] font-mono tabular-nums">
                    <span className="text-[var(--muted-foreground)] font-sans">
                      Candidate start:{' '}
                    </span>
                    {d.candidateStart >= 0 ? (
                      <>
                        {d.candidateStart.toLocaleString()}
                        {offsetIntoCandidate !== null
                          ? ` (+${String(offsetIntoCandidate)} B into candidate)`
                          : ''}
                      </>
                    ) : (
                      'None'
                    )}
                  </span>

                  {offendingByteLabel !== null && (
                    <span className="px-2 py-1 rounded-md border border-amber-500/40 bg-amber-500/15 text-amber-900 dark:text-amber-100 font-mono">
                      <span className="font-sans">Offending byte: </span>
                      {offendingByteLabel}
                    </span>
                  )}
                </div>

                {context && (
                  <div className="space-y-2">
                    <InlineContextPreview
                      bytes={bytes}
                      context={context}
                      focusRelative={focusRelative}
                      candidateRelative={candidateRelative}
                    />
                    <HexDump
                      bytes={bytes}
                      context={context}
                      focusRelative={focusRelative}
                      candidateRelative={candidateRelative}
                    />
                  </div>
                )}
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}
