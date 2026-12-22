// Package browser is the local half of Forebrain Harness's browser bridge
// (plans 547 and 550): the protocol the Chrome extension and a harness process
// speak, the two framings it travels over, the per-process registration record
// and endpoint, the native-messaging host relay Chrome starts, and the
// installer that writes the manifests and the host link.
//
// # Topology
//
//	harness process (TUI / gateway / app-server, started by pkg/process)
//	  └─ Service: listens on <$FOREBRAIN_HOME>/run/browser/<pid>.sock (0600, peer uid checked;
//	     Windows: a loopback TCP port plus a random token in the record), writes
//	     the registration record <same dir>/<pid>.json
//	  └─ pkg/run tools browser / browser_act / browser_evaluate → Service.Call
//	Chrome (every profile with the extension installed)
//	  └─ extension service worker: chrome.runtime.connectNative("com.forebrain_harness.browser")
//	       └─ Chrome starts <home>/browser-extension/bin/forebrain-browser-host (a link to the
//	          forebrain binary; argv[0]'s base name selects host mode) — a pure relay: it
//	          scans the record directory every 2s, connects to every live harness, routes a
//	          request back to the harness that sent it, broadcasts hello to every harness, and
//	          writes protocol frames to stdout and nothing else
//
// # Protocol v1
//
// NDJSON over the local socket; native-messaging length-prefixed frames between
// the host and Chrome; the same JSON on both sides.
//
//	host       host→harness, sent as soon as the connection is made:
//	           {"type":"host","protocol":1,"host":"forebrain-browser-host","version":"…","pid":N}
//	hello      extension→host→every harness:
//	           {"type":"hello","protocol":1,"extension":{"version":"…","chrome":"…","profile":"…","id":"…"}}
//	hello_ack  harness→host→extension (only the first per extension hello is forwarded):
//	           {"type":"hello_ack","protocol":1,"harness":{"version":"…","pid":N,"cwd":"…","surface":"…"}}
//	request    harness→host→extension:
//	           {"type":"request","id":"…","session":"…","sessionTitle":"…","tool":"…","args":{…},"timeoutMs":15000,"profile":"…"}
//	response   extension→host→harness:
//	           {"type":"response","id":"…","ok":true,"result":{…}} or
//	           {"type":"response","id":"…","ok":false,"error":{"code":"…","message":"…","hint":"…"}}
//	ping/pong  harness↔host, one every 30s, keep-alive only
//	bye        host→harness when Chrome closes the host's stdin; the Service closes
//	           that connection and fails its pending calls with NOT_CONNECTED. Never
//	           sent to Chrome.
//
// The envelope (session, sessionTitle, timeoutMs) and args are separate: the
// extension reads the first three from req.* and never from args, and args keys
// are camelCase throughout.
//
// # Files
//
// protocol.go (the messages, the error codes and the NDJSON framing),
// nativemsg.go (the 4-byte length-prefixed native-messaging framing),
// record.go (the <pid>.json registration record and reading a directory of
// them), sys_darwin.go, sys_linux.go, sys_windows.go and sys_other.go
// (per-platform process start times), endpoint.go, endpoint_unix.go and
// endpoint_windows.go (the harness listener), service.go (the per-process
// service), host.go (the native-messaging host relay), and install.go (the
// browser table, the native-messaging manifests, the host link, the home
// marker and the extension ID).
//
// The package is Layer 1 and self-contained: it imports no other pkg/...
// package. pkg/process starts the Service and pkg/run calls it.
package browser
