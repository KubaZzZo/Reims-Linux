"""Self-contained P2 checks using a deterministic summarize(path) stub."""
import importlib.util
import json
import pathlib
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('p2_stats', ROOT/'scripts/stage2-p2-stats.py')
stats = importlib.util.module_from_spec(spec)
spec.loader.exec_module(stats)
SUMMARY_STUB = '''
import pathlib

def summarize(path):
    assert isinstance(path, pathlib.Path) and path.name == 'browser.json'
    round_index = (int(path.parent.name.split('-')[0]) - 1) // 2
    return dict(path=str(path.resolve()), inputSamples=['private'],
                count=3, averageRAFFrequencyHz=50 + round_index,
                p50=101 + round_index, p95=19800 + round_index,
                p99=19800 + round_index, max=19800 + round_index,
                over100ms=2)
'''


def write(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data), encoding='utf-8')


def screen():
    return dict(code=0, stdout='   1920x1080    165.00 +  60.00*   50.00\n')


def browser(workload):
    geometry = dict(width=1920, height=1080, dpr=1, screenWidth=1920, screenHeight=1080)
    times = [0, 2000, 2100, 2201, 22001]
    frames = [dict(index=i, raf=t, callbackStart=t+1, drawMs=i,
                   measured=t > 2000, interval=None if i == 0 else t-times[i-1],
                   visibility='visible', **geometry) for i, t in enumerate(times)]
    return dict(schemaVersion=2, mode='baseline-five', workload=workload,
                utc='2026-12-12T00:00:00Z', timeOrigin=1000,
                viewport=geometry, canvas=dict(width=1920, height=1080),
                visibility='visible', validVisibleRun=True,
                visibilityChanges=[dict(time=1, state='visible')], resizeEvents=[],
                webgl=dict(available=True, pixelPass=True, contextLost=False,
                           finalError=0, centerPixel=[242, 115, 31, 255]),
                frameIntervals=dict(count=3, samples=[100, 101, 19800]),
                frames=frames, inputSamples=[])


def clock(before, guest, boot='boot'):
    return dict(boot_id=boot, valid=True, samples=[dict(
        host_perf_before_ns=before, host_perf_after_ns=before+10,
        guest=dict(monotonic_ns=guest))])


class StatsTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)
        self.results, self.clocks = self.root/'results', self.root/'clocks'
        self.summary_path = self.root/'summary-stub.py'
        self.summary_path.write_text(SUMMARY_STUB, encoding='utf-8')
        self.summary = stats.load_summary(self.summary_path)
        self.context = dict(boot_id='boot', label='baseline-five', repeat_count=5,
                            resolution=screen(), desktop='plasmashell',
                            environment=dict(XDG_SESSION_TYPE='x11', XDG_CURRENT_DESKTOP='KDE'))
        write(self.results/'context.json', self.context)
        for i, workload in enumerate(stats.ORDER, 1):
            trial = self.results/f'{i:02d}-{workload}'
            write(trial/'browser.json', browser(workload))
            write(trial/'screen-result.json', screen())
        write(self.clocks/'clock-before.json', clock(1000, 100))
        write(self.clocks/'clock-after.json', clock(2100, 1100))

    def report(self):
        return stats.build_report(self.results, self.summary, self.clocks)

    def test_summary_thresholds_aggregates_and_privacy(self):
        with mock.patch.object(self.summary, 'summarize', wraps=self.summary.summarize) as call:
            report = self.report()
        self.assertEqual(call.call_count, 10)
        self.assertEqual(call.call_args_list, [mock.call(
            self.results/f'{i:02d}-{workload}'/'browser.json')
            for i, workload in enumerate(stats.ORDER, 1)])
        self.assertTrue(report['valid'])
        self.assertEqual(report['totals'], dict(count=30, atLeast100ms=30, over100ms=20))
        row = report['pages'][0]
        self.assertEqual(row['stats']['p50'], 101)
        self.assertEqual(row['stats']['p95'], 19800)
        self.assertEqual(row['anomalousFrames'][0]['drawMs'], 2)
        self.assertEqual(row['anomalousFrames'][0]['raf'], 2100)
        self.assertEqual(report['workloads']['mixed']['fiveRound']['count'],
                         dict(median=3, min=3, max=3))
        for workload in ('mixed', 'webgl'):
            five_round = report['workloads'][workload]['fiveRound']
            self.assertEqual(five_round['p50'], dict(median=103, min=101, max=105))
            self.assertEqual(five_round['averageRAFFrequencyHz'], dict(median=52, min=50, max=54))
        serialized = json.dumps(report)
        self.assertNotIn(str(self.root), serialized)
        self.assertNotIn('boot_id', serialized)
        self.assertNotIn('inputSamples', serialized)

    def test_page_validation_and_truncation(self):
        mutations = [
            lambda d: d['viewport'].update(dpr=True),
            lambda d: d['visibilityChanges'].append(dict(time=2, state='hidden')),
            lambda d: d['webgl'].update(centerPixel=[0, 0, 0, 255]),
            lambda d: d['frames'][2].update(interval=99),
            lambda d: d['frameIntervals'].update(samples=[100, float('nan'), 19800]),
            lambda d: d.update(frames=[]),
        ]
        for mutate in mutations:
            with self.subTest(mutate=mutate):
                data = browser('mixed')
                mutate(data)
                self.assertTrue(stats.validate_page(data, 'mixed', 'baseline-five'))
        data = browser('mixed')
        data['frames'][-1]['raf'] = 21999
        data['frames'][-1]['interval'] = 19798
        data['frameIntervals']['samples'][-1] = 19798
        self.assertIn('truncated_22_second_window', stats.validate_page(data, 'mixed', 'baseline-five'))
        data['frames'][-1]['raf'] = 22000
        data['frames'][-1]['interval'] = 19799
        data['frameIntervals']['samples'][-1] = 19799
        self.assertEqual(stats.validate_page(data, 'mixed', 'baseline-five'), [])
        self.assertFalse(stats.screen60(dict(code=0, stdout=' 1920x1080 60.00 165.00*')))

    def test_desktop_checks(self):
        for field, value in [('desktop', 'gnome-shell'), ('XDG_SESSION_TYPE', 'wayland'),
                             ('XDG_CURRENT_DESKTOP', 'GNOME')]:
            context = json.loads(json.dumps(self.context))
            target = context if field == 'desktop' else context['environment']
            target[field] = value
            write(self.results/'context.json', context)
            report = self.report()
            self.assertFalse(report['valid'])
            self.assertIn('context_desktop_not_kde_x11', report['errors'])
            self.assertNotIn('totals', report)

    def test_failed_page_retained_and_no_partial_five_rounds(self):
        path = self.results/'01-mixed/browser.json'
        path.write_text('{broken', encoding='utf-8')
        report = self.report()
        self.assertFalse(report['valid'])
        self.assertEqual(len(report['pages']), 10)
        self.assertFalse(report['pages'][0]['valid'])
        self.assertNotIn('fiveRound', report['workloads']['mixed'])
        write(self.results/'11-webgl/browser.json', browser('webgl'))
        self.assertIn('page_sequence_or_count', self.report()['errors'])

    def test_summary_failure_retained_without_sensitive_message(self):
        with mock.patch.object(self.summary, 'summarize', side_effect=ValueError('private detail')):
            report = self.report()
        self.assertFalse(report['valid'])
        self.assertEqual(len(report['pages']), 10)
        self.assertTrue(all(p['errors'] == ['unreadable_or_invalid_ValueError']
                            for p in report['pages']))
        self.assertNotIn('totals', report)
        self.assertNotIn('private detail', json.dumps(report))

    def test_clock_bounds_drift_invalid_points_and_boot(self):
        report = self.report()['clocks']
        self.assertEqual(report['drift']['offsetChangeLowerNs'], 90)
        self.assertEqual(report['drift']['offsetChangeUpperNs'], 110)
        self.assertEqual(report['maxUnobservedNs'], 1090)
        self.assertFalse(report['sharedOffsetInterval']['consistent'])
        data = clock(3000, 2000, boot='another')
        data['samples'].append(dict(host_perf_before_ns=True))
        write(self.clocks/'clock-periodic-000.json', data)
        report = self.report()['clocks']
        self.assertFalse(report['valid'])
        self.assertEqual(len(report['invalidPoints']), 1)
        self.assertIn('boot_mismatch', report['files'][-1]['errors'])
        self.assertEqual(report['drift']['after'], 'clock-after.json')

    def test_cli_new_output_and_failure_exit(self):
        output = self.root/'report.json'
        argv = ['--results', str(self.results), '--clocks', str(self.clocks),
                '--summary-script', str(self.summary_path), '--output', str(output)]
        self.assertEqual(stats.main(argv), 0)
        original = output.read_bytes()
        with mock.patch('sys.stderr'):
            self.assertEqual(stats.main(argv), 2)
        self.assertEqual(output.read_bytes(), original)
        (self.results/'01-mixed/browser.json').write_text('{}', encoding='utf-8')
        argv[-1] = str(self.root/'failed.json')
        self.assertEqual(stats.main(argv), 1)
        self.assertFalse(stats.read_json(self.root/'failed.json')['valid'])


if __name__ == '__main__':
    unittest.main()
