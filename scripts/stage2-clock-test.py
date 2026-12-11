import importlib.util
import pathlib
import json
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('clock', pathlib.Path(__file__).with_name('stage2-clock.py'))
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)


class ClockTests(unittest.TestCase):
    def test_asymmetric_bounds(self):
        samples = [dict(host_before_ns=100,host_after_ns=140,guest=dict(unix_ns=70,monotonic_ns=20)),
                   dict(host_before_ns=200,host_after_ns=210,guest=dict(unix_ns=165,monotonic_ns=115))]
        result=m.bounds(samples)
        self.assertEqual(result['unix_ns'],dict(lower_ns=35,upper_ns=45,midpoint_ns=40,uncertainty_ns=5))
        self.assertEqual(result['monotonic_ns']['midpoint_ns'],90)

    def test_step_rejected(self):
        samples = [dict(host_before_ns=100,host_after_ns=110,guest=dict(unix_ns=50,monotonic_ns=50)),
                   dict(host_before_ns=200,host_after_ns=210,guest=dict(unix_ns=180,monotonic_ns=180))]
        with self.assertRaisesRegex(ValueError,'step/drift'):m.bounds(samples)

    def test_no_samples(self):
        with self.assertRaises(ValueError):m.bounds([])

    def test_clock_precision_is_included(self):
        samples=[dict(host_before_ns=100,host_after_ns=110,host_clock_error_ns=5,
                      guest=dict(unix_ns=50,monotonic_ns=20))]
        self.assertEqual(m.bounds(samples)['unix_ns'],dict(lower_ns=45,upper_ns=65,midpoint_ns=55,uncertainty_ns=10))

    def test_stalled_client_is_bounded_and_failure_saved(self):
        root=pathlib.Path(__file__).resolve().parents[1]/'.debug/tmp/clock-tests'
        root.mkdir(parents=True,exist_ok=True)
        with tempfile.TemporaryDirectory(dir=root) as temp:
            path=pathlib.Path(temp)/'clock.json'
            with self.assertRaises(TimeoutError):
                m.collect([sys.executable,'-c','import time;time.sleep(10)'],path,3,timeout=.2)
            data=json.loads(path.read_text())
            self.assertFalse(data['valid'])
            self.assertIn('deadline',data['error'])
            with self.assertRaises(FileExistsError):
                m.collect([],path,3)


if __name__ == '__main__':unittest.main()
