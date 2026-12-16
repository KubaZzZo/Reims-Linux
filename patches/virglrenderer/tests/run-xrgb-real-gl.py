#!/usr/bin/env python3
"""Build the isolated Windows GL test. Never execute the resulting PE."""
import argparse
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
import shlex
import shutil
import subprocess


def absolute_wsl_path(value):
    if not PurePosixPath(value).is_absolute() or any(c in value for c in '\r\n\x00'):
        raise argparse.ArgumentTypeError('use an absolute WSL path without control characters')
    return value


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--compute', action='store_true', help='extract compute from blit-diagnostics.patch')
    p.add_argument('--source', type=Path, required=True, help='read-only pinned source tree')
    p.add_argument('--patch', type=Path, required=True)
    p.add_argument('--output', type=Path, required=True, help='new directory inside this checkout .debug')
    p.add_argument('--wsl-toolchain', type=absolute_wsl_path, required=True,
                   help='WSL prefix containing bin/x86_64-w64-mingw32-clang')
    p.add_argument('--epoxy-root', type=absolute_wsl_path, required=True,
                   help='WSL installation prefix containing include, lib and bin')
    p.add_argument('--wsl-distribution', help='optional WSL distribution name')
    return p


def build_script(output, toolchain, epoxy):
    compiler = str(PurePosixPath(toolchain) / 'bin/x86_64-w64-mingw32-clang')
    prefix = PurePosixPath(epoxy)
    out = PurePosixPath(output)
    command = [compiler, '-std=c11', '-O2', '-Wall', '-Wextra', '-Werror',
               '-I' + str(prefix / 'include'), str(out / 'xrgb-real-gl.c'),
               '-o', str(out / 'xrgb-real-gl.exe'), '-L' + str(prefix / 'lib'),
               '-lepoxy', '-lopengl32', '-lgdi32', '-luser32']
    dependency = ['cp', '--', str(prefix / 'bin/libepoxy-0.dll'), str(out) + '/']
    return '#!/bin/sh\nset -eu\nexport TMPDIR=' + shlex.quote(str(out)) + '\n' + shlex.join(command) + '\n' + shlex.join(dependency) + '\n'


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main(argv=None):
    p = parser()
    a = p.parse_args(argv)
    a.output = a.output.resolve()
    a.source = a.source.resolve()
    a.patch = a.patch.resolve()
    root = Path(__file__).resolve().parents[3]
    if not a.output.is_relative_to(root / '.debug'):
        p.error('output must be inside this checkout .debug')
    if a.output.exists():
        p.error('output must be a new directory')
    if a.output.is_relative_to(a.source) or a.source.is_relative_to(a.output):
        p.error('source and output must not overlap')
    renderer = a.source / 'src/vrend/vrend_renderer.c'
    if not renderer.is_file() or not a.patch.is_file():
        p.error('source renderer and patch must be existing files')
    wsl = ['wsl.exe']
    if a.wsl_distribution:
        wsl += ['--distribution', a.wsl_distribution]
    # Ask the selected distribution for its actual drive mapping. No /mnt assumption.
    result = subprocess.run(wsl + ['--exec', 'wslpath', '-a', '-u', str(a.output)],
                            check=True, capture_output=True, text=True, encoding='utf-8')
    output = result.stdout.strip()
    try:
        absolute_wsl_path(output)
    except argparse.ArgumentTypeError as error:
        p.error('invalid wslpath output: ' + str(error))
    a.output.mkdir(parents=True, exist_ok=False)
    patch = a.output / 'input.patch'
    shutil.copyfile(a.patch, patch)
    copy = a.output / 'source'
    shutil.copytree(a.source, copy)
    for mode in (['--check'], []):
        subprocess.run(['git', '-c', 'core.autocrlf=false', 'apply', *mode, str(patch)],
                       cwd=copy, check=True)
    text = (copy / 'src/vrend/vrend_renderer.c').read_text(encoding='utf-8')
    names = ['vrend_xrgb_blit_resource', 'vrend_xrgb_blit_eligible', 'vrend_renderer_try_xrgb_blit']
    package = Path(__file__).parent
    prefix = (package / 'xrgb-test-types.h').read_text(encoding='utf-8')
    if a.compute:
        record = json.loads((package.parent / 'blit-diagnostics-manifest.json').read_text())
        if record['patch_sha256'] != sha(patch):
            raise SystemExit('compute patch hash mismatch')
        for entry in record['files']:
            if (sha(a.source / entry['path']) != entry['before_sha256'] or
                    sha(copy / entry['path']) != entry['after_sha256']):
                raise SystemExit('renderer hash mismatch: ' + entry['path'])
        names = ['reims_xrgb_resource', 'reims_xrgb_static', 'reims_image_valid',
                 'reims_compute_program', 'reims_compute_blit', 'reims_compute_fini']
        prefix = ('#define REIMS_XRGB_COMPUTE 1\n'
                  '#define has_feature(f) (epoxy_gl_version() >= 46 || '
                  'epoxy_has_gl_extension("GL_ARB_pipeline_statistics_query"))\n' + prefix)
        prefix += re.search(r'enum reims_xrgb_reason \{.*?\};', text, re.S).group() + '\n'
    functions = []
    for name in names:
        match = re.search(r'static (?:bool|GLuint|void|enum reims_xrgb_reason)\s+' +
                          name + r'\([^{}]*\{.*?\n\}', text, re.S)
        if not match:
            raise SystemExit('missing exact production function ' + name)
        functions.append(match.group())
    (a.output / 'production.inc').write_text(prefix + '\n\n'.join(functions), encoding='utf-8')
    shutil.copyfile(package / 'xrgb-real-gl.c', a.output / 'xrgb-real-gl.c')
    adapter = 'compute-test-adapter.h' if a.compute else 'xrgb-test-adapter.h'
    shutil.copyfile(package / adapter, a.output / 'xrgb-test-adapter.h')
    script = build_script(output, a.wsl_toolchain, a.epoxy_root)
    (a.output / 'build.sh').write_text(script, encoding='utf-8', newline='\n')
    subprocess.run(wsl + ['--exec', '/bin/sh', str(PurePosixPath(output) / 'build.sh')], check=True)
    manifest = {
        'source_renderer_sha256': sha(renderer), 'patch_sha256': sha(patch),
        'patched_renderer_sha256': sha(copy / 'src/vrend/vrend_renderer.c'),
        'extracted_functions': names,
        'build': {'wsl_distribution': a.wsl_distribution, 'wsl_output': output,
                  'wsl_toolchain': a.wsl_toolchain, 'epoxy_root': a.epoxy_root},
        'files': {name: sha(a.output / name) for name in
                  ['production.inc', 'xrgb-test-adapter.h', 'xrgb-real-gl.c',
                   'build.sh', 'xrgb-real-gl.exe', 'libepoxy-0.dll']}}
    (a.output / 'build-manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
    print(a.output / 'xrgb-real-gl.exe')


if __name__ == '__main__':
    main()
