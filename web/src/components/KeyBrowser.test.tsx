import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { PayloadExtract } from '../api/types.ts';
import { KeyBrowser, type ScopedDocument } from './KeyBrowser.tsx';

const sampleExtracts: PayloadExtract[] = [
  {
    payloadIndex: 0,
    filename: 'payload-b.bin',
    status: 'completed',
    sizeBytes: 65,
    bytesProcessed: 65,
    keys: ['sku', 'qty', 'warehouse', 'warehouse.zone'],
    documents: [{ index: 0, startOffset: 10, endOffset: 59, keys: ['sku', 'qty'] }],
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

const sampleDocs: ScopedDocument[] = sampleExtracts.flatMap((ex) =>
  ex.documents.map((doc) => ({
    payloadIndex: ex.payloadIndex,
    filename: ex.filename,
    document: doc,
  })),
);

describe('KeyBrowser', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('toggles Paths vs Flat, switches List vs Tree, filters keys, and copies to clipboard', async () => {
    const user = userEvent.setup();
    const onFormatChange = vi.fn();
    const writeTextSpy = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextSpy },
      configurable: true,
    });

    render(
      <KeyBrowser
        batchId="b_key"
        scopeLabel="all-payloads"
        keyFormat="paths"
        keys={['sku', 'qty', 'warehouse', 'warehouse.zone']}
        documents={sampleDocs}
        totalDocumentsFound={1}
        suppressedDocuments={0}
        extracts={sampleExtracts}
        onKeyFormatChange={onFormatChange}
      />,
    );

    expect(screen.getByText('Carved JSON Docs:')).toBeInTheDocument();
    expect(screen.getByText('payload-b.bin [10..59)')).toBeInTheDocument();
    expect(screen.getByText('4 unique canonical dot-bracket paths')).toBeInTheDocument();

    // Toggle to Flat format.
    await user.click(screen.getByRole('button', { name: 'Flat' }));
    expect(onFormatChange).toHaveBeenCalledWith('flat');

    // Switch to Tree view and confirm hierarchical leaf renders.
    await user.click(screen.getByRole('button', { name: 'Tree' }));
    expect(screen.getByText('zone')).toBeInTheDocument();

    // Filter keys cleanly.
    const filter = screen.getByLabelText('Filter extracted keys');
    await user.type(filter, 'warehouse.zone');
    expect(screen.getByText('1 / 4 unique canonical dot-bracket paths')).toBeInTheDocument();

    // Copy filtered keys.
    await user.click(screen.getByRole('button', { name: 'Copy' }));
    expect(writeTextSpy).toHaveBeenCalledWith('warehouse.zone');
    expect(await screen.findByRole('button', { name: 'Copied!' })).toBeInTheDocument();
  });

  it('renders the empty Carved JSON Docs notice when no valid documents exist', () => {
    render(
      <KeyBrowser
        batchId="b_empty"
        scopeLabel="all-payloads"
        keyFormat="paths"
        keys={[]}
        documents={[]}
        totalDocumentsFound={0}
        suppressedDocuments={0}
        extracts={[]}
        onKeyFormatChange={vi.fn()}
      />,
    );

    expect(screen.getByText('Carved JSON Docs:')).toBeInTheDocument();
    expect(
      screen.getByText('No valid JSON documents committed for this selection.'),
    ).toBeInTheDocument();
    expect(screen.getByText('No keys extracted for this selection.')).toBeInTheDocument();
  });

  it('caps visible Carved JSON Docs pills and shows suppressed overflow summary', async () => {
    const user = userEvent.setup();
    const docs: ScopedDocument[] = Array.from({ length: 15 }, (_, idx) => ({
      payloadIndex: 0,
      filename: 'long-stream.bin',
      document: { index: idx, startOffset: idx * 20, endOffset: idx * 20 + 10, keys: ['seq'] },
    }));

    render(
      <KeyBrowser
        batchId="b_many"
        scopeLabel="all-payloads"
        keyFormat="paths"
        keys={['seq']}
        documents={docs}
        totalDocumentsFound={115}
        suppressedDocuments={100}
        extracts={[]}
        onKeyFormatChange={vi.fn()}
      />,
    );

    expect(screen.getByText('long-stream.bin #0 [0..10)')).toBeInTheDocument();
    expect(screen.queryByText('long-stream.bin #14 [280..290)')).not.toBeInTheDocument();
    expect(screen.getByText('+100 more carved (115 total)')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '+3 more stored' }));
    expect(screen.getByText('long-stream.bin #14 [280..290)')).toBeInTheDocument();
  });
});
