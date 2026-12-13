import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { UploadPanel } from './UploadPanel.tsx';

function jsonResponse(body: unknown, status: number, headers?: Record<string, string>): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: {
      'Content-Type': 'application/json',
      ...headers,
    },
  });
}

describe('UploadPanel', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('stages multiple files, lets user remove one, and submits multipart POST /v1/batches', async () => {
    const user = userEvent.setup();
    const onUploaded = vi.fn();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(
        {
          batchId: 'b_abc',
          status: 'busy',
          payloadCount: 1,
          totalBytes: 3,
          createdAt: '2026-12-12T18:00:00Z',
        },
        202,
      ),
    );

    render(<UploadPanel onUploaded={onUploaded} />);

    // Confirm removed phase-2 mockup elements are absent.
    expect(screen.queryByRole('button', { name: /\+ Sample A/i })).not.toBeInTheDocument();

    const fileInput = screen.getByLabelText(/Select binary payload files/i);
    const f1 = new File([new Uint8Array([1, 2])], 'first.bin', {
      type: 'application/octet-stream',
    });
    const f2 = new File([new Uint8Array([3, 4, 5])], 'second.bin', {
      type: 'application/octet-stream',
    });

    await user.upload(fileInput, [f1, f2]);
    expect(screen.getByText('first.bin')).toBeInTheDocument();
    expect(screen.getByText('second.bin')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Remove first.bin' }));
    expect(screen.queryByText('first.bin')).not.toBeInTheDocument();
    expect(screen.getByText('second.bin')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Run Extraction \(1 payload\)/i }));

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0] ?? [];
    expect(url).toBe('/v1/batches');
    expect(init?.method).toBe('POST');
    expect(init?.body).toBeInstanceOf(FormData);
    expect(onUploaded).toHaveBeenCalledWith(
      expect.objectContaining({ batchId: 'b_abc', payloadCount: 1 }),
    );
  });

  it('supports Raw Hex validation, staging into batch, and immediate Extract Now', async () => {
    const user = userEvent.setup();
    const onUploaded = vi.fn();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(
        {
          batchId: 'b_hex',
          status: 'busy',
          payloadCount: 1,
          totalBytes: 2,
          createdAt: '2026-12-12T18:00:00Z',
        },
        202,
      ),
    );

    render(<UploadPanel onUploaded={onUploaded} />);

    await user.click(screen.getByRole('tab', { name: 'Raw Hex' }));

    const hexBox = screen.getByLabelText(/Hex bytes/i);
    await user.type(hexBox, '7B 7');
    expect(screen.getByText(/Odd number of hex digits/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Stage into Batch' })).toBeDisabled();

    await user.type(hexBox, 'D');
    expect(screen.getByText(/2 B valid hex ready/i)).toBeInTheDocument();

    const nameBox = screen.getByLabelText(/Payload filename/i);
    await user.type(nameBox, 'sample.bin');
    await user.click(screen.getByRole('button', { name: 'Stage into Batch' }));

    // Files tab reflects newly staged file count.
    const filesTab = screen.getByRole('tab', { name: /Files \(1\)/i });
    await user.click(filesTab);
    expect(screen.getByText('sample.bin')).toBeInTheDocument();

    // Switch back to Raw Hex and test immediate Extract Now.
    await user.click(screen.getByRole('tab', { name: 'Raw Hex' }));
    await user.type(screen.getByLabelText(/Hex bytes/i), '7B 7D');
    await user.click(screen.getByRole('button', { name: 'Extract Now' }));

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(onUploaded).toHaveBeenCalledWith(expect.objectContaining({ batchId: 'b_hex' }));
  });

  it.each([
    {
      label: '413 payload_too_large',
      status: 413,
      body: { error: { code: 'payload_too_large', message: 'payload exceeds limit' } },
      headers: undefined,
      expectedText: 'payload exceeds limit',
    },
    {
      label: '429 rate_limited with Retry-After',
      status: 429,
      body: { error: { code: 'rate_limited', message: 'upload rate limit exceeded' } },
      headers: { 'Retry-After': '12' },
      expectedText: 'upload rate limit exceeded (retry after 12s)',
    },
    {
      label: '503 queue_full with Retry-After',
      status: 503,
      body: { error: { code: 'queue_full', message: 'extraction queue is at capacity' } },
      headers: { 'Retry-After': '2' },
      expectedText: 'extraction queue is at capacity (retry after 2s)',
    },
  ])('displays clear inline alert for $label', async ({ status, body, headers, expectedText }) => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse(body, status, headers));

    render(<UploadPanel onUploaded={vi.fn()} />);
    await user.click(screen.getByRole('tab', { name: 'Raw Hex' }));
    await user.type(screen.getByLabelText(/Hex bytes/i), '7B 7D');
    await user.click(screen.getByRole('button', { name: 'Extract Now' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(expectedText);
  });
});
