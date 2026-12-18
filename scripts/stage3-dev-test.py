import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location('dev', Path(__file__).with_name('stage3-dev.py'))
dev = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dev)


class Checkpoints(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)

    def progress(self):
        return json.loads((self.root / 'progress.json').read_text())

    def test_interrupted_after_round(self):
        with patch.object(dev, 'run', side_effect=self.command), \
                patch.object(dev.time, 'sleep', side_effect=KeyboardInterrupt):
            with self.assertRaises(KeyboardInterrupt):
                dev.workload(self.root, 2, 3600, False)
        self.assertEqual(self.progress()['state'], 'interrupted')
        self.assertEqual(self.progress()['rounds'], 1)

    def command(self, *args):
        if 'ls-files' in args:
            return 'a\0b\0'
        if 'show' in args:
            return (self.root / 'workspace/main.c').read_text()
        if args[0] == self.root / 'app':
            return '1\n'
        if 'fsck' in args:
            self.assertEqual(self.progress()['state'], 'verifying')
            self.assertEqual(self.progress()['check'], 'git fsck')
        return ''

    def test_final_checks(self):
        def corrupt(*args):
            if 'fsck' in args:
                (self.root / 'workspace/group-0/0.txt').write_text('bad')
            return self.command(*args)

        with patch.object(dev, 'run', side_effect=corrupt):
            with self.assertRaisesRegex(RuntimeError, 'file mismatch'):
                dev.workload(self.root, 2, 0, False)
        self.assertEqual(self.progress()['state'], 'failed')
        self.assertEqual(self.progress()['check'], 'files')

    def test_fsck_failure(self):
        def fail(*args):
            if 'fsck' in args:
                raise subprocess.CalledProcessError(1, args)
            return self.command(*args)

        with patch.object(dev, 'run', side_effect=fail):
            with self.assertRaises(subprocess.CalledProcessError):
                dev.workload(self.root, 2, 0, False)
        self.assertEqual(self.progress()['state'], 'failed')
        self.assertEqual(self.progress()['check'], 'git fsck')

    def test_success(self):
        with patch.object(dev, 'run', side_effect=self.command):
            dev.workload(self.root, 2, 0, False)
        self.assertEqual(self.progress()['state'], 'passed')
        self.assertEqual(self.progress()['check'], 'complete')


if __name__ == '__main__':
    unittest.main()
