#!/usr/bin/env bash
# Run as the desktop user, in the installed guest. No sudo, input injection or reboot.
set -euo pipefail
export LC_ALL=C

usage() {
    echo 'Usage: bash stage0-guest.sh inspect'
    echo '       bash stage0-guest.sh create /absolute/new-file'
    echo '       bash stage0-guest.sh verify /absolute/same-file HOST_SHA256 HOST_BOOT_ID'
}
[[ $# -gt 0 ]] || { usage >&2; exit 2; }
case "$1" in
    inspect) [[ $# == 1 ]] || { usage >&2; exit 2; } ;;
    create) [[ $# == 2 ]] || { usage >&2; exit 2; } ;;
    verify) [[ $# == 4 ]] || { usage >&2; exit 2; } ;;
    *) usage >&2; exit 2 ;;
esac
if [[ $EUID == 0 ]]; then
    echo 'ERROR: run as the unprivileged desktop user, without sudo.' >&2
    exit 2
fi
if ! command -v python3 >/dev/null 2>&1; then
    echo 'UNAVAILABLE: python3 is required (stdlib fsync, SHA-256 and bounded probes); nothing created.' >&2
    exit 2
fi

python3 - "$@" <<'PY'
import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys

SIZE = 1024 * 1024
VOLATILE_FILESYSTEMS = {'overlay', 'squashfs', 'tmpfs', 'ramfs', 'devtmpfs'}

def emit(kind, **fields):
    print(json.dumps(dict(kind=kind, **fields), ensure_ascii=True), flush=True)

def probe(tool, args, validate=None):
    if not shutil.which(tool):
        emit('probe', tool=tool, state='unavailable', reason='tool missing')
        return False
    try:
        result = subprocess.run([tool] + args, capture_output=True, text=True,
                                errors='replace', timeout=30, check=False)
        renderers = []
        for line in result.stdout.splitlines():
            if 'OpenGL renderer string:' in line or re.match(r'\s*deviceName\s*=', line):
                name = re.split(r':|=', line, maxsplit=1)[1].strip()
                lower = name.lower()
                classification = ('software' if any(x in lower for x in
                                  ('llvmpipe', 'lavapipe', 'softpipe', 'swrast', 'swiftshader',
                                   'software rasterizer', 'gdi generic'))
                                  else 'virgl' if 'virgl' in lower
                                  else 'venus' if 'venus' in lower else 'other_or_unknown')
                renderers.append(dict(name=name, classification=classification))
        identified = tool not in ('glxinfo', 'vulkaninfo') or bool(renderers)
        state = 'failed' if result.returncode != 0 else 'ok' if identified else 'renderer_unavailable'
        emit('probe', tool=tool, args=args, state=state,
             exit_code=result.returncode, renderers=renderers, stdout=result.stdout, stderr=result.stderr)
        if result.returncode != 0 or not identified:
            return False
        if validate:
            validate(result.stdout)
        return True
    except (OSError, subprocess.TimeoutExpired) as error:
        emit('probe', tool=tool, state='failed', reason=str(error))
        return False

def validate_mount(output, role):
    # The raw findmnt JSON has already been emitted by probe, including on rejection.
    try:
        data = json.loads(output)
    except ValueError as error:
        raise ValueError(f'{role} mount evidence is invalid findmnt JSON: {error}') from error
    rows = data.get('filesystems') if isinstance(data, dict) else None
    if not isinstance(rows, list) or len(rows) != 1 or not isinstance(rows[0], dict):
        raise ValueError(f'{role} mount evidence must identify exactly one filesystem')
    mount = rows[0]
    for key in ('source', 'target', 'fstype', 'options'):
        if not isinstance(mount.get(key), str) or not mount[key].strip():
            raise ValueError(f'{role} mount evidence missing {key}')
    fstype = mount['fstype'].strip().lower()
    if fstype in VOLATILE_FILESYSTEMS:
        raise ValueError(f'{role} mount filesystem {fstype} is unsuitable for persistence acceptance')
    if role == 'root' and mount['target'] != '/':
        raise ValueError('root mount evidence does not identify /')
    emit('mount_checked', role=role, source=mount['source'], target=mount['target'], fstype=fstype)

def boot_id():
    with open('/proc/sys/kernel/random/boot_id', encoding='ascii') as stream:
        return stream.read().strip()

def path_arg():
    path = sys.argv[2]
    if not os.path.isabs(path) or os.path.normpath(path) != path:
        raise ValueError('use a normalized absolute file path, saved independently on the host')
    parent = os.path.dirname(path)
    if os.path.realpath(parent) != parent:
        raise ValueError('parent path must not contain symlinks')
    return path

try:
    action = sys.argv[1]
    emit('context', action=action, boot_id=boot_id(), uid=os.geteuid(),
         display=os.environ.get('DISPLAY'), wayland_display=os.environ.get('WAYLAND_DISPLAY'),
         xdg_session_type=os.environ.get('XDG_SESSION_TYPE'),
         renderer_overrides={key: value for key, value in os.environ.items()
                             if key.startswith(('LIBGL_', 'MESA_', 'VK_', 'DRI_'))})
    root_ok = probe('findmnt', ['--json', '--target', '/', '--output', 'SOURCE,TARGET,FSTYPE,OPTIONS'],
                    validate=(lambda output: validate_mount(output, 'root')) if action != 'inspect' else None)
    if action == 'inspect':
        # Full outputs retained; renderer names/CPU fallbacks must be interpreted by the reviewer.
        gl_ok = probe('glxinfo', ['-B'])
        vk_ok = probe('vulkaninfo', ['--summary'])
        emit('inspection', complete=root_ok and gl_ok and vk_ok,
             note='GLX is the active user GLX path (possibly Xwayland); Vulkan enumerates devices, not compositor selection.')
        sys.exit(0 if root_ok and gl_ok and vk_ok else 2)

    path = path_arg()
    if not root_ok or not probe('findmnt', ['--json', '--target', os.path.dirname(path),
                                          '--output', 'SOURCE,TARGET,FSTYPE,OPTIONS'],
                               validate=lambda output: validate_mount(output, 'target')):
        raise RuntimeError('root/file mount evidence unavailable; nothing created or verified')
    if action == 'create':
        # Exclusive creation: never replace or truncate an existing file or follow a symlink.
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, 'wb') as stream:
            data = os.urandom(SIZE)
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        directory = os.open(os.path.dirname(path), os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
        emit('created', path=path, bytes=SIZE, sha256=hashlib.sha256(data).hexdigest(),
             boot_id=boot_id(), file_fsync=True, directory_fsync=True,
             note='Save path, SHA-256 and boot_id independently on the host BEFORE reboot; creation alone is not persistence proof.')
    else:
        expected, before_boot = sys.argv[3:5]
        if not re.fullmatch(r'[a-fA-F0-9]{64}', expected):
            raise ValueError('expected SHA-256 must be the 64 hex characters independently recorded on the host')
        if not re.fullmatch(r'[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}', before_boot):
            raise ValueError('expected pre-reboot boot_id must be independently recorded on the host')
        if boot_id().lower() == before_boot.lower():
            raise ValueError('boot_id unchanged: a guest reboot has not been demonstrated')
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        with os.fdopen(fd, 'rb') as stream:
            info = os.fstat(stream.fileno())
            if not stat.S_ISREG(info.st_mode) or info.st_size != SIZE:
                raise ValueError('expected the same regular 1 MiB file')
            actual = hashlib.sha256(stream.read(SIZE + 1)).hexdigest()
        matched = actual == expected.lower()
        emit('verified', path=path, bytes=info.st_size, expected_sha256=expected.lower(),
             actual_sha256=actual, before_boot_id=before_boot, boot_id=boot_id(), matched=matched)
        if not matched:
            raise ValueError('SHA-256 mismatch against independent host expectation')
except (OSError, ValueError, RuntimeError) as error:
    emit('error', message=str(error))
    sys.exit(2)
PY
