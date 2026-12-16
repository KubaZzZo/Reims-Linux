"""python -B scripts/stage2-present-test.py [--r3 PATH_TO_R3_DIRECTORY]"""
from collections import Counter
from contextlib import redirect_stderr, redirect_stdout
import hashlib
from io import StringIO
import json
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

SCRIPT = Path(__file__).with_name('stage2-present.py').resolve()
module = runpy.run_path(str(SCRIPT))
HEADER = 'H,1000,10,100,200,1,0,0\nL,10,3\nT,11,72\n'
DATA = ('I,12,72\nP,13,72,4,8,0\nO,14,72,5,6\nR,18,72\nI,19,72\n'
        'D,20,100,200\nP,21,72,4,8,0\n')
END = 'Z,9,25,0,0\n'
CAPTURE = dict(host_boot_id='cebe8984-b9b3-4cea-830d-665bc20cc9b3', pid=42,
               qpc_hz=1000, created_filetime=40, before_filetime=90, after_filetime=220,
               before_qpc=8, after_qpc=30, instance='test', start={'code': 0}, stop={'code': 0},
               duration_seconds=0.01)


def convert(text, **kwargs):
    result = StringIO()
    summary = module['convert'](StringIO(text), result, 42, **kwargs)
    return [json.loads(line) for line in result.getvalue().splitlines()], summary


class PresentTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir=SCRIPT.parent.parent / '.debug' / 'tmp')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def test_identity_and_states(self):
        rows, meta = convert(HEADER + DATA + END, capture=CAPTURE)
        self.assertEqual(meta['host_boot_id'], CAPTURE['host_boot_id'])
        self.assertEqual(set(meta['unknown']), {'sdl_swap', 'sdl_present', 'pump_gap', 'gl_delete'})
        self.assertEqual([(r['kind'], r['qpc_begin'], r['qpc_end']) for r in rows], [
            ('present', 13, 13), ('running', 12, 14), ('waiting', 14, 18),
            ('ready', 18, 19), ('dwm', 20, 20), ('present', 21, 21), ('present_gap', 13, 21)])
        for r in rows:
            self.assertEqual(r['host_boot_id'], CAPTURE['host_boot_id'])
            if r['kind'] == 'dwm':
                self.assertEqual((r['scope'], r['pid'], r['tid']), ('desktop', 200, 100))
            else:
                self.assertEqual((r['pid'], r['tid']), (42, 72))
        self.assertEqual(rows[2]['wait_reason'], 6)

    def test_no_guessed_gaps(self):
        for middle in ['E,15,72\nT,16,72\n', 'P,15,72,4,9,0\n',
                       'P,15,72,4,8,3\n', 'U,15,72\n', 'P,15,72,7,8,0\n']:
            rows, meta = convert(HEADER + 'P,13,72,4,8,0\n' + middle + 'P,20,72,4,8,0\n' + END)
            self.assertIn('present_gap', meta['unknown'])
            self.assertTrue(all(r['host_boot_id'] is None for r in rows))

    def test_missing_or_conflicting_data(self):
        for text in [HEADER + DATA, HEADER + 'L,12,1\n' + END, HEADER + 'I,12,42\n' + END,
                     HEADER + DATA + 'R,15,72\n' + END, HEADER.replace(',1,0,0', ',2,0,0') + END]:
            with self.assertRaises(ValueError):
                convert(text)
        for bad in [dict(pid=72), dict(qpc_hz=123), dict(before_qpc=12),
                    dict(after_filetime=199), dict(host_boot_id='unknown'), dict(stop={'code': 1})]:
            with self.assertRaises(ValueError):
                convert(HEADER + DATA + END, capture=CAPTURE | bad)
        clock = dict(host_counter=dict(kind='qpc', boot_id=CAPTURE['host_boot_id'], frequency_hz=1000))
        self.assertEqual(convert(HEADER + DATA + END, capture=CAPTURE, clock=clock)[1]['host_boot_id'],
                         CAPTURE['host_boot_id'])
        with self.assertRaises(ValueError):
            convert(HEADER + DATA + END, capture=CAPTURE, clock={})
        for key, value in [('boot_id', 'unknown'), ('frequency_hz', 10), ('kind', 'monotonic')]:
            invalid = dict(host_counter=clock['host_counter'] | {key: value})
            with self.assertRaises(ValueError):
                convert(HEADER + DATA + END, capture=CAPTURE, clock=invalid)
        self.assertIn('present_gap', convert(HEADER + END)[1]['unknown'])
        short = convert(HEADER + DATA + END, capture=CAPTURE | dict(duration_seconds=1))
        self.assertIn('short_trace', short[1]['unknown'])

    def test_csv(self):
        path = self.root / 'sdl.csv'
        header = 'qpc_begin,qpc_end,qpc_hz,pid,tid,kind\n'
        path.write_text(header + '12,20,1000,42,72,sdl_swap\n21,23,1000,42,72,sdl_present\n',
                        encoding='utf-8')
        rows, meta = convert(HEADER + DATA + END, sdl=path, capture=CAPTURE)
        self.assertEqual(rows[-2]['kind'], 'sdl_swap')
        self.assertEqual(rows[-1]['kind'], 'sdl_present')
        self.assertNotIn('sdl_present', meta['unknown'])
        self.assertIsNone(rows[-1]['host_boot_id'])
        self.assertEqual(meta['sdl_association'], 'unknown')
        for bad in ['12,20,1000,42,72,ready', '12,20,1000,43,72,pump_gap',
                    '12,20,999,42,72,pump_gap', '12,20,1000,42,73,pump_gap',
                    '2,3,1000,42,0,gl_delete', '12,11,1000,42,72,gl_delete',
                    '1,2,1000,43,72,sdl_swap', '30,31,1000,42,72,invalid']:
            path.write_text(header + bad + '\n', encoding='utf-8')
            with self.assertRaises(ValueError):
                convert(HEADER + DATA + END, sdl=path)

    def test_sdl_binding(self):
        etl = self.root / 'host.etl'
        etl.write_bytes(b'fixture')
        capture = self.root / 'capture.json'
        capture.write_text(json.dumps(CAPTURE | dict(etl=str(etl), bytes=7)), encoding='utf-8')
        csv = self.root / 'sdl.csv'
        csv.write_text('''qpc_begin,qpc_end,qpc_hz,pid,tid,kind
2,5,1000,42,33,sdl_swap
8,12,1000,42,72,pump_gap
12,20,1000,42,72,sdl_present
21,25,1000,42,72,sdl_swap
24,26,1000,42,72,gl_delete
27,30,1000,42,90,pump_gap
''', encoding='utf-8-sig')
        binding = self.root / 'binding.json'
        data = {k: CAPTURE[k] for k in ('pid', 'created_filetime', 'host_boot_id', 'qpc_hz')}
        data['sha256'] = hashlib.sha256(csv.read_bytes()).hexdigest().upper()
        output = self.root / 'joined' / 'host' / 'present.jsonl'
        evidence = output.with_name('etw-evidence.json')
        argv = ['test', '--etl', str(etl), '--pid', '42', '--output', str(output),
                '--sdl-binding', str(binding), '--sdl-csv', str(csv), '--capture', str(capture)]

        def decode(*args):
            args[-1].write_text(HEADER + DATA + END, encoding='ascii')

        with (patch.dict(module['main'].__globals__, build=lambda _: None, decode=decode),
              patch.object(sys, 'argv', argv), redirect_stderr(StringIO()), redirect_stdout(StringIO())):
            for bad in [dict(pid=12), dict(created_filetime=41), dict(host_boot_id='other'),
                        dict(qpc_hz=1), dict(pid=42.0), dict(sha256='0'*64), dict(sha256=None)]:
                binding.write_text(json.dumps(data | bad), encoding='utf-8')
                with self.subTest(bad=bad), self.assertRaises(SystemExit):
                    module['main']()
                self.assertFalse(output.exists() or evidence.exists())
            binding.write_text(json.dumps(data), encoding='utf-8')
            with patch.object(sys, 'argv', argv[:-2]), self.assertRaises(SystemExit):
                module['main']()
            module['main']()
            with self.assertRaises(SystemExit):
                module['main']()
        meta = json.loads(evidence.read_bytes())
        self.assertEqual(meta['sdl_association'], 'bound')
        self.assertEqual(meta['sdl_sha256'], data['sha256'].lower())
        self.assertEqual(meta['sdl_outside_range'], 4)
        self.assertEqual(meta['sdl_skipped'], dict(before=1, crossing=2, after=1))
        rows = [json.loads(line) for line in output.read_bytes().splitlines()]
        linked = [r for r in rows if r.get('source') == 'sdl_csv']
        self.assertEqual([r['kind'] for r in linked], ['sdl_present', 'sdl_swap'])
        for row in linked:
            self.assertEqual(row['host_boot_id'], CAPTURE['host_boot_id'])
            self.assertEqual(row['identity'], 'bound')

    def test_loss_blocks_publication_and_existing_evidence(self):
        for i, text in enumerate([HEADER.replace(',1,0,0', ',1,3,0') + DATA + END,
                                  HEADER.replace(',1,0,0', ',1,0,4') + DATA + END,
                                  HEADER + DATA + 'Z,9,25,5,0\n']):
            folder = self.root / str(i)
            folder.mkdir()
            output = folder / 'present.jsonl'
            evidence = folder / 'etw-evidence.json'
            def decode(*args):
                args[-1].write_text(text, encoding='ascii')
            with patch.dict(module['main'].__globals__, build=lambda _: None, decode=decode), \
                    patch.object(sys, 'argv', ['test', '--etl', 'x', '--pid', '42', '--output', str(output)]), \
                    redirect_stderr(StringIO()), redirect_stdout(StringIO()):
                with self.assertRaises(SystemExit) as exit_code:
                    module['main']()
                self.assertEqual(exit_code.exception.code, 2)
                self.assertFalse(output.exists())
                self.assertIn('trace_loss', json.loads(evidence.read_bytes())['unknown'])
                output.write_bytes(b'prior')
                with self.assertRaises(SystemExit):
                    module['main']()
                self.assertEqual(output.read_bytes(), b'prior')


def check_r3(root):
    reference = json.loads((root / 'host-present-gap-costs-v2.json').read_bytes())['gaps']
    origin = json.loads((root / 'qpc-map-v2.json').read_bytes())['trace_origin_qpc']
    windows = [(122900000, 124200000), (141350000, 142050000), (184700000, 185900000)]
    with tempfile.TemporaryDirectory(dir=SCRIPT.parent.parent / '.debug' / 'tmp') as directory:
        output = Path(directory) / 'present.jsonl'
        subprocess.run([sys.executable, '-B', SCRIPT, '--etl', root / 'host.etl',
                        '--pid', '34260', '--tid', '35428', '--output', output,
                        '--begin-qpc', str(origin + windows[0][0]*10),
                        '--end-qpc', str(origin + windows[-1][1]*10)], check=True)
        found, costs = [], [Counter() for _ in reference]
        with output.open(encoding='utf-8') as stream:
            for line in stream:
                row = json.loads(line)
                if row['kind'] == 'dwm':
                    continue
                assert row['pid'] == 34260 and row['tid'] == 35428 and row['qpc_hz'] == 10000000
                a, b = row['qpc_begin'] - origin, row['qpc_end'] - origin
                if not any(x*10 <= a <= b <= y*10 for x, y in windows):
                    continue
                if row['kind'] == 'present_gap' and b-a > 1000000:
                    found.append((a, b))
                if row['kind'] in ('running', 'waiting', 'ready', 'deferred_ready', 'standby'):
                    for gap, cost in zip(reference, costs):
                        cost[row['kind']] += max(0, min(b, gap['end_etw_us']*10) - max(a, gap['begin_etw_us']*10))
        assert len(found) == len(reference) == 9, found
        for (a, b), gap, cost in zip(found, reference, costs):
            assert abs(a-gap['begin_etw_us']*10) <= 5 and abs(b-gap['end_etw_us']*10) <= 5
            for key, ms in gap['main_scheduler_ms'].items():
                ticks = cost[key.lower().replace('deferredready', 'deferred_ready')]
                assert abs(ticks-ms*10000) < 0.01, (gap, key, ticks)
        print('R3 matched 9 gaps within 0.5 us and scheduler totals within one QPC tick')


if __name__ == '__main__':
    (SCRIPT.parent.parent / '.debug' / 'tmp').mkdir(parents=True, exist_ok=True)
    if len(sys.argv) == 3 and sys.argv[1] == '--r3':
        check_r3(Path(sys.argv[2]))
    else:
        unittest.main()
