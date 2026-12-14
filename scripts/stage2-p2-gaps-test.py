#!/usr/bin/env python3
"""Synthetic checks. Run python -B scripts/stage2-p2-gaps-test.py.

All fixtures and outputs live in an automatically cleaned system temp directory.
No VM, runtime, image, VARS or real launch directory is needed by these tests.
"""
import datetime
import importlib.util
import json
import pathlib
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location('p2_gaps', pathlib.Path(__file__).with_name('stage2-p2-gaps.py'))
gaps = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gaps)


def line(us, kind, ident=1):
    time = gaps.EPOCH + datetime.timedelta(microseconds=us)
    stamp = time.isoformat(timespec='microseconds').replace('+00:00', 'Z')
    suffix = ', type 0x207' if kind == 'ctrl' else ''
    return f'{stamp} virtio_gpu_fence_{kind} fence {hex(ident)}{suffix}\n'


class GapTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = pathlib.Path(temporary.name)

    def boot(self, text, name='boot', **metadata):
        root = self.root / name
        root.mkdir()
        (root / 'qemu-trace.log').write_text(text, encoding='utf-8')
        for filename, data in metadata.items():
            (root / filename).write_text(json.dumps(data), encoding='utf-8')
        return root

    def clean_boot(self, name='boot'):
        return self.boot(line(0, 'ctrl') + line(1000, 'resp')
                         + line(101000, 'ctrl', 2) + line(102000, 'resp', 2), name)

    def reasons(self, report):
        return {issue['reason'] for issue in report['issues']}

    def assert_provisional(self, report):
        self.assertFalse(report['valid'])
        self.assertFalse(report['classificationReliable'])
        self.assertTrue(all(not gap['valid'] and not gap['classificationReliable']
                            for gap in report['gaps']))

    def test_idle_gap_between_short_fences_is_retained(self):
        report = gaps.analyze_boot(self.clean_boot())
        self.assertTrue(report['valid'])
        self.assertEqual(report['launchStatus'], 'unknown')
        self.assertEqual(report['eventCount'], 4)
        self.assertEqual(report['adjacentPairs'], 3)
        gap, = report['gaps']
        self.assertEqual((gap['left']['line'], gap['right']['line']), (2, 3))
        self.assertEqual((gap['left']['id'], gap['right']['id']), ('0x1', '0x2'))
        self.assertEqual(gap['durationUs'], 100000)
        self.assertEqual(gap['category'], 'zero_inflight')
        self.assertEqual(gap['inflightIds'], [])
        self.assertEqual(report['stats']['zero_inflight'], dict(
            count=1, totalUs=100000, atLeast100msCount=1, atLeast100msTotalUs=100000))
        self.assertEqual(report['stats']['nonzero_inflight']['count'], 0)

    def test_overlapping_fences_use_state_after_left_event(self):
        root = self.boot(line(0, 'ctrl', 10) + line(50000, 'ctrl', 2)
                         + line(150000, 'resp', 10) + line(250000, 'resp', 2)
                         + line(350000, 'ctrl', 3) + line(350001, 'resp', 3))
        report = gaps.analyze_boot(root)
        self.assertTrue(report['valid'])
        self.assertEqual([gap['inflightIds'] for gap in report['gaps']],
                         [['0xa'], ['0x2', '0xa'], ['0x2'], []])
        self.assertEqual(report['stats']['nonzero_inflight'], dict(
            count=3, totalUs=250000, atLeast100msCount=2, atLeast100msTotalUs=200000))
        self.assertEqual(report['stats']['zero_inflight']['atLeast100msCount'], 1)

    def test_integer_time_zone_precision_and_day_boundary(self):
        a = gaps.event('2026-12-13T23:59:59.999999Z virtio_gpu_fence_ctrl fence 0xAB', 4)
        b = gaps.event('2026-12-14T01:00:00.000000+01:00 virtio_gpu_fence_resp fence 0xab', 5)
        self.assertEqual(b['utcUs'] - a['utcUs'], 1)
        self.assertEqual(a['id'], b['id'])
        self.assertEqual(gaps.event(line(-1, 'ctrl'), 1)['utcUs'], -1)
        self.assertEqual(gaps.event(line(0, 'ctrl'), 1)['utcUs'], 0)
        self.assertIs(type(a['utcUs']), int)

    def test_threshold_inclusive_and_fixed_100ms_independent(self):
        root = self.boot(line(0, 'ctrl') + line(49999, 'resp')
                         + line(99999, 'ctrl', 2) + line(199999, 'resp', 2))
        report = gaps.analyze_boot(root)
        self.assertEqual([gap['durationUs'] for gap in report['gaps']], [50000, 100000])
        report = gaps.analyze_boot(root, 200000)
        self.assertEqual(report['gaps'], [])
        self.assertEqual(report['stats']['nonzero_inflight']['atLeast100msCount'], 1)
        self.assertEqual(report['stats']['nonzero_inflight']['atLeast100msTotalUs'], 100000)
        self.assertEqual(gaps.threshold_us('0.001'), 1)
        self.assertEqual(gaps.threshold_us('50.001'), 50001)

    def test_orphan_at_boundary_invalidates_later_idle_gap(self):
        root = self.boot(line(0, 'resp', 8) + line(100000, 'ctrl') + line(100001, 'resp'))
        report = gaps.analyze_boot(root)
        self.assert_provisional(report)
        self.assertIn('orphan_resp', self.reasons(report))
        self.assertEqual(report['issues'][0]['event']['line'], 1)
        self.assertEqual(len(report['gaps']), 1)

    def test_duplicate_ctrl_resp_and_reused_ids_retained(self):
        root = self.boot(line(0, 'ctrl') + line(50000, 'ctrl') + line(150000, 'resp')
                         + line(250000, 'resp') + line(350000, 'ctrl') + line(350001, 'resp'))
        report = gaps.analyze_boot(root)
        self.assert_provisional(report)
        self.assertEqual(report['eventCount'], 6)
        self.assertEqual(self.reasons(report), {'duplicate_ctrl', 'duplicate_resp', 'reused_id'})
        self.assertEqual(len(report['gaps']), 4)

    def test_backwards_time_keeps_file_order_and_negative_evidence(self):
        root = self.boot(line(100000, 'ctrl') + line(0, 'resp')
                         + line(150000, 'ctrl', 2) + line(150001, 'resp', 2))
        report = gaps.analyze_boot(root)
        self.assert_provisional(report)
        issue, = report['issues']
        self.assertEqual(issue['reason'], 'backwards_time')
        self.assertEqual(issue['durationUs'], -100000)
        self.assertEqual((issue['left']['line'], issue['right']['line']), (1, 2))
        self.assertEqual(report['gaps'][0]['left']['line'], 2)

    def test_unfinished_tail_invalidates_earlier_gap(self):
        root = self.boot(line(0, 'ctrl') + line(100000, 'resp') + line(200000, 'ctrl', 2))
        report = gaps.analyze_boot(root)
        self.assert_provisional(report)
        self.assertEqual(report['unfinished'][0]['line'], 3)
        self.assertEqual(report['unfinished'][0]['id'], '0x2')
        self.assertIn('unfinished_ctrl', self.reasons(report))
        self.assertEqual(len(report['gaps']), 2)

    def test_malformed_event_breaks_adjacency_and_retains_raw(self):
        root = self.boot(line(0, 'ctrl') + 'bad virtio_gpu_fence_ctrl fence 0x2\n'
                         + line(100000, 'resp') + line(150000, 'ctrl', 3) + line(150001, 'resp', 3))
        report = gaps.analyze_boot(root)
        self.assert_provisional(report)
        self.assertEqual(report['issues'][0]['line'], 2)
        self.assertIn('bad virtio_gpu_fence_ctrl', report['issues'][0]['raw'])
        self.assertEqual([(gap['left']['line'], gap['right']['line']) for gap in report['gaps']], [(3, 4)])

    def test_missing_timezone_excess_precision_and_bad_dates_are_invalid(self):
        for index, stamp in enumerate(('2026-12-14T00:00:00', '2026-12-14T00:00:00.1234567Z',
                                       '2026-02-30T00:00:00Z', '2026-12-14T00:00:00+99:00')):
            with self.subTest(stamp=stamp):
                report = gaps.analyze_boot(self.boot(
                    stamp + ' virtio_gpu_fence_ctrl fence 0x1\n', str(index)))
                self.assert_provisional(report)
                self.assertIn('invalid_event_or_timestamp', self.reasons(report))

    def test_empty_missing_and_unreadable_boots_stay_in_output(self):
        empty = self.boot('unrelated log line\n', 'empty')
        missing = self.root / 'missing'
        unreadable = self.boot('', 'unreadable')
        (unreadable / 'qemu-trace.log').write_bytes(b'\xff')
        good = self.clean_boot('good')
        output = self.root / 'report.json'
        self.assertEqual(gaps.main([str(p) for p in (empty, missing, unreadable, good)]
                                   + ['--output', str(output)]), 1)
        report = json.loads(output.read_text(encoding='utf-8'))
        self.assertFalse(report['valid'])
        self.assertEqual([boot['valid'] for boot in report['boots']], [False, False, False, True])
        self.assertIn('no_events', self.reasons(report['boots'][0]))
        self.assertIn('unreadable_trace', self.reasons(report['boots'][1]))
        self.assertIn('unreadable_trace', self.reasons(report['boots'][2]))

    def test_failed_launch_and_bad_metadata_keep_gap_evidence(self):
        cases = [({'exit_code': 1}, 'failed_launch'),
                 ({'exit_code': 0, 'forced': True}, 'failed_launch'),
                 ({'exit_code': 0, 'shutdown_errors': ['error']}, 'failed_launch'),
                 ({'exit_code': True}, 'invalid_exit_metadata'),
                 ([], 'invalid_exit_metadata')]
        for index, (data, reason) in enumerate(cases):
            with self.subTest(data=data):
                root = self.clean_boot(str(index))
                (root / 'exit.json').write_text(json.dumps(data), encoding='utf-8')
                report = gaps.analyze_boot(root)
                self.assert_provisional(report)
                self.assertIn(reason, self.reasons(report))
                self.assertEqual(len(report['gaps']), 1)
        root = self.clean_boot('measurement')
        (root / 'exit.json').write_text('{"exit_code": 0}', encoding='utf-8')
        (root / 'measurement-exit.json').write_text('{"exit_code": 2}', encoding='utf-8')
        self.assertEqual(gaps.analyze_boot(root)['launchStatus'], 'failed')
        (root / 'measurement-exit.json').write_text('{broken', encoding='utf-8')
        self.assertEqual(gaps.analyze_boot(root)['launchStatus'], 'invalid_metadata')
        (root / 'measurement-exit.json').write_text('{"exit_code": 0}', encoding='utf-8')
        self.assertTrue(gaps.analyze_boot(root)['valid'])

    def test_boots_never_share_state_or_intervals(self):
        a = self.boot(line(0, 'ctrl', 7), 'a')
        b = self.boot(line(999999999, 'resp', 7), 'b')
        output = self.root / 'separate.json'
        self.assertEqual(gaps.main([str(a), str(b), '--output', str(output)]), 1)
        report = json.loads(output.read_text(encoding='utf-8'))
        self.assertEqual(len(report['boots']), 2)
        for boot in report['boots']:
            self.assertEqual(boot['gaps'], [])
            self.assertEqual(boot['adjacentPairs'], 0)
        self.assertIn('unfinished_ctrl', self.reasons(report['boots'][0]))
        self.assertIn('orphan_resp', self.reasons(report['boots'][1]))

    def test_failure_marker_overrides_exit_zero_without_reading_marker(self):
        for name in ('valid_trace', 'empty_trace', 'invalid_metadata'):
            with self.subTest(name=name):
                root = self.clean_boot(name)
                (root / 'exit.json').write_text('{"exit_code": 0}', encoding='utf-8')
                (root / 'measurement-exit.json').write_text('{"exit_code": 0}', encoding='utf-8')
                (root / 'failure.txt').write_bytes(b'\xffprivate failure content')
                if name == 'empty_trace':
                    (root / 'qemu-trace.log').write_text('', encoding='utf-8')
                elif name == 'invalid_metadata':
                    (root / 'measurement-exit.json').write_text('{broken', encoding='utf-8')
                real_open = pathlib.Path.open

                def guarded_open(path, *args, **kwargs):
                    self.assertNotEqual(path.name, 'failure.txt', 'Marker contents must not be read')
                    return real_open(path, *args, **kwargs)

                output = self.root / (name + '.json')
                with mock.patch.object(pathlib.Path, 'open', guarded_open):
                    self.assertEqual(gaps.main([str(root), '--output', str(output)]), 1)
                report = json.loads(output.read_text(encoding='utf-8'))['boots'][0]
                self.assertEqual(report['launchStatus'], 'failed')
                self.assert_provisional(report)
                self.assertIn(dict(reason='failed_launch', file='failure.txt'), report['issues'])
                self.assertIn(dict(file='failure.txt', failed=True), report['exitEvidence'])
                self.assertEqual(len(report['gaps']), 0 if name == 'empty_trace' else 1)
                self.assertNotIn('private failure content', json.dumps(report))

    def test_exclusive_output_is_checked_before_scanning(self):
        root = self.clean_boot()
        output = self.root / 'new.json'
        argv = [str(root), '--threshold-ms', '50.001', '--output', str(output)]
        self.assertEqual(gaps.main(argv), 0)
        original = output.read_bytes()
        self.assertEqual(json.loads(original)['thresholdUs'], 50001)
        with mock.patch.object(gaps, 'analyze_boot') as analyze, mock.patch('sys.stderr'):
            self.assertEqual(gaps.main(argv), 2)
            analyze.assert_not_called()
        self.assertEqual(output.read_bytes(), original)

    def test_single_scan_and_partial_read_failure_preserve_evidence(self):
        root = self.clean_boot()
        real_open = pathlib.Path.open
        opens = []

        def tracked_open(path, *args, **kwargs):
            opens.append(path.name)
            return real_open(path, *args, **kwargs)

        with mock.patch.object(pathlib.Path, 'open', tracked_open):
            self.assertTrue(gaps.analyze_boot(root)['valid'])
        self.assertEqual(opens.count('qemu-trace.log'), 1)

        def broken_lines():
            yield line(0, 'ctrl')
            yield line(100000, 'resp')
            yield line(200000, 'ctrl', 2)
            raise OSError('read failed')

        original_scan = gaps.scan

        def broken_scan(lines, report, minimum_us):
            original_scan(broken_lines(), report, minimum_us)

        with mock.patch.object(gaps, 'scan', broken_scan):
            output = self.root / 'partial-read.json'
            self.assertEqual(gaps.main([str(root), '--output', str(output)]), 1)
            report = json.loads(output.read_text(encoding='utf-8'))['boots'][0]
        self.assert_provisional(report)
        self.assertEqual(len(report['gaps']), 2)
        self.assertEqual(report['unfinished'][0]['id'], '0x2')
        self.assertIn('unreadable_trace', self.reasons(report))

    def test_invalid_cli_threshold_does_not_create_output(self):
        root = self.clean_boot()
        output = self.root / 'absent.json'
        for value in ('0', '-1', 'nan', 'inf', '0.0001'):
            with self.subTest(value=value), mock.patch('sys.stderr'):
                with self.assertRaises(SystemExit) as raised:
                    gaps.main([str(root), '--threshold-ms', value, '--output', str(output)])
                self.assertEqual(raised.exception.code, 2)
                self.assertFalse(output.exists())

    def test_non_event_lines_keep_physical_line_numbers_and_equal_times(self):
        root = self.boot('\ufeffignored\n' + line(0, 'ctrl') + '\n'
                         + line(0, 'resp') + 'other\n'
                         + line(50000, 'ctrl', 2) + line(50000, 'resp', 2))
        report = gaps.analyze_boot(root)
        self.assertTrue(report['valid'])
        self.assertEqual(report['lineCount'], 7)
        self.assertEqual((report['gaps'][0]['left']['line'], report['gaps'][0]['right']['line']), (4, 6))


if __name__ == '__main__':
    unittest.main()
