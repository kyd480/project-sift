import type { PayloadExtract } from '../api/types.ts';

export function buildKeysJsonExport(
  batchId: string,
  scopeLabel: string,
  keys: readonly string[],
  extracts: readonly PayloadExtract[],
): string {
  return JSON.stringify(
    {
      batchId,
      scope: scopeLabel,
      keyCount: keys.length,
      keys,
      payloads: extracts.map((ex) => ({
        payloadIndex: ex.payloadIndex,
        filename: ex.filename ?? null,
        status: ex.status,
        keys: ex.keys,
      })),
    },
    null,
    2,
  );
}

function escapeCsvCell(raw: string): string {
  if (/[",\r\n]/.test(raw)) {
    return `"${raw.replaceAll('"', '""')}"`;
  }
  return raw;
}

export function buildKeysCsvExport(
  keys: readonly string[],
  extracts: readonly PayloadExtract[],
): string {
  const header = ['key', 'payload_indices'].join(',');
  const payloadIndexMap = new Map<string, number[]>();
  for (const ex of extracts) {
    for (const k of ex.keys) {
      const list = payloadIndexMap.get(k);
      if (list) {
        if (!list.includes(ex.payloadIndex)) {
          list.push(ex.payloadIndex);
        }
      } else {
        payloadIndexMap.set(k, [ex.payloadIndex]);
      }
    }
  }

  const lines = keys.map((k) => {
    const indices = payloadIndexMap.get(k) ?? [];
    return [escapeCsvCell(k), escapeCsvCell(indices.join(';'))].join(',');
  });

  return [header, ...lines].join('\n');
}

export function triggerFileDownload(filename: string, content: string, mimeType: string): void {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  URL.revokeObjectURL(url);
}
