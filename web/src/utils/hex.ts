export type HexParseResult = { ok: true; bytes: Uint8Array } | { ok: false; error: string };

const HEX_ONLY_RE = /^[0-9a-fA-F]+$/;

export function parseHexInput(raw: string): HexParseResult {
  const trimmed = raw.trim();
  if (trimmed.length === 0) {
    return { ok: false, error: 'Enter hex bytes to parse.' };
  }

  // Strip separators (whitespace, commas, colons, semicolons) and per-token 0x prefixes.
  const tokens = trimmed.split(/[\s,:;]+/).filter((t) => t.length > 0);
  let normalized = '';
  for (const token of tokens) {
    const cleanToken = token.startsWith('0x') || token.startsWith('0X') ? token.slice(2) : token;
    if (cleanToken.length === 0) {
      return { ok: false, error: 'Incomplete 0x prefix without hex digits.' };
    }
    if (!HEX_ONLY_RE.test(cleanToken)) {
      return {
        ok: false,
        error: `Invalid hex character in "${token}". Use digits 0-9 and A-F.`,
      };
    }
    normalized += cleanToken;
  }

  if (normalized.length % 2 !== 0) {
    return {
      ok: false,
      error: `Odd number of hex digits (${String(normalized.length)}). Complete the final byte.`,
    };
  }

  const out = new Uint8Array(normalized.length / 2);
  for (let i = 0; i < normalized.length; i += 2) {
    out[i / 2] = Number.parseInt(normalized.slice(i, i + 2), 16);
  }
  return { ok: true, bytes: out };
}

export function bytesToFile(bytes: Uint8Array, filename: string): File {
  const safeName = filename.trim() || 'raw-hex.bin';
  const copy = new Uint8Array(bytes.byteLength);
  copy.set(bytes);
  return new File([copy.buffer], safeName, { type: 'application/octet-stream' });
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) {
    return '0 B';
  }
  if (bytes < 1024) {
    return `${String(Math.round(bytes))} B`;
  }
  const units = ['KiB', 'MiB', 'GiB', 'TiB'] as const;
  let value = bytes / 1024;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx++;
  }
  const unit = units[unitIdx] ?? 'TiB';
  return `${value >= 100 ? value.toFixed(0) : value.toFixed(1)} ${unit}`;
}

export function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) {
    return '0 ms';
  }
  if (ms < 1) {
    return `${ms.toFixed(2)} ms`;
  }
  if (ms < 1000) {
    return `${ms.toFixed(1)} ms`;
  }
  return `${(ms / 1000).toFixed(2)} s`;
}

export function formatTimestamp(iso: string | undefined): string {
  if (!iso) {
    return '—';
  }
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso;
  }
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}
