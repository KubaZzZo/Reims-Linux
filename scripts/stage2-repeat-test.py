"""Exercise real trial exception paths without a VM, desktop or subprocess."""
import importlib.util
import json
import pathlib
import subprocess
import sys
import tempfile
import types
import unittest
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
                    pathlib.Path(argv[argv.index('--output')+1]).write_text(json.dumps({
                        'frameIntervals': {}, 'validVisibleRun': True, 'webgl': {'pixelPass': True}}))
                    return server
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


if __name__ == '__main__':
    unittest.main()
