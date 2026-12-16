"""Guest-local evidence receiver. Serve only loopback, bound request sizes/runtime."""
import argparse
import http.server
import json
import os
import pathlib
import re
import socket
import threading
import tempfile
import time
from urllib.parse import parse_qs, urlsplit

parser = argparse.ArgumentParser()
parser.add_argument('--output', type=pathlib.Path, required=True)
parser.add_argument('--port', type=int, default=8765)
parser.add_argument('--seconds', type=int, default=180)
parser.add_argument('--anchors', action='store_true', help='enable bounded browser/guest monotonic clock exchanges')
args = parser.parse_args()
if os.path.lexists(args.output):
    parser.error('output must not already exist')
page = pathlib.Path(__file__).with_name('stage2-browser.html').read_bytes()
deadline = time.monotonic() + min(max(args.seconds, 1), 600)
stop_file = args.output.with_suffix('.stop')
anchor_log = None
anchor_lock = threading.Lock()
anchor_requests = 0
MAX_ANCHOR_REQUESTS = 64
guest_boot_id = None
if args.anchors:
    if args.output.name.lower() == 'browser-anchors.jsonl' or os.path.lexists(stop_file):
        parser.error('anchor log and stop file must be separate, unused paths')
    try:
        guest_boot_id = pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip() or None
    except OSError:
        pass  # Offline hosts cannot claim a guest boot epoch.


def reserve_anchor_request():
    global anchor_requests
    with anchor_lock:
        if anchor_requests >= MAX_ANCHOR_REQUESTS:
            return False
        anchor_requests += 1
        return True


def valid_anchor_request(query):
    if set(query) != {'pageId', 'phase', 'sequence'} or any(len(values) != 1 for values in query.values()):
        return None
    page_id, phase, sequence_text = query['pageId'][0], query['phase'][0], query['sequence'][0]
    if (not re.fullmatch(r'[A-Za-z0-9_.-]{1,100}', page_id) or
            phase not in ('before-warmup', 'measuring', 'after-measurement') or
            not re.fullmatch(r'[0-9]{1,2}', sequence_text)):
        return None
    return page_id, phase, int(sequence_text)


class Handler(http.server.BaseHTTPRequestHandler):
    def log_request(self, code='-', size='-'):
        # Keep query strings and page identities out of the HTTP access log.
        self.log_message('%s %s %s', self.command, self.path.partition('?')[0][:100], code)

    def do_GET(self):
        received = time.monotonic_ns()
        parts = urlsplit(self.path)
        if parts.path == '/anchor':
            if not args.anchors or anchor_log is None:
                self.send_error(404)
                return
            if not reserve_anchor_request():
                self.send_error(400, 'Anchor request limit exceeded')
                return
            try:
                if len(self.path) > 1024 or time.monotonic() >= deadline:
                    raise ValueError('invalid anchor request')
                query = parse_qs(parts.query, strict_parsing=True, keep_blank_values=True, max_num_fields=3)
                request = valid_anchor_request(query)
                if request is None:
                    raise ValueError('invalid anchor request')
                page_id, phase, sequence = request
                sent = time.monotonic_ns()
                row = dict(pageId=page_id, phase=phase, sequence=sequence, guestBootId=guest_boot_id,
                           guestReceiveMonotonicNs=str(received), guestSendMonotonicNs=str(sent))
                body = json.dumps(row, separators=(',', ':'))
                with anchor_lock:
                    anchor_log.write(body + '\n')
                    anchor_log.flush()
            except (OSError, ValueError):
                self.send_error(400, 'Invalid anchor')
                return
            self.send_response(200)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body.encode('ascii'))
            return
        if parts.path != '/':
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header('Content-Type', 'text/html; charset=utf-8')
        self.send_header('Cache-Control', 'no-store')
        self.send_header('Content-Length', str(len(page)))
        self.end_headers()
        self.wfile.write(page)

    def do_POST(self):
        if self.path != '/result':
            self.send_error(404)
            return
        try:
            length = int(self.headers.get('Content-Length', '0'))
            if not 0 < length <= 2_000_000:
                raise ValueError('invalid size')
            raw = self.rfile.read(length)
            if len(raw) != length or time.monotonic() >= deadline:
                raise ValueError('request incomplete or lifetime expired')
            result = json.loads(raw)
            if not isinstance(result, dict) or 'frameIntervals' not in result:
                raise ValueError('invalid result')
            # Publish a complete JSON document in one exclusive operation.
            # Collectors may read immediately when the destination appears.
            temporary = None
            try:
                with tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=args.output.parent,
                                                 prefix='.stage2-', suffix='.json', delete=False) as stream:
                    temporary = pathlib.Path(stream.name)
                    json.dump(result, stream, indent=2, allow_nan=False)
                    stream.flush()
                    os.fsync(stream.fileno())
                if time.monotonic() >= deadline:
                    raise ValueError('lifetime expired')
                os.link(temporary, args.output)
            finally:
                if temporary is not None:
                    temporary.unlink(missing_ok=True)
        except (OSError, ValueError, RecursionError):
            # HTTP reason phrases must be Latin-1. Windows filesystem errors
            # can be localized Unicode and may include private local paths.
            self.send_error(400, 'Invalid, expired or duplicate result')
            return
        self.send_response(201)
        self.end_headers()
        self.wfile.write(b'saved')

class Server(http.server.ThreadingHTTPServer):
    # Finish handlers before Python finalizes buffered stderr. Interrupt their
    # sockets at the deadline so incomplete requests cannot delay the join.
    daemon_threads = False
    block_on_close = True

    def __init__(self, *args, **kwargs):
        self.active_requests = set()
        self.active_lock = threading.Lock()
        super().__init__(*args, **kwargs)

    def process_request(self, request, client_address):
        with self.active_lock:
            self.active_requests.add(request)
        try:
            super().process_request(request, client_address)
        except Exception:
            with self.active_lock:
                self.active_requests.discard(request)
            raise

    def process_request_thread(self, request, client_address):
        try:
            super().process_request_thread(request, client_address)
        finally:
            with self.active_lock:
                self.active_requests.discard(request)

    def server_close(self):
        with self.active_lock:
            for request in self.active_requests:
                try:
                    request.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass  # The handler may already have closed its socket.
        super().server_close()

    def get_request(self):
        sock, address = super().get_request()
        sock.settimeout(max(.01, min(2, deadline-time.monotonic())))
        return sock, address

server = Server(('127.0.0.1', args.port), Handler)
server.timeout = 1
if args.anchors:
    anchor_path = args.output.with_name('browser-anchors.jsonl')
    try:
        anchor_log = anchor_path.open('x', encoding='utf-8')
    except OSError:
        server.server_close()
        parser.error('anchor log must be a new file in the output directory')
print(json.dumps({'port': server.server_port, 'bind': '127.0.0.1', 'lifetime_seconds': min(max(args.seconds, 1), 600)}), flush=True)
try:
    while time.monotonic() < deadline and not stop_file.exists():
        server.timeout = min(1, max(.01, deadline-time.monotonic()))
        server.handle_request()
finally:
    server.server_close()
    if anchor_log is not None:
        anchor_log.close()
