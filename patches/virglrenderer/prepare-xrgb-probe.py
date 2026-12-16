"""Reconstruct locked4086 and apply the A2 diagnostic in a fresh private tree."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess

PACKAGE = Path(__file__).resolve().parent
RENDERER = 'src/vrend/vrend_renderer.c'


def check(path, expected):
    actual = hashlib.sha256(path.read_bytes()).hexdigest()
    if actual != expected:
        raise ValueError(f'{path}: unexpected SHA256 {actual}')


def prepare(source, locked, output):
    source, locked, output = (p.resolve() for p in (source, locked, output))
    if any(output.is_relative_to(p) or p.is_relative_to(output) for p in (source, locked)):
        raise ValueError('output must be separate from both inputs')
    manifest = json.loads((PACKAGE / 'manifest.json').read_text(encoding='utf-8'))
    for item in [manifest, *manifest['build_support']['files']]:
        check(source / item['path'], item['after_sha256'])
    check(source / RENDERER, 'a2840a1c6140eb77fd81c3a1ba53f12daba1edb2877175d2ff952437c472a3e6')
    check(PACKAGE / 'xrgb-blit.patch', '82e8e4cc4f36a99000ecabd431406c2b9c73bdb3ad7a7e4103f9569e0424d549')
    check(locked / 'probe.patch', 'ee476848e84af11366f8a316d8437a939c60abedd31307b0b4655deda043f902')
    header = locked / 'reims_p2_trace.h'
    check(header, '2ffd40258a3b2ebd17c5709b23cec9c3f03e0684d21c358d4ac09fa71c972c72')
    shutil.copytree(source, output, ignore=shutil.ignore_patterns('.git'))
    # Restrict git apply to the copy even inside another worktree.
    env = dict(os.environ, GIT_CEILING_DIRECTORIES=str(output.parent))
    for key in ('GIT_DIR', 'GIT_WORK_TREE', 'GIT_INDEX_FILE'):
        env.pop(key, None)

    def apply(path, *args):
        command = ['git', '-c', 'core.autocrlf=false', 'apply', *args]
        for mode in (['--check'], []):
            subprocess.run([*command, *mode, str(path)], cwd=output, env=env, check=True)

    renderer = output / RENDERER
    apply(PACKAGE / 'xrgb-blit.patch')
    check(renderer, 'dd8b8968170d12efbc7e27c137302e72b9f61bdf97247a8144a928e8f30995b8')
    apply(locked / 'probe.patch', '--directory=src/vrend')
    check(renderer, '436e61ccb624371b06b9a78afa473ff409b3e685a21bb82a43a0b757d06b42ea')
    shutil.copyfile(header, renderer.parent / header.name)
    apply(PACKAGE / 'xrgb-probe-a2.patch')
    check(renderer, '617a7c1ef3b0f92ef03c1af1e0544c5a50f7ba8d70a95a9086f5b36aeb2278c7')
    print('A2 renderer SHA256', hashlib.sha256(renderer.read_bytes()).hexdigest())


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path, help='combined pinned source, before XRGB')
    parser.add_argument('locked', type=Path, help='read-only locked4086 directory')
    parser.add_argument('output', type=Path, help='new source directory')
    prepare(**vars(parser.parse_args()))
