"""Exercise real trial exception paths without a VM, desktop or subprocess."""
import importlib.util
import json
import pathlib
import subprocess
import sys
import tempfile
import types
import unittest
from urllib.parse import parse_qs, urlsplit
from unittest.mock import Mock, patch

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('repeat', ROOT/'scripts/stage2-repeat.py')
repeat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(repeat)


class CleanupTests(unittest.TestCase):
    def test_result_exists_then_screenshot_raises_closes_own_browser(self):
        self.run_failed_trial(close_timeout=False)

    def test_browser_close_timeout_still_releases_server_and_logs(self):
        self.run_failed_trial(close_timeout=True)

    def run_failed_trial(self, close_timeout):
        base = ROOT/'.debug/tmp/repeat-tests'
        base.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=base) as tmp:
            home = pathlib.Path(tmp)
            (home/'snap/firefox/common').mkdir(parents=True)
            args = types.SimpleNamespace(output=home/'results', desktop='plasmashell',
                                         label='test', repeats=3, port=8800)
            server, browser = Mock(), Mock(pid=54321)
            server.poll.return_value = browser.poll.return_value = None
            if close_timeout:
                browser.wait.side_effect = subprocess.TimeoutExpired('firefox', 30)
            logs = []

            def spawn(argv, **kwargs):
                logs.append(kwargs['stdout'])
                if argv[0] == 'python3':
                    self.assertNotIn('--anchors', argv)
                    pathlib.Path(argv[argv.index('--output')+1]).write_text(json.dumps({
                        'frameIntervals': {}, 'validVisibleRun': True, 'webgl': {'pixelPass': True}}))
                    return server
                self.assertNotIn('anchors=', argv[-1])
                return browser

            calls = []
            read_text = pathlib.Path.read_text
            def read(path, *args, **kwargs):
                if path.as_posix().endswith('/proc/sys/kernel/random/boot_id'):
                    return 'synthetic-boot-id'
                return read_text(path, *args, **kwargs)
            def command(argv, env, timeout=15):
                calls.append(argv)
                if argv[0] == 'gnome-screenshot':
                    raise subprocess.TimeoutExpired(argv, timeout)
                return {'command': argv, 'code': 0, 'stdout': '123\n', 'stderr': ''}

            with patch.object(repeat, 'desktop_environment', return_value={}), \
                 patch.object(repeat, 'command', side_effect=command), \
                 patch.object(repeat.pathlib.Path, 'home', return_value=home), \
                 patch.object(repeat.pathlib.Path, 'read_text', read), \
                 patch.object(repeat.subprocess, 'Popen', side_effect=spawn), \
                 patch.object(repeat.threading, 'Thread') as thread, \
                 patch.object(repeat.time, 'sleep'):
                with self.assertRaises(subprocess.TimeoutExpired) as error:
                    repeat.run(args)
            self.assertEqual(error.exception.cmd, 'firefox' if close_timeout else ['gnome-screenshot', '-f', str(args.output/'01-mixed/browser.png')])
            self.assertIn(['xdotool', 'search', '--onlyvisible', '--pid', '54321'], calls)
            self.assertIn(['xdotool', 'windowclose', '123'], calls)
            browser.wait.assert_called_once_with(timeout=30)
            server.terminate.assert_called_once()
            thread.return_value.join.assert_called_once_with(timeout=2)
            self.assertTrue(all(log.closed for log in logs))
            browser.terminate.assert_not_called()
            browser.kill.assert_not_called()


class AnchorTests(unittest.TestCase):
    def setUp(self):
        self.home = pathlib.Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.path = self.home / 'browser-anchors.jsonl'
        self.rows = [dict(sequence=i, pageId='page', guestBootId='boot',
                          phase=('before-warmup', 'measuring', 'after-measurement')[i // 3],
                          guestReceiveMonotonicNs=str(i*10), guestSendMonotonicNs=str(i*10+1))
                     for i in range(9)]
        self.context = dict(label='sample', boot_id='boot')
        self.result = dict(mode='sample', workload='mixed', validVisibleRun=True, visibility='visible',
                           inputSamples=[dict(key=k) for k in 'abcde'],
                           browserGuestAnchors=dict(valid=True, errors=[], pageId='page',
                                                    guestBootId='boot', samples=self.rows))

    def test_wait_for_complete_measuring_line_and_reject_mismatch(self):
        self.assertIsNone(repeat.first_measuring_anchor(self.path, 'boot'))
        prefix = ''.join(json.dumps(row)+'\n' for row in self.rows[:3])
        self.path.write_text(prefix + json.dumps(self.rows[3]))
        self.assertIsNone(repeat.first_measuring_anchor(self.path, 'boot'))
        self.path.write_text(prefix + json.dumps(self.rows[3]) + '\n')
        self.assertEqual(repeat.first_measuring_anchor(self.path, 'boot'), self.rows[3])
        for change in (dict(pageId='other'), dict(guestBootId='other'), dict(sequence=True),
                       dict(phase='after-measurement'), dict(guestReceiveMonotonicNs='9')):
            with self.subTest(change=change):
                self.path.write_text(prefix + json.dumps(dict(self.rows[3], **change)) + '\n')
                with self.assertRaises(RuntimeError):
                    repeat.first_measuring_anchor(self.path, 'boot')

    def test_injection_failure_is_recorded_once(self):
        with patch.object(repeat, 'command', side_effect=[{'code': 0}, {'code': 1}]) as command:
            with self.assertRaisesRegex(RuntimeError, 'not be retried'):
                repeat.inject_once(self.home, {}, {}, '123', self.rows[3], 1)
            self.assertEqual(command.call_count, 2)
        record = json.loads((self.home/'input-injection.json').read_bytes())
        self.assertFalse(record['sent'])
        self.assertEqual(record['attempts'], 1)
        self.assertEqual(record['measuringAnchor'], self.rows[3])

    def test_reject_missing_or_wrong_page_evidence(self):
        check = repeat.validate_anchored_result
        anchor = self.rows[3].copy()
        check(self.result, self.context, anchor, True)
        for change in (dict(inputSamples=[]), dict(mode='another'), dict(validVisibleRun=False),
                       dict(browserGuestAnchors=None)):
            with self.assertRaises(RuntimeError):
                check(dict(self.result, **change), self.context, anchor, True)
        with self.assertRaises(RuntimeError):
            check(self.result, self.context, anchor, False)
        self.rows[-1]['guestBootId'] = 'another'
        with self.assertRaises(RuntimeError):
            check(self.result, self.context, anchor, True)

    def test_existing_directory_and_label_escape_rejected_before_desktop(self):
        with patch.object(repeat, 'desktop_environment') as desktop:
            with self.assertRaises(FileExistsError):
                repeat.run(types.SimpleNamespace(output=self.home, label='existing'))
            with self.assertRaises(ValueError):
                repeat.run(types.SimpleNamespace(output=self.home/'new', label='../other'))
            desktop.assert_not_called()

    def test_run_forwards_flags_and_injects_only_after_log(self):
        (self.home/'snap/firefox/common').mkdir(parents=True)
        args = types.SimpleNamespace(output=self.home/'results', desktop='plasmashell',
                                     label='sample&anchors=0', repeats=1, port=8800, anchors=True)
        trial = args.output/'01-mixed'
        server, browser = Mock(), Mock(pid=123)
        server.poll.return_value = browser.poll.return_value = None
        def spawn(argv, **kwargs):
            if argv[0] == 'python3':
                self.assertIn('--anchors', argv)
                return server
            query = parse_qs(urlsplit(argv[-1]).query)
            self.assertEqual(query['anchors'], ['1'])
            self.assertEqual(query['mode'], [args.label])
            return browser
        def command(argv, env, timeout=15):
            if argv[:3] == ['xdotool', 'key', '--clearmodifiers']:
                self.assertTrue((trial/self.path.name).exists())
                (trial/'browser.json').write_text(json.dumps(dict(self.result, mode=args.label)))
            if argv[0] == 'gnome-screenshot':
                raise subprocess.TimeoutExpired(argv, timeout)
            return dict(code=0, stdout='123\n', stderr='')
        def sleep(seconds):
            if seconds == .25:
                (trial/self.path.name).write_text(''.join(json.dumps(r)+'\n' for r in self.rows[:4]))
        read = pathlib.Path.read_text
        def read_text(path, *args, **kwargs):
            return 'boot' if path.name == 'boot_id' else read(path, *args, **kwargs)
        with patch.object(repeat, 'desktop_environment', return_value={}), \
             patch.object(repeat, 'command', side_effect=command) as commands, \
             patch.object(pathlib.Path, 'home', return_value=self.home), \
             patch.object(pathlib.Path, 'read_text', read_text), \
             patch.object(repeat.subprocess, 'Popen', side_effect=spawn), \
             patch.object(repeat.threading, 'Thread'), \
             patch.object(repeat.time, 'monotonic', side_effect=[0, 10, 10, 11, 11, 12]), \
             patch.object(repeat.time, 'sleep', side_effect=sleep):
            with self.assertRaises(subprocess.TimeoutExpired):
                repeat.run(args)
        sent = [call.args[0] for call in commands.call_args_list if call.args[0][:2] == ['xdotool', 'key']]
        self.assertEqual(sent, [['xdotool', 'key', '--clearmodifiers', *'abcde']])
        self.assertTrue(json.loads((trial/'input-injection.json').read_bytes())['sent'])
        self.assertTrue((trial/'browser.stop').is_file())
        server.terminate.assert_not_called()
        server.wait.assert_called_once_with(timeout=5)


if __name__ == '__main__':
    unittest.main()
