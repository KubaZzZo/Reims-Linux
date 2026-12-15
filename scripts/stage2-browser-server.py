"""Guest-local evidence receiver. Serve only loopback, bound request sizes/runtime."""
import argparse
import http.server
import json
import os
import pathlib
import socket
import threading
import tempfile
import time
from urllib.parse import urlsplit

parser = argparse.ArgumentParser()
parser.add_argument('--output', type=pathlib.Path, required=True)
parser.add_argument('--port', type=int, default=8765)
parser.add_argument('--seconds', type=int, default=180)
args = parser.parse_args()
if args.output.exists():
    parser.error('output must not already exist')
page = pathlib.Path(__file__).with_name('stage2-browser.html').read_bytes()
deadline = time.monotonic() + min(max(args.seconds, 1), 600)

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if urlsplit(self.path).path != '/':
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header('Content-Type', 'text/html; charset=utf-8')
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
                    json.dump(result, stream, indent=2)
                    stream.flush()
                    os.fsync(stream.fileno())
                os.link(temporary, args.output)
            finally:
                if temporary is not None:
                    temporary.unlink(missing_ok=True)
        except (OSError, ValueError):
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
print(json.dumps({'port': server.server_port, 'bind': '127.0.0.1', 'lifetime_seconds': min(max(args.seconds, 1), 600)}), flush=True)
try:
    while time.monotonic() < deadline:
        server.timeout = min(1, max(.01, deadline-time.monotonic()))
        server.handle_request()
finally:
    server.server_close()
