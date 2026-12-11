#!/usr/bin/env bash
# Build a new combined Venus/video DLL; never install or launch a VM.
set -euo pipefail
if [ "$#" -ne 3 ]; then
  echo 'usage: build-isolated.sh CLEAN_PINNED_CHECKOUT NEW_OUTPUT VULKAN_WIN32_HEADER' >&2
  exit 2
fi
task_package=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
task_source=$(cd -- "$1" && pwd)
task_output=$(realpath -m -- "$2")
task_header=$(realpath -- "$3")
test "$(git -C "$task_source" rev-parse HEAD)" = e80354b8f5a0dedc62374b905a181874682659cc
test -z "$(git -C "$task_source" status --porcelain --untracked-files=all)"
test ! -e "$task_output"
python3 - "$task_package" "$task_source" "$task_header" <<'PY'
import hashlib,json,pathlib,subprocess,sys
package,source,header=map(pathlib.Path,sys.argv[1:])
m=json.loads((package/'manifest.json').read_text())
digest=lambda p:hashlib.sha256(p.read_bytes()).hexdigest()
assert digest(header)==m['build_support']['vulkan_win32']['sha256']
for name,want in [('h264-short-config.patch',m['patch_sha256']),('windows-build-support.patch',m['build_support']['patch_sha256'])]:
 p=package/name;assert digest(p)==want
 subprocess.run(['git','-c','core.autocrlf=false','apply','--check',str(p)],cwd=source,check=True)
for name in ['h264-short-config.patch','windows-build-support.patch']:
 p=package/name
 subprocess.run(['git','-c','core.autocrlf=false','apply',str(p)],cwd=source,check=True)
assert digest(source/m['path'])==m['after_sha256']
for record in m['build_support']['files']:assert digest(source/record['path'])==record['after_sha256']
PY
mkdir -- "$task_output"
mkdir -p -- "$task_output/headers/vulkan" "$task_output/tests"
cp -- "$task_header" "$task_output/headers/vulkan/vulkan_win32.h"
cp -- "$task_source"/src/venus/venus-protocol/{vulkan.h,vulkan_core.h,vk_platform.h} "$task_output/headers/vulkan/"
cp -R -- "$task_source/src/venus/venus-protocol/vk_video" "$task_output/headers/vulkan/"
python3 "$task_package/test-config.py" --source "$task_source/src/vrend/virgl_video_win32.c" --temp-root "$task_output/tests" --mutation-check
# Supply CC/AR/pkg-config via a Meson cross file; standard host environment is
# honored. Windows dependencies (epoxy etc.) must be installed in that sysroot.
: "${REIMS_VIRGL_CROSS_FILE:?set the absolute Meson Windows cross-file path}"
meson setup "$task_output/build" "$task_source" --cross-file "$REIMS_VIRGL_CROSS_FILE" \
  -Dvenus=true -Dvulkan-dload=true -Dvideo=true -Dtests=false -Dplatforms=egl \
  "-Dc_args=-I$task_output/headers"
ninja -C "$task_output/build" src/libvirglrenderer-1.dll
cp -- "$task_output/build/src/libvirglrenderer-1.dll" "$task_output/"
python3 - "$task_package" "$task_output" <<'PY'
import hashlib,json,pathlib,sys
package,out=map(pathlib.Path,sys.argv[1:]);dll=out/'libvirglrenderer-1.dll'
record=dict(source=json.loads((package/'manifest.json').read_text()),bytes=dll.stat().st_size,
 sha256=hashlib.sha256(dll.read_bytes()).hexdigest(),scope='isolated combined DLL; not installed or guest-validated by this script')
(out/'build-manifest.json').write_text(json.dumps(record,indent=2)+'\n')
PY
