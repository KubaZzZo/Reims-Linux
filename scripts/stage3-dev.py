#!/usr/bin/env python3
"""Exercise a disposable workspace in an unlocked Linux desktop session."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time


def run(*args, **options):
    return subprocess.run(args, check=True, timeout=90, text=True,
                          capture_output=True, **options).stdout


def record(root, progress, state, **changes):
    # Keep the last complete checkpoint if the session disappears mid-write.
    progress.update(state=state, updated_utc=time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
                    **changes)
    temp = root / 'progress.tmp'
    with temp.open('w', encoding='utf-8') as stream:
        json.dump(progress, stream, sort_keys=True)
        stream.write('\n')
        stream.flush()
        os.fsync(stream.fileno())
    temp.replace(root / 'progress.json')


def exercise(root, count, seconds, editor, progress):
    repo = root / 'workspace'
    repo.mkdir()
    def git(*args):
        return run('git', '-C', repo, *args)

    git('init', '-q', '--template=')
    for i in range(count):
        directory = repo / f'group-{i // 100}'
        directory.mkdir(exist_ok=True)
        (directory / f'{i}.txt').write_text(f'{i}\n')
    git('add', '.')
    git('-c', 'user.name=Reims', '-c', 'user.email=test@localhost',
        '-c', 'commit.gpgsign=false', 'commit', '-qm', 'fixture')
    if len(git('ls-files', '-z').split('\0')) != count + 1:
        raise RuntimeError('incomplete index')
    source = repo / 'main.c'
    source.write_text('int main(void) { return 0; }\n')
    if editor:
        profile = root / 'profile'
        (profile / 'User').mkdir(parents=True)
        (profile / 'User/settings.json').write_text(json.dumps({
            'telemetry.telemetryLevel': 'off', 'update.mode': 'none',
            'workbench.startupEditor': 'none', 'window.title': root.name,
        }))
        code = ['code', '--user-data-dir', profile, '--extensions-dir', root / 'extensions',
                '--disable-extensions']
        run(*code, '--new-window', repo, source)
        for _ in range(45):
            status = run(*code, '--status')
            if root.name in status and 'window' in status.lower():
                break
            time.sleep(1)
        else:
            raise RuntimeError('VS Code workspace did not open')
    start = time.monotonic()
    rounds = 0
    while True:
        rounds += 1
        source.write_text('#include <stdio.h>\nint main(void) { puts("%d"); }\n' % rounds)
        run('cc', '-Wall', '-Werror', source, '-o', root / 'app')
        if run(root / 'app') != f'{rounds}\n':
            raise RuntimeError('wrong build output')
        git('add', 'main.c')
        git('-c', 'user.name=Reims', '-c', 'user.email=test@localhost',
            '-c', 'commit.gpgsign=false', 'commit', '-qm', str(rounds))
        if git('status', '--porcelain') or git('show', 'HEAD:main.c') != source.read_text():
            raise RuntimeError('unexpected worktree or commit')
        if editor:
            status = run(*code, '--status')
            if not any(root.name in line and 'window' in line.lower() for line in status.splitlines()):
                raise RuntimeError('VS Code window lost')
        elapsed = time.monotonic() - start
        record(root, progress, 'running', rounds=rounds, seconds=round(elapsed, 2))
        print(json.dumps(dict(rounds=rounds, seconds=round(elapsed, 2), files=count,
                              vscode=editor)), flush=True)
        if elapsed >= seconds:
            break
        time.sleep(min(10, seconds - elapsed))
    record(root, progress, 'verifying', check='git fsck')
    git('fsck', '--full')
    record(root, progress, 'verifying', check='files')
    for i in range(count):
        if (repo / f'group-{i // 100}' / f'{i}.txt').read_text() != f'{i}\n':
            raise RuntimeError(f'file mismatch at {i}')


def workload(root, count, seconds, editor):
    progress = dict(files=count, target_seconds=seconds, vscode=editor, rounds=0, seconds=0)
    record(root, progress, 'preparing')
    try:
        exercise(root, count, seconds, editor, progress)
    except KeyboardInterrupt:
        record(root, progress, 'interrupted')
        raise
    except Exception as err:
        record(root, progress, 'failed', error=type(err).__name__)
        raise
    record(root, progress, 'passed', check='complete')
    print('PASS', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--seconds', type=int, default=3600)
    parser.add_argument('--files', type=int, default=10000)
    parser.add_argument('--headless', action='store_true', help='exclude editor from this run')
    args = parser.parse_args()
    if args.seconds < 0 or args.files < 1:
        parser.error('invalid workload')
    for tool in ['git', 'cc'] + ([] if args.headless else ['code']):
        if not shutil.which(tool):
            parser.error(f'{tool} not available')
    root = Path(tempfile.mkdtemp(prefix='reims-dev-', dir=Path.cwd()))
    print(f'Workspace retained in {root}', flush=True)
    for name in ('GIT_DIR', 'GIT_WORK_TREE', 'GIT_INDEX_FILE', 'GIT_OBJECT_DIRECTORY',
                 'GIT_COMMON_DIR', 'GIT_ALTERNATE_OBJECT_DIRECTORIES'):
        os.environ.pop(name, None)
    os.environ.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM='1')
    try:
        workload(root, args.files, args.seconds, not args.headless)
    except subprocess.CalledProcessError as err:
        print(err.stderr, flush=True)
        raise
