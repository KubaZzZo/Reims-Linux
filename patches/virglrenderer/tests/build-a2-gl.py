"""Build the native WGL integration fixture against a local Meson MinGW build."""
import argparse
import json
from pathlib import Path
import shlex
import shutil
import subprocess


def build(directory, epoxy, out):
    out.mkdir(parents=True, exist_ok=False)
    commands = json.loads((directory / 'compile_commands.json').read_text(encoding='utf-8'))
    cmd = next(c['command'] for c in commands if Path(c['file']).name == 'vrend_renderer.c')
    flags = shlex.split(cmd.split(' -MD ')[0])
    source = Path(__file__).with_name('xrgb-real-gl.c').resolve()
    libraries = 'd3d11 dxgi dxguid uuid mfplat mfuuid mf mfreadwrite ole32 strmiids ws2_32 winmm opengl32 gdi32 user32'
    subprocess.run([*flags, '-DA2_DISPATCH', str(source), '-o', str(out / 'dispatch.exe'),
                    *map(str, (directory / 'src/libvirglrenderer-1.dll.p').glob('*.obj')),
                    '-Wl,--start-group', 'src/libvirgl.a', 'src/gallium/libgallium.a',
                    'src/mesa/libmesa.a', str(epoxy / 'lib/libepoxy.dll.a'),
                    *('-l' + lib for lib in libraries.split()), '-Wl,--end-group'],
                   cwd=directory, check=True)
    shutil.copyfile(epoxy / 'bin/libepoxy-0.dll', out / 'libepoxy-0.dll')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for arg in ('directory', 'epoxy', 'out'):
        parser.add_argument(arg, type=lambda s: Path(s).resolve())
    build(**vars(parser.parse_args()))
