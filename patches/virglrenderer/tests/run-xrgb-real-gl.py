#!/usr/bin/env python3
"""Extract production XRGB functions and build an isolated Windows GL test."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
p = argparse.ArgumentParser()
p.add_argument('--source', type=Path, required=True)
p.add_argument('--patch', type=Path, required=True)
p.add_argument('--output', type=Path, required=True)
a = p.parse_args()
a.output = a.output.resolve()
root = Path(__file__).resolve().parents[3]
if not a.output.is_relative_to(root / '.debug'):
    p.error('output must be inside this worktree .debug')
a.output.mkdir(parents=True, exist_ok=False)
patch = a.output / 'input.patch'
shutil.copyfile(a.patch, patch)
copy = a.output / 'source'
shutil.copytree(a.source, copy)
subprocess.run(['git', '-c', 'core.autocrlf=false', 'apply', '--check', str(patch)], cwd=copy, check=True)
subprocess.run(['git', '-c', 'core.autocrlf=false', 'apply', str(patch)], cwd=copy, check=True)
text = (copy / 'src/vrend/vrend_renderer.c').read_text(encoding="utf-8")
names = ['vrend_xrgb_blit_resource', 'vrend_xrgb_blit_eligible', 'vrend_renderer_try_xrgb_blit']
functions = []
for name in names:
    m = re.search(r'static bool ' + name + r'\([^{}]*\{.*?\n\}', text, re.S)
    if not m:
        raise SystemExit('missing exact production function ' + name)
    functions.append(m.group())
prefix = (Path(__file__).parent / 'xrgb-test-types.h').read_text(encoding="utf-8")
(a.output / 'production.inc').write_text(prefix + '\n\n'.join(functions))
shutil.copyfile(Path(__file__).parent / 'xrgb-real-gl.c', a.output / 'xrgb-real-gl.c')
shutil.copyfile(Path(__file__).parent / 'xrgb-test-adapter.h', a.output / 'xrgb-test-adapter.h')
def wslpath(path):
    return '/mnt/' + path.drive[0].lower() + path.as_posix()[2:]
output = wslpath(a.output)
import shlex
out = shlex.quote(output)
script = ('#!/bin/sh\nset -eu\n'
    '"$HOME/reims-p2-1214/toolchain/bin/x86_64-w64-mingw32-clang" '
    '-std=c11 -O2 -Wall -Wextra -Werror '
    '-I"$HOME/reims-p2-1214/epoxy/ucrt64/include" '
    + out + '/xrgb-real-gl.c -o ' + out + '/xrgb-real-gl.exe '
    '-L"$HOME/reims-p2-1214/epoxy/ucrt64/lib" -lepoxy -lopengl32 -lgdi32 -luser32\n'
    'cp "$HOME/reims-p2-1214/epoxy/ucrt64/bin/libepoxy-0.dll" ' + out + '/\n')
(a.output / 'build.sh').write_text(script, encoding='utf-8', newline='\n')
subprocess.run(['wsl.exe', '--exec', '/bin/sh', output + '/build.sh'], check=True)
def sha(path): return hashlib.sha256(path.read_bytes()).hexdigest()
manifest = {'source_renderer_sha256': sha(a.source / 'src/vrend/vrend_renderer.c'),
            'patch_sha256': sha(patch), 'patched_renderer_sha256': sha(copy / 'src/vrend/vrend_renderer.c'),
            'extracted_functions': names,
            'files': {name: sha(a.output / name) for name in
                      ['production.inc', 'xrgb-test-adapter.h', 'xrgb-real-gl.c', 'xrgb-real-gl.exe', 'libepoxy-0.dll']}}
(a.output / 'build-manifest.json').write_text(json.dumps(manifest, indent=2) + '\n')
print(a.output / 'xrgb-real-gl.exe')
