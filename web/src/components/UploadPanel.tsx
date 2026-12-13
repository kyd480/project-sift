import { useId, useRef, useState, type DragEvent } from 'react';
import { formatApiErrorMessage, uploadBatchFiles } from '../api/client.ts';
import type { UploadBatchResponse } from '../api/types.ts';
import { bytesToFile, formatBytes, parseHexInput } from '../utils/hex.ts';

interface StagedItem {
  id: string;
  file: File;
}

export interface UploadPanelProps {
  onUploaded: (response: UploadBatchResponse) => void;
}

type UploadTab = 'files' | 'hex';

export function UploadPanel({ onUploaded }: UploadPanelProps) {
  const [activeTab, setActiveTab] = useState<UploadTab>('files');
  const [staged, setStaged] = useState<StagedItem[]>([]);
  const [dragActive, setDragActive] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const [hexInput, setHexInput] = useState('');
  const [hexFilename, setHexFilename] = useState('');

  const fileInputRef = useRef<HTMLInputElement>(null);
  const nextIdRef = useRef(1);
  const hexInputId = useId();
  const hexFilenameId = useId();

  const parsedHex = hexInput.trim().length > 0 ? parseHexInput(hexInput) : null;

  const appendFiles = (incoming: FileList | readonly File[]) => {
    const items: StagedItem[] = [];
    for (const file of incoming) {
      const id = `staged-${String(nextIdRef.current)}`;
      nextIdRef.current += 1;
      items.push({ id, file });
    }
    if (items.length > 0) {
      setStaged((prev) => [...prev, ...items]);
      setErrorMsg(null);
    }
  };

  const handleDrop = (e: DragEvent<HTMLButtonElement>) => {
    e.preventDefault();
    e.stopPropagation();
    setDragActive(false);
    if (e.dataTransfer.files.length > 0) {
      appendFiles(e.dataTransfer.files);
    }
  };

  const handleDragOver = (e: DragEvent<HTMLButtonElement>) => {
    e.preventDefault();
    e.stopPropagation();
    if (!dragActive) {
      setDragActive(true);
    }
  };

  const handleDragLeave = (e: DragEvent<HTMLButtonElement>) => {
    e.preventDefault();
    e.stopPropagation();
    setDragActive(false);
  };

  const removeStaged = (id: string) => {
    setStaged((prev) => prev.filter((item) => item.id !== id));
  };

  const submitFiles = async (files: readonly File[], clearStagedOnSuccess: boolean) => {
    if (files.length === 0 || submitting) {
      return;
    }
    setSubmitting(true);
    setErrorMsg(null);
    try {
      const res = await uploadBatchFiles(files);
      if (clearStagedOnSuccess) {
        setStaged([]);
      }
      onUploaded(res);
    } catch (err) {
      setErrorMsg(formatApiErrorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleStageHex = () => {
    if (!parsedHex?.ok) {
      return;
    }
    const defaultName = `hex-payload-${String(staged.length + 1)}.bin`;
    const file = bytesToFile(parsedHex.bytes, hexFilename || defaultName);
    appendFiles([file]);
    setHexInput('');
    setHexFilename('');
  };

  const handleExtractHexNow = () => {
    if (!parsedHex?.ok) {
      return;
    }
    const file = bytesToFile(parsedHex.bytes, hexFilename || 'raw-hex.bin');
    void submitFiles([file], false);
  };

  const totalStagedBytes = staged.reduce((sum, item) => sum + item.file.size, 0);

  return (
    <section
      aria-label="Upload Binary Payloads"
      className="bg-[var(--card)] border border-[var(--border)] rounded-xl p-4 space-y-3"
    >
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-sm font-semibold m-0">Upload Binary Payloads</h2>
        <span className="text-xs text-[var(--muted-foreground)] font-mono">POST /v1/batches</span>
      </div>

      {/* Mode Tabs */}
      <div
        role="tablist"
        aria-label="Payload input mode"
        className="grid grid-cols-2 gap-1 p-1 rounded-lg bg-[var(--muted)]"
      >
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'files'}
          onClick={() => setActiveTab('files')}
          className={`px-3 py-1.5 rounded-md text-xs font-medium cursor-pointer transition-colors ${
            activeTab === 'files'
              ? 'bg-[var(--card)] text-[var(--foreground)] shadow-xs'
              : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
          }`}
        >
          Files{staged.length > 0 ? ` (${String(staged.length)})` : ''}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'hex'}
          onClick={() => setActiveTab('hex')}
          className={`px-3 py-1.5 rounded-md text-xs font-medium cursor-pointer transition-colors ${
            activeTab === 'hex'
              ? 'bg-[var(--card)] text-[var(--foreground)] shadow-xs'
              : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
          }`}
        >
          Raw Hex
        </button>
      </div>

      {activeTab === 'files' ? (
        <div role="tabpanel" aria-label="Files upload" className="space-y-3">
          <input
            ref={fileInputRef}
            type="file"
            multiple
            aria-label="Select binary payload files"
            className="sr-only"
            onChange={(e) => {
              if (e.target.files && e.target.files.length > 0) {
                appendFiles(e.target.files);
              }
              e.target.value = '';
            }}
          />

          <button
            type="button"
            onClick={() => fileInputRef.current?.click()}
            onDragOver={handleDragOver}
            onDragLeave={handleDragLeave}
            onDrop={handleDrop}
            className={`w-full border-2 border-dashed rounded-xl p-4 text-center cursor-pointer transition-colors space-y-1 ${
              dragActive
                ? 'border-[var(--primary)] bg-[var(--primary)]/5'
                : 'border-[var(--border)] bg-[var(--background)] hover:border-[var(--primary)]'
            }`}
          >
            <div className="text-xs font-medium">
              Drop <code className="font-mono">.bin</code> files here or click to browse
            </div>
            <div className="text-xs text-[var(--muted-foreground)]">
              Streams multipart uploads · multiple files or staged hex payloads
            </div>
          </button>

          {staged.length > 0 && (
            <div className="space-y-2">
              <div className="flex items-center justify-between text-xs">
                <span className="font-medium text-[var(--muted-foreground)]">
                  Staged batch ({String(staged.length)} · {formatBytes(totalStagedBytes)})
                </span>
                <button
                  type="button"
                  onClick={() => setStaged([])}
                  disabled={submitting}
                  className="text-xs text-[var(--muted-foreground)] hover:text-[var(--destructive)] cursor-pointer disabled:opacity-50"
                >
                  Clear all
                </button>
              </div>
              <ul className="space-y-1.5 max-h-44 overflow-y-auto m-0 p-0 list-none">
                {staged.map((item) => (
                  <li
                    key={item.id}
                    className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs"
                  >
                    <div className="min-w-0 flex items-center gap-2">
                      <span className="font-mono truncate">{item.file.name}</span>
                      <span className="text-[var(--muted-foreground)] shrink-0 font-mono tabular-nums">
                        {formatBytes(item.file.size)}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => removeStaged(item.id)}
                      disabled={submitting}
                      aria-label={`Remove ${item.file.name}`}
                      className="text-xs px-1.5 py-0.5 rounded text-[var(--muted-foreground)] hover:text-[var(--destructive)] hover:bg-[var(--muted)] cursor-pointer shrink-0 disabled:opacity-50"
                    >
                      Remove
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}

          <button
            type="button"
            disabled={staged.length === 0 || submitting}
            onClick={() => {
              void submitFiles(
                staged.map((item) => item.file),
                true,
              );
            }}
            className="w-full px-3 py-2 rounded-lg text-xs font-semibold bg-[var(--primary)] text-[var(--primary-foreground)] hover:opacity-90 disabled:opacity-50 disabled:cursor-not-allowed cursor-pointer transition-opacity"
          >
            {submitting
              ? 'Uploading Batch…'
              : staged.length > 0
                ? `Run Extraction (${String(staged.length)} payload${staged.length === 1 ? '' : 's'})`
                : 'Stage Files to Run Extraction'}
          </button>
        </div>
      ) : (
        <div role="tabpanel" aria-label="Raw Hex upload" className="space-y-3">
          <div className="space-y-1">
            <label
              htmlFor={hexFilenameId}
              className="block text-xs font-medium text-[var(--muted-foreground)]"
            >
              Payload filename (optional)
            </label>
            <input
              id={hexFilenameId}
              type="text"
              value={hexFilename}
              onChange={(e) => setHexFilename(e.target.value)}
              placeholder={`hex-payload-${String(staged.length + 1)}.bin`}
              className="w-full px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-mono"
            />
          </div>

          <div className="space-y-1">
            <label
              htmlFor={hexInputId}
              className="block text-xs font-medium text-[var(--muted-foreground)]"
            >
              Hex bytes
            </label>
            <textarea
              id={hexInputId}
              rows={4}
              value={hexInput}
              onChange={(e) => {
                setHexInput(e.target.value);
                setErrorMsg(null);
              }}
              placeholder="DE AD BE EF 01 7B 22 6F 72 64 65 72 49 64 22 3A 22 41 31 22 7D"
              className="w-full px-2.5 py-2 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-mono resize-y"
            />
            <div className="text-xs min-h-4">
              {parsedHex === null ? (
                <span className="text-[var(--muted-foreground)]">
                  Accepts space-separated, 0x-prefixed, or contiguous hex pairs.
                </span>
              ) : parsedHex.ok ? (
                <span className="text-[var(--success)] font-mono">
                  {String(parsedHex.bytes.byteLength)} B valid hex ready
                </span>
              ) : (
                <span className="text-[var(--destructive)]">{parsedHex.error}</span>
              )}
            </div>
          </div>

          <div className="grid grid-cols-2 gap-2">
            <button
              type="button"
              disabled={!parsedHex?.ok || submitting}
              onClick={handleStageHex}
              className="px-3 py-2 rounded-lg text-xs font-medium border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--muted)] disabled:opacity-50 disabled:cursor-not-allowed cursor-pointer"
            >
              Stage into Batch
            </button>
            <button
              type="button"
              disabled={!parsedHex?.ok || submitting}
              onClick={handleExtractHexNow}
              className="px-3 py-2 rounded-lg text-xs font-semibold bg-[var(--primary)] text-[var(--primary-foreground)] hover:opacity-90 disabled:opacity-50 disabled:cursor-not-allowed cursor-pointer"
            >
              {submitting ? 'Uploading…' : 'Extract Now'}
            </button>
          </div>
        </div>
      )}

      {errorMsg !== null && (
        <div
          role="alert"
          className="px-3 py-2 rounded-lg border border-[var(--destructive)]/40 bg-[var(--destructive)]/10 text-xs text-[var(--destructive)] flex items-start justify-between gap-2"
        >
          <span>{errorMsg}</span>
          <button
            type="button"
            onClick={() => setErrorMsg(null)}
            aria-label="Dismiss upload error"
            className="underline cursor-pointer shrink-0"
          >
            Dismiss
          </button>
        </div>
      )}
    </section>
  );
}
