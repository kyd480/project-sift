import { describe, expect, it } from 'vitest';
import type { PayloadExtract } from '../api/types.ts';
import { buildKeysCsvExport, buildKeysJsonExport } from './keys.ts';

describe('exporters', () => {
  const sampleExtracts: PayloadExtract[] = [
    {
      payloadIndex: 0,
      filename: 'payload-b.bin',
      status: 'completed',
      sizeBytes: 65,
      bytesProcessed: 65,
      keys: ['sku', 'qty', 'warehouse', 'zone', 'note,quoted"key'],
      diagnostics: [],
      stats: {
        bytesProcessed: 65,
        falseStartsSkipped: 0,
        diagnosticsCount: 0,
        suppressedDiagnostics: 0,
      },
    },
  ];

  it('produces valid JSON and RFC 4180 escaped CSV', () => {
    const json = buildKeysJsonExport(
      'b_123',
      'all-payloads',
      ['sku', 'warehouse', 'zone'],
      sampleExtracts,
    );
    const parsed = JSON.parse(json) as { batchId: string; keyCount: number; keys: string[] };
    expect(parsed.batchId).toBe('b_123');
    expect(parsed.keyCount).toBe(3);
    expect(parsed.keys).toEqual(['sku', 'warehouse', 'zone']);

    const csv = buildKeysCsvExport(['sku', 'note,quoted"key'], sampleExtracts);
    expect(csv.split('\n')).toEqual(['key,payload_indices', 'sku,0', '"note,quoted""key",0']);
  });
});
