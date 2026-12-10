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

    def start(self, output, seconds=2):
        process = subprocess.Popen([sys.executable, str(SERVER), '--port', '0', '--seconds', str(seconds), '--output', str(output)], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.addCleanup(self.cleanup_process, process)
        first = process.stdout.readline()
        self.assertTrue(first, process.stderr.read() if process.poll() is not None else 'missing ready line')
        return process, json.loads(first)['port']

    @staticmethod
    def cleanup_process(process):
        if process.poll() is None:
            process.terminate()
        process.communicate(timeout=5)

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
            process.wait(timeout=4)
            rejected = subprocess.run([sys.executable, str(SERVER), '--output', str(output)], capture_output=True, timeout=3)
            self.assertNotEqual(rejected.returncode, 0)
            self.assertEqual(original, output.read_bytes())

    def test_stalled_body_cannot_outlive_server(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'never.json'
            started = time.monotonic()
            process, port = self.start(output, seconds=1)
            with socket.create_connection(('127.0.0.1', port), timeout=2) as sock:
                sock.sendall(b'POST /result HTTP/1.1\r\nHost: localhost\r\nContent-Length: 1000\r\n\r\n{')
                process.wait(timeout=3)
            self.assertLess(time.monotonic()-started, 3)
            self.assertFalse(output.exists())

    def test_stalled_headers_cannot_outlive_server(self):
        with tempfile.TemporaryDirectory(dir=TMP) as directory:
            output = pathlib.Path(directory) / 'never.json'
            process, port = self.start(output, seconds=1)
            with socket.create_connection(('127.0.0.1', port), timeout=2) as sock:
                sock.sendall(b'POST /result HTTP/1.1\r\nHost:')
                process.wait(timeout=3)
            self.assertFalse(output.exists())

if __name__ == '__main__':
    unittest.main()
