import { describe, expect, it } from 'vitest';
import type { PayloadExtract } from '../api/types.ts';
import { buildKeyTree, buildKeysCsvExport, buildKeysJsonExport, tokenizeKeyPath } from './keys.ts';

describe('tokenizeKeyPath & buildKeyTree', () => {
  it('preserves array suffixes and bracket-quoted special keys', () => {
    expect(tokenizeKeyPath('warehouse.zone')).toEqual(['warehouse', 'zone']);
    expect(tokenizeKeyPath('items[]["a.b"].sku')).toEqual(['items[]', '["a.b"]', 'sku']);
  });

  it('builds a nested hierarchy without splitting quoted dots', () => {
    const tree = buildKeyTree([
      'sku',
      'warehouse',
      'warehouse.zone',
      'items[].id',
      'items[]["meta.v1"].tag',
    ]);

    expect(tree.map((n) => n.label)).toEqual(['sku', 'warehouse', 'items[]']);
    const warehouse = tree[1];
    expect(warehouse?.isExtracted).toBe(true);
    expect(warehouse?.children[0]?.fullPath).toBe('warehouse.zone');

    const items = tree[2];
    expect(items?.isExtracted).toBe(false);
    expect(items?.children.map((c) => c.label)).toEqual(['id', '["meta.v1"]']);
    expect(items?.children[1]?.children[0]?.fullPath).toBe('items[]["meta.v1"].tag');
  });
});

describe('exporters', () => {
  const sampleExtracts: PayloadExtract[] = [
    {
      payloadIndex: 0,
      filename: 'payload-b.bin',
      status: 'completed',
      sizeBytes: 65,
      bytesProcessed: 65,
      keys: ['sku', 'warehouse', 'warehouse.zone', 'note,quoted"key'],
      documents: [{ index: 0, startOffset: 10, endOffset: 59, keys: ['sku'] }],
      diagnostics: [],
      stats: {
        bytesProcessed: 65,
        documentsFound: 1,
        falseStartsSkipped: 0,
        diagnosticsCount: 0,
        suppressedDiagnostics: 0,
        rewindsPerformed: 0,
      },
    },
  ];

  it('produces valid JSON and RFC 4180 escaped CSV', () => {
    const json = buildKeysJsonExport(
      'b_123',
      'paths',
      'all-payloads',
      ['sku', 'warehouse.zone'],
      sampleExtracts,
    );
    const parsed = JSON.parse(json) as { batchId: string; keyCount: number; keys: string[] };
    expect(parsed.batchId).toBe('b_123');
    expect(parsed.keyCount).toBe(2);
    expect(parsed.keys).toEqual(['sku', 'warehouse.zone']);

    const csv = buildKeysCsvExport('paths', ['sku', 'note,quoted"key'], sampleExtracts);
    expect(csv.split('\n')).toEqual([
      'key,key_format,payload_indices',
      'sku,paths,0',
      '"note,quoted""key",paths,0',
    ]);
  });
});
