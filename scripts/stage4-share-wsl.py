#!/usr/bin/env python3
"""Exercise the Windows share and Linux VFS on a mirrored WSL2 loopback."""
import argparse
from contextlib import ExitStack, contextmanager
import hashlib
import os
from pathlib import Path
import shutil
import signal
import subprocess
import tempfile
import time


def mount_options(target):
    # Use mountinfo even if an interrupted FUSE daemon left a stale mount.
    for line in Path('/proc/self/mountinfo').read_text().splitlines():
        fields = line.split()
        if fields[4] == str(target):
            return fields[5]
    return None


def windows(path):
    return subprocess.check_output(['wslpath', '-w', path], text=True).strip()


def wait_for(condition, description, timeout=20):
    deadline = time.monotonic() + timeout
    while not condition():
        if time.monotonic() >= deadline:
            raise TimeoutError(description)
        time.sleep(.2)


@contextmanager
def serving(exe, keys, share, endpoint, client):
    env = os.environ.copy()
    env['REIMS_MANAGER_PIPE'] = '1'
    env['WSLENV'] = 'REIMS_MANAGER_PIPE/w'
    cmd = [exe, 'serve', '--keys', windows(keys), '--listen', endpoint, '--rw', 'work=' + windows(share)]
    proc = subprocess.Popen(cmd, env=env, stdin=subprocess.PIPE)
    try:
        def ready():
            if proc.poll() is not None:
                raise RuntimeError('Windows service stopped during startup')
            return subprocess.run(client('list', 'work'), capture_output=True, timeout=5).returncode == 0
        wait_for(ready, 'Linux client could not reach Windows service')
        yield
    finally:
        proc.stdin.close()
        if proc.wait(timeout=25):
            raise RuntimeError('Windows service exited with an error')


@contextmanager
def mounted(client, target):
    proc = subprocess.Popen(client('mount', 'work', target))
    try:
        def ready():
            if proc.poll() is not None:
                raise RuntimeError('mount exited during startup')
            return mount_options(target) is not None
        wait_for(ready, 'mount never appeared')
        print('mount options', mount_options(target), flush=True)
        yield
    finally:
        requested = proc.poll() is None
        if requested:
            proc.send_signal(signal.SIGINT)
        rc = proc.wait(timeout=40)
        # rclone 1.60 returns 128 + SIGINT after handling a requested unmount.
        if not requested or rc not in (0, 128 + signal.SIGINT) or mount_options(target) is not None:
            raise RuntimeError(f'unclean unmount, status {rc}')


def exercise(bindir, host, guest, remount):
    exe = bindir / 'reims-share.exe'
    binary = guest / 'reims-share'
    shutil.copyfile(bindir / 'reims-share', binary)
    binary.chmod(0o700)
    keys, work = host / 'keys', host / 'work'
    target, pair = guest / 'mount', guest / 'guest'
    work.mkdir()
    target.mkdir()
    subprocess.run([exe, 'pair', '--keys', windows(keys), '--ip', '127.0.0.1'], check=True, timeout=15)
    shutil.copytree(keys / 'guest', pair)
    pair.chmod(0o700)
    (pair / 'guest.key').chmod(0o600)
    # Select a free port in Windows, where the listener actually binds.
    probe = ('$s = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0); '
             '$s.Start(); $s.LocalEndpoint.Port; $s.Stop()')
    port = int(subprocess.check_output(['powershell.exe', '-NoProfile', '-Command', probe], timeout=15))
    endpoint = f'127.0.0.1:{port}'

    def client(op, *args):
        return [binary, op, '--keys', pair, '--host', endpoint, *args]

    def service():
        return serving(exe, keys, work, endpoint, client)

    original = b'original'
    dest = work / 'sample.bin'
    dest.write_bytes(original)
    source = guest / 'source.bin'
    data = os.urandom(1024 * 1024)
    source.write_bytes(data)

    # Unmount before closing the restarted service, even on an assertion failure.
    with ExitStack() as online, ExitStack() as mount:
        online.enter_context(service())
        mount.enter_context(mounted(client, target))
        other = guest / 'other'
        other.mkdir()
        second = subprocess.run(client('mount', 'work', other), capture_output=True, timeout=10)
        if not second.returncode or b'cannot exclusively lock write cache' not in second.stderr:
            raise RuntimeError('duplicate writable mount did not report the cache lock')
        print('second writer refused', flush=True)
        path = target / dest.name
        if path.read_bytes() != original:
            raise RuntimeError('unexpected initial content')
        with path.open('wb') as writer:
            online.close()
            print('service offline, writing 1 MiB', flush=True)
            writer.write(data)
        time.sleep(2)
        if remount:
            mount.close()
            print('unmounted while offline', flush=True)
        cached = list(pair.glob('vfs-*/vfs/**/sample.bin'))
        if len(cached) != 1 or cached[0].read_bytes() != data:
            raise RuntimeError('offline payload missing from write cache')
        if dest.read_bytes() != original:
            raise RuntimeError('original host file changed during outage')
        # Start before reconnect. The verifier must not confirm cached bytes.
        start = time.monotonic()
        command = client('verify', '--wait', '2m', source, 'work/sample.bin')
        with subprocess.Popen(command, stdout=subprocess.PIPE) as check:
            try:
                time.sleep(1)
                if check.poll() is not None:
                    raise RuntimeError('verify exited before reconnect')
                online.enter_context(service())
                if remount:
                    mount.enter_context(mounted(client, target))
                output, _ = check.communicate(timeout=125)
            finally:
                if check.poll() is None:
                    check.kill()
            expected = f'sha256 {hashlib.sha256(data).hexdigest()}  {len(data)} bytes\n'.encode()
            if check.returncode or output != expected or dest.read_bytes() != data:
                raise RuntimeError(f'write-back verification failed: {check.returncode}, {output!r}')
            print(f'host verified after {time.monotonic()-start:.2f}s including outage', flush=True)
        subprocess.run(client('verify', source, 'work/sample.bin'), check=True, timeout=15)
    if dest.read_bytes() != data:
        raise RuntimeError('host bytes changed after unmount')
    # Restart both ends, using a clean local download, independent of VFS.
    with service():
        fresh = guest / 'download.bin'
        subprocess.run(client('get', 'work/sample.bin', fresh), check=True, timeout=15)
        if fresh.read_bytes() != data:
            raise RuntimeError('host bytes changed after service restart')
        print('fresh download verified after restart', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('desktop', type=Path)
    args = parser.parse_args()
    if not shutil.which('rclone') or not Path('/dev/fuse').exists():
        parser.error('run inside WSL2 with FUSE and rclone in PATH')
    parent = Path(__file__).resolve().parents[1] / '.debug' / 'tmp'
    parent.mkdir(parents=True, exist_ok=True)
    for remount in (False, True):
        print('case:', 'remount' if remount else 'reconnect', flush=True)
        with tempfile.TemporaryDirectory(dir=parent) as host:
            guest = Path(tempfile.mkdtemp(prefix='reims-share-', dir='/tmp'))
            try:
                exercise(args.desktop.resolve(strict=True), Path(host), guest, remount)
            finally:
                if any(mount_options(guest / name) for name in ('mount', 'other')):
                    raise RuntimeError(f'mount still active, retaining {guest}')
                shutil.rmtree(guest)
    print('PASS')
