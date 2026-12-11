package pipeline

import (
	"bytes"
	"testing"
)

func TestCaptureHexContext(t *testing.T) {
	data := []byte("\xde\xad\xbe\xef{\"test\":1}\x00\xff")
	r := bytes.NewReader(data)

	ctx := CaptureHexContext(r, int64(len(data)), 4, 4)
	if ctx == nil {
		t.Fatalf("expected non-nil HexContext")
	}
	if ctx.StartOffset != 0 || ctx.FocusOffset != 4 {
		t.Errorf("offsets = (%d, %d), want (0, 4)", ctx.StartOffset, ctx.FocusOffset)
	}
	if ctx.Hex != "DE AD BE EF 7B 22 74 65" {
		t.Errorf("Hex = %q", ctx.Hex)
	}
	if ctx.ASCII != "....{\"te" {
		t.Errorf("ASCII = %q", ctx.ASCII)
	}

	// EOF focusOffset (e.g. truncated_json at EOF) still captures trailing context.
	eofCtx := CaptureHexContext(r, int64(len(data)), int64(len(data)), 4)
	if eofCtx == nil || eofCtx.ASCII != "1}.." {
		t.Errorf("eofCtx = %+v", eofCtx)
	}

	// Empty file returns nil.
	if got := CaptureHexContext(bytes.NewReader(nil), 0, 0, 32); got != nil {
		t.Errorf("expected nil for empty file, got %+v", got)
	}
}
