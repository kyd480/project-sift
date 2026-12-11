package ingest

import (
	"bytes"
	"errors"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"
)

func TestSpoolOctetStreamAndCleanup(t *testing.T) {
	ctx := t.Context()
	spoolDir := t.TempDir()

	spooled, err := SpoolBatch(ctx, spoolDir, "b_1", MediaTypeOctetStream, bytes.NewReader([]byte(`{"a":1}`)), DefaultLimits())
	if err != nil {
		t.Fatalf("SpoolBatch: %v", err)
	}
	if len(spooled) != 1 || spooled[0].SizeBytes != 7 {
		t.Fatalf("unexpected spooled: %+v", spooled)
	}
	got, err := os.ReadFile(spooled[0].SpoolPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != `{"a":1}` {
		t.Fatalf("spooled contents = %q", got)
	}

	// Oversize must fail with ErrPayloadTooLarge and delete the batch spool directory.
	_, err = SpoolBatch(ctx, spoolDir, "b_over", MediaTypeOctetStream, bytes.NewReader(bytes.Repeat([]byte{'x'}, 20)), Limits{MaxPayloadBytes: 10, MaxBatchPayloads: 5})
	if !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(spoolDir, "b_over")); !os.IsNotExist(statErr) {
		t.Fatalf("expected batch spool dir to be cleaned up, statErr=%v", statErr)
	}

	// Empty octet-stream must fail with ErrInvalidBatch.
	_, err = SpoolBatch(ctx, spoolDir, "b_empty", MediaTypeOctetStream, bytes.NewReader(nil), DefaultLimits())
	if !errors.Is(err, ErrInvalidBatch) {
		t.Fatalf("expected ErrInvalidBatch, got %v", err)
	}
}

func TestSpoolFramedStream(t *testing.T) {
	ctx := t.Context()
	spoolDir := t.TempDir()

	var buf bytes.Buffer
	if err := WriteFramedPayloads(&buf, []byte("first"), []byte("second-payload")); err != nil {
		t.Fatalf("WriteFramedPayloads: %v", err)
	}

	spooled, err := SpoolBatch(ctx, spoolDir, "b_framed", MediaTypeFramed, &buf, DefaultLimits())
	if err != nil {
		t.Fatalf("SpoolBatch framed: %v", err)
	}
	if len(spooled) != 2 || spooled[0].SizeBytes != 5 || spooled[1].SizeBytes != 14 {
		t.Fatalf("unexpected framed spooled: %+v", spooled)
	}

	// Truncated frame body must fail with ErrInvalidBatch and remove spool dir.
	bad := []byte{0x00, 0x00, 0x00, 0x10, 'a', 'b'}
	_, err = SpoolBatch(ctx, spoolDir, "b_badframe", MediaTypeFramed, bytes.NewReader(bad), DefaultLimits())
	if !errors.Is(err, ErrInvalidBatch) {
		t.Fatalf("expected ErrInvalidBatch on truncated frame, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(spoolDir, "b_badframe")); !os.IsNotExist(statErr) {
		t.Fatalf("expected badframe dir cleanup")
	}

	// Too many frames must fail with ErrTooManyPayloads.
	var many bytes.Buffer
	_ = WriteFramedPayloads(&many, []byte("1"), []byte("2"), []byte("3"))
	_, err = SpoolBatch(ctx, spoolDir, "b_many", MediaTypeFramed, &many, Limits{MaxPayloadBytes: 1024, MaxBatchPayloads: 2})
	if !errors.Is(err, ErrTooManyPayloads) {
		t.Fatalf("expected ErrTooManyPayloads, got %v", err)
	}
}

func TestSpoolMultipartAndUnsupportedMedia(t *testing.T) {
	ctx := t.Context()
	spoolDir := t.TempDir()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("note", "ignored-metadata")
	w1, _ := mw.CreateFormFile("files", "../../nested/sampleA.bin")
	_, _ = w1.Write([]byte("AAA"))
	w2, _ := mw.CreateFormFile("files", "empty.bin")
	_ = w2
	_ = mw.Close()

	spooled, err := SpoolBatch(ctx, spoolDir, "b_mp", mw.FormDataContentType(), &body, DefaultLimits())
	if err != nil {
		t.Fatalf("SpoolBatch multipart: %v", err)
	}
	if len(spooled) != 2 {
		t.Fatalf("expected 2 spooled parts, got %d", len(spooled))
	}
	if spooled[0].Filename != "sampleA.bin" || spooled[0].SizeBytes != 3 {
		t.Errorf("part 0 = %+v", spooled[0])
	}
	if spooled[1].Filename != "empty.bin" || spooled[1].SizeBytes != 0 {
		t.Errorf("part 1 = %+v", spooled[1])
	}

	_, err = SpoolBatch(ctx, spoolDir, "b_unsup", "application/json", bytes.NewReader([]byte(`{}`)), DefaultLimits())
	if !errors.Is(err, ErrUnsupportedMediaType) {
		t.Fatalf("expected ErrUnsupportedMediaType, got %v", err)
	}
}
