"""Regression checks: retain worst frames, reject corrupt timelines, do not pool."""
import importlib.util
import json
import pathlib
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location('summary', ROOT/'scripts/stage2-summary.py')
summary = importlib.util.module_from_spec(spec)
spec.loader.exec_module(summary)


class SummaryTests(unittest.TestCase):
    def test_long_frame_and_input_origin_survive(self):
        directory = ROOT/'.debug/tmp/summary-tests'
        directory.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=directory) as temp:
            path = pathlib.Path(temp)/'browser.json'
            data = {'mode': 'kde-virgl', 'utc': 'test', 'workload': 'mixed', 'viewport': {'width': 1920},
                    'validVisibleRun': True, 'webgl': {'pixelPass': True},
                    'frameIntervals': {'samples': [16, 17, 1515]},
                    'frames': [{'measured': False, 'interval': 2000, 'drawMs': 0}]+[
                        {'measured': True, 'interval': v, 'drawMs': 1} for v in [16, 17, 1515]],
                    'inputSamples': [{'source': 'xdotool-XTEST-guest', 'nextRAFCallback': 10, 'eventToRAFMs': 4}]}
            path.write_text(json.dumps(data), encoding='utf-8')
            result = summary.summarize(path)
            self.assertEqual((result['count'], result['p99'], result['max'], result['over1000ms']), (3, 1515, 1515, 1))
            self.assertEqual(result['inputSources'], ['xdotool-XTEST-guest'])
            self.assertEqual(result['eventToRAFCallbackMs'], [4])
            self.assertEqual(result['meanIntervalMs'], (16+17+1515)/3)
            self.assertEqual(result['averageRAFFrequencyHz'], 3000/(16+17+1515))
            data['frames'][-1]['interval'] = 16
            path.write_text(json.dumps(data), encoding='utf-8')
            with self.assertRaisesRegex(ValueError, 'timeline differs'):
                summary.summarize(path)

    def test_nearest_rank_percentile(self):
        self.assertEqual(summary.percentile([50, 10, 20, 30], .5), 20)
        self.assertIsNone(summary.percentile([], .99))


if __name__ == '__main__':
    unittest.main()
