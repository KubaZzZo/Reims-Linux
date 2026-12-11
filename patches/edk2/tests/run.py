#!/usr/bin/env python3
"""Test actual DXE sources extracted from the pinned patch, without firmware writes."""
import argparse
import hashlib
import json
import pathlib
import shutil
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--cc', default='cc')
    parser.add_argument('--mutation-check', action='store_true')
    args = parser.parse_args()
    tests = pathlib.Path(__file__).resolve().parent
    patch = tests.parent / 'virtio-gpu-shmem-cache.patch'
    manifest = json.loads((tests.parent / 'manifest.json').read_text())
    assert hashlib.sha256(patch.read_bytes()).hexdigest() == manifest['patch_sha256']
    with tempfile.TemporaryDirectory(prefix='reims-edk2-test-') as tmp:
        root = pathlib.Path(tmp)
        subprocess.run(['git', 'init', '-q'], cwd=root, check=True)
        names = ['VirtioGpuShmem.c', 'VirtioGpuShmem.h']
        command = ['git', '-c', 'core.autocrlf=false', 'apply']
        command += ['--include=OvmfPkg/QemuVideoDxe/' + n for n in names]
        subprocess.run(command + [str(patch)], cwd=root, check=True)
        source = root / 'OvmfPkg/QemuVideoDxe'
        for record in manifest['files']:
            if pathlib.PurePosixPath(record['path']).name in names:
                assert hashlib.sha256((root / record['path']).read_bytes()).hexdigest() == record['after_sha256']
        # Only platform includes are doubled. The implementation is byte-for-byte
        # the new files in the reviewed patch; no production test hooks.
        (source / 'Qemu.h').write_text('/* Types supplied by cache-policy-test.c. */\n')
        shutil.copy2(tests / 'cache-policy-test.c', source)
        flags = [args.cc, '-std=c17', '-Wall', '-Wextra', '-Werror',
                 '-Wno-unused-variable', '-Wno-unused-but-set-variable',
                 '-fsanitize=address,undefined', '-g', '-I', str(tests / 'include'), '-I', str(source)]
        for name in ['shared-bar-test', 'cache-policy-test']:
            original = tests / (name + '.c')
            exe = root / name
            subprocess.run(flags + [str(original), '-o', str(exe)], check=True)
            subprocess.run([str(exe)], check=True)
        if args.mutation_check:
            original = (source / 'VirtioGpuShmem.c').read_text()
            mutations = {
                'physical BAR used as packed resource index': original.replace(
                    'GetBarAttributes (PciIo, ResourceIndex,', 'GetBarAttributes (PciIo, Bar,'),
                'missing CPU attribute rollback': original.replace(
                    'RestoreStatus = gDS->SetMemorySpaceAttributes (Base, Length, Gcd.Attributes);',
                    'RestoreStatus = EFI_SUCCESS;'),
            }
            for label, text in mutations.items():
                assert text != original
                (source / 'VirtioGpuShmem.c').write_text(text)
                exe = root / 'mutated-test'
                subprocess.run(flags + [str(source / 'cache-policy-test.c'), '-o', str(exe)], check=True)
                result = subprocess.run([str(exe)], capture_output=True)
                assert result.returncode != 0, 'Regression test accepted mutation: ' + label
                print('Regression rejected:', label, flush=True)
            (source / 'VirtioGpuShmem.c').write_text(original)


if __name__ == '__main__':
    main()
