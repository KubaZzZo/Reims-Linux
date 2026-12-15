#!/usr/bin/env bash
# Build in a new isolated output directory. No install, VM launch, or elevation.
set -euo pipefail
if [ "$#" -ne 3 ]; then
  echo 'usage: build-blit-diagnostics.sh ISOLATED_PATCHED_SOURCE OUTPUT HEADER_DIRECTORY' >&2
  exit 2
fi
package=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
source=$(cd -- "$1" && pwd)
root=$(realpath -m -- "$2")
headers=$(cd -- "$3" && pwd)
: "${REIMS_VIRGL_CROSS_FILE:?set an absolute Meson Windows cross-file path}"
if [ -e "$root" ] || [ -L "$root" ]; then
  echo 'OUTPUT must be a new directory; existing build directories are not accepted' >&2
  exit 2
fi
test -f "$headers/vulkan/vulkan_win32.h"
python3 - "$source" "$package" "$headers" <<'PY'
import hashlib, json, pathlib, sys
source, package, headers = map(pathlib.Path, sys.argv[1:])
def verify(path, expected):
    if hashlib.sha256(path.read_bytes()).hexdigest() != expected:
        raise SystemExit(f'SHA-256 mismatch: {path}')
record = json.loads((package/'blit-diagnostics-manifest.json').read_text())
for f in record['files']:
    verify(source/f['path'], f['after_sha256'])
verify(package/'blit-diagnostics.patch', record['patch_sha256'])
support = json.loads((package/'manifest.json').read_text())
verify(headers/'vulkan/vulkan_win32.h', support['build_support']['vulkan_win32']['sha256'])
PY
case "${REIMS_BUILD_COMPUTE:-0}" in
  0) compute_flag='' ;;
  1) compute_flag=' -DREIMS_XRGB_COMPUTE' ;;
  *) echo 'REIMS_BUILD_COMPUTE must be 0 or 1' >&2; exit 2 ;;
esac
mkdir -- "$root"
meson setup "$root/build" "$source" --cross-file "$REIMS_VIRGL_CROSS_FILE" \
  -Dvenus=true -Dvulkan-dload=true -Dvideo=true -Dtests=false -Dplatforms=egl \
  "-Dc_args=-I$headers -DREIMS_BLIT_DIAGNOSTICS$compute_flag"
ninja -C "$root/build" -j 6 src/libvirglrenderer-1.dll
python3 - "$root" "$package" "$REIMS_VIRGL_CROSS_FILE" "$source" "$headers" <<'PY'
import hashlib, json, os, pathlib, shutil, subprocess, sys
root, package, cross, source, headers = map(pathlib.Path, sys.argv[1:])
digest = lambda p: hashlib.sha256(p.read_bytes()).hexdigest()
built = root/'build/src/libvirglrenderer-1.dll'
if b'REIMS_BLIT_DETAIL' not in built.read_bytes():
    raise SystemExit('Built DLL is missing REIMS_BLIT_DETAIL; refusing to deliver it')
compute = os.getenv('REIMS_BUILD_COMPUTE') == '1'
if (b'REIMS_XRGB_COMPUTE' in built.read_bytes()) != compute:
    raise SystemExit('Unexpected compute configuration in DLL')
dll = root / 'libvirglrenderer-1.dll'
shutil.copyfile(built, dll)
source_files = sorted(p for p in source.rglob('*') if p.is_file())
record = dict(schema=1, dll=str(dll), sha256=digest(dll), bytes=dll.stat().st_size,
    diagnostic_marker='REIMS_BLIT_DETAIL', compute_compiled=compute,
    diagnostics=json.loads((package/'blit-diagnostics-manifest.json').read_text()),
    cross_file_sha256=digest(cross),
    tools={name: subprocess.check_output([name, '--version'], text=True).splitlines()[0]
           for name in ['meson', 'ninja', 'x86_64-w64-mingw32-clang']},
    source_files=[dict(path=str(p.relative_to(source)), sha256=digest(p))
                  for p in source_files],
    headers=[dict(path=str(p.relative_to(headers)), sha256=digest(p))
             for p in sorted(headers.rglob('*')) if p.is_file()],
    validation='cross-compiled only, not VM or GPU accepted',
    enable='Set REIMS_BLIT_DIAGNOSTICS=1 in the launching process environment')
(root/'build-manifest.json').write_text(json.dumps(record, indent=2)+'\n')
print(json.dumps({k: record[k] for k in ['dll', 'sha256', 'bytes', 'validation']}))
PY
