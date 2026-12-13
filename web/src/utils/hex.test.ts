import { describe, expect, it } from 'vitest';
import { bytesToFile, formatBytes, formatDurationMs, parseHexInput } from './hex.ts';

describe('parseHexInput', () => {
  it('parses space-separated, newline-delimited, and 0x-prefixed hex bytes', () => {
    const res = parseHexInput('0xDE 0xAD\nbe:ef,01 7b');
    expect(res.ok).toBe(true);
    if (!res.ok) {
      return;
    }
    expect(Array.from(res.bytes)).toEqual([0xde, 0xad, 0xbe, 0xef, 0x01, 0x7b]);
  });

  it('rejects empty input, odd nibble count, and invalid characters', () => {
    expect(parseHexInput('   ').ok).toBe(false);

    const odd = parseHexInput('DE AD B');
    expect(odd.ok).toBe(false);
    if (!odd.ok) {
      expect(odd.error).toContain('Odd number');
    }

    const bad = parseHexInput('DE ZZ');
    expect(bad.ok).toBe(false);
    if (!bad.ok) {
      expect(bad.error).toContain('Invalid hex');
    }

    const barePrefix = parseHexInput('0x');
    expect(barePrefix.ok).toBe(false);
  });

  it('creates a binary File object from decoded bytes', async () => {
    const file = bytesToFile(new Uint8Array([0x7b, 0x7d]), '  empty.bin  ');
    expect(file.name).toBe('empty.bin');
    expect(file.size).toBe(2);
    expect(file.type).toBe('application/octet-stream');
    const bytes = await new Promise<Uint8Array>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        if (reader.result instanceof ArrayBuffer) {
          resolve(new Uint8Array(reader.result));
        } else {
          reject(new Error('Expected ArrayBuffer'));
        }
      };
      reader.onerror = () => reject(new Error('FileReader failed'));
      reader.readAsArrayBuffer(file);
    });
    expect(Array.from(bytes)).toEqual([0x7b, 0x7d]);
  });
});

describe('formatters', () => {
  it('formats byte counts cleanly', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1536)).toBe('1.5 KiB');
    expect(formatBytes(2 * 1024 * 1024)).toBe('2.0 MiB');
  });

  it('formats latency durations', () => {
    expect(formatDurationMs(0)).toBe('0 ms');
    expect(formatDurationMs(0.42)).toBe('0.42 ms');
    expect(formatDurationMs(12.34)).toBe('12.3 ms');
    expect(formatDurationMs(1500)).toBe('1.50 s');
  });
});
