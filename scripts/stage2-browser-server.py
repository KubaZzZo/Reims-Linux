"""Guest-local evidence receiver. Serve only loopback, bound request sizes/runtime."""
import argparse
import http.server
import json
import pathlib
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
            with args.output.open('x', encoding='utf-8') as stream:
                json.dump(result, stream, indent=2)
        except (OSError, ValueError) as error:
            self.send_error(400, str(error))
            return
        self.send_response(201)
        self.end_headers()
        self.wfile.write(b'saved')

class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True
    block_on_close = False

    def get_request(self):
        sock, address = super().get_request()
        sock.settimeout(max(.01, min(2, deadline-time.monotonic())))
        return sock, address

server = Server(('127.0.0.1', args.port), Handler)
server.timeout = 1
print(json.dumps({'port': server.server_port, 'bind': '127.0.0.1', 'lifetime_seconds': min(max(args.seconds, 1), 600)}), flush=True)
while time.monotonic() < deadline:
    server.timeout = min(1, max(.01, deadline-time.monotonic()))
    server.handle_request()
server.server_close()
