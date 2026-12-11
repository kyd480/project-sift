// Package pipeline orchestrates async batch extraction, hex context capture,
// SSE progress streaming, and observability metrics.
package pipeline

import (
	"fmt"
	"io"
	"strings"

	"github.com/ripsim/project-sift/internal/store"
)

// CaptureHexContext reads up to 2*radius bytes centered around focusOffset from r
// and formats an uppercase hex and printable-ASCII preview for diagnostics.
func CaptureHexContext(r io.ReaderAt, fileSize, focusOffset int64, radius int) *store.HexContext {
	if r == nil || fileSize <= 0 || focusOffset < 0 {
		return nil
	}
	if radius <= 0 {
		radius = 32
	}

	clampedFocus := min(focusOffset, fileSize)
	start := max(0, clampedFocus-int64(radius))
	end := min(fileSize, clampedFocus+int64(radius))
	if end <= start {
		return nil
	}

	buf := make([]byte, end-start)
	n, err := r.ReadAt(buf, start)
	if n == 0 && err != nil {
		return nil
	}
	buf = buf[:n]

	var hexB, asciiB strings.Builder
	hexB.Grow(n * 3)
	asciiB.Grow(n)
	for i, b := range buf {
		if i > 0 {
			hexB.WriteByte(' ')
		}
		fmt.Fprintf(&hexB, "%02X", b)
		if b >= 0x20 && b <= 0x7E {
			asciiB.WriteByte(b)
		} else {
			asciiB.WriteByte('.')
		}
	}

	return &store.HexContext{
		StartOffset: start,
		FocusOffset: focusOffset,
		Hex:         hexB.String(),
		ASCII:       asciiB.String(),
	}
}
