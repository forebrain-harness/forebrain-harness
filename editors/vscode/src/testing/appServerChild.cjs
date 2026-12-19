// A stand-in app-server child for AppServerLink's tests: the same stdio frame
// protocol, with two behaviours — `ok` stays up, `die` exits shortly after
// answering its first RPC. Run as `node appServerChild.js ok|die`.
// ok     — stays up, answers everything;
// flap   — answers its probe then dies, so the link restarts and gives up;
// hangup — answers the probe, then dies unanswered on the next call;
// env    — answers every http call with the FOREBRAIN_HOME it was started with,
//   so a test can see what the link handed its child;
// exit-on-frame — answers the probe, then exits the moment the next frame
//   starts arriving, so a write larger than the pipe buffer lands on a dying
//   child (the EPIPE case).
const mode = process.argv[2] || 'ok';

let buffer = Buffer.alloc(0);
let answered = false;

function frame(payload) {
  const body = JSON.stringify(payload);
  process.stdout.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
}

function respond(id, result) {
  frame({ jsonrpc: '2.0', id, result });
}

function notify(method, params) {
  frame({ jsonrpc: '2.0', method, params });
}

function handle(message) {
  if (message.method === '$/cancelRequest') {
    const id = Number(message.params?.id);
    process.stderr.write(`cancel-request:${id}\n`);
    frame({ jsonrpc: '2.0', id, error: { code: -32800, message: 'cancelled' } });
    return;
  }
  if (typeof message.id !== 'number') return;
  switch (message.method) {
    case 'http':
      if (mode === 'hangup' && answered) process.exit(4);
      if (mode === 'hang' && answered) return;
      respond(message.id, {
        status: 200,
        statusText: 'OK',
        headers: {},
        body: mode === 'env' ? JSON.stringify({ home: process.env.FOREBRAIN_HOME ?? '' }) : '{"ok":true}',
      });
      answered = true;
      if (mode === 'flap') setTimeout(() => process.exit(5), 50);
      return;
    case 'ws.open':
      notify('ws.state', { socket: 1, up: true });
      respond(message.id, { socket: 1 });
      return;
    case 'ws.pong':
      respond(message.id, null);
      return;
    default:
      respond(message.id, null);
  }
}

process.stdin.on('data', (chunk) => {
  if (mode === 'exit-on-frame' && answered) process.exit(4);
  buffer = Buffer.concat([buffer, chunk]);
  for (;;) {
    const headerEnd = buffer.indexOf('\r\n\r\n');
    if (headerEnd < 0) return;
    const match = /Content-Length:\s*(\d+)/i.exec(buffer.subarray(0, headerEnd).toString('utf8'));
    if (!match) {
      buffer = Buffer.alloc(0);
      return;
    }
    const length = Number.parseInt(match[1], 10);
    const start = headerEnd + 4;
    if (buffer.length < start + length) return;
    const raw = buffer.subarray(start, start + length).toString('utf8');
    buffer = buffer.subarray(start + length);
    try {
      handle(JSON.parse(raw));
    } catch {
      process.exit(1);
    }
  }
});
