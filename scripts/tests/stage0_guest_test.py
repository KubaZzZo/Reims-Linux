"""Portable synthetic probes; no guest, real desktop renderer or VM disk is used."""
import builtins
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[1] / 'stage0-guest.sh'
PROGRAM = SCRIPT.read_text(encoding='utf-8').split("<<'PY'\n", 1)[1].rsplit('\nPY', 1)[0]
BEFORE = '12345678-1234-1234-1234-123456789abc'
AFTER = 'abcdef12-1234-1234-1234-123456789abc'


def run_probe(args, boot=BEFORE, missing=(), gl='virgl (Intel)', vk='llvmpipe (LLVM)',
              root_fstype='ext4', target_fstype='ext4', mount_outputs=None):
    real_open, real_os_open, real_fsync, real_close = builtins.open, os.open, os.fsync, os.close
    fsyncs = []

    def file_open(path, *args, **kwargs):
        if str(path) == '/proc/sys/kernel/random/boot_id':
            return io.StringIO(boot + '\n')
        return real_open(path, *args, **kwargs)

    def fd_open(path, flags, *args):
        # Windows cannot open/fsync directories; simulate only that syscall.
        if os.path.isdir(path):
            return 987654
        return real_os_open(path, flags, *args)

    def fsync(fd):
        fsyncs.append(fd)
        if fd != 987654:
            real_fsync(fd)

    def close(fd):
        if fd != 987654:
            real_close(fd)

    def probe(command, **kwargs):
        tool = command[0]
        role = 'root' if tool == 'findmnt' and command[command.index('--target') + 1] == '/' else 'target'
        mount = json.dumps({'filesystems': [{'source': '/dev/vda2', 'target': '/',
                           'fstype': root_fstype if role == 'root' else target_fstype, 'options': 'rw'}]})
        if mount_outputs and role in mount_outputs:
            mount = mount_outputs[role]
        output = ('OpenGL renderer string: ' + gl if tool == 'glxinfo' else
                  ' deviceName = ' + vk if tool == 'vulkaninfo' else
                  mount)
        return SimpleNamespace(returncode=0, stdout=output, stderr='')

    output = io.StringIO()
    code = 0
    with contextlib.ExitStack() as stack:
        for name in ('O_NOFOLLOW', 'O_DIRECTORY', 'O_NONBLOCK'):
            if not hasattr(os, name):
                stack.enter_context(patch.object(os, name, 0, create=True))
        stack.enter_context(patch.object(sys, 'argv', [str(SCRIPT)] + args))
        stack.enter_context(patch('builtins.open', side_effect=file_open))
        stack.enter_context(patch('os.open', side_effect=fd_open))
        stack.enter_context(patch('os.fsync', side_effect=fsync))
        stack.enter_context(patch('os.close', side_effect=close))
        stack.enter_context(patch('os.geteuid', return_value=1000, create=True))
        stack.enter_context(patch('shutil.which', side_effect=lambda tool: None if tool in missing else '/synthetic/' + tool))
        stack.enter_context(patch('subprocess.run', side_effect=probe))
        stack.enter_context(contextlib.redirect_stdout(output))
        try:
            exec(compile(PROGRAM, str(SCRIPT), 'exec'), {'__name__': '__main__'})
        except SystemExit as error:
            code = error.code
    return code, [json.loads(line) for line in output.getvalue().splitlines()], fsyncs


class GuestProbeTest(unittest.TestCase):
    def test_renderers_and_missing_tools(self):
        code, rows, _ = run_probe(['inspect'])
        self.assertEqual(code, 0)
        probes = {row['tool']: row for row in rows if row['kind'] == 'probe'}
        self.assertEqual(probes['glxinfo']['renderers'][0]['classification'], 'virgl')
        self.assertEqual(probes['vulkaninfo']['renderers'][0]['classification'], 'software')
        code, rows, _ = run_probe(['inspect'], missing=('glxinfo', 'vulkaninfo'))
        self.assertEqual(code, 2)
        self.assertEqual([r['state'] for r in rows if r.get('tool') in ('glxinfo', 'vulkaninfo')],
                         ['unavailable', 'unavailable'])

    def test_create_exclusive_fsync_and_independent_verify(self):
        root = SCRIPT.parents[1] / '.debug' / 'tmp'
        root.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix='guest-fixture-', dir=root) as directory:
            path = str(Path(directory).resolve() / 'persist.bin')
            code, rows, fsyncs = run_probe(['create', path])
            self.assertEqual(code, 0, rows)
            self.assertEqual(len(fsyncs), 2)
            created = rows[-1]
            self.assertEqual(Path(path).stat().st_size, 1024 * 1024)
            host_sha = created['sha256']
            code, rows, _ = run_probe(['create', path])
            self.assertEqual(code, 2)
            self.assertEqual(Path(path).stat().st_size, 1024 * 1024)
            code, rows, _ = run_probe(['verify', path, host_sha, BEFORE])
            self.assertEqual(code, 2, 'verification accepted without reboot')
            code, rows, _ = run_probe(['verify', path, host_sha, BEFORE], boot=AFTER)
            self.assertEqual(code, 0, rows)
            self.assertTrue(rows[-1]['matched'])
            with open(path, 'r+b') as stream:
                stream.write(b'corruption')
            code, rows, _ = run_probe(['verify', path, host_sha, BEFORE], boot=AFTER)
            self.assertEqual(code, 2, 'corrupted file accepted')
            self.assertFalse(rows[-2]['matched'])

    def test_missing_mount_tool_refuses_creation(self):
        code, rows, _ = run_probe(['create', '/does-not-exist/persist.bin'], missing=('findmnt',))
        self.assertEqual(code, 2)
        self.assertEqual(rows[-1]['kind'], 'error')

    def test_unknown_renderer_not_called_accelerated(self):
        code, rows, _ = run_probe(['inspect'], gl='some GPU', vk='some device')
        self.assertEqual(code, 0)
        for row in rows:
            for renderer in row.get('renderers', []):
                self.assertEqual(renderer['classification'], 'other_or_unknown')

    def test_volatile_root_or_target_never_creates_or_verifies(self):
        root = SCRIPT.parents[1] / '.debug' / 'tmp'
        root.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix='mount-fixture-', dir=root) as directory:
            path = str(Path(directory).resolve() / 'persist.bin')
            for action in ('create', 'verify'):
                for role in ('root', 'target'):
                    for fstype in ('overlay', 'squashfs', 'tmpfs', 'ramfs', 'devtmpfs'):
                        with self.subTest(action=action, role=role, fstype=fstype):
                            args = [action, path] + (["a" * 64, BEFORE] if action == 'verify' else [])
                            code, rows, fsyncs = run_probe(args, boot=AFTER, **{role + '_fstype': fstype})
                            self.assertEqual(code, 2, rows)
                            self.assertIn(f'{role} mount filesystem {fstype}', rows[-1]['message'])
                            self.assertFalse(any(r['kind'] in ('created', 'verified') for r in rows))
                            evidence = [r for r in rows if r.get('tool') == 'findmnt']
                            self.assertEqual(json.loads(evidence[-1]['stdout'])['filesystems'][0]['fstype'], fstype)
                            self.assertEqual(fsyncs, [])
                            self.assertFalse(Path(path).exists())

    def test_malformed_or_missing_mount_fields_rejected(self):
        invalid = ('not json', '{}', '{"filesystems":[]}', '{"filesystems":[null]}',
                   '{"filesystems":[{"fstype":"ext4"}]}', '{"filesystems":"ext4"}',
                   '{"filesystems":[{"source":"/dev/vda2","target":"/","fstype":null,"options":"rw"}]}')
        root = SCRIPT.parents[1] / '.debug' / 'tmp'
        root.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix='invalid-mount-', dir=root) as directory:
            path = str(Path(directory).resolve() / 'persist.bin')
            for role in ('root', 'target'):
                for output in invalid:
                    with self.subTest(role=role, output=output):
                        code, rows, _ = run_probe(['create', path], mount_outputs={role: output})
                        self.assertEqual(code, 2)
                        self.assertIn(f'{role} mount evidence', rows[-1]['message'])
                        self.assertEqual([r for r in rows if r.get('tool') == 'findmnt'][-1]['stdout'], output)
                        self.assertFalse(Path(path).exists())

    def test_regular_filesystems_create_and_verify(self):
        root = SCRIPT.parents[1] / '.debug' / 'tmp'
        root.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix='regular-mount-', dir=root) as directory:
            for fstype in ('ext4', 'xfs', 'btrfs'):
                with self.subTest(fstype=fstype):
                    path = str(Path(directory).resolve() / (fstype + '.bin'))
                    code, rows, _ = run_probe(['create', path], root_fstype=fstype, target_fstype=fstype)
                    self.assertEqual(code, 0, rows)
                    created = rows[-1]
                    code, rows, _ = run_probe(['verify', path, created['sha256'], BEFORE], boot=AFTER,
                                              root_fstype=fstype, target_fstype=fstype)
                    self.assertEqual(code, 0, rows)
                    self.assertTrue(rows[-1]['matched'])


if __name__ == '__main__':
    unittest.main()
