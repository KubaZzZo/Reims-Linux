#!/usr/bin/env python3
"""Capture sustained Vulkan output in an existing X11 or native Wayland session.

This is a visibility probe, not an FPS or frame-completion benchmark. Only its
own cube process is terminated. Review the PNGs separately before acceptance.
Copy beside stage2-repeat.py in the isolated guest. No VM lifecycle changes.
"""
import argparse
import importlib.util
import json
import os
import pathlib
import re
import subprocess
import time

spec = importlib.util.spec_from_file_location('stage2_repeat', pathlib.Path(__file__).with_name('stage2-repeat.py'))
repeat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(repeat)


def selected_device(stdout, stderr):
    """vkcube versions report selection on either stream; reject conflicting evidence."""
    lines = [line for line in (stdout + '\n' + stderr).splitlines()
             if line.startswith('Selected GPU')]
    if len(lines) > 1:
        raise RuntimeError('Ambiguous Vulkan device selection: ' + str(lines))
    return lines[0] if lines else None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--session', choices=['x11', 'wayland'], required=True)
    parser.add_argument('--gpu', type=int,
                        help='physical-device index; omitted to probe and match --expected-gpu by name')
    parser.add_argument('--expected-gpu', required=True)
    parser.add_argument('--output', type=pathlib.Path, required=True)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=False)
    if args.session == 'x11':
        env = repeat.desktop_environment('plasmashell')
    else:
        env = os.environ.copy()
        env.update(XDG_RUNTIME_DIR='/run/user/' + str(os.getuid()),
                   DBUS_SESSION_BUS_ADDRESS='unix:path=/run/user/' + str(os.getuid()) + '/bus',
                   WAYLAND_DISPLAY='wayland-0', XDG_SESSION_TYPE='wayland')
        env.pop('DISPLAY', None)
        assert pathlib.Path(env['XDG_RUNTIME_DIR'], env['WAYLAND_DISPLAY']).is_socket()
        sessions = subprocess.run(['loginctl', 'show-user', str(os.getuid()), '-p', 'Display', '--value'],
                                  capture_output=True, text=True, check=True).stdout.strip()
        kind = subprocess.run(['loginctl', 'show-session', sessions, '-p', 'Type', '--value'],
                              capture_output=True, text=True, check=True).stdout.strip()
        assert kind == 'wayland', kind
    os.environ.update(env)

    def command(cmd, timeout=12):
        p = subprocess.run(cmd, env=env, capture_output=True, text=True, timeout=timeout)
        return dict(command=cmd, code=p.returncode, stdout=p.stdout, stderr=p.stderr)

    import gi
    from gi.repository import Gio, GLib
    bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
    if args.session == 'x11':
        service, path, interface = 'org.freedesktop.ScreenSaver', '/ScreenSaver', 'org.freedesktop.ScreenSaver'
        cookie = bus.call_sync(service, path, interface, 'Inhibit',
            GLib.Variant('(ss)', ('Reims visibility probe', 'Bounded Vulkan screenshots')),
            GLib.VariantType.new('(u)'), Gio.DBusCallFlags.NONE, 3000, None).unpack()[0]
        uninhibit = 'UnInhibit'
    else:
        service, path, interface = 'org.gnome.SessionManager', '/org/gnome/SessionManager', 'org.gnome.SessionManager'
        cookie = bus.call_sync(service, path, interface, 'Inhibit',
            GLib.Variant('(susu)', ('Reims visibility probe', 0, 'Bounded Vulkan screenshots', 8)),
            GLib.VariantType.new('(u)'), Gio.DBusCallFlags.NONE, 3000, None).unpack()[0]
        uninhibit = 'Uninhibit'
    context = dict(boot_id=pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip(),
                   session=args.session, requested_gpu=args.gpu, expected_gpu=args.expected_gpu,
                   vulkan=command(['vulkaninfo', '--summary'], 30),
                   mtrr=command(['sudo', '-n', 'cat', '/proc/mtrr']),
                   scope='sustained visible output; terminated after capture; no frame completion or FPS claim')
    (args.output / 'context.json').write_text(json.dumps(context, indent=2))
    cube = None
    actions = []
    try:
        if args.gpu is None:
            count = len(re.findall(r'(?m)^GPU\d+:', context['vulkan']['stdout']))
            assert count > 0, 'vulkaninfo did not enumerate any devices'
            probes = []
            for candidate in range(count):
                probe = ['vkcube-wayland' if args.session == 'wayland' else 'vkcube',
                         '--gpu_number', str(candidate), '--c', '1', '--width', '64', '--height', '64']
                try:
                    sample = subprocess.run(probe, env=env, capture_output=True, text=True, timeout=15)
                    selected = selected_device(sample.stdout, sample.stderr)
                    item = dict(index=candidate, command=probe, exit=sample.returncode,
                                selected_gpu=selected, stderr=sample.stderr)
                    if selected and args.expected_gpu in selected and sample.returncode == 0:
                        args.gpu = candidate
                        probes.append(item)
                        break
                except subprocess.TimeoutExpired as exc:
                    item = dict(index=candidate, command=probe, timeout=True,
                                stdout=(exc.stdout or b'').decode(errors='replace') if isinstance(exc.stdout, bytes) else exc.stdout)
                probes.append(item)
            (args.output / 'device-selection.json').write_text(json.dumps(probes, indent=2))
            assert args.gpu is not None, 'No Vulkan device matched expected name: ' + args.expected_gpu
        sessions = command(['loginctl', 'list-sessions', '--no-legend'])
        for line in sessions['stdout'].splitlines():
            fields = line.split()
            if len(fields) > 3 and fields[1] == str(os.getuid()) and fields[3] == 'seat0':
                actions.append(command(['loginctl', 'unlock-session', fields[0]]))
        def check_screen():
            if args.session == 'x11':
                bus.call_sync(service, path, interface, 'SimulateUserActivity', None, None,
                              Gio.DBusCallFlags.NONE, 3000, None)
                active = bus.call_sync(service, path, interface, 'GetActive', None,
                                      GLib.VariantType.new('(b)'), Gio.DBusCallFlags.NONE, 3000, None).unpack()[0]
                actions.append(dict(screen_saver_active=active))
                assert not active, 'Screen saver still active; capture cannot pass visibility review'
        time.sleep(2)
        check_screen()
        before = set()
        if args.session == 'x11':
            before_state = command(['xprop', '-root', '_NET_CLIENT_LIST'])
            actions.append(before_state)
            before = set(re.findall(r'0x[0-9a-fA-F]+', before_state['stdout']))
        cmd = ['stdbuf', '-oL', '-eL', 'vkcube-wayland' if args.session == 'wayland' else 'vkcube',
               '--gpu_number', str(args.gpu), '--c', '60000', '--width', '960', '--height', '540']
        with (args.output / 'cube.log').open('xb') as log:
            cube = subprocess.Popen(cmd, env=env, stdout=log, stderr=subprocess.STDOUT)
            if args.session == 'x11':
                deadline = time.monotonic() + 15
                candidates = []
                while time.monotonic() < deadline and cube.poll() is None:
                    clients = command(['xprop', '-root', '_NET_CLIENT_LIST'])
                    ids = set(re.findall(r'0x[0-9a-fA-F]+', clients['stdout'])) - before
                    candidates = []
                    for window in ids:
                        info = command(['xwininfo', '-id', window])
                        if ('Width: 960' in info['stdout'] and 'Height: 540' in info['stdout']
                                and 'Map State: IsViewable' in info['stdout']):
                            candidates.append(window)
                    if len(candidates) == 1:
                        actions.extend([clients, info])
                        break
                    time.sleep(.2)
                assert len(candidates) == 1, 'Expected one newly mapped 960x540 cube window'
                actions.append(command(['xdotool', 'windowactivate', '--sync', candidates[0]], 4))
                actions.append(command(['xdotool', 'windowraise', candidates[0]], 4))
                actions.append(command(['xwininfo', '-root', '-tree']))
            time.sleep(2)
            for n in [1, 2]:
                check_screen()
                assert cube.poll() is None, 'Cube exited before screenshot'
                result = command(['gnome-screenshot', '-f', str(args.output / ('visible-' + str(n) + '.png'))])
                actions.append(result)
                assert result['code'] == 0, result
                assert cube.poll() is None, 'Cube exited during screenshot'
                check_screen()
                time.sleep(1)
            selected = selected_device((args.output / 'cube.log').read_text(), '')
            assert selected and args.expected_gpu in selected, selected
            (args.output / 'result.json').write_text(json.dumps(dict(
                command=cmd, selected_gpu=selected, alive_during_both_captures=True,
                visibility_review='required; screenshots are not automatically accepted'), indent=2))
    finally:
        if cube is not None and cube.poll() is None:
            cube.terminate()
            cube.wait(timeout=8)
        (args.output / 'actions.json').write_text(json.dumps(actions, indent=2))
        bus.call_sync(service, path, interface, uninhibit, GLib.Variant('(u)', (cookie,)),
                      None, Gio.DBusCallFlags.NONE, 3000, None)


if __name__ == '__main__':
    main()
