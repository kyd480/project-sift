import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { PayloadExtract } from '../api/types.ts';
import { KeyBrowser } from './KeyBrowser.tsx';

const sampleExtracts: PayloadExtract[] = [
  {
    payloadIndex: 0,
    filename: 'payload-b.bin',
    status: 'completed',
    sizeBytes: 65,
    bytesProcessed: 65,
    keys: ['sku', 'qty', 'warehouse', 'zone'],
    diagnostics: [],
    stats: {
      bytesProcessed: 65,
      falseStartsSkipped: 0,
      diagnosticsCount: 0,
      suppressedDiagnostics: 0,
    },
  },
];

describe('KeyBrowser', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('renders flat key pills, filters keys, and copies to clipboard', async () => {
    const user = userEvent.setup();
    const writeTextSpy = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextSpy },
      configurable: true,
    });

    render(
      <KeyBrowser
        batchId="b_key"
        scopeLabel="all-payloads"
        keys={['sku', 'qty', 'warehouse', 'zone']}
        extracts={sampleExtracts}
      />,
    );

    expect(screen.getByText('4 unique extracted keys')).toBeInTheDocument();
    expect(screen.queryByText('Carved JSON Docs:')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Paths' })).not.toBeInTheDocument();

    // Filter keys cleanly.
    const filter = screen.getByLabelText('Filter extracted keys');
    await user.type(filter, 'zone');
    expect(screen.getByText('1 / 4 unique extracted keys')).toBeInTheDocument();

    // Copy filtered keys.
    await user.click(screen.getByRole('button', { name: 'Copy' }));
    expect(writeTextSpy).toHaveBeenCalledWith('zone');
    expect(await screen.findByRole('button', { name: 'Copied!' })).toBeInTheDocument();
  });

  it('renders the empty keys message when no keys were extracted', () => {
    render(<KeyBrowser batchId="b_empty" scopeLabel="all-payloads" keys={[]} extracts={[]} />);

    expect(screen.getByText('0 unique extracted keys')).toBeInTheDocument();
    expect(screen.getByText('No keys extracted for this selection.')).toBeInTheDocument();
  });
});
