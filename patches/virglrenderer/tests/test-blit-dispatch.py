#!/usr/bin/env python3
"""Test actual patched dispatch and QPC logging without linking GL."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', type=Path, required=True, help='patched source copy')
    parser.add_argument('--cc', default='cc')
    args = parser.parse_args()
    tests = Path(__file__).resolve().parent
    manifest = json.loads((tests.parent / 'blit-diagnostics-manifest.json').read_text())
    for record in manifest['files']:
        data = (args.source / record['path']).read_bytes()
        if hashlib.sha256(data).hexdigest() != record['after_sha256']:
            raise SystemExit('unexpected patched source ' + record['path'])
    code = (args.source / 'src/vrend/vrend_renderer.c').read_text(encoding='utf-8')
    static = code[code.index('/* Metadata only.'):code.index('/* Included by vrend_renderer.c')]
    if re.search(r'\b(?:gl[A-Z]\w*|epoxy_\w*|getenv|has_feature)\s*\(', static):
        raise SystemExit('static classification must be independent of GL and switches')
    dispatch = code[code.index('#if defined(REIMS_BLIT_DIAGNOSTICS) ||'):code.index('static void vrend_renderer_blit_fbo(')]
    dispatch += code[code.index('static void vrend_renderer_blit_int('):code.index('void vrend_renderer_blit(struct')]
    with tempfile.TemporaryDirectory() as temp:
        root = Path(temp)
        (root / 'dispatch.inc').write_text(dispatch, encoding='utf-8')
        exe = root / 'dispatch'
        for diagnostic in (True, False):
            flags = ['-DDIAGNOSTICS_ONLY'] if diagnostic else []
            subprocess.run([args.cc, '-std=gnu11', '-Wall', '-Wextra', '-Werror',
                            '-fsanitize=undefined', '-fno-sanitize-recover=all', *flags,
                            '-I', root, tests / 'blit-dispatch.c', '-o', exe], check=True)
            for enabled in (False, True):
                env = os.environ.copy()
                env.pop('REIMS_XRGB_COMPUTE', None)
                env['REIMS_BLIT_DIAGNOSTICS'] = '1' if enabled else '0'
                result = subprocess.run([exe, 'on' if enabled else 'off'], env=env,
                                        text=True, capture_output=True)
                if result.returncode:
                    raise SystemExit(result.stderr[-2000:] or result.returncode)
                print('diagnostics_only', diagnostic, 'observe', enabled, result.stdout.strip())
                if not enabled:
                    assert not result.stderr
                    continue
                rows = [dict(re.findall(r'(\w+)=([^ ]+)', line))
                        for line in result.stderr.splitlines()]
                details = {int(r['seq']): r for r in rows if 'seq' in r}
                assert 5 not in details and details[4]['slow'] == '0'
                for seq in (6, 7, 8):
                    row = details[seq]
                    assert row['path'] == 'gl_fallback' and row['slow'] == '1'
                    assert int(row['qpc']) - int(row['start_qpc']) == 100
                    assert row['xrgb_static'] == '1' and row['xrgb_reason'] == '0'
                    assert row['compute_requested'] == str(int(seq == 8 and not diagnostic))
                assert details[9]['path'] == ('gl_fallback' if diagnostic else 'compute')
                assert details[10]['path'] == 'fbo' and details[10]['xrgb_static'] == '0'
                assert details[10]['slow'] == '1' and details[10]['xrgb_reason'] == '3'
                last = rows[-1]
                assert last['done'] == '1' and last['total'] == '65536'
                assert sum(int(last[k]) for k in ('fbo', 'fallback', 'compute')) == 65536
                assert int(last['slow']) == (5 if diagnostic else 4)


if __name__ == '__main__':
    main()
