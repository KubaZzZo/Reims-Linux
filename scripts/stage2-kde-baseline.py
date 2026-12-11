"""Run five interleaved baseline pairs in an existing KDE X11 guest.

Copy beside stage2-repeat.py, stage2-browser-server.py and stage2-browser.html
from commit 842b99ff85e7efe69faa2972197db7f893565516. Pass a unique profile label.
Results are written beside this script, using stage2-repeat's exclusive output
creation. The screen saver inhibitor is released when the process exits.
"""
import importlib.util
import json
import os
import pathlib
import subprocess
import sys
import time
import types

from gi.repository import Gio, GLib

root = pathlib.Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('repeat', root / 'stage2-repeat.py')
repeat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(repeat)
for _ in range(60):
    try:
        env = repeat.desktop_environment('plasmashell')
        break
    except RuntimeError:
        time.sleep(2)
else:
    sessions = repeat.command(['loginctl', 'list-sessions', '--no-legend'], os.environ.copy())
    processes = repeat.command(['ps', '-eo', 'pid,uid,comm,args'], os.environ.copy())
    with (root / 'desktop-unavailable.json').open('x') as stream:
        json.dump({'sessions': sessions, 'processes': processes}, stream, indent=2)
    raise RuntimeError('Plasma desktop did not become available within 120 seconds')

os.environ.update(env)
bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
cookie = bus.call_sync(
    'org.freedesktop.ScreenSaver', '/ScreenSaver', 'org.freedesktop.ScreenSaver',
    'Inhibit', GLib.Variant('(ss)', ('Reims Baseline', 'Five interleaved pairs at 1080p60')),
    GLib.VariantType.new('(u)'), Gio.DBusCallFlags.NONE, 3000, None,
).unpack()[0]
try:
    sessions = repeat.command(['loginctl', 'list-sessions', '--no-legend'], env)
    for row in sessions['stdout'].splitlines():
        fields = row.split()
        if len(fields) > 3 and fields[1] == str(os.getuid()) and fields[3] == 'seat0':
            subprocess.run(['loginctl', 'unlock-session', fields[0]], check=True)
    repeat.run(types.SimpleNamespace(
        output=root / 'results', label=sys.argv[1], desktop='plasmashell',
        repeats=5, port=8960,
    ))
finally:
    bus.call_sync(
        'org.freedesktop.ScreenSaver', '/ScreenSaver', 'org.freedesktop.ScreenSaver',
        'UnInhibit', GLib.Variant('(u)', (cookie,)), None,
        Gio.DBusCallFlags.NONE, 3000, None,
    )
