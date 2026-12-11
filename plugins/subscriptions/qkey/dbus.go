// dbus.go is the Secret Service's wire format: the marshalling of a method
// call, the parsing of a reply, and the alignment rules both obey.
//
// The code is portable on purpose. It is pure — bytes in, bytes out — so it
// can be checked by a test on any operating system, while only the
// connection to the bus is Linux's business (secret_linux.go).
package qkey

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

// The D-Bus message types this speaks.
const (
	dbusTypeMethodCall = 1
	dbusTypeError      = 3
)

// errTruncated answers a bus answer that ended early.
var errTruncated = errors.New("qkey: the secret service answer is truncated")

// dbusConn is one connection to the session bus.
type dbusConn struct {
	conn net.Conn
	rd   *bufio.Reader
	seq  uint32
}

// dbusReply is one parsed reply.
type dbusReply struct {
	typ         byte
	replySerial uint32
	signature   string
	errorName   string
	body        []byte
}

// readReply reads one whole message off the bus.
func (c *dbusConn) readReply() (dbusReply, error) {
	header := make([]byte, 16)
	if _, err := io.ReadFull(c.rd, header); err != nil {
		return dbusReply{}, err
	}
	if header[0] != 'l' {
		return dbusReply{}, errors.New("qkey: the bus answered in big endian")
	}
	reply := dbusReply{typ: header[1]}
	bodyLen := binary.LittleEndian.Uint32(header[4:8])
	fieldsLen := binary.LittleEndian.Uint32(header[12:16])
	fields := make([]byte, fieldsLen)
	if _, err := io.ReadFull(c.rd, fields); err != nil {
		return dbusReply{}, err
	}
	reader := &dbusReader{buf: fields}
	if err := reader.readHeaderFields(&reply); err != nil {
		return dbusReply{}, err
	}
	// The body starts at the next eight-byte boundary after the fields.
	if padding := (8 - int(fieldsLen)%8) % 8; padding > 0 {
		if _, err := io.ReadFull(c.rd, make([]byte, padding)); err != nil {
			return dbusReply{}, err
		}
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(c.rd, body); err != nil {
		return dbusReply{}, err
	}
	reply.body = body
	return reply, nil
}

// dbusReader reads marshalled values out of a buffer.
type dbusReader struct {
	buf []byte
	off int
}

// align moves the offset to the next multiple of n.
func (r *dbusReader) align(n int) {
	for r.off%n != 0 {
		r.off++
	}
}

// readUint32 reads a uint32.
func (r *dbusReader) readUint32() (uint32, error) {
	r.align(4)
	if r.off+4 > len(r.buf) {
		return 0, errTruncated
	}
	value := binary.LittleEndian.Uint32(r.buf[r.off:])
	r.off += 4
	return value, nil
}

// readString reads a string or an object path.
func (r *dbusReader) readString() (string, error) {
	r.align(4)
	if r.off+4 > len(r.buf) {
		return "", errTruncated
	}
	length := int(binary.LittleEndian.Uint32(r.buf[r.off:]))
	r.off += 4
	if r.off+length+1 > len(r.buf) {
		return "", errTruncated
	}
	value := string(r.buf[r.off : r.off+length])
	r.off += length + 1
	return value, nil
}

// readSignature reads a signature.
func (r *dbusReader) readSignature() (string, error) {
	if r.off >= len(r.buf) {
		return "", errTruncated
	}
	length := int(r.buf[r.off])
	r.off++
	if r.off+length+1 > len(r.buf) {
		return "", errTruncated
	}
	value := string(r.buf[r.off : r.off+length])
	r.off += length + 1
	return value, nil
}

// readByteArray reads a byte array.
func (r *dbusReader) readByteArray() ([]byte, error) {
	r.align(4)
	length, err := r.readUint32()
	if err != nil {
		return nil, err
	}
	if r.off+int(length) > len(r.buf) {
		return nil, errTruncated
	}
	value := r.buf[r.off : r.off+int(length)]
	r.off += int(length)
	return value, nil
}

// readHeaderFields reads the header fields a reply needs: the serial it
// answers, the error name and the body signature.
func (r *dbusReader) readHeaderFields(reply *dbusReply) error {
	for r.off < len(r.buf) {
		r.align(8)
		if r.off >= len(r.buf) {
			return nil
		}
		code := r.buf[r.off]
		r.off++
		signature, err := r.readSignature()
		if err != nil {
			return err
		}
		switch {
		case code == 5 && signature == "u":
			value, err := r.readUint32()
			if err != nil {
				return err
			}
			reply.replySerial = value
		case code == 4 && signature == "s":
			value, err := r.readString()
			if err != nil {
				return err
			}
			reply.errorName = value
		case code == 8 && signature == "g":
			value, err := r.readSignature()
			if err != nil {
				return err
			}
			reply.signature = value
		default:
			if err := r.skip(signature); err != nil {
				return err
			}
		}
	}
	return nil
}

// skip steps over one value of the given type.
func (r *dbusReader) skip(signature string) error {
	switch {
	case signature == "y" || signature == "b" || signature == "h":
		r.off++
	case signature == "n" || signature == "q":
		r.align(2)
		r.off += 2
	case signature == "i" || signature == "u":
		r.align(4)
		r.off += 4
	case signature == "x" || signature == "t" || signature == "d":
		r.align(8)
		r.off += 8
	case signature == "s" || signature == "o":
		_, err := r.readString()
		return err
	case signature == "g":
		_, err := r.readSignature()
		return err
	case strings.HasPrefix(signature, "a"):
		r.align(4)
		length, err := r.readUint32()
		if err != nil {
			return err
		}
		end := r.off + int(length)
		if end > len(r.buf) {
			return errTruncated
		}
		element := signature[1:]
		for r.off < end {
			r.align(dbusAlignment(element))
			if err := r.skip(element); err != nil {
				return err
			}
		}
		r.off = end
	case strings.HasPrefix(signature, "("):
		for _, part := range splitDbusTypes(signature[1 : len(signature)-1]) {
			if err := r.skip(part); err != nil {
				return err
			}
		}
	case signature == "v":
		inner, err := r.readSignature()
		if err != nil {
			return err
		}
		return r.skip(inner)
	default:
		return fmt.Errorf("qkey: the bus answer holds an unknown type %q", signature)
	}
	return nil
}

// dbusAlignment is the alignment a value of the given type starts on.
func dbusAlignment(signature string) int {
	switch {
	case signature == "n" || signature == "q":
		return 2
	case signature == "i" || signature == "u" || signature == "s" || signature == "o":
		return 4
	case signature == "x" || signature == "t" || signature == "d":
		return 8
	case strings.HasPrefix(signature, "(") || strings.HasPrefix(signature, "{"):
		return 8
	case strings.HasPrefix(signature, "a"):
		return 4
	}
	return 1
}

// parseOpenSession reads the session path out of an OpenSession reply: the
// unlock path, then the result variant that holds the session.
func parseOpenSession(body []byte) (string, error) {
	reader := &dbusReader{buf: body}
	if _, err := reader.readString(); err != nil {
		return "", err
	}
	signature, err := reader.readSignature()
	if err != nil {
		return "", err
	}
	if signature != "o" {
		return "", fmt.Errorf("qkey: the secret service answered %q instead of a session", signature)
	}
	return reader.readString()
}

// parseObjectPaths reads the item paths out of a SearchItems reply.
func parseObjectPaths(body []byte) ([]string, error) {
	reader := &dbusReader{buf: body}
	length, err := reader.readUint32()
	if err != nil {
		return nil, err
	}
	end := reader.off + int(length)
	if end > len(body) {
		return nil, errTruncated
	}
	var out []string
	for reader.off < end {
		value, err := reader.readString()
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

// parseGetSecret reads the credential out of a GetSecret reply: the struct
// (session, parameters, value, content type).
func parseGetSecret(body []byte) ([]byte, error) {
	reader := &dbusReader{buf: body}
	if _, err := reader.readString(); err != nil {
		return nil, err
	}
	// The parameters are an array this build does not read: the plain
	// algorithm leaves it empty, and an answer that fills it is refused
	// rather than guessed at.
	if err := reader.skipEmptyArray(); err != nil {
		return nil, err
	}
	return reader.readByteArray()
}

// skipEmptyArray steps over an array this build does not read, which the
// plain algorithm leaves empty.
func (r *dbusReader) skipEmptyArray() error {
	r.align(4)
	length, err := r.readUint32()
	if err != nil {
		return err
	}
	if length != 0 {
		return errors.New("qkey: the secret service answered parameters this build does not read")
	}
	return nil
}

// marshalMethodCall builds one D-Bus method call.
func marshalMethodCall(serial uint32, dest, path, iface, member, signature string, body []byte) []byte {
	type headerField struct {
		code  byte
		sig   string
		value string
	}
	fields := []headerField{
		{1, "o", path},
		{2, "s", iface},
		{3, "s", member},
		{6, "s", dest},
	}
	if signature != "" {
		fields = append(fields, headerField{8, "g", signature})
	}
	var encoded []byte
	for _, field := range fields {
		encoded = alignBytes(encoded, 8)
		encoded = append(encoded, field.code)
		encoded = append(encoded, marshalDbusSignature(nil, field.sig)...)
		// The value is marshalled in place: its alignment is the one it has
		// inside the message, not the one it would have in a buffer of its
		// own.
		if field.sig == "g" {
			encoded = marshalDbusSignature(encoded, field.value)
			continue
		}
		encoded = marshalDBusString(encoded, field.value)
	}
	message := []byte{'l', dbusTypeMethodCall, 0, 1}
	message = appendUint32(message, uint32(len(body)))
	message = appendUint32(message, serial)
	message = appendUint32(message, uint32(len(encoded)))
	message = alignBytes(message, 8)
	message = append(message, encoded...)
	message = alignBytes(message, 8)
	return append(message, body...)
}

// marshalDBusString appends a string or an object path.
func marshalDBusString(b []byte, value string) []byte {
	b = alignBytes(b, 4)
	b = appendUint32(b, uint32(len(value)))
	b = append(b, value...)
	return append(b, 0)
}

// marshalDbusSignature appends a signature.
func marshalDbusSignature(b []byte, value string) []byte {
	b = append(b, byte(len(value)))
	b = append(b, value...)
	return append(b, 0)
}

// marshalDBusStringArray appends an array of string pairs. The length covers
// the elements; the elements themselves start on their own alignment, which
// the padding after the length provides.
func marshalDBusStringArray(b []byte, entries [][2]string) []byte {
	var elements []byte
	for _, entry := range entries {
		elements = alignBytes(elements, 8)
		// Both strings are marshalled in place: the second one starts on the
		// alignment it has inside the entry, not on the one it would have in
		// a buffer of its own.
		elements = marshalDBusString(elements, entry[0])
		elements = marshalDBusString(elements, entry[1])
	}
	b = alignBytes(b, 4)
	b = appendUint32(b, uint32(len(elements)))
	b = alignBytes(b, 8)
	return append(b, elements...)
}

// alignBytes pads the buffer to the next multiple of n.
func alignBytes(b []byte, n int) []byte {
	for len(b)%n != 0 {
		b = append(b, 0)
	}
	return b
}

// appendUint32 appends a little endian uint32.
func appendUint32(b []byte, value uint32) []byte {
	return append(b, byte(value), byte(value>>8), byte(value>>16), byte(value>>24))
}

// splitDbusTypes splits a signature into its complete types: an array
// prefix belongs to the type that follows it, and a struct is one type.
func splitDbusTypes(signature string) []string {
	var out []string
	for i := 0; i < len(signature); {
		start := i
		for i < len(signature) && signature[i] == 'a' {
			i++
		}
		if i >= len(signature) {
			break
		}
		if signature[i] == '(' || signature[i] == '{' {
			i = endOfBracketed(signature, i)
		} else {
			i++
		}
		out = append(out, signature[start:i])
	}
	return out
}

// endOfBracketed returns the offset just past the bracket that starts at
// index.
func endOfBracketed(signature string, index int) int {
	depth := 0
	for i := index; i < len(signature); i++ {
		switch signature[i] {
		case '(', '{':
			depth++
		case ')', '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(signature)
}
