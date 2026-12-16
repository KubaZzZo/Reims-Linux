#!/usr/bin/env python3
"""Synthetic offline timeline regression tests. All fixtures are local and temporary."""
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
SCRIPT = Path(__file__).resolve().with_name('stage2-timeline.py')
spec = importlib.util.spec_from_file_location('timeline', SCRIPT)
timeline = importlib.util.module_from_spec(spec)
spec.loader.exec_module(timeline)


def write(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    rows = data if path.suffix == '.jsonl' else [data]
    path.write_text(''.join(json.dumps(row) + '\n' for row in rows), encoding='utf-8')


def host(kind='present_gap', a=3_000_000, b=3_060_000, **changes):
    row = dict(kind=kind, qpc_begin=a, qpc_end=b, pid=42, tid=9, host_boot_id='host', qpc_hz=10**6)
    return row | changes


def fixture(root, name='single', arm=None, repeats=1):
    run = root / name
    guest = run / 'guest-results'
    boot = 'boot-' + name
    context = dict(label=name, boot_id=boot, repeat_count=repeats)
    write(guest / 'context.json', context)
    write(run / 'context.json', dict(qemu_pid=42))
    write(run / 'exit.json', dict(exit_code=0))
    samples = [dict(guest=dict(monotonic_ns=t*1000, unix_ns=0), host_counter_before_tick=t,
                    host_counter_after_tick=t, host_before_ns=0, host_wall_before_tick=t,
                    host_wall_before_end_tick=t) for t in (1_000_000, 26_000_000)]
    write(run / 'clocks/c.json', dict(schema=2, valid=True, boot_id=boot, samples=samples,
                                     host_counter=dict(kind='qpc', host='pc', boot_id='host', frequency_hz=10**6)))
    info = dict(run=name, arm=arm, pair=1 if arm else None, group='g' if arm else None, **context)
    pages = []
    geometry = dict(width=1920, height=1080, screenWidth=1920, screenHeight=1080, dpr=1)
    for folder, load, index, rnd in timeline.profile.expected_pages(repeats):
        path = guest / folder
        page_id = name + folder
        pages.append(dict(run=name, load=load, page=index, round=rnd, pageId=page_id,
                          path=(path / 'browser.json').relative_to(root).as_posix()))
        anchors = []
        for i, t in enumerate((20, 40, 60, 3000, 10000, 17000, 23100, 23200, 23300)):
            ns = str((1000+t)*10**6)
            anchors.append(dict(phase=('before-warmup', 'measuring', 'after-measurement')[i//3], pageId=page_id, guestBootId=boot,
                                sequence=i, browserBeforeMs=t-2, browserAfterMs=t+2, browserRoundTripMs=4,
                                guestReceiveMonotonicNs=ns, guestSendMonotonicNs=ns))
        write(path / 'browser-anchors.jsonl', anchors)
        write(path / 'guest-load.jsonl', [dict(monotonic=2), dict(monotonic=4)])
        write(path / 'screen-result.json', dict(code=0, stdout='1920x1080 60.00*+'))
        frames = []
        for i, (t, callback) in enumerate([(100, 100), (2100, 2100), (2200, 2190), (2220, 2300),
                                          (3220, 3300), (22100, 22100)]):
            frames.append(dict(index=i, raf=t, callbackStart=callback, drawMs=1, measured=i >= 2,
                               interval=t-frames[-1]['raf'] if i else None, visibility='visible', **geometry))
        write(path / 'browser.json', dict(
            schemaVersion=2, mode=name, workload=load, utc='fixture', timeOrigin=1,
            visibility='visible', visibilityChanges=[dict(state='visible', time=0)], validVisibleRun=True,
            viewport=geometry, canvas=dict(width=1920, height=1080), resizeEvents=[], frames=frames,
            frameIntervals=dict(count=4, samples=[100, 20, 1000, 18880]),
            webgl=dict(pixelPass=True, available=True, contextLost=False, finalError=0,
                       centerPixel=[242, 115, 31, 255]),
            browserGuestAnchors=dict(pageId=page_id, guestBootId=boot, valid=True, samples=anchors, errors=[])))
    return info, pages


class TimelineTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(dir=SCRIPT.parents[1])
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.info, self.pages = fixture(self.root)
        self.run_dir = self.root / 'single'
        self.host_dir = self.run_dir / 'host'
        self.present = self.host_dir / 'present.jsonl'
        self.whpx = self.host_dir / 'whpx.jsonl'
        self.profile = self.root / 'profile.json'
        write(self.profile, dict(runs=[self.info], pages=self.pages))
        self.output = self.root / 'new.json'

    def cli(self, code):
        command = [sys.executable, '-B', str(SCRIPT), str(self.root), '--drift-ppm', '0',
                   '--output', str(self.output)]
        proc = subprocess.run(command, capture_output=True, text=True, timeout=30)
        self.assertEqual(proc.returncode, code, proc.stderr)
        return json.loads(self.output.read_text(encoding='utf-8'))

    def analyze(self):
        return timeline.analyze(self.root, 0)

    def test_cli_exact_tick_bounds_union_points_and_exclusive_output(self):
        write(self.present, [host(a=3_000_000, b=3_150_000),
                             host('dwm', 3_100_000, 3_100_000, pid=88, scope='desktop'),
                             host('present', 3_120_000, 3_120_000)])
        write(self.whpx, [host('ready', 3_140_000, 3_160_000), host('irq_request', 3_180_000, 3_250_000),
                          host('delivery', 3_160_000, 3_180_000)])
        result = self.cli(0)
        self.assertTrue(result['valid'])
        self.assertEqual(result['runs'][0]['launch_status'], 'success_reported')
        page = result['pages'][0]
        self.assertEqual([event['frame'] for event in page['events']], [2, 3, 4, 5])
        for k, v in dict(p95=18880, p99=18880, atLeast100ms=3, over100ms=2,
                         atLeast100msTotalMs=19980, atLeast1s=2).items():
            self.assertEqual(page['stats'][k], v)
        event = page['events'][0]
        raf, callback = event['raf_window'], event['callback_window']
        self.assertEqual(raf['guest_monotonic_start_ns'], 3_100_000_000)
        self.assertEqual(raf['inner']['qpc'], [3_102_001, 3_197_999])
        self.assertEqual(raf['outer']['qpc'], [3_097_999, 3_202_001])
        self.assertEqual(callback['outer']['qpc'][1], 3_192_001)
        for key, ticks, count in [('inner', 75998, 0), ('outer', 84002, 1)]:
            coverage = raf[key]['coverage']
            self.assertEqual(coverage['covered_ticks'], ticks)
            self.assertEqual(coverage['unexplained_ticks'], 20000)
            self.assertEqual(raf[key]['dwm_count'], count)
            self.assertEqual(len(coverage['union_qpc']), 2)
        self.assertEqual(raf['outer']['dwm_points'][0]['pid'], 88)
        before = self.output.read_bytes()
        self.cli(2)
        self.assertEqual(self.output.read_bytes(), before)

    def test_no_host_and_drift_failure_retain_frames(self):
        result = self.cli(1)
        self.assertFalse(result['valid'])
        self.assertEqual(result['event_count'], 8)
        self.assertTrue(result['runs'][0]['clocks']['valid'])
        window = result['pages'][0]['events'][0]['raf_window']
        self.assertIsNotNone(window['outer']['qpc'])
        self.assertIsNone(window['outer']['coverage'])
        path = self.run_dir / 'clocks/c.json'
        doc = json.loads(path.read_text())
        doc['samples'][1]['guest']['monotonic_ns'] += 100_000_000
        write(path, doc)
        result = self.analyze()
        self.assertIn('drift_bound_inconsistent', result['runs'][0]['clocks']['errors'])
        self.assertIn('error', result['pages'][0]['events'][0]['raf_window'])

    def test_legacy_whpx_only_and_empty_inner(self):
        write(self.profile, dict(runs=[dict(run='single')],
                                 pages=[dict(run='single', load=p['load']) for p in self.pages]))
        write(self.whpx, [host('ready', 3_100_000, 3_200_000)])
        result = self.analyze()
        self.assertTrue(result['valid'])
        self.assertEqual(result['paired_comparisons'], [])
        window = dict(browser_start_ms=2100, browser_end_ms=2200)
        rows = timeline.calibration(self.run_dir, 'boot-single', 0, dict(errors=[]))
        points = [(100, 1_100_000_000), (5000, 6_000_000_000)]
        timeline.correlate(window, points, 60, [], rows, 0, [host('ready')])
        self.assertIsNone(window['inner']['coverage'])
        self.assertIsNotNone(window['outer']['coverage'])
        with self.assertRaisesRegex(ValueError, 'extrapolation'):
            timeline.correlate(window, points, 2200, [], rows, 0, [])
        with self.assertRaisesRegex(ValueError, 'outside_anchors'):
            timeline.correlate(window, points[1:], 0, [], rows, 0, [])

    def test_rejected_records_and_old_events_do_not_supply_coverage(self):
        invalid = [host('arbitrary'), host(tid=True), host(pid=43), host(valid=False),
                   host(simulation=True), host(simulated=True), host(events_lost=1),
                   host(host_boot_id='wrong'), host(qpc_hz=1), host('dwm', pid=5, scope='desktop'),
                   host('dwm', 3_150_000, 3_150_000, pid=7), host(b=1)]
        write(self.present, invalid + [host(a=10, b=15)])
        result = self.analyze()
        self.assertFalse(result['valid'])
        state = result['runs'][0]['sources']['present']
        self.assertEqual([e['line'] for e in state['errors'] if 'line' in e], list(range(1, len(invalid)+1)))
        self.assertEqual(state['outside_qpc_range'], [len(invalid)+1])
        self.assertIsNone(result['pages'][0]['events'][0]['raf_window']['outer']['coverage'])
        write(self.present, [host(a=10, b=15)])
        self.assertFalse(self.analyze()['valid'])

    def test_etw_loss_and_failed_launch(self):
        write(self.present, [host()])
        meta = dict(pid=42, host_boot_id='host', qpc_hz=10**6, events_lost=0, buffers_lost=0, consumer_lost=0)
        for key in ('events_lost', 'buffers_lost', 'consumer_lost'):
            write(self.host_dir / 'etw-evidence.json', meta | {key: 1})
            result = self.analyze()
            self.assertIn('invalid_present', result['runs'][0]['errors'])
            self.assertIsNone(result['pages'][0]['events'][0]['raf_window']['outer']['coverage'])
        write(self.host_dir / 'etw-evidence.json', meta)
        self.assertTrue(self.analyze()['valid'])
        write(self.run_dir / 'exit.json', dict(exit_code=1))
        self.assertEqual(self.cli(1)['runs'][0]['launch_status'], 'failed')
        write(self.run_dir / 'exit.json', dict(exit_code='bad'))
        self.assertEqual(self.analyze()['runs'][0]['launch_status'], 'invalid_metadata')

    def test_pair_by_round_and_load_and_keep_broken_pages(self):
        a, pa = fixture(self.root, 'left', 'A', 2)
        b, pb = fixture(self.root, 'right', 'B', 2)
        for name in ('left', 'right'):
            write(self.root / name / 'host/present.jsonl', [host()])
        write(self.profile, dict(runs=[a, b], pages=pa+pb))
        result = self.analyze()
        self.assertTrue(result['valid'])
        pairs = result['paired_comparisons']
        self.assertEqual([(p['round'], p['load']) for p in pairs],
                         [(1, 'mixed'), (1, 'webgl'), (2, 'mixed'), (2, 'webgl')])
        self.assertEqual(pairs[0]['delta_B_minus_A']['p95'], 0)
        path = self.root / pa[0]['path']
        data = json.loads(path.read_text())
        data['webgl']['centerPixel'][0] = 0
        data['viewport']['dpr'] = 2
        data['visibility'] = 'hidden'
        write(path, data)
        pb[0]['pageId'] = 'wrong'
        del pa[1]['path']
        write(self.profile, dict(runs=[a, b], pages=pa+pb))
        result = self.analyze()
        self.assertFalse(result['valid'])
        self.assertEqual(len(result['pages']), 8)
        self.assertTrue({'geometry', 'pixel', 'visibility'} <= set(result['pages'][0]['errors']))
        self.assertFalse(result['pages'][1]['valid'])
        self.assertFalse(result['pages'][4]['valid'])
        self.assertNotIn('delta_B_minus_A', result['paired_comparisons'][0])

    def test_desktop_only_keeps_points_with_unknown_qemu_coverage(self):
        write(self.present, [host('dwm', 3_150_000, 3_150_000, pid=88, scope='desktop')])
        result = self.analyze()
        self.assertFalse(result['valid'])
        inner = result['pages'][0]['events'][0]['raf_window']['inner']
        self.assertEqual(inner['dwm_count'], 1)
        self.assertIsNone(inner['coverage'])

    def test_missing_arm_is_reported_as_incomplete(self):
        write(self.present, [host()])
        single = dict(run='single', group='only', pair=9, arm='A')
        write(self.profile, dict(runs=[single], pages=self.pages))
        result = self.analyze()
        self.assertEqual(len(result['paired_comparisons']), 2)
        self.assertTrue(all(not pair['complete'] and pair['arms']['B'] == []
                            for pair in result['paired_comparisons']))


if __name__ == '__main__':
    unittest.main()
