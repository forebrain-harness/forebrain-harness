//go:build linux

// secret_linux.go reads QKey's device credential out of the desktop Secret
// Service (GNOME Keyring and every other implementation of the
// org.freedesktop.Secret API). QKey seals the credential as an item whose
// attributes are {"service": "top.evtoken.qkey", "id": <ident>} and whose
// label is "QKey device credential"; the reference carries that ident.
//
// The Secret Service is a D-Bus service, so this speaks D-Bus itself: no
// extra tool has to be installed for the credential to be readable, and the
// item is read exactly the way QKey wrote it.
package qkey

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// The Secret Service's names.
const (
	secretServiceName      = "org.freedesktop.secrets"
	secretServicePath      = "/org/freedesktop/secrets"
	secretServiceInterface = "org.freedesktop.Secret.Service"
	secretItemInterface    = "org.freedesktop.Secret.Item"
	// secretLabel is the label QKey gives the item it seals.
	secretLabel = "QKey device credential"
	// secretServiceAttribute is the attribute every QKey item carries.
	secretServiceAttribute = "top.evtoken.qkey"
)

// The D-Bus message types this speaks.
const (
	dbusTypeMethodCall = 1
	dbusTypeError      = 3
)

// errTruncated answers a bus answer that ended early.
var errTruncated = errors.New("qkey: the secret service answer is truncated")

// platformSecret reads one credential out of the desktop Secret Service.
func platformSecret(ctx context.Context, ref sealedRef) (string, error) {
	if ref.store != storeSecretService {
		return "", fmt.Errorf("%w: this reference names a store Linux does not have", ErrCredentialUnreadable)
	}
	ident := strings.TrimSpace(ref.payload)
	if ident == "" {
		return "", fmt.Errorf("%w: the secret service reference names no item", ErrCredentialUnreadable)
	}
	secret, err := readSecretService(ctx, ident)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrCredentialUnreadable, err)
	}
	return secret, nil
}

// readSecretService opens a session on the secret service, finds the item
// QKey sealed and reads the credential it holds.
func readSecretService(ctx context.Context, ident string) (string, error) {
	bus, err := dialSessionBus(ctx)
	if err != nil {
		return "", err
	}
	defer bus.close()
	session, err := bus.openSession(ctx)
	if err != nil {
		return "", err
	}
	items, err := bus.searchItems(ctx, ident)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", fmt.Errorf("the secret service holds no item with that id")
	}
	return bus.getSecret(ctx, items[0], session)
}

// dbusConn is one connection to the session bus.
type dbusConn struct {
	conn net.Conn
	rd   *bufio.Reader
	seq  uint32
}

// close hangs up.
func (c *dbusConn) close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

// dialSessionBus connects to the session bus, trying every address it
// offers.
func dialSessionBus(ctx context.Context) (*dbusConn, error) {
	addresses := strings.Split(os.Getenv("DBUS_SESSION_BUS_ADDRESS"), ";")
	var lastErr error
	for _, address := range addresses {
		if strings.TrimSpace(address) == "" {
			continue
		}
		bus, err := dialBusAddress(ctx, address)
		if err != nil {
			lastErr = err
			continue
		}
		return bus, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no session bus address is set")
	}
	return nil, fmt.Errorf("the secret service is unreachable: %w", lastErr)
}

// dialBusAddress connects to one unix bus address.
func dialBusAddress(ctx context.Context, address string) (*dbusConn, error) {
	address = strings.TrimSpace(address)
	if !strings.HasPrefix(address, "unix:") {
		return nil, fmt.Errorf("%q is not a unix bus address", address)
	}
	var path string
	for _, field := range strings.Split(strings.TrimPrefix(address, "unix:"), ",") {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch key {
		case "path":
			path = value
		case "abstract":
			// An abstract socket is addressed with a leading "@".
			path = "@" + value
		}
	}
	if path == "" {
		return nil, fmt.Errorf("%q names no socket", address)
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	bus := &dbusConn{conn: conn, rd: bufio.NewReader(conn)}
	if err := bus.authenticate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return bus, nil
}

// authenticate performs the SASL handshake the bus asks for before any
// message.
func (c *dbusConn) authenticate() error {
	if _, err := c.conn.Write([]byte{0}); err != nil {
		return err
	}
	uid := strconv.Itoa(os.Getuid())
	if _, err := fmt.Fprintf(c.conn, "AUTH EXTERNAL %s\r\n", hex.EncodeToString([]byte(uid))); err != nil {
		return err
	}
	line, err := c.rd.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.TrimRight(line, "\r\n"), "OK") {
		// A bus that refuses EXTERNAL still speaks ANONYMOUS.
		if _, err := fmt.Fprint(c.conn, "AUTH ANONYMOUS 6c6962646275732d707974686f6e\r\n"); err != nil {
			return err
		}
		line, err = c.rd.ReadString('\n')
		if err != nil {
			return err
		}
		if !strings.HasPrefix(strings.TrimRight(line, "\r\n"), "OK") {
			return errors.New("the bus refused the handshake")
		}
	}
	if _, err := fmt.Fprint(c.conn, "BEGIN\r\n"); err != nil {
		return err
	}
	return nil
}

// call performs one method call and answers the reply's body.
func (c *dbusConn) call(ctx context.Context, dest, path, iface, member, signature string, body []byte) ([]byte, error) {
	c.seq++
	serial := c.seq
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(deadline)
		defer func() { _ = c.conn.SetDeadline(time.Time{}) }()
	}
	if _, err := c.conn.Write(marshalMethodCall(serial, dest, path, iface, member, signature, body)); err != nil {
		return nil, err
	}
	for {
		reply, err := c.readReply()
		if err != nil {
			return nil, err
		}
		if reply.replySerial != serial {
			// Another call's answer, or a signal: keep reading.
			continue
		}
		if reply.typ == dbusTypeError {
			if reply.errorName == "" {
				reply.errorName = "unknown error"
			}
			return nil, errors.New(reply.errorName)
		}
		return reply.body, nil
	}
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

// openSession opens a plain session with the secret service.
func (c *dbusConn) openSession(ctx context.Context) (string, error) {
	body, err := c.call(ctx, secretServiceName, secretServicePath, secretServiceInterface,
		"OpenSession", "s", marshalDBusString(nil, "plain"))
	if err != nil {
		return "", err
	}
	return parseOpenSession(body)
}

// searchItems finds the items whose attributes match.
func (c *dbusConn) searchItems(ctx context.Context, ident string) ([]string, error) {
	attributes := [][2]string{{"id", ident}}
	body, err := c.call(ctx, secretServiceName, secretServicePath, secretServiceInterface,
		"SearchItems", "a{ss}", marshalDBusStringArray(nil, attributes))
	if err != nil {
		return nil, err
	}
	return parseObjectPaths(body)
}

// getSecret reads the credential one item holds.
func (c *dbusConn) getSecret(ctx context.Context, item, session string) (string, error) {
	body, err := c.call(ctx, secretServiceName, item, secretItemInterface,
		"GetSecret", "o", marshalDBusString(nil, session))
	if err != nil {
		return "", err
	}
	value, err := parseGetSecret(body)
	if err != nil {
		return "", err
	}
	return string(value), nil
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
	if err := reader.skip("a(yv)"); err != nil {
		return nil, err
	}
	return reader.readByteArray()
}

// marshalMethodCall builds one D-Bus method call.
func marshalMethodCall(serial uint32, dest, path, iface, member, signature string, body []byte) []byte {
	type headerField struct {
		code  byte
		sig   string
		value []byte
	}
	fields := []headerField{
		{1, "o", marshalDBusString(nil, path)},
		{2, "s", marshalDBusString(nil, iface)},
		{3, "s", marshalDBusString(nil, member)},
		{6, "s", marshalDBusString(nil, dest)},
	}
	if signature != "" {
		fields = append(fields, headerField{8, "g", marshalDbusSignature(nil, signature)})
	}
	var encoded []byte
	for _, field := range fields {
		encoded = alignBytes(encoded, 8)
		encoded = append(encoded, field.code)
		encoded = append(encoded, marshalDbusSignature(nil, field.sig)...)
		encoded = append(encoded, field.value...)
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
		elements = append(elements, marshalDBusString(nil, entry[0])...)
		elements = append(elements, marshalDBusString(nil, entry[1])...)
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

// relayPlatform is the platform the relay reads out of the header. Only a
// macOS client sends it.
func relayPlatform() string { return "" }

// relayUserAgent is the agent the relay admits.
func relayUserAgent() string { return "QKey/" + relayVersion + " (Linux)" }
