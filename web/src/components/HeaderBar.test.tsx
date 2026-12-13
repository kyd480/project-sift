import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { HeaderBar } from './HeaderBar.tsx';

describe('HeaderBar', () => {
  it('renders healthy / reconnecting states, theme toggle, and omits any API Key UI', async () => {
    const user = userEvent.setup();
    const onToggleTheme = vi.fn();

    const { rerender } = render(
      <HeaderBar
        connectionState="reconnecting"
        metrics={null}
        theme="light"
        onToggleTheme={onToggleTheme}
      />,
    );

    expect(screen.getByText(/Waking up \/ reconnecting/i)).toBeInTheDocument();
    expect(screen.queryByText(/API Key/i)).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText(/X-API-Key/i)).not.toBeInTheDocument();

    rerender(
      <HeaderBar
        connectionState="healthy"
        metrics={{
          uptimeSeconds: 12,
          activeWorkers: 1,
          queueDepth: 0,
          queueCapacity: 16,
          batchesSubmitted: 4,
          batchesRejectedQueueFull: 0,
          batchesCompleted: 4,
          batchesFailed: 0,
          payloadsProcessed: 9,
          payloadsFailed: 0,
          bytesProcessed: 512,
          documentsExtracted: 9,
          diagnosticsTotal: 1,
          diagnosticsByCode: { malformed_json: 1 },
          extractionLatencyMs: { count: 9, minMs: 0.2, maxMs: 1.4, avgMs: 0.8 },
        }}
        theme="light"
        onToggleTheme={onToggleTheme}
      />,
    );

    expect(screen.getByText('siftd healthy')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Swagger \/docs/i })).toHaveAttribute('href', '/docs');

    await user.click(screen.getByRole('button', { name: 'Switch to dark theme' }));
    expect(onToggleTheme).toHaveBeenCalledTimes(1);
  });
});
