#!/usr/bin/env bash
# Build only in the delegated worktree. No install, VM launch, or elevation.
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
test -f "$headers/vulkan/vulkan_win32.h"
python3 - "$source" "$package" <<'PY'
import hashlib, json, pathlib, sys
source, package = map(pathlib.Path, sys.argv[1:])
record = json.loads((package/'blit-diagnostics-manifest.json').read_text())
for f in record['files']:
    assert hashlib.sha256((source/f['path']).read_bytes()).hexdigest() == f['after_sha256'], f['path']
assert hashlib.sha256((package/'blit-diagnostics.patch').read_bytes()).hexdigest() == record['patch_sha256']
PY
if [ ! -f "$root/build/build.ninja" ]; then
  meson setup "$root/build" "$source" --cross-file "$REIMS_VIRGL_CROSS_FILE" \
    -Dvenus=true -Dvulkan-dload=true -Dvideo=true -Dtests=false -Dplatforms=egl \
    "-Dc_args=-I$headers -DREIMS_BLIT_DIAGNOSTICS"
fi
ninja -C "$root/build" -j 6 src/libvirglrenderer-1.dll
cp -- "$root/build/src/libvirglrenderer-1.dll" "$root/libvirglrenderer-1.dll"
python3 - "$root" "$package" "$REIMS_VIRGL_CROSS_FILE" "$source" "$headers" <<'PY'
import hashlib, json, pathlib, subprocess, sys
root, package, cross, source, headers = map(pathlib.Path, sys.argv[1:])
digest = lambda p: hashlib.sha256(p.read_bytes()).hexdigest()
dll = root / 'libvirglrenderer-1.dll'
source_files = sorted(p for p in source.rglob('*') if p.is_file())
record = dict(schema=1, dll=str(dll), sha256=digest(dll), bytes=dll.stat().st_size,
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
