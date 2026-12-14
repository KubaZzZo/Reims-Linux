import importlib.util
import pathlib
import json
import sys
import tempfile
import unittest
import argparse
import hashlib
import random
from unittest import mock
from fractions import Fraction

spec = importlib.util.spec_from_file_location('clock', pathlib.Path(__file__).with_name('stage2-clock.py'))
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
spec = importlib.util.spec_from_file_location('correlate', pathlib.Path(__file__).with_name('stage2-clock-correlate.py'))
c = importlib.util.module_from_spec(spec); spec.loader.exec_module(c)
EVIDENCE_DIR = None


class ClockTests(unittest.TestCase):
    def test_local_raw_counter_and_boot_identity(self):
        counter, info = m.counter_clock()
        before, after = counter(), counter()
        self.assertGreaterEqual(after, before)
        self.assertGreater(info['frequency_hz'], 0)
        self.assertEqual(info, m.counter_clock()[1])
        self.assertTrue(info['boot_id'])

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

    def test_periodic_collection_retains_qpc_when_wall_offsets_fail(self):
        root = pathlib.Path(__file__).resolve().parents[1]/'.debug/tmp/clock-tests'
        root.mkdir(parents=True, exist_ok=True)
        # Local fake transport only. No SSH or VM is started.
        program = ('import sys,json,time; print(json.dumps(dict(boot_id="test-boot")),flush=True); '
                   'exec("for line in sys.stdin:\\n print(json.dumps(dict(unix_ns=time.time_ns(),'
                   'monotonic_ns=time.perf_counter_ns())),flush=True)")')
        with tempfile.TemporaryDirectory(dir=root) as temp:
            path = pathlib.Path(temp)/'clock.json'
            with mock.patch.object(m, 'bounds', side_effect=ValueError('wall step/drift')):
                m.collect([sys.executable, '-u', '-c', program], path, 3, rounds=2, interval=.01)
            data = json.loads(path.read_text())
            self.assertTrue(data['valid'])
            self.assertIn('offsets_error', data)
            self.assertEqual([s['batch'] for s in data['samples']], [0, 0, 0, 1, 1, 1])
            result = c.analyze([('local', data)], drift_ppm=100000)
            self.assertEqual(result['groups'][0]['sample_count'], 6)

    def test_periodic_wait_obeys_total_deadline(self):
        root = pathlib.Path(__file__).resolve().parents[1]/'.debug/tmp/clock-tests'
        root.mkdir(parents=True, exist_ok=True)
        program = ('import sys,json,time; print(json.dumps(dict(boot_id="test-boot")),flush=True); '
                   'exec("for line in sys.stdin:\\n print(json.dumps(dict(unix_ns=time.time_ns(),'
                   'monotonic_ns=time.perf_counter_ns())),flush=True)")')
        with tempfile.TemporaryDirectory(dir=root) as temp:
            path = pathlib.Path(temp)/'partial.json'
            with self.assertRaises(TimeoutError):
                m.collect([sys.executable, '-u', '-c', program], path, 1,
                          timeout=.5, rounds=2, interval=10)
            data = json.loads(path.read_text())
            self.assertFalse(data['valid'])
            self.assertEqual(len(data['samples']), 1)
            self.assertIn('deadline', data['error'])

    def test_invalid_collection_arguments_do_not_create_output(self):
        for keyword in (dict(interval=float('nan')), dict(timeout=float('inf')), dict(rounds=0)):
            with self.assertRaises(ValueError):
                m.collect([], pathlib.Path('should-not-exist.json'), 1, **keyword)


def legacy(samples, boot='guest'):
    return dict(schema=1, valid=True, boot_id=boot, samples=[
        dict(host_perf_before_ns=lo, host_perf_after_ns=hi,
             host_before_ns=10**18+lo, host_after_ns=10**18+hi,
             guest=dict(monotonic_ns=g, unix_ns=2*10**18+g))
        for g, lo, hi in samples])


class CorrelationTests(unittest.TestCase):
    def rows(self, samples):
        return c.anchors(legacy(samples), 'test', 'host-boot')

    def test_asymmetric_multiple_points_bound_true_event(self):
        rows = self.rows([(0, 100, 200), (1000, 1130, 1140), (2000, 2100, 2150)])
        result = c.correlate(rows, 1500, 0)
        self.assertEqual((result['lower_ns'], result['upper_ns']), (1629, 1641))
        self.assertGreaterEqual(result['uncertainty_ns'], 6)

    def test_drift_cones_expand_with_distance(self):
        rows = self.rows([(0, 100, 100), (1_000_000, 1_001_100, 1_001_100)])
        self.assertGreater(c.minimum_drift(rows), 990)
        with self.assertRaisesRegex(ValueError, 'inconsistent'):
            c.correlate(rows, 500000, 900)
        result = c.correlate(rows, 500000, 2000)
        self.assertLessEqual(result['lower_ns'], 500600)
        self.assertGreaterEqual(result['upper_ns'], 500600)
        self.assertGreater(result['uncertainty_ns'], 400)

    def test_wall_jump_does_not_move_monotonic_association(self):
        data = legacy([(0, 100, 110), (1_000_000_000, 1_000_000_100, 1_000_000_110)])
        before = c.analyze([('test', data)], 'host', 0, 500000000)
        data['samples'][1]['guest']['unix_ns'] += 1_000_000_000
        data['samples'][1]['host_before_ns'] -= 2_000_000_000
        after = c.analyze([('test', data)], 'host', 0, 500000000)
        self.assertEqual(before['groups'][0]['event'], after['groups'][0]['event'])
        self.assertEqual(after['groups'][0]['wall_discontinuities'][0]['clock'], 'guest_wall')

    def test_reboots_partition_and_query_refused(self):
        docs = [('a', legacy([(0, 100, 110)], 'boot-a')),
                ('b', legacy([(0, 200, 210)], 'boot-b'))]
        self.assertEqual(len(c.analyze(docs, 'host')['groups']), 2)
        with self.assertRaisesRegex(ValueError, 'one boot group'):
            c.analyze(docs, 'host', 100, 0)

    def test_no_silent_legacy_epoch_or_extrapolation(self):
        data = legacy([(0, 100, 110), (100, 200, 210)])
        with self.assertRaisesRegex(ValueError, 'legacy_host_epoch'):
            c.analyze([('a', data)])
        with self.assertRaisesRegex(ValueError, 'extrapolation'):
            c.correlate(self.rows([(0, 100, 110)]), 1, 10)
        with self.assertRaisesRegex(ValueError, 'requires explicit drift'):
            c.analyze([('a', data)], 'host', guest_ns=50)

    def test_exact_integer_conversion_large_qpc_and_boot_partition(self):
        tick = 2**57+7
        data = legacy([(100, 0, 0)])
        data.update(schema=2, host_counter=dict(kind='qpc', frequency_hz=3_000_001,
                                               host='windows', boot_id='host-a'))
        data['samples'][0].update(host_counter_before_tick=tick, host_counter_after_tick=tick+3,
                                  host_wall_before_tick=tick-3, host_wall_before_end_tick=tick-2)
        rows = c.anchors(data, 'raw')
        result = c.correlate(rows, 100, 0)
        self.assertEqual(result['host_qpc_tick_bounds']['lower_tick'], tick-1)
        self.assertEqual(result['host_qpc_tick_bounds']['upper_tick'], tick+4)
        self.assertEqual(rows[0]['lower'], Fraction((tick-1)*10**9, 3_000_001))
        other = json.loads(json.dumps(data))
        other['host_counter']['boot_id'] = 'host-b'
        self.assertEqual(len(c.analyze([('a', data), ('b', other)])['groups']), 2)

    def test_invalid_failed_and_regressed_samples_rejected(self):
        data = legacy([(0, 20, 10)])
        with self.assertRaisesRegex(ValueError, 'regressed'):
            c.analyze([('a', data)], 'host')
        data['valid'] = False
        with self.assertRaisesRegex(ValueError, 'invalid/incomplete'):
            c.analyze([('a', data)], 'host')
        with self.assertRaisesRegex(ValueError, 'regressed'):
            c.analyze([('a', legacy([(10, 0, 1), (5, 100, 101)]))], 'host')

    def test_simultaneous_inconsistent_samples_and_invalid_drift(self):
        rows = self.rows([(0, 100, 110), (0, 200, 210)])
        with self.assertRaisesRegex(ValueError, 'simultaneous'):
            c.minimum_drift(rows)
        for ppm in (-1, 1000000):
            with self.assertRaises(ValueError):
                c.correlate(self.rows([(0, 100, 110)]), 0, ppm)

    def test_continuous_error_ceiling_includes_gap_drift(self):
        data = legacy([(0, 100, 110), (1_000_000_000, 1_000_000_100, 1_000_000_110)])
        result = c.analyze([('a', data)], 'host', 100)
        self.assertEqual(result['groups'][0]['continuous_uncertainty_ceiling_ns'], 50006)

    def cone_rows(self, samples):
        rows = self.rows([(g, g+100, g+100) for g, _, _ in samples])
        for row, (g, lo, hi) in zip(rows, samples):
            row.update(lower=Fraction(g+lo), upper=Fraction(g+hi))
        return rows

    def exhaustive_envelope_maximum(self, rows, ppm):
        # Independent small-input oracle. Enumerate every cone branch pair's
        # intersection, including inactive branches, then evaluate all anchors.
        rate = Fraction(str(ppm))/1_000_000
        start = min(r['guest_ns'] for r in rows)
        end = max(r['guest_ns'] for r in rows)
        points = {Fraction(start), Fraction(end)}
        lines = []
        for row in rows:
            g = row['guest_ns']
            points.add(Fraction(g))
            for value in (row['lower']-g, row['upper']-g):
                for slope in (-rate, rate):
                    lines.append((slope, value-slope*g))
        for a, intercept_a in lines:
            for b, intercept_b in lines:
                if a != b:
                    point = (intercept_b-intercept_a)/(a-b)
                    if start <= point <= end:
                        points.add(point)
        def halfwidth(point):
            lo = max(r['lower']-r['guest_ns']-rate*abs(point-r['guest_ns']) for r in rows)
            hi = min(r['upper']-r['guest_ns']+rate*abs(point-r['guest_ns']) for r in rows)
            return (hi-lo)/2
        return max(halfwidth(point) for point in points)

    def test_continuous_fractional_interior_extremum(self):
        rows = self.cone_rows([(0, -1, 1), (11, -2, 2)])
        halfwidth, location = c.continuous_uncertainty(rows, 250000)
        self.assertEqual(halfwidth, Fraction(23, 8))
        self.assertEqual(location, Fraction(15, 2))
        self.assertNotEqual(location, Fraction(11, 2))

    def test_continuous_all_anchors_tighten_wide_samples(self):
        rows = self.cone_rows([(0, -1000, 1000), (10, -1, 1),
                               (20, -1000, 1000), (30, -1, 1)])
        halfwidth, location = c.continuous_uncertainty(rows, 100000)
        self.assertEqual(halfwidth, 2)
        self.assertEqual(location, 0)
        self.assertLess(halfwidth, 1000)

    def test_continuous_duplicates_single_and_zero_drift(self):
        for samples, ppm, expected in (
                ([(0, -3, 5)], 0, 4),
                ([(0, -3, 5), (0, -1, 1)], 100, 1),
                ([(0, -100, 100), (10, -1, 1), (20, -5, 5)], 0, 1)):
            rows = self.cone_rows(samples)
            self.assertEqual(c.continuous_uncertainty(rows, ppm)[0], expected)

    def test_continuous_rejects_invalid_drift_or_mixed_boots(self):
        rows = self.rows([(0, 100, 100), (1_000_000, 1_001_100, 1_001_100)])
        for ppm in (-1, 900, 1000000):
            with self.assertRaises(ValueError):
                c.continuous_uncertainty(rows, ppm)
        rows[1]['guest_boot_id'] = 'other'
        with self.assertRaisesRegex(ValueError, 'across'):
            c.continuous_uncertainty(rows, 2000)
        with self.assertRaisesRegex(ValueError, 'no clock samples'):
            c.continuous_uncertainty([], 0)

    def test_continuous_envelope_matches_exhaustive_branch_oracle(self):
        rng = random.Random(60208)
        for _ in range(50):
            # Every interval contains zero offset, hence the drift is feasible.
            samples = [(rng.randrange(40), -rng.randrange(1, 40), rng.randrange(1, 40))
                       for _ in range(rng.randrange(1, 8))]
            rows = self.cone_rows(samples)
            ppm = rng.choice([0, 100, 100000, 250000, Fraction(1_000_000, 3)])
            actual, _ = c.continuous_uncertainty(rows, ppm)
            self.assertEqual(actual, self.exhaustive_envelope_maximum(rows, ppm))
            self.assertEqual(actual, c.continuous_uncertainty(list(reversed(rows)), ppm)[0])

    def test_continuous_serialization_and_wall_independence(self):
        data = legacy([(0, 100, 102), (11, 110, 114)])
        before = c.analyze([('test', data)], 'host', 250000)['groups'][0]
        for sample in data['samples']:
            sample['guest']['unix_ns'] *= 1234567
            sample['host_before_ns'] *= -7654321
        after = c.analyze([('test', data)], 'host', 250000)['groups'][0]
        for key in ('continuous_uncertainty_ceiling_ns', 'continuous_uncertainty_exact_ns',
                    'continuous_uncertainty_guest_ns'):
            self.assertEqual(before[key], after[key])
        exact = before['continuous_uncertainty_exact_ns']
        self.assertEqual(Fraction(exact['numerator'], exact['denominator']), Fraction(31, 8))
        self.assertEqual(before['continuous_uncertainty_ceiling_ns'], 4)

    def test_continuous_asymmetric_drifting_offsets_and_fractional_qpc(self):
        rng = random.Random(60209)
        origin = Fraction((2**57+7)*10**9, 3_000_001)
        for _ in range(20):
            samples = [(g, origin+Fraction(g, 10)-rng.randrange(1, 10),
                        origin+Fraction(g, 10)+rng.randrange(1, 20))
                       for g in sorted(rng.sample(range(50), 5))]
            rows = self.cone_rows(samples)
            actual, _ = c.continuous_uncertainty(rows, 200000)
            self.assertEqual(actual, self.exhaustive_envelope_maximum(rows, 200000))

    def test_host_wall_jump_reported_with_raw_brackets(self):
        data = legacy([(0, 100, 110), (1000, 1100, 1110)])
        data.update(schema=2, host_counter=dict(kind='qpc', frequency_hz=10**9,
                                               host='windows', boot_id='host'))
        for sample in data['samples']:
            tick = sample['host_perf_before_ns']
            sample.update(host_counter_before_tick=tick,
                          host_counter_after_tick=sample['host_perf_after_ns'],
                          host_wall_before_tick=tick-2, host_wall_before_end_tick=tick-1)
        data['samples'][1]['host_before_ns'] += 10**9
        result = c.analyze([('raw', data)], drift_ppm=0, guest_ns=500)
        self.assertEqual(result['groups'][0]['wall_discontinuities'][0]['clock'], 'host_wall')
        self.assertEqual(result['groups'][0]['event']['midpoint_ns'], 605)

    def test_linear_drift_truth_stays_in_exact_cones(self):
        samples = [(g, g+10000+g//10000-20, g+10000+g//10000+80)
                   for g in range(0, 1_000_000_001, 100_000_000)]
        rows = self.rows(samples)
        for g in range(0, 1_000_000_001, 17_000_000):
            truth = Fraction(g)+10000+Fraction(g, 10000)
            bound = c.correlate(rows, g, 100)
            self.assertLessEqual(bound['lower_ns'], truth)
            self.assertGreaterEqual(bound['upper_ns'], truth)


class HistoricalEvidenceTests(unittest.TestCase):
    def test_original_r3_analysis_reproduced_without_rewriting_evidence(self):
        if EVIDENCE_DIR is None:
            self.skipTest('pass --evidence-dir to validate local historical evidence')
        paths = [EVIDENCE_DIR/'clock-before.json', *sorted(EVIDENCE_DIR.glob('clock-periodic-*.json')),
                 EVIDENCE_DIR/'clock-after.json']
        evidence_paths = paths + [EVIDENCE_DIR/'clock-analysis.json']
        def fingerprints():
            return {str(p): hashlib.sha256(p.read_bytes()).hexdigest() for p in evidence_paths}
        original_hashes = fingerprints()
        self.addCleanup(lambda: self.assertEqual(fingerprints(), original_hashes))
        docs = [(p.name, json.loads(p.read_text())) for p in paths]
        previous = json.loads((EVIDENCE_DIR/'clock-analysis.json').read_text())
        group = c.analyze(docs, 'explicit-r3-host-boot')['groups'][0]
        self.assertEqual(group['sample_count'], 215)
        self.assertEqual(group['collection_count'], len(previous['anchors']))
        self.assertAlmostEqual(group['narrowest_exchange_offset_range_ns']/1e6,
                               previous['qpc_minus_mono_offset_range_ms'], places=6)
        for source, document in docs:
            rows = c.anchors(document, source, 'explicit-r3-host-boot')
            narrowest = min(rows, key=lambda r: r['upper']-r['lower'])
            old = next(a for a in previous['anchors'] if a['file'] == source)
            self.assertEqual((narrowest['lower']+narrowest['upper'])/2, old['host_qpc_ns'])
            self.assertEqual((narrowest['upper']-narrowest['lower'])/2-1, old['halfwidth_ns'])
        self.assertGreater(group['minimum_required_drift_ppm'], 4260)
        self.assertLess(group['minimum_required_drift_ppm'], 4261)
        jumps = group['wall_discontinuities']
        self.assertEqual(len(jumps), 1)
        self.assertEqual(jumps[0]['apparent_offset_change_ns'], 830139829)
        failed = c.analyze(docs, 'explicit-r3-host-boot', 1000)['groups'][0]
        self.assertFalse(failed['drift_bound_consistent'])
        self.assertNotIn('continuous_uncertainty_ceiling_ns', failed)
        self.assertNotIn('continuous_uncertainty_exact_ns', failed)
        accepted = c.analyze(docs, 'explicit-r3-host-boot', 5000)['groups'][0]
        self.assertTrue(accepted['drift_bound_consistent'])
        rows = [row for source, doc in docs
                for row in c.anchors(doc, source, 'explicit-r3-host-boot')]
        exact = accepted['continuous_uncertainty_exact_ns']
        width = Fraction(exact['numerator'], exact['denominator'])
        where = accepted['continuous_uncertainty_guest_ns']
        guest = Fraction(where['numerator'], where['denominator'])
        rate = Fraction(5000, 1_000_000)
        lower = max(r['lower']-r['guest_ns']-rate*abs(guest-r['guest_ns']) for r in rows)
        upper = min(r['upper']-r['guest_ns']+rate*abs(guest-r['guest_ns']) for r in rows)
        self.assertEqual(width, (upper-lower)/2)
        ordered = sorted(rows, key=lambda r: r['guest_ns'])
        old_ceiling = max(r['upper']-r['lower'] for r in rows)/2 + rate*max(
            b['guest_ns']-a['guest_ns'] for a, b in zip(ordered, ordered[1:]))/2
        self.assertLessEqual(width, old_ceiling)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(add_help=False)
    parser.add_argument('--evidence-dir', type=pathlib.Path)
    options, remaining = parser.parse_known_args()
    EVIDENCE_DIR = options.evidence_dir
    unittest.main(argv=[sys.argv[0], *remaining])
