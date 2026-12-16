"""Run bounded, interleaved visible browser probes in an existing X11 desktop.

No VM lifecycle or package changes. Copy beside stage2-browser*. Existing
evidence is never overwritten; Firefox exits through its window close action.
"""
import argparse
import datetime
import json
import os
import pathlib
import subprocess
import threading
import time
from urllib.parse import urlencode


def write_new(path, text):
    with path.open('x', encoding='utf-8') as stream:
        stream.write(text)


def command(args, env, timeout=15):
    p = subprocess.run(args, env=env, capture_output=True, text=True,
                       errors='replace', timeout=timeout)
    return {'command': args, 'code': p.returncode, 'stdout': p.stdout, 'stderr': p.stderr}


def desktop_environment(expected):
    env = os.environ.copy()
    keys = ('DISPLAY', 'XAUTHORITY', 'XDG_RUNTIME_DIR', 'DBUS_SESSION_BUS_ADDRESS',
            'XDG_SESSION_TYPE', 'XDG_CURRENT_DESKTOP', 'DESKTOP_SESSION')
    for proc in pathlib.Path('/proc').iterdir():
        try:
            if proc.name.isdigit() and (proc/'comm').read_text().strip() == expected and proc.stat().st_uid == os.getuid():
                for item in (proc/'environ').read_bytes().split(b'\0'):
                    key, _, value = item.partition(b'=')
                    if key.decode() in keys:
                        env[key.decode()] = value.decode()
                break
        except (OSError, UnicodeError):
            continue
    else:
        raise RuntimeError('Expected desktop process absent: ' + expected)
    if env.get('XDG_SESSION_TYPE') != 'x11' or not env.get('DISPLAY'):
        raise RuntimeError('This probe requires a verified X11 desktop')
    return env


def load_sample():
    return {'unix': time.time(), 'monotonic': time.monotonic(),
            'loadavg': pathlib.Path('/proc/loadavg').read_text().strip(),
            'stat': pathlib.Path('/proc/stat').read_text().splitlines()[0],
            'meminfo': pathlib.Path('/proc/meminfo').read_text()}


def close_owned_browser(browser, env):
    if browser is not None and browser.poll() is None:
        found = command(['xdotool', 'search', '--onlyvisible', '--pid', str(browser.pid)], env)
        for window in found['stdout'].splitlines():
            command(['xdotool', 'windowclose', window], env)
        browser.wait(timeout=30)


def cleanup_trial(done, thread, server, logs, stop_file=None):
    """Release per-page resources before the outer normal browser close."""
    errors = []
    done.set()
    thread.join(timeout=2)
    try:
        if server is not None and server.poll() is None:
            if stop_file is not None:
                try:
                    stop_file.touch(exist_ok=False)
                    server.wait(timeout=5)
                except Exception as error:
                    errors.append(error)
                    if server.poll() is None:
                        server.terminate()
                        server.wait(timeout=5)
            else:
                server.terminate()
                server.wait(timeout=5)
    except Exception as error:
        errors.append(error)
    finally:
        for log in logs:
            if log is not None:
                try:
                    log.close()
                except Exception as error:
                    errors.append(error)
    if errors:
        raise RuntimeError('Trial cleanup incomplete; guest preserved: '+str(errors)) from errors[0]


def first_measuring_anchor(path, boot_id):
    """Use only complete lines from this new trial's exclusive server log."""
    if not isinstance(boot_id, str) or not boot_id.strip() or path.is_symlink():
        raise RuntimeError('Missing boot identity or redirected anchor log')
    try:
        raw = path.read_bytes()
    except FileNotFoundError:
        return None
    complete = raw.split(b'\n')[:-1]
    first = None
    previous_send = -1
    page_id = None
    for index, line in enumerate(complete):
        try:
            row = json.loads(line.decode('utf-8'))
        except (UnicodeError, ValueError):
            raise RuntimeError('Invalid current-page anchor log line') from None
        if (not isinstance(row, dict) or type(row.get('sequence')) is not int or row['sequence'] != index or
            row.get('guestBootId') != boot_id or not isinstance(row.get('pageId'), str) or not row['pageId'].strip()):
            raise RuntimeError('Invalid current-page anchor identity or sequence')
        if page_id is None:
            page_id = row['pageId']
        if row['pageId'] != page_id:
            raise RuntimeError('Multiple page identities in current trial anchor log')
        fields = [row.get(key) for key in ('guestReceiveMonotonicNs', 'guestSendMonotonicNs')]
        if any(not isinstance(value, str) or not value.isascii() or not value.isdecimal() for value in fields):
            raise RuntimeError('Invalid anchor monotonic timestamp')
        receive, send = map(int, fields)
        if not previous_send <= receive <= send:
            raise RuntimeError('Anchor monotonic order invalid')
        previous_send = send
        if index < 3:
            if row.get('phase') != 'before-warmup':
                raise RuntimeError('Missing pre-warmup anchor prefix')
        elif row.get('phase') != 'measuring':
            raise RuntimeError('Unexpected measurement anchor phase')
        elif index == 3:
            first = row
    return first


def inject_once(trial, env, found, window, anchor, navigation_start_ns):
    """One attempt only, preserving the original activation and a-e key argv."""
    record = dict(source='guest XTEST via xdotool, software injection', unix=time.time(),
                  navigation_start_guest_monotonic_ns=str(navigation_start_ns),
                  anchor_observed_guest_monotonic_ns=str(time.monotonic_ns()),
                  pageId=anchor['pageId'], sequence=anchor['sequence'], guestBootId=anchor['guestBootId'],
                  measuringAnchor=anchor, attempts=1, results=[found], sent=False)
    try:
        activated = command(['xdotool', 'windowactivate', '--sync', window], env)
        record['results'].append(activated)
        if activated['code']:
            raise RuntimeError('Browser activation failed; input will not be retried')
        record['send_before_guest_monotonic_ns'] = str(time.monotonic_ns())
        try:
            sent = command(['xdotool', 'key', '--clearmodifiers', 'a', 'b', 'c', 'd', 'e'], env)
        finally:
            record['send_after_guest_monotonic_ns'] = str(time.monotonic_ns())
        record['results'].append(sent)
        if sent['code']:
            raise RuntimeError('XTEST injection failed; input will not be retried')
        record['sent'] = True
    except BaseException as error:
        record['error'] = repr(error)
        raise
    finally:
        with (trial/'input-injection.json').open('x', encoding='utf-8') as stream:
            json.dump(record, stream, indent=2)


def validate_anchored_result(result, context, anchor, input_sent):
    if not input_sent or anchor is None:
        raise RuntimeError('No ready-page input injection before original result/deadline')
    anchors = result.get('browserGuestAnchors')
    if (not isinstance(anchors, dict) or anchors.get('valid') is not True or anchors.get('errors') != [] or
            result.get('mode') != context['label'] or result.get('validVisibleRun') is not True or
            result.get('visibility') != 'visible'):
        raise RuntimeError('Browser clock calibration missing or invalid')
    if (anchors.get('pageId') != anchor['pageId'] or
        anchors.get('guestBootId') != anchor['guestBootId'] or
        anchors.get('guestBootId') != context.get('boot_id')):
        raise RuntimeError('Current page anchor identity mismatch')
    samples = anchors.get('samples')
    if not isinstance(samples, list) or not 9 <= len(samples) <= 64:
        raise RuntimeError('Browser clock calibration samples missing')
    for index, sample in enumerate(samples):
        phase = 'before-warmup' if index < 3 else 'after-measurement' if index >= len(samples)-3 else 'measuring'
        if (not isinstance(sample, dict) or type(sample.get('sequence')) is not int or
                sample['sequence'] != index or sample.get('phase') != phase or
                sample.get('pageId') != anchor['pageId'] or sample.get('guestBootId') != anchor['guestBootId']):
            raise RuntimeError('Current page sample identity mismatch')
    if any(samples[3].get(key) != value for key, value in anchor.items()):
        raise RuntimeError('First measuring anchor missing from browser result')
    keys = [sample.get('key') if isinstance(sample, dict) else None for sample in result.get('inputSamples', [])]
    if keys != ['a', 'b', 'c', 'd', 'e']:
        raise RuntimeError('Current page did not record exactly the original a-e input; no retry')


def run(args):
    if not args.label.strip() or any(c in args.label for c in ('/', '\\', '\x00')):
        raise ValueError('Expected a nonempty profile label without path separators')
    out = args.output
    out.mkdir(parents=True, exist_ok=False)
    anchors_enabled = bool(getattr(args, 'anchors', False))
    env = desktop_environment(args.desktop)
    resolution = command(['xrandr', '--output', 'Virtual-1', '--mode', '1920x1080', '--rate', '60'], env)
    if resolution['code']:
        raise RuntimeError('Could not set controlled 1080p/60 Hz mode: '+str(resolution))
    context = {'utc': datetime.datetime.now(datetime.timezone.utc).isoformat(),
               'boot_id': pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip(),
               'session': command(['loginctl', 'list-sessions', '--no-legend'], env),
               'environment': {k: env.get(k) for k in ('DISPLAY', 'XAUTHORITY', 'XDG_SESSION_TYPE', 'XDG_CURRENT_DESKTOP', 'DESKTOP_SESSION')},
               'desktop': args.desktop, 'label': args.label, 'repeat_count': args.repeats,
               'startup': 'one new Firefox process and dedicated profile; first page cold, subsequent pages warm in the same session',
               'glxinfo': command(['glxinfo', '-B'], env),
               'resolution': command(['xrandr', '--current'], env),
               'compositor': command(['sh', '-c', 'ps -eo pid,comm,args | grep -E "gnome-shell|kwin|xfwm4|Xorg"'], env)}
    if anchors_enabled:
        if not context['boot_id']:
            raise RuntimeError('Guest boot identity unavailable')
        context['anchors'] = True
    write_new(out/'context.json', json.dumps(context, indent=2))
    profile = pathlib.Path.home()/'snap/firefox/common'/('followup-' + args.label)
    profile.mkdir(exist_ok=False)
    write_new(profile/'user.js', 'user_pref("browser.aboutwelcome.enabled", false);\nuser_pref("browser.shell.checkDefaultBrowser", false);\nuser_pref("browser.startup.homepage_override.mstone", "ignore");\n')
    workload_order = [w for i in range(args.repeats) for w in (['mixed', 'webgl'] if i % 2 == 0 else ['webgl', 'mixed'])]
    browser = None
    try:
        for index, workload in enumerate(workload_order):
            trial = out/f'{index+1:02d}-{workload}'
            trial.mkdir()
            done = threading.Event()
            def monitor():
                with (trial/'guest-load.jsonl').open('x') as stream:
                    while not done.is_set():
                        stream.write(json.dumps(load_sample())+'\n'); stream.flush()
                        done.wait(.5)
            thread = threading.Thread(target=monitor, daemon=True)
            thread.start()
            port = args.port + index
            server = server_log = browser_log = None
            try:
                server_log = (trial/'server.log').open('xb')
                server_argv = ['python3', str(pathlib.Path(__file__).with_name('stage2-browser-server.py')),
                               '--output', str(trial/'browser.json'), '--port', str(port), '--seconds', '70']
                if anchors_enabled:
                    server_argv.append('--anchors')
                server = subprocess.Popen(server_argv, stdout=server_log, stderr=subprocess.STDOUT)
                browser_log = (trial/'firefox.log').open('xb')
                time.sleep(.5)
                if server.poll() is not None:
                    raise RuntimeError('Evidence receiver failed to start')
                query = dict(mode=args.label, workload=workload, inputSource='xdotool-XTEST-guest')
                if anchors_enabled:
                    query['anchors'] = '1'
                url = f'http://127.0.0.1:{port}/?' + urlencode(query)
                navigation_start_ns = time.monotonic_ns()
                if browser is None:
                    browser = subprocess.Popen(['firefox', '--no-remote', '--profile', str(profile), '--kiosk', url], env=env, stdout=browser_log, stderr=subprocess.STDOUT)
                else:
                    for cmd in (['xdotool', 'key', 'ctrl+l'], ['xdotool', 'type', '--clearmodifiers', url], ['xdotool', 'key', 'Return']):
                        if command(cmd, env)['code']:
                            raise RuntimeError('Browser navigation failed')
                start = time.monotonic()
                input_sent = False
                anchor = None
                while time.monotonic()-start < 55 and not (trial/'browser.json').exists():
                    if time.monotonic()-start > 9 and not input_sent:
                        if anchors_enabled:
                            anchor = first_measuring_anchor(trial/'browser-anchors.jsonl', context['boot_id'])
                        if not anchors_enabled or anchor is not None:
                            found = command(['xdotool', 'search', '--onlyvisible', '--pid', str(browser.pid)], env)
                            if anchors_enabled and found['code']:
                                raise RuntimeError('Browser window search failed')
                            windows = found['stdout'].splitlines()
                            if windows:
                                input_sent = True
                                if anchors_enabled:
                                    inject_once(trial, env, found, windows[-1], anchor, navigation_start_ns)
                                else:
                                    results = [found, command(['xdotool', 'windowactivate', '--sync', windows[-1]], env),
                                               command(['xdotool', 'key', '--clearmodifiers', 'a', 'b', 'c', 'd', 'e'], env)]
                                    record = dict(source='guest XTEST via xdotool, software injection', unix=time.time(), results=results)
                                    write_new(trial/'input-injection.json', json.dumps(record, indent=2))
                    time.sleep(.25)
                if not (trial/'browser.json').exists():
                    raise RuntimeError('Browser result deadline expired; guest preserved')
                result = json.loads((trial/'browser.json').read_text())
                if anchors_enabled:
                    if result.get('workload') != workload:
                        raise RuntimeError('Unexpected browser workload')
                    validate_anchored_result(result, context, anchor, input_sent)
                write_new(trial/'screen-result.json', json.dumps(command(['xrandr', '--current'], env), indent=2))
                write_new(trial/'screenshot-result.json', json.dumps(command(['gnome-screenshot', '-f', str(trial/'browser.png')], env), indent=2))
                # Preserve Firefox's actual feature decisions, including software fallback.
                support = []
                for cmd in (['xdotool', 'key', 'ctrl+l'], ['xdotool', 'type', 'about:support'], ['xdotool', 'key', 'Return']):
                    support.append(command(cmd, env))
                time.sleep(2)
                support.append(command(['xdotool', 'key', 'ctrl+a', 'ctrl+c'], env))
                time.sleep(.3)
                clipboard = command(['python3', '-c', 'import gi;gi.require_version("Gtk","3.0");from gi.repository import Gtk,Gdk;print(Gtk.Clipboard.get(Gdk.SELECTION_CLIPBOARD).wait_for_text())'], env)
                write_new(trial/'firefox-support.txt', clipboard['stdout']+'\n'+clipboard['stderr'])
                write_new(trial/'support-commands.json', json.dumps(support, indent=2))
                print(json.dumps({'trial': str(trial), 'workload': workload, 'frames': {k: v for k,v in result['frameIntervals'].items() if k != 'samples'}, 'visible': result['validVisibleRun'], 'pixel': result['webgl']['pixelPass']}), flush=True)
            finally:
                cleanup_trial(done, thread, server, (server_log, browser_log),
                              stop_file=trial/'browser.stop' if anchors_enabled else None)
    finally:
        # Covers failures between trials as well as commands after result publication.
        close_owned_browser(browser, env)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True, type=pathlib.Path)
    parser.add_argument('--label', required=True)
    parser.add_argument('--desktop', required=True, choices=['gnome-shell', 'plasmashell', 'xfce4-session'])
    parser.add_argument('--repeats', type=int, choices=range(1, 7), default=3)
    parser.add_argument('--port', type=int, default=8800)
    parser.add_argument('--anchors', action='store_true', help='enable bounded browser/guest clock calibration')
    run(parser.parse_args())
