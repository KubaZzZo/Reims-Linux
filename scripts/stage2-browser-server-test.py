"""Regression checks for bounded loopback evidence collection; no guest required."""
import http.client
import json
import os
import pathlib
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
TMP = ROOT / '.debug/tmp/stage2-server-tests'
TMP.mkdir(parents=True, exist_ok=True)
SERVER = ROOT / 'scripts/stage2-browser-server.py'

class ServerTests(unittest.TestCase):
    def test_result_is_complete_as_soon_as_visible(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'result.json'
            process, port = self.start(output, seconds=4)
            payload = {'frameIntervals': {'samples': [16.666] * 100000}}
            errors = []
            finished = threading.Event()
            def post():
                try:
                    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=3)
                    conn.request('POST', '/result', json.dumps(payload))
                    response = conn.getresponse()
                    if response.status != 201:
                        errors.append(response.status)
                    response.read(); conn.close()
                except Exception as error:
                    errors.append(str(error))
                finally:
                    finished.set()
            sender = threading.Thread(target=post)
            sender.start()
            while not finished.wait(.001):
                if output.exists():
                    try:
                        self.assertEqual(json.loads(output.read_text()), payload)
                    except (ValueError, AssertionError) as error:
                        errors.append(str(error))
                        break
            sender.join(timeout=4)
            self.assertFalse(sender.is_alive())
            self.assertEqual(errors, [])
            self.assertEqual(json.loads(output.read_text()), payload)
            self.assertEqual(list(pathlib.Path(directory).glob('.stage2-*')), [])

    def start(self, output, seconds=2, anchors=False):
        argv = [sys.executable, str(SERVER), '--port', '0', '--seconds', str(seconds), '--output', str(output)]
        if anchors:
            argv.append('--anchors')
        # A burst can fill a Windows pipe before communicate() drains it.
        self.server_errors = self.enterContext(tempfile.TemporaryFile(dir=TMP, mode='w+', errors='replace'))
        process = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=self.server_errors, text=True)
        self.addCleanup(self.cleanup_process, process)
        first = process.stdout.readline()
        if not first:
            self.server_errors.seek(0)
            self.fail('missing ready line: ' + self.server_errors.read())
        return process, json.loads(first)['port']

    @staticmethod
    def cleanup_process(process):
        if process.poll() is None:
            process.terminate()
        process.communicate(timeout=5)

    def assert_clean_exit(self, process, timeout):
        process.wait(timeout=timeout)
        stdout, _ = process.communicate(timeout=5)
        self.server_errors.seek(0)
        stderr = self.server_errors.read()
        self.assertEqual(process.returncode, 0, stdout + stderr)
        self.assertNotIn('_enter_buffered_busy', stderr)

    def test_normal_and_existing_file_protection(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'result.json'
            process, port = self.start(output)
            conn = http.client.HTTPConnection('127.0.0.1', port, timeout=2)
            conn.request('GET', '/')
            response = conn.getresponse()
            self.assertEqual(response.status, 200)
            self.assertIn(b'Stage 2 browser graphics probe', response.read())
            body = json.dumps({'frameIntervals': {'count': 10}})
            conn.request('POST', '/result', body, {'Content-Type': 'application/json'})
            response = conn.getresponse()
            self.assertEqual(response.status, 201)
            response.read()
            original = output.read_bytes()
            conn.request('POST', '/result', body)
            response = conn.getresponse()
            self.assertEqual(response.status, 400)
            response.read()
            conn.close()
            self.assertEqual(original, output.read_bytes())
            self.assert_clean_exit(process, timeout=4)
            rejected = subprocess.run([sys.executable, str(SERVER), '--output', str(output)], capture_output=True, timeout=3)
            self.assertNotEqual(rejected.returncode, 0)
            self.assertEqual(original, output.read_bytes())

    def get_anchor(self, port, query, expected=200):
        conn = http.client.HTTPConnection('127.0.0.1', port, timeout=2)
        try:
            conn.request('GET', '/anchor?' + query)
            response = conn.getresponse()
            self.assertEqual(response.status, expected)
            body = response.read()
            if expected == 200:
                self.assertEqual(response.getheader('Cache-Control'), 'no-store')
                return json.loads(body)
        finally:
            conn.close()

    def test_anchor_opt_in_and_exclusive_log(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'browser.json'
            log = output.with_name('browser-anchors.jsonl')
            process, port = self.start(output)
            self.get_anchor(port, 'pageId=one&phase=measuring&sequence=3', 404)
            self.assertFalse(log.exists())
            self.cleanup_process(process)
            log.write_bytes(b'sentinel')
            for target in (output, log):
                rejected = subprocess.run([sys.executable, str(SERVER), '--port', '0', '--anchors',
                                           '--output', str(target)], capture_output=True, timeout=3)
                self.assertNotEqual(rejected.returncode, 0)
                self.assertEqual(log.read_bytes(), b'sentinel')
            self.assertFalse(output.exists())

    def test_anchor_validation_budget_and_stop(self):
        directory = self.enterContext(tempfile.TemporaryDirectory(dir=TMP))
        output = pathlib.Path(directory) / 'browser.json'
        log = output.with_name('browser-anchors.jsonl')
        process, port = self.start(output, seconds=15, anchors=True)
        with self.subTest(port=port):
            query = 'pageId=page-1&phase=measuring&sequence=3'
            invalid = [query + '&sequence=4', query + '&extra=1', query[:-1] + '-1',
                       query[:-1] + '100', query.replace('measuring', 'wrong'),
                       query.replace('page-1', '%20'), query.replace('page-1', 'a' * 1024)]
            for value in invalid:
                self.get_anchor(port, value, 400)
            self.assertEqual(log.read_bytes(), b'')
            rows = []
            for index in range(64 - len(invalid)):
                phase = 'before-warmup' if index < 3 else 'measuring' if index < 54 else 'after-measurement'
                row = self.get_anchor(port, f'pageId=page-1&phase={phase}&sequence={index}')
                self.assertEqual((row['pageId'], row['phase'], row['sequence']), ('page-1', phase, index))
                self.assertLessEqual(int(row['guestReceiveMonotonicNs']), int(row['guestSendMonotonicNs']))
                self.assertIn('guestBootId', row)
                rows.append(row)
            self.get_anchor(port, query, 400)
            self.assertEqual([json.loads(line) for line in log.read_bytes().splitlines()], rows)
            output.with_suffix('.stop').touch(exist_ok=False)
            self.assert_clean_exit(process, timeout=3)
            self.assertFalse(output.exists())

    def test_stalled_body_cannot_outlive_server(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'never.json'
            started = time.monotonic()
            process, port = self.start(output, seconds=1)
            with socket.create_connection(('127.0.0.1', port), timeout=2) as sock:
                sock.sendall(b'POST /result HTTP/1.1\r\nHost: localhost\r\nContent-Length: 1000\r\n\r\n{')
                self.assert_clean_exit(process, timeout=3)
            self.assertLess(time.monotonic()-started, 3)
            self.assertFalse(output.exists())

    def test_stalled_headers_cannot_outlive_server(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'never.json'
            process, port = self.start(output, seconds=1)
            with socket.create_connection(('127.0.0.1', port), timeout=2) as sock:
                sock.sendall(b'POST /result HTTP/1.1\r\nHost:')
                self.assert_clean_exit(process, timeout=3)
            self.assertFalse(output.exists())

    def test_trickling_body_cannot_extend_lifetime(self):
        # Per-read socket timeouts alone allow a sender to extend its lifetime
        # indefinitely. Exercise explicit shutdown of every active handler.
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'never.json'
            process, port = self.start(output, seconds=1)
            stopped = threading.Event()
            with socket.create_connection(('127.0.0.1', port), timeout=2) as sock:
                sock.sendall(b'POST /result HTTP/1.1\r\nHost: localhost\r\nContent-Length: 1000\r\n\r\n{')
                def trickle():
                    while not stopped.wait(.05):
                        try:
                            sock.sendall(b' ')
                        except OSError:
                            break
                sender = threading.Thread(target=trickle)
                sender.start()
                try:
                    self.assert_clean_exit(process, timeout=3)
                finally:
                    stopped.set()
                    sender.join(timeout=4)
                self.assertFalse(sender.is_alive())
            self.assertFalse(output.exists())

if __name__ == '__main__':
    unittest.main()
