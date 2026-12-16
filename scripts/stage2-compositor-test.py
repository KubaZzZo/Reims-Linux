"""Offline Windows/Linux tests. No session, privilege, perf or GPU access required."""
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import types
import unittest
from unittest.mock import Mock, patch

sys.dont_write_bytecode = True
HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('compositor', HERE/'stage2-compositor.py')
c = importlib.util.module_from_spec(spec)
spec.loader.exec_module(c)
trace = types.ModuleType('trace_guest')
script = (HERE/'stage2-guest-trace.sh').read_text(encoding='utf-8')
exec(compile(script.split("<<'PY'\n")[1].rsplit('\nPY', 1)[0], 'guest-trace', 'exec'), trace.__dict__)
BOOT = 'a3c750a7-379b-48cb-8f5a-593c974e9c3a'
GPU = 'virgl (Intel(R) Iris(R) Xe Graphics)'
GLX = 'direct rendering: Yes\n    Accelerated: yes\nOpenGL renderer string: ' + GPU
SCREEN = 'Virtual-1 connected primary 1920x1080+0+0\n   1920x1080     60.00*+  59.94'
ENV = dict(DISPLAY=':0', XDG_SESSION_TYPE='x11')
IDENTITY = dict(desktop='plasmashell', display=':0', wm=123)


class Offline(unittest.TestCase):
    def setUp(self):
        self.base = Path(self.enterContext(tempfile.TemporaryDirectory(dir=HERE.parent)))
        self.out = self.base/'guest-results'
        self.args = c.arguments(['--session', 'kde-x11', '--compositor', 'enabled', '--workload', 'browser',
                                 '--repeats', '5', '--label', '唯一', '--anchors', '--output', str(self.out),
                                 '--state-timeout', '0'])

    def desktop(self, active=False):
        self.active = active
        self.enterContext(patch.object(c, 'session', return_value=(ENV, IDENTITY)))
        self.enterContext(patch.object(c, 'boot_id', return_value=BOOT))
        self.enterContext(patch.object(c, 'run', side_effect=lambda env, tool, *args: GLX if tool == 'glxinfo' else SCREEN))
        def state(*args):
            return dict(active=self.active, renderer=c.renderer(GPU) if self.active else None)
        def change(env, kind, value):
            self.active = value
        self.enterContext(patch.object(c, 'state', side_effect=state))
        return self.enterContext(patch.object(c, 'change', side_effect=change))

    def test_real_repeat_creates_first_trial_and_forwards_anchors(self):
        self.desktop()
        (self.base/'snap/firefox/common').mkdir(parents=True)
        original = Path.read_text
        def read(path, *args, **kwargs):
            if path.as_posix().endswith('/proc/sys/kernel/random/boot_id'):
                return BOOT
            return original(path, *args, **kwargs)
        def spawn(argv, **kwargs):
            self.assertEqual(argv[0], 'python3')
            self.assertIn('--anchors', argv)
            target = Path(argv[argv.index('--output')+1])
            self.assertEqual(target, self.out/'01-mixed/browser.json')
            c.save(target, {'partial': True})
            raise RuntimeError('offline stop at server startup')
        with patch.object(Path, 'home', return_value=self.base), patch.object(Path, 'read_text', read), \
             patch('threading.Thread'), patch.object(subprocess, 'Popen', side_effect=spawn), \
             patch.object(subprocess, 'run', return_value=Mock(returncode=0, stdout='', stderr='')):
            result = c.execute(self.args)
        self.assertFalse(result['passed'])
        self.assertIn('offline stop', str(result['errors']))
        self.assertTrue(result['restoration']['verified'])
        self.assertFalse(self.active)
        self.assertTrue(c.read(self.out/'context.json')['anchors'])
        self.assertTrue((self.out/'compositor-context.json').is_file())
        self.assertTrue((self.out/'01-mixed/browser.json').is_file())
        self.assertFalse((self.out/'repeat').exists())
        with self.assertRaises(FileExistsError):
            c.execute(self.args)


    def test_kwin_bus_identity_selection_and_support(self):
        description = 'Compositing is active\nCompositing Type: OpenGL\nOpenGL renderer string: ' + GPU
        replies = ['44', '(uint32 123,)', '_NET_WM_PID:  not found.', '(<true>,)', repr((description,))]
        with patch.object(c, 'run', side_effect=replies) as call:
            actual = c.state(ENV, 'kde-x11', 123)
            self.assertEqual(actual['renderer'], c.renderer(GPU))
            self.assertIn('/Compositor', call.call_args_list[3].args)
        for index, bad in [(1, '(uint32 456,)'), (2, '_NET_WM_PID(CARDINAL) = 45'),
                           (3, '(<false>,)'), (4, repr(('Compositing is active',)))]:
            values = replies.copy()
            values[index] = bad
            with patch.object(c, 'run', side_effect=values), self.assertRaises(RuntimeError):
                c.state(ENV, 'kde-x11', 123)
        with patch.object(c, 'run', side_effect=['0', '(uint32 123,)', '(<false>,)',
                                                 repr(('Compositing is not active',))]):
            self.assertFalse(c.state(ENV, 'kde-x11', 123)['active'])
        with patch.object(c, 'run') as call:
            c.change(ENV, 'kde-x11', False)
            c.change(ENV, 'kde-x11', True)
            self.assertEqual([x.args[-1].split('.')[-1] for x in call.call_args_list], ['suspend', 'resume'])

    def test_xfwm_requires_property_and_owner(self):
        with patch.object(c, 'run', side_effect=['12', '_NET_WM_PID(CARDINAL) = 123', 'true']):
            self.assertTrue(c.state(ENV, 'xfce-x11', 123)['active'])
        for replies in [['0', 'true'], ['0', ''], ['22', '_NET_WM_PID: not found.']]:
            with patch.object(c, 'run', side_effect=replies), self.assertRaises(RuntimeError):
                c.state(ENV, 'xfce-x11', 123)

    def test_apply_timeout_still_restores(self):
        change = self.desktop()
        def timeout(env, kind, target):
            self.active = target
            if target:
                raise subprocess.TimeoutExpired('apply', 1)
        change.side_effect = timeout
        result = c.execute(self.args)
        self.assertFalse(result['passed'])
        self.assertTrue(result['restoration']['verified'])
        self.assertFalse(self.active)

    def test_failed_restore_rejects_evidence(self):
        change = self.desktop()
        change.side_effect = lambda *args: setattr(self, 'active', True)
        with patch.object(c, 'browser'), patch.object(c, 'check_browser', return_value={'samples': 50}):
            result = c.execute(self.args)
        self.assertFalse(result['passed'])
        self.assertFalse(result['restoration']['verified'])

    def test_gl_raw_frames(self):
        self.out.mkdir()
        (self.out/'probes').mkdir()
        raw = dict(display=':0', renderer=GPU, frames=[dict(start_ns=i*10, swap_start_ns=i*10+2,
                                                           swap_done_ns=i*10+5) for i in range(60)])
        with patch.object(c, 'run', return_value=json.dumps(raw)):
            result = c.pure_gl(self.args, ENV, c.renderer(GPU))
        self.assertEqual(result['frame_count'], 60)
        self.assertEqual(result['swap_return_ms']['p95'], .00001)
        raw['frames'][3]['swap_done_ns'] = 1
        with patch.object(c, 'run', return_value=json.dumps(raw)), patch.object(c, 'save'), \
             self.assertRaises(RuntimeError):
            c.pure_gl(self.args, ENV, c.renderer(GPU))

    def test_software_unknown_or_indirect_gl(self):
        for info in (GLX.replace('yes', 'no'), GLX.replace(GPU, 'unknown'), GLX.replace(GPU, 'virgl (llvmpipe)'),
                     GLX.replace(GPU, 'virgl (unknown)'), GLX + '\n' + GLX):
            with self.assertRaises(RuntimeError):
                c.glx(info)
        self.assertEqual(c.mode(SCREEN), c.MODE)
        with self.assertRaises(RuntimeError):
            c.mode(SCREEN.replace('*', '+'))

    def test_five_pairs_output_and_missing_data(self):
        self.desktop(True)
        def simulate(args, env, identity):
            screen = dict(code=0, stdout=SCREEN)
            c.save(self.out/'context.json', dict(boot_id=BOOT, desktop='plasmashell', environment=ENV,
                   label=args.label, repeat_count=5, anchors=True, glxinfo=dict(code=0, stdout=GLX), resolution=screen))
            viewport = dict(width=1920, height=1080, dpr=1, screenWidth=1920, screenHeight=1080)
            for i, workload in enumerate((['mixed', 'webgl', 'webgl', 'mixed']*3)[:10], 1):
                path = self.out/f'{i:02d}-{workload}'
                path.mkdir()
                anchors = [dict(pageId=str(i), guestBootId=BOOT, sequence=j) for j in range(9)]
                c.save(path/'browser.json', dict(schemaVersion=2, mode=args.label, workload=workload,
                       viewport=viewport, canvas=dict(width=1920, height=1080), visibility='visible',
                       validVisibleRun=True, visibilityChanges=[dict(state='visible')],
                       webgl=dict(available=True, pixelPass=True, contextLost=False, finalError=0),
                       frameIntervals=dict(count=2, samples=[16, 18], p50=16, p95=18, p99=18, max=18),
                       frames=[dict(visibility='visible', measured=True, interval=n, **viewport) for n in (16, 18)],
                       browserGuestAnchors=dict(guestBootId=BOOT, pageId=str(i), samples=anchors, errors=[], valid=True)))
                c.save(path/'input-injection.json', dict(pageId=str(i), sent=True, guestBootId=BOOT,
                                                        measuringAnchor=anchors[3]))
                (path/'browser-anchors.jsonl').write_text(''.join(json.dumps(a)+'\n' for a in anchors))
                c.save(path/'support-commands.json', [dict(code=0)]*4)
                c.save(path/'screen-result.json', screen)
                c.save(path/'screenshot-result.json', dict(code=0))
                (path/'browser.png').write_bytes(b'fixture')
                (path/'firefox-support.txt').write_text('Compositing\tWebRender\nWebGL 1 Driver Renderer\tMesa -- '+GPU)
        with patch.object(c, 'browser', side_effect=simulate):
            result = c.execute(self.args)
        self.assertTrue(result['passed'], result)
        self.assertEqual(len(c.read(self.out/'compositor-context.json')['browser']), 10)
        (self.out/'01-mixed/browser-anchors.jsonl').unlink()
        with self.assertRaises(FileNotFoundError):
            c.check_browser(self.args, IDENTITY, BOOT, c.renderer(GPU))

    def test_venus_rejects_ambiguous_or_wrong_selection(self):
        device = 'GPU0:\n deviceName = Iris Xe\n deviceType = PHYSICAL_DEVICE_TYPE_INTEGRATED_GPU\n driverName = venus\n'
        with patch.object(c, 'save'), patch.object(c, 'run', return_value=device + device), self.assertRaises(RuntimeError):
            c.venus(ENV, self.base)
        with patch.object(c, 'run', return_value=device), patch.object(subprocess, 'run',
             return_value=Mock(stdout='Selected GPU 0: other, type: DiscreteGpu', stderr='')), self.assertRaises(RuntimeError):
            c.venus(ENV, self.base)

    def test_trace_real_stream_and_timeout(self):
        markers, counts = [], {'sched:sched_switch': 0}
        argv = [sys.executable, '-B', '-c', 'print("sched:sched_switch:"); print("PERF_RECORD_LOST 4")']
        trace.command(argv, 5, self.base, 'audit', markers, counts)
        self.assertEqual(counts['sched:sched_switch'], 1)
        self.assertEqual(markers, ['PERF_RECORD_LOST 4'])
        with self.assertRaises(subprocess.TimeoutExpired):
            trace.command(argv[:-1]+['import time; time.sleep(10)'], .1, self.base, 'timeout', [])

    def test_trace_missing_perf_and_existing_output(self):
        with patch.object(trace.shutil, 'which', return_value=None):
            result = trace.capture(self.args_with_perf())
            self.assertFalse(result['acceptance']['passed'])
            self.assertEqual(result['loss']['status'], 'unknown')
            self.assertEqual(len(result['events']['missing_categories']), 4)
            with self.assertRaises(FileExistsError):
                trace.capture(self.args_with_perf())

    def args_with_perf(self):
        return types.SimpleNamespace(output=self.out, seconds=1, label='offline', perf='fixture-perf')

    def test_trace_coverage_loss_and_incomplete_audit(self):
        events = ['sched:sched_switch', 'irq:irq_handler_entry', 'virtio_gpu:virtio_gpu_cmd_queue', 'drm:drm_vblank_event']
        def command(argv, timeout, folder, name, markers, samples=None):
            self.assertEqual(argv[0], 'fixture-perf')
            if name == 'record':
                (folder/'perf.data').write_bytes(b'fixture')
            if name == 'audit':
                self.assertIn('--show-lost-events', argv)
                if case == 'timeout':
                    raise subprocess.TimeoutExpired(argv, 1)
                if case == 'loss':
                    markers.append('lost 8 events')
                for event in samples:
                    samples[event] = int(case != 'empty')
            return '\n'.join(events[:-1] if case == 'missing' else events)
        for case in ('complete', 'missing', 'loss', 'timeout', 'empty'):
            self.out = self.base/case
            with patch.object(trace.shutil, 'which', side_effect=lambda s: s), \
                 patch.object(trace.os, 'geteuid', create=True, return_value=1000), \
                 patch.object(Path, 'read_text', return_value=BOOT), patch.object(trace, 'command', side_effect=command):
                result = trace.capture(self.args_with_perf())
            self.assertEqual(result['acceptance']['passed'], case == 'complete', result)
            if case == 'loss':
                self.assertEqual(result['loss']['status'], 'observed')
            if case == 'timeout':
                self.assertFalse(result['loss']['audit_complete'])


    def test_mode_restored_on_browser_interrupt(self):
        self.desktop(True)
        initial = SCREEN.replace('1920x1080', '1280x720')
        current = initial
        def run(env, tool, *argv):
            nonlocal current
            if tool == 'glxinfo':
                return GLX
            if '--mode' in argv:
                current = initial if '1280x720' in argv else SCREEN
            return current
        with patch.object(c, 'run', side_effect=run), patch.object(c, 'browser', side_effect=KeyboardInterrupt):
            result = c.execute(self.args)
        self.assertFalse(result['passed'])
        self.assertEqual(current, initial)
        self.assertTrue(result['restoration']['verified'])

    def test_locked_or_ambiguous_session_is_rejected(self):
        raw = b'DISPLAY=:0\0XDG_RUNTIME_DIR=/run/user/1000\0DBUS_SESSION_BUS_ADDRESS=unix:path=/bus\0' \
              b'XDG_SESSION_TYPE=x11\0XDG_CURRENT_DESKTOP=KDE\0XDG_SESSION_ID=3\0'
        def read(path, *args, **kwargs):
            return 'plasmashell' if path.parent.name == '31' else 'kwin_x11'
        props = 'Id=3\nUser=1000\nType=x11\nActive=yes\nRemote=no\nState=active\nLockedHint=yes'
        with patch.object(c.os, 'getuid', create=True, return_value=1000), \
             patch.object(Path, 'glob', return_value=[Path('31'), Path('32')]) as glob, \
             patch.object(Path, 'stat', return_value=types.SimpleNamespace(st_uid=1000)), \
             patch.object(Path, 'read_text', read), patch.object(Path, 'read_bytes', return_value=raw), \
             patch.object(c, 'run', return_value=props) as command:
            with self.assertRaisesRegex(RuntimeError, 'unlocked'):
                c.session('kde-x11')
            self.assertEqual(command.call_count, 1)
            command.return_value = props.replace('LockedHint=yes', 'LockedHint=no')
            self.assertEqual(c.session('kde-x11')[1]['wm'], 32)
            glob.return_value = [Path('31'), Path('32'), Path('33')]
            with self.assertRaisesRegex(RuntimeError, 'ambiguous'):
                c.session('kde-x11')

    def test_weston_private_runtime_and_cleanup(self):
        process = Mock()
        process.poll.return_value = None
        def start(argv, **kwargs):
            self.assertNotIn('DISPLAY', kwargs['env'])
            self.assertNotIn('DBUS_SESSION_BUS_ADDRESS', kwargs['env'])
            self.assertEqual(kwargs['env']['XDG_RUNTIME_DIR'], str(self.base/'runtime'))
            kwargs['stdout'].write(('GL renderer: '+GPU+'\n').encode())
            return process
        env = ENV | {'DBUS_SESSION_BUS_ADDRESS': 'test'}
        with patch.object(subprocess, 'Popen', side_effect=start), patch.object(Path, 'is_socket', return_value=True), \
             patch.object(c, 'run', side_effect=['--renderer', 'wl_compositor']):
            self.assertEqual(c.weston(env, self.base)['renderer'], c.renderer(GPU))
        process.terminate.assert_called_once()
        process.wait.assert_called_once()
        self.assertEqual(env['DISPLAY'], ':0')


if __name__ == '__main__':
    unittest.main()
