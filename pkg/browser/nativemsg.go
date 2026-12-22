// Native messaging framing: the link Chrome and the host share, where every
// message is a 32-bit length in native byte order followed by that many bytes
// of UTF-8 JSON. Chrome caps host→browser messages at 1 MB and browser→host
// messages at 64 MiB.
package browser

import (
	"encoding/binary"
	"errors"
	"io"
)

// ReadNative reads one length-prefixed message from r. A declared length past
// MaxFrameBytes is refused before anything is allocated, so a bad header costs
// four bytes rather than 64 MiB.
func ReadNative(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, errors.New("browser: nil reader")
	}
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.NativeEndian.Uint32(header[:])
	if uint64(n) > uint64(MaxFrameBytes) {
		return nil, ErrTooLarge
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// WriteNative writes one length-prefixed message to w. A message larger than
// Chrome's 1 MB host→browser limit is refused rather than written: Chrome
// drops an oversized message and closes the port.
func WriteNative(w io.Writer, b []byte) error {
	if w == nil {
		return errors.New("browser: nil writer")
	}
	if len(b) > MaxChromeFrameBytes {
		return ErrTooLarge
	}
	var header [4]byte
	binary.NativeEndian.PutUint32(header[:], uint32(len(b)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err := w.Write(b)
	return err
}
