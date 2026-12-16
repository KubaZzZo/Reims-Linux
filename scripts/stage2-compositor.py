#!/usr/bin/env python3
"""Collect Stage 2 X11 controls as the desktop user. Never unlock or change KWin preferences.

Use --session kde-x11|xfce-x11 --compositor enabled|disabled and a fresh label.
The existing repeat runner owns browser output. GLX swap returns and browser rAF
are client observations, not compositor-internal frame or scanout timestamps.
"""
import argparse
import ast
import ctypes as c
import importlib.util
import json
import math
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import time
import uuid

DESKTOP = {'kde-x11': ('plasmashell', 'kwin_x11'), 'xfce-x11': ('xfce4-session', 'xfwm4')}
XFCONF = ['xfconf-query', '-c', 'xfwm4', '-p', '/general/use_compositing']
MODE = ('1920x1080', 60.0)
SOFTWARE = re.compile('llvmpipe|lavapipe|softpipe|swrast|swiftshader|software|pixman|osmesa', re.I)


def require(ok, error):
    if not ok:
        raise RuntimeError(error)


def save(path, data):
    with path.open('x', encoding='utf-8') as stream:
        json.dump(data, stream, indent=2, allow_nan=False)


def read(path):
    return json.loads(path.read_text(encoding='utf-8'))


def run(env, *argv, timeout=8):
    p = subprocess.run(argv, env=env, capture_output=True, text=True, errors='replace', timeout=timeout)
    require(p.returncode == 0, f'{argv[0]} failed ({p.returncode}): {p.stderr[-600:]}')
    return p.stdout.strip()


def unique(items, name):
    require(len(items) == 1, f'Missing or ambiguous {name}')
    return items[0]


def field(text, name):
    return unique(re.findall(rf'^[ 	]*{name}[ 	]*:[ 	]*(.+)$', text, re.I | re.M), name).strip()


def renderer(value):
    name = re.sub(r'^mesa\s*(?:--|:)\s*', '', ' '.join(value.lower().split()))
    require(re.fullmatch(r'virgl \(.+\)', name) and not SOFTWARE.search(name)
            and not re.search(r'\b(unknown|null|none|generic)\b', name), f'Unverified renderer: {value}')
    return name


def glx(text):
    require(all(field(text, key).lower() == 'yes' for key in ('direct rendering', 'Accelerated')),
            'GLX direct acceleration unverified')
    return renderer(field(text, 'OpenGL renderer string'))


def mode(text):
    active = []
    output = None
    for line in text.splitlines():
        if line and not line[0].isspace():
            output = line.split()[0]
        elif output == 'Virtual-1' and '*' in line:
            name, *rates = line.split()
            require(re.fullmatch(r'\d+x\d+', name), 'Unknown mode')
            active.extend((name, float(r.rstrip('*+'))) for r in rates if '*' in r)
    name, hz = unique(active, 'Virtual-1 mode')
    require(0 < hz < 1000, 'Unknown refresh rate')
    return name, hz


def controlled(current):
    return current[0] == MODE[0] and abs(current[1] - MODE[1]) < .1


def session(kind):
    uid = os.getuid()
    require(uid != 0, 'Run as the desktop user')
    desktop, wm = DESKTOP[kind]
    processes = {desktop: [], wm: []}
    for proc in Path('/proc').glob('[0-9]*'):
        try:
            if proc.stat().st_uid != uid:
                continue
            comm = (proc/'comm').read_text().strip()
            if comm in processes:
                processes[comm].append(proc)
        except (FileNotFoundError, ProcessLookupError, UnicodeError):
            continue
    shell, manager = (unique(paths, name) for name, paths in processes.items())
    keys = ('DISPLAY', 'XAUTHORITY', 'XDG_RUNTIME_DIR', 'DBUS_SESSION_BUS_ADDRESS',
            'XDG_SESSION_TYPE', 'XDG_CURRENT_DESKTOP', 'DESKTOP_SESSION', 'XDG_SESSION_ID')
    def environment(proc):
        items = (proc/'environ').read_bytes().decode(errors='replace').split('\0')
        return {k: v for k, _, v in (item.partition('=') for item in items) if k in keys and v}
    env, other = environment(shell), environment(manager)
    for key in ('DISPLAY', 'XDG_RUNTIME_DIR', 'DBUS_SESSION_BUS_ADDRESS', 'XDG_SESSION_TYPE'):
        require(env.get(key) and env[key] == other.get(key), f'Unverified {key}')
    require(env['XDG_SESSION_TYPE'] == 'x11' and re.fullmatch(r':\d+(?:\.0)?', env['DISPLAY']),
            'Local X11 display required')
    require(kind.split('-')[0] in env['XDG_CURRENT_DESKTOP'].lower().split(':'), 'Wrong desktop')
    sid = env.get('XDG_SESSION_ID') or run(env, 'loginctl', 'show-user', str(uid), '-p', 'Display', '--value')
    require(re.fullmatch(r'\w+', sid) and other.get('XDG_SESSION_ID', sid) == sid, 'Unverified session id')
    env = {k: v for k, v in os.environ.items() if k not in (*keys, 'WAYLAND_DISPLAY')} | env
    env.update(LC_ALL='C.UTF-8', XDG_SESSION_ID=sid)
    props = dict(line.split('=', 1) for line in run(env, 'loginctl', 'show-session', sid).splitlines() if '=' in line)
    expected = dict(Id=sid, User=str(uid), Type='x11', Active='yes', Remote='no', State='active', LockedHint='no')
    require(expected.items() <= props.items() and props.get('Display', '') in ('', env['DISPLAY']),
            'Local active unlocked X11 session unverified')
    return env, dict(uid=uid, id=sid, display=env['DISPLAY'], desktop=desktop, pid=int(shell.name), wm=int(manager.name))


def selection():
    # Run in a child so an Xlib connection error cannot bypass parent cleanup.
    x = c.CDLL('libX11.so.6')
    x.XOpenDisplay.restype = c.c_void_p
    d = c.c_void_p(x.XOpenDisplay(None))
    require(d, 'Cannot open X display')
    try:
        x.XInternAtom.restype = x.XGetSelectionOwner.restype = c.c_ulong
        atom = x.XInternAtom(d, f'_NET_WM_CM_S{x.XDefaultScreen(d)}'.encode(), 1)
        return x.XGetSelectionOwner(d, c.c_ulong(atom)) if atom else 0
    finally:
        x.XCloseDisplay(d)


def dbus(env, path, method, *args):
    return run(env, 'gdbus', 'call', '--session', '--dest', 'org.kde.KWin', '--object-path', path,
                '--method', method, *args)


def state(env, kind, pid):
    owner = int(run(env, sys.executable, '-B', __file__, '--selection'))
    require(owner >= 0, 'Unknown X11 selection')
    active = owner != 0
    data = dict(active=active, owner=owner)
    if kind == 'kde-x11':
        service = run(env, 'gdbus', 'call', '--session', '--dest', 'org.freedesktop.DBus',
                      '--object-path', '/org/freedesktop/DBus', '--method',
                      'org.freedesktop.DBus.GetConnectionUnixProcessID', 'org.kde.KWin')
        require(service == f'(uint32 {pid},)', 'KWin bus PID mismatch')
        data['bus_pid'] = pid
    if active:
        prop = run(env, 'xprop', '-id', str(owner), '_NET_WM_PID')
        # KWin selection windows may omit _NET_WM_PID. The bus service must
        # independently belong to the exact same-UID kwin_x11 process.
        missing = re.fullmatch(r'_NET_WM_PID:\s+not found\.?|_NET_WM_PID: no such atom on any window\.', prop)
        require((kind == 'kde-x11' and missing) or prop == f'_NET_WM_PID(CARDINAL) = {pid}',
                'Unverified compositor PID')
        data['selection_pid'] = None if missing else pid
    if kind == 'xfce-x11':
        require(run(env, *XFCONF) == str(active).lower(), 'xfwm4 property and X11 disagree')
    else:
        raw = dbus(env, '/Compositor', 'org.freedesktop.DBus.Properties.Get',
                   'org.kde.kwin.Compositing', 'active')
        require(raw == f'(<{str(active).lower()}>,)', 'KWin D-Bus and X11 disagree')
        support, = ast.literal_eval(dbus(env, '/KWin', 'org.kde.KWin.supportInformation'))
        data['support'] = support
        if active:
            require(re.search(r'^Compositing is active\b', support, re.M) and
                    field(support, 'Compositing Type').lower().startswith('opengl'), 'KWin OpenGL unverified')
            data['renderer'] = renderer(field(support, 'OpenGL renderer string'))
        else:
            require(re.search(r'^Compositing is (not active|disabled|suspended)\b', support, re.M),
                    'KWin inactive state unverified')
    return data


def change(env, kind, active):
    if kind == 'xfce-x11':
        run(env, *XFCONF, '-s', str(active).lower())
    else:
        dbus(env, '/Compositor', 'org.kde.kwin.Compositing.' + ('resume' if active else 'suspend'))


def wait_state(env, args, pid, target):
    end = time.monotonic() + args.state_timeout
    while True:
        try:
            current = state(env, args.session, pid)
            require(current['active'] is target, f'Expected compositor active={target}')
            return current
        except RuntimeError:
            if time.monotonic() >= end:
                raise
            time.sleep(.2)


def check_browser(args, identity, boot, expected):
    root = args.output
    context = read(root/'context.json')
    require(context['boot_id'] == boot and context['desktop'] == identity['desktop']
            and context['environment']['DISPLAY'] == identity['display']
            and context['environment']['XDG_SESSION_TYPE'] == 'x11'
            and context['label'] == args.label and context['repeat_count'] == args.repeats
            and context.get('anchors', False) is args.anchors, 'Repeat context mismatch')
    require(context['glxinfo']['code'] == 0 and glx(context['glxinfo']['stdout']) == expected
            and context['resolution']['code'] == 0 and controlled(mode(context['resolution']['stdout'])),
            'Repeat display or renderer mismatch')
    order = ['mixed', 'webgl', 'webgl', 'mixed'] * args.repeats
    trials = {f'{i:02d}-{name}': name for i, name in enumerate(order[:2*args.repeats], 1)}
    require({p.name for p in root.iterdir() if p.is_dir() and p.name != 'probes'} == trials.keys(),
            'Unexpected or incomplete repeat schedule')
    viewport = dict(width=1920, height=1080, dpr=1, screenWidth=1920, screenHeight=1080)
    counts, pages = {}, set()
    for name, workload in trials.items():
        trial = root/name
        page = read(trial/'browser.json')
        require(page['schemaVersion'] == 2 and page['mode'] == args.label and page['workload'] == workload
                and page['validVisibleRun'] is True and page['visibility'] == 'visible'
                and page['visibilityChanges'] and all(v['state'] == 'visible' for v in page['visibilityChanges'])
                and page['viewport'] == viewport and page['canvas'] == dict(width=1920, height=1080),
                f'{name}: browser identity or visibility')
        web = page['webgl']
        require(web['available'] is True and web['contextLost'] is False and web['finalError'] == 0
                and web['pixelPass'] is True, f'{name}: WebGL pixel/context failure')
        for value in (web.get('renderer'), web.get('unmaskedRenderer')):
            if value:
                require(not SOFTWARE.search(value) and ('virgl' not in value.lower() or renderer(value) == expected),
                        f'{name}: conflicting WebGL renderer')
        intervals = page['frameIntervals']
        samples = intervals['samples']
        require(2 <= len(samples) == intervals['count'] and
                all(type(v) in (int, float) and math.isfinite(v) and v > 0
                    for v in samples + [intervals[k] for k in ('p50', 'p95', 'p99', 'max')]) and
                samples == [f['interval'] for f in page['frames'] if f['measured'] is True] and
                all(f['visibility'] == 'visible' and viewport.items() <= f.items() for f in page['frames']),
                f'{name}: incomplete frame data')
        if args.anchors:
            anchors = page['browserGuestAnchors']
            injection = read(trial/'input-injection.json')
            rows = [json.loads(line) for line in (trial/'browser-anchors.jsonl').read_text().splitlines()]
            require(anchors['valid'] is True and anchors['guestBootId'] == boot and anchors['errors'] == []
                    and anchors['pageId'] and anchors['pageId'] not in pages and injection['sent'] is True
                    and anchors['pageId'] == injection['pageId'] and injection['guestBootId'] == boot
                    and 9 <= len(rows) == len(anchors['samples']) <= 64 and rows[3] == injection['measuringAnchor']
                    and all(row['sequence'] == i and row['pageId'] == anchors['pageId'] and row['guestBootId'] == boot
                            and row.items() <= anchors['samples'][i].items() for i, row in enumerate(rows)),
                    f'{name}: missing or inconsistent anchor evidence')
            pages.add(anchors['pageId'])
        screen = read(trial/'screen-result.json')
        require(screen['code'] == 0 and controlled(mode(screen['stdout'])) and
                read(trial/'screenshot-result.json')['code'] == 0 and (trial/'browser.png').stat().st_size,
                f'{name}: screen or screenshot missing')
        commands = read(trial/'support-commands.json')
        require(len(commands) == 4 and all(cmd['code'] == 0 for cmd in commands), f'{name}: about:support failed')
        support = (trial/'firefox-support.txt').read_text(encoding='utf-8')
        support = '\n'.join(line.strip() for line in support.splitlines())
        drivers = re.findall(r'^WebGL [12] Driver Renderer[ \t:]+(.+)$', support, re.M | re.I)
        require(re.findall(r'^Compositing[ \t:]+(.+)$', support, re.M) == ['WebRender'] and drivers
                and all(renderer(d) == expected for d in drivers), f'{name}: Firefox renderer mismatch')
        counts[name] = len(samples)
    return counts


def gl_probe(seconds, limit):
    """One short-lived GLX client. Its X11 and GL resources die with this process."""
    ptr, xid, integer = c.c_void_p, c.c_ulong, c.c_int
    class Visual(c.Structure):
        _fields_ = [('visual', ptr), ('id', xid), ('screen', integer), ('depth', integer)]

    class Attributes(c.Structure):
        _fields_ = [('background_pixmap', xid), ('background_pixel', xid), ('border_pixmap', xid),
                    ('border_pixel', xid), ('bit_gravity', integer), ('win_gravity', integer),
                    ('backing_store', integer), ('backing_planes', xid), ('backing_pixel', xid),
                    ('save_under', integer), ('event_mask', c.c_long), ('do_not_propagate_mask', c.c_long),
                    ('override_redirect', integer), ('colormap', xid), ('cursor', xid)]

    x, gl = c.CDLL('libX11.so.6'), c.CDLL('libGL.so.1')
    x.XOpenDisplay.restype = gl.glXCreateContext.restype = ptr
    x.XRootWindow.restype = x.XCreateWindow.restype = x.XCreateColormap.restype = xid
    gl.glXChooseVisual.restype = c.POINTER(Visual)
    gl.glGetString.restype = c.c_char_p
    gl.glClearColor.argtypes = [c.c_float] * 4
    gl.glVertex2f.argtypes = [c.c_float] * 2
    display = ptr(x.XOpenDisplay(None))
    require(display, 'XOpenDisplay failed')
    screen = x.XDefaultScreen(display)
    root = xid(x.XRootWindow(display, screen))
    visual = gl.glXChooseVisual(display, screen, (integer * 9)(4, 5, 8, 1, 9, 1, 10, 1, 0))
    require(visual, 'No double buffered GLX visual')
    v = ptr(visual.contents.visual)
    attrs = Attributes(colormap=x.XCreateColormap(display, root, v, 0))
    window = xid(x.XCreateWindow(display, root, 80, 80, 960, 540, 0, visual.contents.depth, 1,
                                 v, xid((1 << 13) | (1 << 3)), c.byref(attrs)))
    x.XStoreName(display, window, b'Stage 2 GLX timing')
    x.XMapWindow(display, window)
    x.XSync(display, 0)
    context = ptr(gl.glXCreateContext(display, visual, None, 1))
    require(context and gl.glXMakeCurrent(display, window, context) and gl.glXIsDirect(display, context),
            'Direct GLX context unavailable')
    name = renderer(gl.glGetString(0x1F01).decode())
    gl.glViewport(0, 0, 960, 540)
    frames = []
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline and len(frames) < limit:
        begin = time.monotonic_ns()
        gl.glClearColor(.03, .06, .10, 1.)
        gl.glClear(0x4000)
        gl.glBegin(4)  # GL_TRIANGLES
        gl.glVertex2f(-.75, -.65)
        gl.glVertex2f(.75, -.65)
        gl.glVertex2f(.3 * math.sin(len(frames) * .03), .8)
        gl.glEnd()
        gl.glFinish()
        swap = time.monotonic_ns()
        gl.glXSwapBuffers(display, window)
        end = time.monotonic_ns()
        require(gl.glGetError() == 0, 'GL error')
        frames.append(dict(start_ns=begin, swap_start_ns=swap, swap_done_ns=end))
    x.XSync(display, 0)
    print(json.dumps(dict(renderer=name, display=os.environ['DISPLAY'], frames=frames,
                          clock='CLOCK_MONOTONIC', scope='GLX draw + glFinish, swap call return')))


def pure_gl(args, env, expected):
    raw = json.loads(run(env, sys.executable, '-B', __file__, '--gl-child', str(args.gl_seconds),
                         str(args.gl_max_frames), timeout=args.gl_seconds + 12))
    save(args.output/'probes'/'gl-frames.json', raw)
    frames = raw['frames']
    require(raw['display'] == env['DISPLAY'] and renderer(raw['renderer']) == expected
            and args.gl_min_frames <= len(frames) <= args.gl_max_frames, 'GL identity or frame count')
    previous, intervals = 0, []
    for frame in frames:
        start, swap, end = (frame[k] for k in ('start_ns', 'swap_start_ns', 'swap_done_ns'))
        require(all(type(v) is int for v in (start, swap, end)) and previous <= start < swap < end,
                'Invalid GL monotonic timestamps')
        if previous:
            intervals.append((end - previous) / 1e6)
        previous = end
    intervals.sort()
    return dict(frame_count=len(frames), swap_return_ms={
        f'p{q}': intervals[math.ceil(len(intervals)*q/100)-1] for q in (50, 95, 99, 100)})



def weston(env, folder):
    runtime = folder/'runtime'
    runtime.mkdir(mode=0o700)
    child = {k: v for k, v in env.items() if k not in ('DISPLAY', 'DBUS_SESSION_BUS_ADDRESS', 'WAYLAND_SOCKET')}
    child.update(XDG_RUNTIME_DIR=str(runtime), WAYLAND_DISPLAY='stage2', XDG_CONFIG_HOME=str(runtime))
    option = '--renderer=gl' if '--renderer' in run(child, 'weston', '--help') else '--use-gl'
    log = folder/'weston.log'
    with log.open('xb') as stream:
        process = subprocess.Popen(['weston', '--backend=headless-backend.so', '--socket=stage2',
                                    '--no-config', '--idle-time=0', option], env=child, stdout=stream,
                                   stderr=subprocess.STDOUT, start_new_session=True)
        try:
            end = time.monotonic() + 8
            while not (runtime/'stage2').is_socket():
                require(process.poll() is None and time.monotonic() < end, 'Weston startup failed')
                time.sleep(.1)
            info = run(child, shutil.which('wayland-info') or 'weston-info')
            save(folder/'interfaces.json', info)
            require('wl_compositor' in info and process.poll() is None, 'Weston compositor unavailable')
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=3)
    value = unique(re.findall(r'GL renderer:\s*(.+)', log.read_text(errors='replace')), 'Weston GL renderer')
    return dict(renderer=renderer(value), scope='private headless Weston GL startup and registry')


def venus(env, folder):
    summary = run(env, 'vulkaninfo', '--summary', timeout=25)
    save(folder/'devices.json', summary)
    candidates = []
    for index, block in re.findall(r'^GPU(\d+):\s*$(.*?)(?=^GPU\d+:|\Z)', summary, re.M | re.S):
        props = dict(re.findall(r'^\s*(\w+)[ \t]*=[ \t]*(.+)$', block, re.M))
        if 'venus' in (props.get('driverName', '') + props.get('driverID', '')).lower():
            name = props['deviceName'].strip()
            require(name and not SOFTWARE.search(name) and re.fullmatch(
                r'PHYSICAL_DEVICE_TYPE_(INTEGRATED|DISCRETE|VIRTUAL)_GPU', props['deviceType']), 'Unknown Venus GPU')
            candidates.append((index, name))
    index, name = unique(candidates, 'Venus GPU')
    p = subprocess.run(['vkcube', '--gpu_number', index, '--c', '30'], env=env, capture_output=True,
                       text=True, timeout=20, check=True)
    output = p.stdout + '\n' + p.stderr
    save(folder/'cube.json', output)
    lines = re.findall(r'^Selected GPU .+$', output, re.M)
    require(re.fullmatch(rf'Selected GPU {index}: {re.escape(name)}, type: (?!.*CPU).+',
                         unique(lines, 'selected GPU'), re.I), 'vkcube device mismatch')
    return dict(device=name, index=index, scope='30-frame Venus vkcube completion, visibility unverified')


def browser(args, env, identity):
    path = Path(__file__).with_name('stage2-repeat.py')
    spec = importlib.util.spec_from_file_location('repeat', path)
    repeat = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(repeat)
    # The wrapper already reserved this exact directory. Only acknowledge the
    # first mkdir for the same empty directory. Trial paths are ordinary Paths.
    root = args.output
    reserved = root.stat()

    class ReservedOutput:
        claimed = False

        def mkdir(self, *, parents, exist_ok):
            require(not self.claimed and parents and not exist_ok and not root.is_symlink()
                    and os.path.samestat(root.stat(), reserved) and not any(root.iterdir()), 'Output changed')
            self.claimed = True

        def __truediv__(self, name):
            return root/name

    # Bind this private module to the verified desktop, including its Xauthority.
    repeat.desktop_environment = lambda desktop: env.copy()
    repeat.run(argparse.Namespace(output=ReservedOutput(), desktop=identity['desktop'], label=args.label,
                                  repeats=args.repeats, port=args.port, anchors=args.anchors))


def primary(args, record):
    env, identity = session(args.session)
    record['identity'] = identity
    pid = identity['wm']
    target = args.compositor == 'enabled'
    initial = record['initial'] = state(env, args.session, pid)
    original = record['initial_mode'] = mode(run(env, 'xrandr', '--current'))
    expected = record['renderer'] = glx(run(env, 'glxinfo', '-B'))
    changed = initial['active'] != target
    restore = record['restoration'] = dict(verified=False, changed=changed)
    try:
        if changed:
            change(env, args.session, target)
        if not controlled(original):
            run(env, 'xrandr', '--output', 'Virtual-1', '--mode', '1920x1080', '--rate', '60')
        def verify(stage):
            actual = record[stage] = wait_state(env, args, pid, target)
            require(session(args.session)[1] == identity and controlled(mode(run(env, 'xrandr', '--current'))),
                    'Session or mode changed')
            require(glx(run(env, 'glxinfo', '-B')) == expected, 'GLX renderer changed')
            if target and args.session == 'kde-x11':
                require(actual['renderer'] == expected, 'KWin GLX mismatch')
        verify('before')
        if args.workload != 'pure-gl':
            browser(args, env, identity)
            verify('after_browser')
            record['browser'] = check_browser(args, identity, record['boot_id'], expected)
        (args.output/'probes').mkdir()
        if args.workload != 'browser':
            record['pure_gl'] = pure_gl(args, env, expected)
            verify('after_gl')
    finally:
        # Restore independently even when an apply command timed out after taking effect.
        try:
            if changed:
                change(env, args.session, initial['active'])
        finally:
            try:
                if mode(run(env, 'xrandr', '--current')) != original:
                    run(env, 'xrandr', '--output', 'Virtual-1', '--mode', original[0], '--rate', str(original[1]))
            finally:
                try:
                    restore['mode'] = mode(run(env, 'xrandr', '--current'))
                finally:
                    restored = restore['state'] = wait_state(env, args, pid, initial['active'])
                require(restore['mode'] == original and restored.get('renderer') == initial.get('renderer'),
                        'Restoration readback mismatch')
                restore['verified'] = True
    return env


def boot_id():
    return str(uuid.UUID(Path('/proc/sys/kernel/random/boot_id').read_text().strip()))


def execute(args):
    root = args.output
    root.mkdir(mode=0o700, parents=True, exist_ok=False)
    record = dict(schema=1, started_ns=time.time_ns(), args=vars(args) | {'output': str(root)},
                  passed=False, errors=[], auxiliary={})
    try:
        record['boot_id'] = boot_id()
        require(record['boot_id'] and uuid.UUID(record['boot_id']).int, 'Invalid boot ID')
        if args.session in DESKTOP:
            env = primary(args, record)
            requested = args.auxiliary
        else:
            (root/'probes').mkdir()
            requested = args.session
            env = os.environ.copy()
            if requested == 'venus':
                matches = []
                for kind in DESKTOP:
                    try:
                        matches.append(session(kind))
                    except (OSError, KeyError, RuntimeError):
                        continue
                env, record['identity'] = unique(matches, 'local X11 desktop')
        for name, sample in [('weston', weston), ('venus', venus)]:
            if requested in ('all', name):
                folder = root/'probes'/name
                folder.mkdir()
                try:
                    record['auxiliary'][name] = sample(env, folder)
                except Exception as error:
                    record['errors'].append(f'{name}: {error}')
        require(record['boot_id'] == boot_id(), 'Boot changed')
        record['passed'] = not record['errors']
    except (Exception, KeyboardInterrupt) as error:
        record['errors'].append(repr(error))
    record['finished_ns'] = time.time_ns()
    save(root/'compositor-context.json', record)
    result = {key: record.get(key) for key in ('passed', 'errors', 'restoration', 'auxiliary')}
    save(root/'result.json', result)
    return result


def arguments(argv):
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--session', required=True, choices=(*DESKTOP, 'weston', 'venus'))
    p.add_argument('--compositor', choices=('enabled', 'disabled'))
    p.add_argument('--workload', choices=('browser', 'pure-gl', 'both'), default='browser')
    p.add_argument('--repeats', type=int, choices=range(1, 7), default=3)
    p.add_argument('--output', required=True, type=Path)
    p.add_argument('--label', required=True)
    p.add_argument('--anchors', action='store_true')
    p.add_argument('--port', type=int, default=8800)
    p.add_argument('--state-timeout', type=float, default=10)
    p.add_argument('--gl-seconds', type=int, default=5)
    p.add_argument('--gl-min-frames', type=int, default=60)
    p.add_argument('--gl-max-frames', type=int, default=5000)
    p.add_argument('--auxiliary', choices=('none', 'weston', 'venus', 'all'), default='none')
    a = p.parse_args(argv)
    if not re.fullmatch(r'[\w.-]{1,64}', a.label) or a.label in ('.', '..'):
        p.error('Invalid label')
    if not (0 <= a.state_timeout <= 60 and 1 <= a.port <= 65536 - 2*a.repeats and
            1 <= a.gl_seconds <= 60 and 10 <= a.gl_min_frames <= a.gl_max_frames <= 10000):
        p.error('Invalid timeout, port or GL bounds')
    if a.session in DESKTOP:
        if not a.compositor or (a.anchors and a.workload == 'pure-gl'):
            p.error('Specify compositor and use anchors only with browser trials')
    elif a.compositor or a.anchors or a.workload != 'browser' or a.auxiliary != 'none':
        p.error('Standalone auxiliary sessions cannot take primary controls')
    a.output = a.output.absolute()
    return a


if __name__ == '__main__':
    if sys.argv[1:] == ['--selection']:
        print(selection())
    elif sys.argv[1:2] == ['--gl-child']:
        seconds, limit = map(int, sys.argv[2:])
        require(1 <= seconds <= 60 and 10 <= limit <= 10000, 'Invalid probe bounds')
        gl_probe(seconds, limit)
    else:
        sys.dont_write_bytecode = True
        signal.signal(signal.SIGTERM, signal.default_int_handler)
        if hasattr(signal, 'SIGHUP'):
            signal.signal(signal.SIGHUP, signal.default_int_handler)
        try:
            result = execute(arguments(sys.argv[1:]))
        except OSError as error:
            sys.exit(str(error))
        print(json.dumps(dict(passed=result['passed'], errors=result['errors'])))
        sys.exit(0 if result['passed'] else 1)
