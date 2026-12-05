package sift

import "io"

const maxEmptyReads = 100

// byteWindow provides O(1)-memory buffered reading over an io.Reader with
// bounded, amortized O(n) rewind capability from an explicit mark.
type byteWindow struct {
	r            io.Reader
	buf          []byte
	pos          int
	baseOffset   int64
	totalRead    int64
	eof          bool
	readErr      error
	readBufSize  int
	maxRewind    int
	markActive   bool
	markOffset   int64
	rewindBudget int64
	maxBudget    int64
	rewinds      int64
}

func newByteWindow(r io.Reader, readBufSize, maxRewind int) *byteWindow {
	return &byteWindow{
		r:            r,
		buf:          make([]byte, 0, readBufSize+maxRewind),
		readBufSize:  readBufSize,
		maxRewind:    maxRewind,
		rewindBudget: int64(maxRewind),
		maxBudget:    int64(maxRewind) * 16,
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

// Mark sets a rewind anchor at the current offset.
func (w *byteWindow) Mark() {
	w.markActive = true
	w.markOffset = w.Offset()
}

// ClearMark releases the active rewind anchor.
func (w *byteWindow) ClearMark() {
	w.markActive = false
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

// RewindTo restores the stream position to targetOffset if it remains within
// the retained mark window and rewind budget.
func (w *byteWindow) RewindTo(targetOffset int64) bool {
	if !w.markActive || targetOffset < w.baseOffset || targetOffset > w.Offset() {
		return false
	}
	delta := w.Offset() - targetOffset
	if delta > w.rewindBudget {
		return false
	}
	w.pos = int(targetOffset - w.baseOffset)
	w.rewindBudget -= delta
	w.rewinds++
	return true
}

func (w *byteWindow) refill() {
	keepFrom := w.pos
	if w.markActive {
		markIdx := int(w.markOffset - w.baseOffset)
		if markIdx < 0 || w.pos-markIdx > w.maxRewind {
			w.markActive = false
			keepFrom = w.pos
		} else {
			keepFrom = markIdx
		}
	}

	if keepFrom > 0 {
		remaining := len(w.buf) - keepFrom
		copy(w.buf[:remaining], w.buf[keepFrom:])
		w.buf = w.buf[:remaining]
		w.baseOffset += int64(keepFrom)
		w.pos -= keepFrom
	}

	if cap(w.buf)-len(w.buf) < w.readBufSize {
		newCap := len(w.buf) + w.readBufSize
		if w.markActive && newCap < w.maxRewind+w.readBufSize {
			newCap = w.maxRewind + w.readBufSize
		}
		grown := make([]byte, len(w.buf), newCap)
		copy(grown, w.buf)
		w.buf = grown
	}

	for range maxEmptyReads {
		n, err := w.r.Read(w.buf[len(w.buf) : len(w.buf)+w.readBufSize])
		if n > 0 {
			w.buf = w.buf[:len(w.buf)+n]
			w.totalRead += int64(n)
			w.rewindBudget = min(w.maxBudget, w.rewindBudget+int64(n))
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
