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


def cleanup_trial(done, thread, server, logs):
    """Release per-page resources before the outer normal browser close."""
    errors = []
    done.set()
    thread.join(timeout=2)
    try:
        if server is not None and server.poll() is None:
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


def run(args):
    out = args.output
    out.mkdir(parents=True, exist_ok=False)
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
    (out/'context.json').write_text(json.dumps(context, indent=2))
    profile = pathlib.Path.home()/'snap/firefox/common'/('followup-' + args.label)
    profile.mkdir(exist_ok=False)
    (profile/'user.js').write_text('user_pref("browser.aboutwelcome.enabled", false);\nuser_pref("browser.shell.checkDefaultBrowser", false);\nuser_pref("browser.startup.homepage_override.mstone", "ignore");\n')
    workload_order = [w for i in range(args.repeats) for w in (['mixed', 'webgl'] if i % 2 == 0 else ['webgl', 'mixed'])]
    browser = None
    try:
        for index, workload in enumerate(workload_order):
            trial = out/f'{index+1:02d}-{workload}'
            trial.mkdir()
            done = threading.Event()
            def monitor():
                with (trial/'guest-load.jsonl').open('w') as stream:
                    while not done.is_set():
                        stream.write(json.dumps(load_sample())+'\n'); stream.flush()
                        done.wait(.5)
            thread = threading.Thread(target=monitor, daemon=True)
            thread.start()
            port = args.port + index
            server = server_log = browser_log = None
            try:
                server_log = (trial/'server.log').open('wb')
                server = subprocess.Popen(['python3', str(pathlib.Path(__file__).with_name('stage2-browser-server.py')), '--output', str(trial/'browser.json'), '--port', str(port), '--seconds', '70'], stdout=server_log, stderr=subprocess.STDOUT)
                browser_log = (trial/'firefox.log').open('wb')
                time.sleep(.5)
                url = f'http://127.0.0.1:{port}/?mode={args.label}&workload={workload}&inputSource=xdotool-XTEST-guest'
                if browser is None:
                    browser = subprocess.Popen(['firefox', '--no-remote', '--profile', str(profile), '--kiosk', url], env=env, stdout=browser_log, stderr=subprocess.STDOUT)
                else:
                    for cmd in (['xdotool', 'key', 'ctrl+l'], ['xdotool', 'type', '--clearmodifiers', url], ['xdotool', 'key', 'Return']):
                        if command(cmd, env)['code']:
                            raise RuntimeError('Browser navigation failed')
                start = time.monotonic()
                input_sent = False
                windows = []
                while time.monotonic()-start < 55 and not (trial/'browser.json').exists():
                    if time.monotonic()-start > 9 and not input_sent:
                        found = command(['xdotool', 'search', '--onlyvisible', '--pid', str(browser.pid)], env)
                        windows = found['stdout'].splitlines()
                        if windows:
                            results = [found, command(['xdotool', 'windowactivate', '--sync', windows[-1]], env),
                                       command(['xdotool', 'key', '--clearmodifiers', 'a', 'b', 'c', 'd', 'e'], env)]
                            (trial/'input-injection.json').write_text(json.dumps({'source': 'guest XTEST via xdotool, software injection', 'unix': time.time(), 'results': results}, indent=2))
                            input_sent = True
                    time.sleep(.25)
                if not (trial/'browser.json').exists():
                    raise RuntimeError('Browser result deadline expired; guest preserved')
                result = json.loads((trial/'browser.json').read_text())
                (trial/'screen-result.json').write_text(json.dumps(command(['xrandr', '--current'], env), indent=2))
                (trial/'screenshot-result.json').write_text(json.dumps(command(['gnome-screenshot', '-f', str(trial/'browser.png')], env), indent=2))
                # Preserve Firefox's actual feature decisions, including software fallback.
                support = []
                for cmd in (['xdotool', 'key', 'ctrl+l'], ['xdotool', 'type', 'about:support'], ['xdotool', 'key', 'Return']):
                    support.append(command(cmd, env))
                time.sleep(2)
                support.append(command(['xdotool', 'key', 'ctrl+a', 'ctrl+c'], env))
                time.sleep(.3)
                clipboard = command(['python3', '-c', 'import gi;gi.require_version("Gtk","3.0");from gi.repository import Gtk,Gdk;print(Gtk.Clipboard.get(Gdk.SELECTION_CLIPBOARD).wait_for_text())'], env)
                (trial/'firefox-support.txt').write_text(clipboard['stdout']+'\n'+clipboard['stderr'])
                (trial/'support-commands.json').write_text(json.dumps(support, indent=2))
                print(json.dumps({'trial': str(trial), 'workload': workload, 'frames': {k: v for k,v in result['frameIntervals'].items() if k != 'samples'}, 'visible': result['validVisibleRun'], 'pixel': result['webgl']['pixelPass']}), flush=True)
            finally:
                cleanup_trial(done, thread, server, (server_log, browser_log))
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
    run(parser.parse_args())
