#!/usr/bin/env python3
"""Compile WINQ-EMU's VirGL fence path, queue owner and callbacks without a VM."""
import argparse
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
VIRGL = 'hw/display/virtio-gpu-virgl.c'
GPU = 'hw/display/virtio-gpu.c'
QUEUE = 'include/qemu/queue.h'
PINS = {
    VIRGL: 'ca710dbba756aa8a8efe2eb9bad21042a9f69f78c1c185c67662a9fea67c108d',
    GPU: 'fe888a6c5afbddcd063d1538bd6e9575a35c2de0f7f6c81842fc8c76a51d0c2c',
    QUEUE: '7e9b631e83757ac14f0bc251860eeba82540ac1ac72d2d959681a00a50248f67',
}


def extract(root):
    src = (root / VIRGL).read_text(encoding='utf-8')
    start = src.index('void virtio_gpu_virgl_process_cmd(')
    # Replace only opcode dispatch. Exercise the real guards and both APIs.
    end = src.index('void virtio_gpu_virgl_reset_async_fences(', start)
    dispatch = src.index('    switch (cmd->cmd_hdr.type)', start)
    guards = src.index('    if (cmd_suspended || cmd->finished)', dispatch)
    src = src[start:dispatch] + '    submissions++;\n' + src[guards:end]
    gpu = (root / GPU).read_text(encoding='utf-8')
    start = gpu.index('void virtio_gpu_process_cmdq(')
    return src + gpu[start:gpu.index('\n}', start) + 2] + '\n'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path)
    parser.add_argument('--cc', default=os.environ.get('CC', 'cc'))
    parser.add_argument('--baseline', action='store_true', help='run against unpatched input (expect failure)')
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(dir=HERE) as tmp:
        root = Path(tmp)
        for path, digest in PINS.items():
            data = (args.source / path).read_bytes().replace(b'\r\n', b'\n')
            if hashlib.sha256(data).hexdigest() != digest:
                raise SystemExit(f'unexpected WINQ-EMU source: {path}')
            (root / path).parent.mkdir(parents=True, exist_ok=True)
            (root / path).write_bytes(data)
        if not args.baseline:
            subprocess.run(
                ['git', '-c', 'core.autocrlf=false', 'apply', '--no-index',
                 '--whitespace=error', HERE / 'virgl-fence.patch'],
                cwd=root, env=dict(os.environ, GIT_CEILING_DIRECTORIES=str(HERE)), check=True)
            if hashlib.sha256((root / VIRGL).read_bytes()).hexdigest() == PINS[VIRGL]:
                raise SystemExit('patch did not change the VirGL source')
        (root / 'qemu.inc').write_text(extract(root), encoding='utf-8')
        failed = False
        for major in (1, 0):
            exe = root / 'test.exe'
            subprocess.run([args.cc, '-I', root, f'-DVIRGL_VERSION_MAJOR={major}',
                            HERE / 'test-fence.c', '-o', exe], check=True)
            result = subprocess.run([exe], timeout=10)
            if result.returncode:
                failed = True
            status = 'FAIL' if result.returncode else 'PASS'
            print(f'{status} VIRGL_VERSION_MAJOR={major}', flush=True)
        if failed:
            raise SystemExit(1)


if __name__ == '__main__':
    main()
