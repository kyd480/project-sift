import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { BatchSummary } from '../api/types.ts';
import { BatchList } from './BatchList.tsx';

const sampleBatches: BatchSummary[] = [
  {
    batchId: 'b_one',
    status: 'completed',
    progress: { totalPayloads: 2, processedPayloads: 2, totalBytes: 120, bytesProcessed: 120 },
    diagnosticsCount: 1,
    payloadsWithDiagnostics: 1,
    createdAt: '2026-12-12T18:00:00Z',
    updatedAt: '2026-12-12T18:00:01Z',
  },
  {
    batchId: 'b_two',
    status: 'busy',
    progress: { totalPayloads: 1, processedPayloads: 0, totalBytes: 100, bytesProcessed: 40 },
    diagnosticsCount: 0,
    payloadsWithDiagnostics: 0,
    createdAt: '2026-12-12T18:01:00Z',
    updatedAt: '2026-12-12T18:01:01Z',
  },
];

describe('BatchList', () => {
  it('renders batch statuses, diagnostic badges, filter tabs, and pagination', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onFilter = vi.fn();
    const onPage = vi.fn();

    render(
      <BatchList
        batches={sampleBatches}
        total={25}
        limit={20}
        offset={0}
        statusFilter="all"
        selectedBatchId="b_one"
        loading={false}
        error={null}
        onSelectBatch={onSelect}
        onStatusFilterChange={onFilter}
        onPageChange={onPage}
        onRefresh={vi.fn()}
      />,
    );

    expect(screen.getByText('b_one')).toBeInTheDocument();
    expect(screen.getByText(/1 diagnostic/i)).toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: 'Completed' }));
    expect(onFilter).toHaveBeenCalledWith('completed');

    await user.click(screen.getByRole('button', { name: /b_two/i }));
    expect(onSelect).toHaveBeenCalledWith('b_two');

    await user.click(screen.getByRole('button', { name: 'Next' }));
    expect(onPage).toHaveBeenCalledWith(20);
  });
});
