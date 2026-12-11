#!/usr/bin/env bash
# Build in a prepared, isolated EDK2 checkout; never install firmware.
set -euo pipefail
if [ "$#" -ne 2 ]; then
    echo "usage: bash build-isolated.sh PINNED_EDK2_CHECKOUT NEW_OUTPUT_DIRECTORY" >&2
    exit 2
fi
task_patch_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
task_source=$(cd -- "$1" && pwd)
task_output=$(realpath -m -- "$2")
task_commit=4dfdca63a93497203f197ec98ba20e2327e4afe4
test "$(git -C "$task_source" rev-parse HEAD)" = "$task_commit"
test ! -e "$task_output"
# The caller supplies an isolated checkout with initialized pinned submodules.
# Reject unrelated modifications; an already applied, byte-identical patch is OK.
python3 - "$task_source" "$task_patch_dir" <<'PY'
import hashlib, json, pathlib, subprocess, sys
source, package = map(pathlib.Path, sys.argv[1:])
manifest = json.loads((package/'manifest.json').read_text())
patch = package/'virtio-gpu-shmem-cache.patch'
assert hashlib.sha256(patch.read_bytes()).hexdigest() == manifest['patch_sha256']
status = subprocess.run(['git','status','--porcelain','--untracked-files=all'],cwd=source,check=True,capture_output=True,text=True).stdout.splitlines()
changed = [line[3:] for line in status]
allowed = {f['path'] for f in manifest['files']}
normalize = lambda p: p.replace('\\','/')
assert {normalize(p) for p in changed} <= allowed, 'Unrelated tracked or untracked changes in isolated EDK2 checkout'
actual = lambda f: hashlib.sha256((source/f['path']).read_bytes()).hexdigest() if (source/f['path']).exists() else None
if not all(actual(f) == f['after_sha256'] for f in manifest['files']):
    assert all(actual(f) == f['before_sha256'] for f in manifest['files']), 'Mixed or unexpected source state'
    subprocess.run(['git','-c','core.autocrlf=false','apply','--check',str(patch)],cwd=source,check=True)
    subprocess.run(['git','-c','core.autocrlf=false','apply',str(patch)],cwd=source,check=True)
assert all(actual(f) == f['after_sha256'] for f in manifest['files'])
PY
python3 "$task_patch_dir/tests/run.py" --mutation-check
export WORKSPACE="$task_source"
export EDK_TOOLS_PATH="$WORKSPACE/BaseTools"
export PACKAGES_PATH="$WORKSPACE"
cd -- "$WORKSPACE"
make -C BaseTools -j4
set +u
source edksetup.sh BaseTools
set -u
build -a X64 -t GCC5 -p OvmfPkg/OvmfPkgX64.dsc -b DEBUG -D FD_SIZE_4MB -n 4
mkdir -- "$task_output"
cp Build/OvmfX64/DEBUG_GCC5/FV/OVMF_CODE.fd "$task_output/"
cp Build/OvmfX64/DEBUG_GCC5/FV/OVMF_VARS.fd "$task_output/"
python3 - "$task_output" "$task_patch_dir" <<'PY'
import hashlib, json, pathlib, sys
out, package = map(pathlib.Path,sys.argv[1:])
record = {'source':json.loads((package/'manifest.json').read_text()),
          'build':'X64 GCC5 DEBUG FD_SIZE_4MB',
          'scope':'isolated artifacts; not installed; never replace an existing VM VARS file',
          'artifacts':{p.name:{'bytes':p.stat().st_size,'sha256':hashlib.sha256(p.read_bytes()).hexdigest()}
                       for p in out.glob('*.fd')}}
(out/'build-manifest.json').write_text(json.dumps(record,indent=2)+'\n')
PY
echo "Isolated firmware artifacts: $task_output"
