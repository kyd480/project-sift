import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { DiagnosticViewer, type ScopedDiagnostic } from './DiagnosticViewer.tsx';

describe('DiagnosticViewer', () => {
  it('displays plain-English diagnostic guidance, metadata chips, and highlights candidate start + focusOffset byte', () => {
    const diagnostics: ScopedDiagnostic[] = [
      {
        payloadIndex: 0,
        filename: 'broken.bin',
        diagnostic: {
          code: 'malformed_json',
          offset: 18,
          candidateStart: 16,
          message: 'unexpected trailing bytes after nested object',
          context: {
            startOffset: 16,
            focusOffset: 18,
            hex: '7B 22 61 22 3A 31 7D',
            ascii: '{"a":1}',
          },
        },
      },
    ];

    render(<DiagnosticViewer diagnostics={diagnostics} />);

    expect(screen.getByText('Malformed JSON Candidate')).toBeInTheDocument();
    expect(screen.getByText('malformed_json')).toBeInTheDocument();
    expect(screen.getByText(/18 \(0x00000012\)/i)).toBeInTheDocument();
    expect(screen.getByText(/\(\+2 B into candidate\)/i)).toBeInTheDocument();
    expect(screen.getByText(/'a' \(0x61\)/i)).toBeInTheDocument();

    // focusOffset 18 - startOffset 16 = index 2 -> byte "61"; candidateStart 16 -> byte "7B".
    const highlighted = screen.getByText('61');
    expect(highlighted).toHaveAttribute('data-focus', 'true');

    const candidateStartByte = screen.getByText('7B');
    expect(candidateStartByte).toHaveAttribute('data-candidate-start', 'true');
    expect(candidateStartByte).not.toHaveAttribute('data-focus');
  });

  it('renders an EOF highlight marker and non-printable byte badge cleanly', () => {
    const diagnostics: ScopedDiagnostic[] = [
      {
        payloadIndex: 0,
        diagnostic: {
          code: 'truncated_json',
          offset: 4,
          candidateStart: 0,
          message: 'unexpected EOF before closing brace',
          context: {
            startOffset: 0,
            focusOffset: 4,
            hex: '7B 22 6F 72',
            ascii: '{"or',
          },
        },
      },
    ];

    render(<DiagnosticViewer diagnostics={diagnostics} />);

    expect(screen.getByText('Truncated JSON at End of Stream')).toBeInTheDocument();
    expect(screen.getByText(/EOF \(end of stream\)/i)).toBeInTheDocument();
    const eofMarkers = screen.getAllByText('EOF');
    expect(eofMarkers.some((el) => el.getAttribute('data-focus') === 'true')).toBe(true);
  });
});
