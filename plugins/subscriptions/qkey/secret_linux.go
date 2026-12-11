//go:build linux

// secret_linux.go reads QKey's device credential out of the desktop Secret
// Service (GNOME Keyring and every other implementation of the
// org.freedesktop.Secret API). QKey seals the credential as an item whose
// attributes are {"service": "top.evtoken.qkey", "id": <ident>} and whose
// label is "QKey device credential"; the reference carries that ident.
//
// The Secret Service is a D-Bus service, so this speaks D-Bus itself: no
// extra tool has to be installed for the credential to be readable, and the
// item is read exactly the way QKey wrote it. The wire format lives in
// dbus.go, which every operating system compiles; only the connection to the
// session bus is Linux's business.
package qkey

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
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

// relayPlatform is the platform the relay reads out of the header. Only a
// macOS client sends it.
func relayPlatform() string { return "" }

// relayUserAgent is the agent the relay admits.
func relayUserAgent() string { return "QKey/" + relayVersion().Version + " (Linux)" }

// qkeyDesktopEntryPaths are the places a Linux install of QKey registers
// itself: the XDG application directories, where the desktop entry names
// the program and, for an AppImage, carries its version.
func qkeyDesktopEntryPaths() []string {
	var dirs []string
	if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
		dirs = append(dirs, filepath.Join(dir, "applications"))
	} else if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "applications"))
	}
	dirs = append(dirs, "/usr/share/applications")
	names := []string{"qkey.desktop", "QKey.desktop", "top.evtoken.qkey.desktop"}
	var paths []string
	for _, dir := range dirs {
		for _, name := range names {
			paths = append(paths, filepath.Join(dir, name))
		}
	}
	return paths
}

// readInstalledVersion reads the version of the installed QKey from the
// desktop entry the install registered itself with.
func readInstalledVersion() (string, error) {
	var lastErr error
	for _, entry := range qkeyDesktopEntryPaths() {
		version, err := readDesktopEntryVersion(entry)
		if err == nil {
			return version, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("qkey: no QKey desktop entry was found")
	}
	return "", lastErr
}
