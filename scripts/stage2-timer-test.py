import importlib.util
import json
import os
import pathlib
import sys
import tempfile
import unittest


sys.dont_write_bytecode = True
LIVE = '--live' in sys.argv
if LIVE:
    sys.argv.remove('--live')

SPEC = importlib.util.spec_from_file_location(
    'stage2_timer', pathlib.Path(__file__).with_name('stage2-timer.py'))
m = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(m)

ROOT = pathlib.Path(__file__).resolve().parents[1] / '.debug' / 'tmp' / 'stage2-timer-tests'
ROOT.mkdir(parents=True, exist_ok=True)
REQUIRED = {'kind', 'qpc_begin', 'qpc_end', 'qpc_hz', 'pid', 'tid', 'host_boot_id'}


class FakeBackend:
    def __init__(self, hz=10_000_000, fail_identity_at=None, wake_errors=None,
                 window_errors=None, windows=None, completed_delta=0):
        self.qpc_hz = hz
        self.host_boot_id = 'host-boot-A'
        self.tick = 1000
        self.thread_id = 77
        self.identity_calls = 0
        self.fail_identity_at = fail_identity_at
        self.wake_errors = list(wake_errors or [0, 100, -50, 250])
        self.window_errors = list(window_errors or [])
        self.window_rows = list(windows if windows is not None else [
            dict(hwnd=10, pid=42, title='test vm', class_name='SDL_app',
                 visible=True, minimized=False, foreground=True, hung=False,
                 cloaked=False),
        ])
        self.completed_delta = completed_delta
        self.wake_calls = 0
        self.sleep_calls = []

    def qpc(self):
        return self.tick

    def current_thread_id(self):
        return self.thread_id

    def process_identity(self):
        self.identity_calls += 1
        if (self.fail_identity_at is not None and
                self.identity_calls >= self.fail_identity_at):
            raise m.ProcessIdentityError('simulated process exit')
        return dict(
            pid=42,
            executable=r'C:\QEMU\qemu-system-x86_64.exe',
            created_100ns=123456789,
            alive=True,
            identity_matches=True,
        )

    def query_timer_resolution(self):
        return dict(
            status='0x00000000',
            minimum_100ns=156250,
            maximum_100ns=5000,
            current_100ns=156250,
            current_ns=15_625_000,
        )

    def query_system_time_adjustment(self):
        return dict(
            time_adjustment_100ns=156250,
            time_increment_100ns=156250,
            disabled=False,
            time_increment_ns=15_625_000,
        )

    def measure_periodic_wakes(self, period_ms, count):
        self.wake_calls += 1
        start = self.tick
        period_ticks = period_ms * self.qpc_hz // 1000
        wakes = []
        for index in range(1, count + 1):
            error = self.wake_errors[(self.wake_calls + index - 2) % len(self.wake_errors)]
            wakes.append(dict(
                index=index,
                qpc=start + index * period_ticks,
                scheduled_ns=index * period_ms * 1_000_000,
                error_ns=error,
            ))
        self.tick = start + count * period_ticks
        return dict(
            mode='high-resolution',
            period_ms=period_ms,
            requested_count=count,
            completed_count=count + self.completed_delta,
            set_qpc_begin=start,
            set_qpc_end=start,
            wakes=wakes,
        )

    def windows(self, pid):
        return dict(windows=self.window_rows, errors=self.window_errors)

    def sleeper(self, seconds):
        self.sleep_calls.append(seconds)
        self.tick += round(seconds * self.qpc_hz)


class TimerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=ROOT)
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)

    def read_jsonl(self, path):
        return [json.loads(line) for line in
                path.read_text(encoding='utf-8').splitlines() if line]

    def test_collection_writes_samples_and_complete_summary(self):
        backend = FakeBackend()
        output = self.root / 'host' / 'timer.jsonl'
        summary = m.collect(
            backend, 42, 0.25, output, interval=0.1,
            wake_period_ms=10, wake_count=4, sleeper=backend.sleeper)
        self.assertTrue(summary['complete'])
        self.assertTrue(summary['identity_stable'])
        self.assertEqual(summary['sample_count'], 2)
        self.assertEqual(summary['observed_ns'], 250_000_000)
        self.assertEqual(summary['periodic_wake']['total_completed'], 8)
        self.assertEqual(summary['errors'], [])
        rows = self.read_jsonl(output)
        samples = [row for row in rows if row['kind'] == 'timer_sample']
        self.assertEqual(len(samples), 2)
        self.assertEqual(rows[-1]['kind'], 'timer_summary')
        self.assertEqual([row['sequence'] for row in samples], [0, 1])
        for row in rows:
            self.assertTrue(REQUIRED.issubset(row), row)
            self.assertEqual(row['pid'], 42)
            self.assertEqual(row['tid'], 77)
            self.assertEqual(row['sampler_pid'], os.getpid())
            self.assertEqual(row['sampler_tid'], 77)
            self.assertEqual(row['tid_role'], 'sampler')
            self.assertEqual(row['qpc_hz'], 10_000_000)
            self.assertEqual(row['host_boot_id'], 'host-boot-A')
        sample = samples[0]
        self.assertTrue(sample['valid'])
        self.assertEqual(sample['timer_resolution']['current_100ns'], 156250)
        self.assertEqual(sample['system_time_adjustment']['time_increment_ns'],
                         15_625_000)
        self.assertEqual(sample['process']['created_100ns'], 123456789)
        self.assertTrue(sample['process']['identity_matches'])
        self.assertEqual(sample['window_count'], 1)
        self.assertEqual(sample['visible_window_count'], 1)
        self.assertEqual(sample['windows'][0]['title'], 'test vm')
        wakes = sample['periodic_wake']
        self.assertEqual(wakes['completed_count'], 4)
        self.assertEqual(len(wakes['wakes']), 4)
        self.assertEqual(wakes['error_summary_ns']['count'], 4)
        self.assertEqual(wakes['error_summary_ns']['max_abs_ns'], 250)
        before = output.read_bytes()
        with self.assertRaises(FileExistsError):
            m.collect(backend, 42, 0.01, output, interval=0.01,
                      sleeper=backend.sleeper)
        self.assertEqual(output.read_bytes(), before)

    def test_identity_loss_writes_error_without_complete_summary(self):
        backend = FakeBackend(fail_identity_at=3)
        output = self.root / 'identity-loss.jsonl'
        with self.assertRaises(m.ProcessIdentityError):
            m.collect(
                backend, 42, 0.5, output, interval=0.1,
                wake_period_ms=10, wake_count=1, sleeper=backend.sleeper)
        rows = self.read_jsonl(output)
        self.assertEqual([row['kind'] for row in rows], ['timer_sample', 'timer_error'])
        self.assertFalse(rows[-1]['valid'])
        self.assertFalse(rows[-1]['complete'])
        self.assertEqual(rows[-1]['sampler_pid'], os.getpid())
        self.assertEqual(rows[-1]['sampler_tid'], 77)
        self.assertEqual(rows[-1]['tid'], 77)
        self.assertIn('simulated process exit', rows[-1]['error'])
        self.assertNotIn('timer_summary', [row['kind'] for row in rows])

    def test_missing_window_data_marks_summary_incomplete(self):
        backend = FakeBackend(
            window_errors=['hwnd 10: DwmGetWindowAttribute 0x80070005'])
        output = self.root / 'window-error.jsonl'
        summary = m.collect(
            backend, 42, 0.05, output, interval=0.1,
            wake_period_ms=10, wake_count=1, sleeper=backend.sleeper)
        self.assertFalse(summary['complete'])
        self.assertTrue(summary['errors'])
        rows = self.read_jsonl(output)
        sample = next(row for row in rows if row['kind'] == 'timer_sample')
        self.assertFalse(sample['valid'])
        self.assertTrue(sample['window_errors'])

    def test_short_wake_result_and_invalid_arguments_never_pass(self):
        backend = FakeBackend(completed_delta=-1)
        output = self.root / 'short-wake.jsonl'
        with self.assertRaisesRegex(ValueError, 'periodic wake count mismatch'):
            m.collect(
                backend, 42, 0.05, output, interval=0.1,
                wake_period_ms=1, wake_count=1, sleeper=backend.sleeper)
        rows = self.read_jsonl(output)
        self.assertFalse(any(row['kind'] == 'timer_summary' for row in rows))
        self.assertEqual(rows[-1]['kind'], 'timer_error')

        invalid_cases = [
            dict(seconds=0, interval=1.0, wake_period_ms=10, wake_count=1),
            dict(seconds=1, interval=float('nan'), wake_period_ms=10, wake_count=1),
            dict(seconds=1, interval=1.0, wake_period_ms=0, wake_count=1),
            dict(seconds=1, interval=1.0, wake_period_ms=10, wake_count=0),
            dict(seconds=1000, interval=0.001, wake_period_ms=1, wake_count=1),
        ]
        for index, case in enumerate(invalid_cases):
            path = self.root / f'invalid-{index}.jsonl'
            with self.assertRaises(ValueError):
                m.collect(
                    FakeBackend(), 42, case['seconds'], path,
                    interval=case['interval'],
                    wake_period_ms=case['wake_period_ms'],
                    wake_count=case['wake_count'],
                    sleeper=lambda seconds: None)
            self.assertFalse(path.exists())

    def test_pid_reuse_between_samples_or_before_summary_is_rejected(self):
        class ReusedPid(FakeBackend):
            def process_identity(self):
                identity = super().process_identity()
                if self.identity_calls >= 3:
                    identity['created_100ns'] += 1
                return identity

        for seconds in (0.01, 0.25):
            backend = ReusedPid()
            output = self.root / f'reuse-{seconds}.jsonl'
            with self.assertRaisesRegex(m.ProcessIdentityError, 'identity changed'):
                m.collect(backend, 42, seconds, output, interval=0.1,
                          sleeper=backend.sleeper)
            self.assertEqual(self.read_jsonl(output)[-1]['kind'], 'timer_error')
        with self.assertRaisesRegex(ValueError, 'DWORD'):
            m.collect(FakeBackend(), 2**32 + 42, 0.01, self.root / 'overflow')

    def test_unknown_window_state_and_wrong_owner_never_pass(self):
        backend = FakeBackend()
        backend.window_rows[0]['cloaked'] = None
        result = m.collect(backend, 42, 0.01, self.root / 'unknown.jsonl')
        self.assertFalse(result['complete'])
        self.assertIn('missing cloaked', result['errors'][0])
        backend.window_rows[0]['pid'] = 99
        with self.assertRaisesRegex(m.ProcessIdentityError, 'window identity'):
            m.collect(backend, 42, 0.01, self.root / 'wrong-owner.jsonl')

    def test_regressed_first_wake_and_bad_resolution_are_rejected(self):
        class Regressed(FakeBackend):
            def measure_periodic_wakes(self, period_ms, count):
                result = super().measure_periodic_wakes(period_ms, count)
                result['wakes'][0]['qpc'] = result['set_qpc_end'] - 1
                return result

        with self.assertRaisesRegex(ValueError, 'QPC regressed'):
            m.collect(Regressed(), 42, 0.01, self.root / 'regressed.jsonl')
        for overrides in (dict(current_ns=1), dict(minimum_100ns=0),
                          dict(status='0xc0000001')):
            with self.assertRaises(ValueError):
                m.validate_timer_resolution(FakeBackend().query_timer_resolution() | overrides)

    def test_periodic_wakes_use_arming_midpoint_and_signed_qpc_error(self):
        class TimerCalls:
            def SetWaitableTimer(self, handle, due, period, *args):
                self.period = period
                return True

            def WaitForSingleObject(self, handle, timeout):
                return m.WAIT_OBJECT_0

            def CancelWaitableTimer(self, handle):
                self.cancelled = True
                return True

        backend = object.__new__(m.LiveWindows)
        backend.kernel32 = TimerCalls()
        backend.timer_handle = 1
        backend.qpc_hz = 10_000_000
        backend._qpc = iter([1000, 1003, 11_002, 21_000]).__next__
        result = backend.measure_periodic_wakes(1, 2)
        self.assertEqual(backend.kernel32.period, 1)
        self.assertTrue(backend.kernel32.cancelled)
        self.assertEqual(m.validate_wake_result(result, 1, 2), [50, -150])

    def test_error_statistics_are_deterministic(self):
        stats = m.wake_error_stats([-100, 0, 50, 200, 200])
        self.assertEqual(stats['count'], 5)
        self.assertEqual(stats['min_ns'], -100)
        self.assertEqual(stats['max_ns'], 200)
        self.assertEqual(stats['max_abs_ns'], 200)
        self.assertEqual(stats['p50_abs_ns'], 100)
        self.assertEqual(stats['p95_abs_ns'], 200)
        self.assertEqual(stats['mean_abs_ns'], 110)
        self.assertEqual(m.wake_error_stats([]), dict(count=0))

    @unittest.skipUnless(
        LIVE and os.name == 'nt',
        'pass --live for a short read-only Windows API check')
    def test_live_read_only_sampler_on_current_process(self):
        output = self.root / 'live.jsonl'
        pid = os.getpid()
        with m.LiveWindows(pid) as backend:
            summary = m.collect(
                backend, pid, 0.08, output, interval=0.04,
                wake_period_ms=1, wake_count=2)
        self.assertTrue(summary['complete'], summary)
        rows = self.read_jsonl(output)
        samples = [row for row in rows if row['kind'] == 'timer_sample']
        self.assertGreaterEqual(len(samples), 1)
        self.assertTrue(all(REQUIRED.issubset(row) for row in rows))
        self.assertTrue(all(row['sampler_tid'] > 0 for row in rows))
        self.assertEqual(samples[0]['sampler_pid'], os.getpid())
        self.assertEqual(samples[0]['tid'], samples[0]['sampler_tid'])
        self.assertGreater(samples[0]['timer_resolution']['maximum_100ns'], 0)
        self.assertEqual(samples[0]['periodic_wake']['completed_count'], 2)
        self.assertEqual(samples[0]['process']['pid'], pid)


if __name__ == '__main__':
    unittest.main()
