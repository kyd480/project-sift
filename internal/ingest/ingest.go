// Package ingest streams incoming HTTP batch payloads onto bounded disk spool files.
package ingest

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
)

const (
	MediaTypeOctetStream = "application/octet-stream"
	MediaTypeFramed      = "application/vnd.ripsim.framed"
	MediaTypeMultipart   = "multipart/form-data"
)

var (
	ErrUnsupportedMediaType = errors.New("ingest: unsupported media type")
	ErrPayloadTooLarge      = errors.New("ingest: payload exceeds maximum size")
	ErrTooManyPayloads      = errors.New("ingest: batch exceeds maximum payload count")
	ErrInvalidBatch         = errors.New("ingest: invalid batch payload")
)

// Limits bounds the size of individual payloads and the number of payloads per batch.
type Limits struct {
	MaxPayloadBytes  int64
	MaxBatchPayloads int
}

// DefaultLimits returns production defaults (256 MiB per payload, 500 payloads per batch).
func DefaultLimits() Limits {
	return Limits{
		MaxPayloadBytes:  256 << 20,
		MaxBatchPayloads: 500,
	}
}

func normalizeLimits(l Limits) Limits {
	def := DefaultLimits()
	if l.MaxPayloadBytes <= 0 {
		l.MaxPayloadBytes = def.MaxPayloadBytes
	}
	if l.MaxBatchPayloads <= 0 {
		l.MaxBatchPayloads = def.MaxBatchPayloads
	}
	return l
}

// SpooledPayload describes a single payload streamed to disk for asynchronous processing.
type SpooledPayload struct {
	PayloadIndex int
	Filename     string
	SizeBytes    int64
	SpoolPath    string
}

// SpoolBatch streams payloads from body directly into spoolDir/batchID without buffering
// whole payloads in memory. On any error, the batch spool directory is removed.
func SpoolBatch(ctx context.Context, spoolDir, batchID, contentType string, body io.Reader, limits Limits) ([]SpooledPayload, error) {
	if spoolDir == "" || batchID == "" {
		return nil, fmt.Errorf("%w: spoolDir and batchID are required", ErrInvalidBatch)
	}
	if body == nil {
		return nil, fmt.Errorf("%w: request body must not be nil", ErrInvalidBatch)
	}
	limits = normalizeLimits(limits)

	mediaType := MediaTypeOctetStream
	var params map[string]string
	if strings.TrimSpace(contentType) != "" {
		mt, p, err := mime.ParseMediaType(contentType)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid Content-Type %q: %v", ErrInvalidBatch, contentType, err)
		}
		mediaType = mt
		params = p
	}

	batchDir := filepath.Join(spoolDir, batchID)
	if err := os.MkdirAll(batchDir, 0o750); err != nil {
		return nil, fmt.Errorf("ingest: create spool dir: %w", err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(batchDir)
		}
	}()

	var spooled []SpooledPayload
	var err error

	switch mediaType {
	case MediaTypeOctetStream:
		spooled, err = spoolOctetStream(ctx, batchDir, body, limits)
	case MediaTypeFramed:
		spooled, err = spoolFramedStream(ctx, batchDir, body, limits)
	case MediaTypeMultipart:
		boundary := params["boundary"]
		if boundary == "" {
			return nil, fmt.Errorf("%w: missing multipart boundary", ErrInvalidBatch)
		}
		spooled, err = spoolMultipart(ctx, batchDir, boundary, body, limits)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedMediaType, mediaType)
	}

	if err != nil {
		return nil, err
	}
	cleanup = false
	return spooled, nil
}

func spoolOctetStream(ctx context.Context, batchDir string, body io.Reader, limits Limits) ([]SpooledPayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dstPath := filepath.Join(batchDir, "0.bin")
	n, err := copyBoundedFile(dstPath, body, limits.MaxPayloadBytes)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("%w: empty octet-stream body", ErrInvalidBatch)
	}
	return []SpooledPayload{
		{
			PayloadIndex: 0,
			Filename:     "payload-0.bin",
			SizeBytes:    n,
			SpoolPath:    dstPath,
		},
	}, nil
}

func spoolFramedStream(ctx context.Context, batchDir string, body io.Reader, limits Limits) ([]SpooledPayload, error) {
	var hdr [4]byte
	spooled := make([]SpooledPayload, 0, 4)

	for idx := 0; ; idx++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, err := io.ReadFull(body, hdr[:])
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: truncated length prefix at payload %d: %v", ErrInvalidBatch, idx, err)
		}
		if idx >= limits.MaxBatchPayloads {
			return nil, fmt.Errorf("%w: limit is %d", ErrTooManyPayloads, limits.MaxBatchPayloads)
		}

		frameLen := int64(binary.BigEndian.Uint32(hdr[:]))
		if frameLen > limits.MaxPayloadBytes {
			return nil, fmt.Errorf("%w: frame %d is %d bytes (limit %d)", ErrPayloadTooLarge, idx, frameLen, limits.MaxPayloadBytes)
		}

		dstPath := filepath.Join(batchDir, fmt.Sprintf("%d.bin", idx))
		if err := copyExactFile(dstPath, body, frameLen); err != nil {
			return nil, fmt.Errorf("%w: truncated frame body at payload %d: %v", ErrInvalidBatch, idx, err)
		}

		spooled = append(spooled, SpooledPayload{
			PayloadIndex: idx,
			Filename:     fmt.Sprintf("payload-%d.bin", idx),
			SizeBytes:    frameLen,
			SpoolPath:    dstPath,
		})
	}

	if len(spooled) == 0 {
		return nil, fmt.Errorf("%w: framed stream contained no payloads", ErrInvalidBatch)
	}
	return spooled, nil
}

func spoolMultipart(ctx context.Context, batchDir, boundary string, body io.Reader, limits Limits) ([]SpooledPayload, error) {
	mr := multipart.NewReader(body, boundary)
	spooled := make([]SpooledPayload, 0, 4)

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: read multipart part: %v", ErrInvalidBatch, err)
		}

		rawName := part.FileName()
		formField := strings.ToLower(part.FormName())
		isPayloadPart := rawName != "" || formField == "file" || formField == "files" || formField == "payload" || formField == "payloads"
		if !isPayloadPart {
			_ = part.Close()
			continue
		}

		idx := len(spooled)
		if idx >= limits.MaxBatchPayloads {
			_ = part.Close()
			return nil, fmt.Errorf("%w: limit is %d", ErrTooManyPayloads, limits.MaxBatchPayloads)
		}

		dstPath := filepath.Join(batchDir, fmt.Sprintf("%d.bin", idx))
		n, copyErr := copyBoundedFile(dstPath, part, limits.MaxPayloadBytes)
		_ = part.Close()
		if copyErr != nil {
			return nil, copyErr
		}

		spooled = append(spooled, SpooledPayload{
			PayloadIndex: idx,
			Filename:     sanitizeFilename(rawName, idx),
			SizeBytes:    n,
			SpoolPath:    dstPath,
		})
	}

	if len(spooled) == 0 {
		return nil, fmt.Errorf("%w: multipart upload contained no payload files", ErrInvalidBatch)
	}
	return spooled, nil
}

func copyBoundedFile(dstPath string, r io.Reader, maxBytes int64) (int64, error) {
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("ingest: create spool file: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	n, err := io.Copy(f, io.LimitReader(r, maxBytes+1))
	if err != nil {
		return 0, fmt.Errorf("ingest: write spool file: %w", err)
	}
	if n > maxBytes {
		return 0, fmt.Errorf("%w: limit is %d bytes", ErrPayloadTooLarge, maxBytes)
	}
	if err := f.Close(); err != nil {
		return 0, fmt.Errorf("ingest: close spool file: %w", err)
	}
	return n, nil
}

func copyExactFile(dstPath string, r io.Reader, exactBytes int64) error {
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("ingest: create spool file: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	if exactBytes > 0 {
		if _, err := io.CopyN(f, r, exactBytes); err != nil {
			return err
		}
	}
	return f.Close()
}

func sanitizeFilename(raw string, idx int) string {
	clean := filepath.Base(strings.TrimSpace(raw))
	if clean == "" || clean == "." || clean == "/" || clean == `\` {
		return fmt.Sprintf("payload-%d.bin", idx)
	}
	return clean
}

// WriteFramedPayloads encodes payloads into the 4-byte big-endian length-prefixed
// application/vnd.ripsim.framed wire format.
func WriteFramedPayloads(w io.Writer, payloads ...[]byte) error {
	var hdr [4]byte
	for _, p := range payloads {
		binary.BigEndian.PutUint32(hdr[:], uint32(len(p)))
		if _, err := w.Write(hdr[:]); err != nil {
			return fmt.Errorf("ingest: write frame header: %w", err)
		}
		if len(p) > 0 {
			if _, err := w.Write(p); err != nil {
				return fmt.Errorf("ingest: write frame body: %w", err)
			}
		}
	}
	return nil
}
