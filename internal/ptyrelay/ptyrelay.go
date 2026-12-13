// Package ptyrelay runs a shell on a PTY made on the far side of a pipe, and talks to
// it over that pipe: the companion's root terminal. KernelSU's su gives a root shell
// the app's own PTY, whose tty ioctls SELinux refuses it (so no prompt, "not a tty").
// The helper (cmd/scr01pty) runs under su instead, opens its own PTY as root, and
// relays: frames in on stdin (data, or a new size), the terminal's bytes out on stdout.
package ptyrelay

import (
	"encoding/binary"
	"errors"
	"io"
)

// Frame types.
const (
	frameData   byte = 'd'
	frameResize byte = 'r'
)

// maxFrame bounds a frame's payload.
const maxFrame = 1 << 20

// Writer sends frames to the helper.
type Writer struct{ w io.Writer }

func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Data sends what the user typed.
func (w *Writer) Data(data []byte) error {
	for len(data) > 0 {
		chunk := data[:min(len(data), maxFrame)]
		if err := w.frame(frameData, chunk); err != nil {
			return err
		}
		data = data[len(chunk):]
	}
	return nil
}

// Resize sends the terminal's new size.
func (w *Writer) Resize(rows, columns uint16) error {
	var size [4]byte
	binary.BigEndian.PutUint16(size[0:2], rows)
	binary.BigEndian.PutUint16(size[2:4], columns)
	return w.frame(frameResize, size[:])
}

func (w *Writer) frame(kind byte, payload []byte) error {
	header := [5]byte{kind}
	binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
	if _, err := w.w.Write(append(header[:], payload...)); err != nil {
		return err
	}
	return nil
}

// Frame is one frame read by the helper.
type Frame struct {
	Data          []byte
	Rows, Columns uint16
	Resize        bool
}

// ReadFrame reads the next frame.
func ReadFrame(r io.Reader) (Frame, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length > maxFrame {
		return Frame{}, errors.New("ptyrelay: frame too large")
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, err
	}
	switch header[0] {
	case frameData:
		return Frame{Data: payload}, nil
	case frameResize:
		if len(payload) != 4 {
			return Frame{}, errors.New("ptyrelay: bad resize")
		}
		return Frame{Resize: true, Rows: binary.BigEndian.Uint16(payload[0:2]), Columns: binary.BigEndian.Uint16(payload[2:4])}, nil
	}
	return Frame{}, errors.New("ptyrelay: unknown frame")
}
