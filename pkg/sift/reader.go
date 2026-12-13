package sift

import "io"

const maxEmptyReads = 100

// byteWindow provides O(1)-memory single-pass buffered reading over an io.Reader
// with 1-byte lookahead (PeekByte) and exact 0-based stream offset tracking.
type byteWindow struct {
	r           io.Reader
	buf         []byte
	pos         int
	baseOffset  int64
	totalRead   int64
	eof         bool
	readErr     error
	readBufSize int
}

func newByteWindow(r io.Reader, readBufSize int) *byteWindow {
	return &byteWindow{
		r:           r,
		buf:         make([]byte, 0, readBufSize),
		readBufSize: readBufSize,
	}
}

// Offset returns the current absolute byte offset in the input stream.
func (w *byteWindow) Offset() int64 {
	return w.baseOffset + int64(w.pos)
}

// TotalRead returns the total number of bytes read from the underlying reader.
func (w *byteWindow) TotalRead() int64 {
	return w.totalRead
}

// PeekByte returns the byte at the current offset without advancing the stream.
func (w *byteWindow) PeekByte() (byte, error) {
	if w.pos < len(w.buf) {
		return w.buf[w.pos], nil
	}
	if w.readErr != nil {
		return 0, w.readErr
	}
	if w.eof {
		return 0, io.EOF
	}
	w.refill()
	if w.pos < len(w.buf) {
		return w.buf[w.pos], nil
	}
	if w.readErr != nil {
		return 0, w.readErr
	}
	return 0, io.EOF
}

// ReadByte returns the byte at the current offset and advances by one byte.
func (w *byteWindow) ReadByte() (byte, error) {
	b, err := w.PeekByte()
	if err != nil {
		return 0, err
	}
	w.pos++
	return b, nil
}

func (w *byteWindow) refill() {
	if w.pos > 0 {
		remaining := len(w.buf) - w.pos
		if remaining > 0 {
			copy(w.buf[:remaining], w.buf[w.pos:])
		}
		w.buf = w.buf[:remaining]
		w.baseOffset += int64(w.pos)
		w.pos = 0
	}

	if cap(w.buf)-len(w.buf) < w.readBufSize {
		grown := make([]byte, len(w.buf), len(w.buf)+w.readBufSize)
		copy(grown, w.buf)
		w.buf = grown
	}

	for range maxEmptyReads {
		n, err := w.r.Read(w.buf[len(w.buf) : len(w.buf)+w.readBufSize])
		if n > 0 {
			w.buf = w.buf[:len(w.buf)+n]
			w.totalRead += int64(n)
		}
		if err == io.EOF {
			w.eof = true
			return
		}
		if err != nil {
			w.readErr = err
			return
		}
		if n > 0 {
			return
		}
	}
	w.readErr = io.ErrNoProgress
}
