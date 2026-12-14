"""Synthetic end-to-end checks for strict A/B integrity and metric separation."""
import importlib.util
import json
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
SCRIPT = pathlib.Path(__file__).with_name('stage2-ab.py')
spec = importlib.util.spec_from_file_location('ab', SCRIPT)
ab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ab)
SCREEN = dict(code=0, stdout='Virtual-1 connected primary 1920x1080+0+0\n   1920x1080 165.00 + 60.00* 50.00\n')
GEOMETRY = dict(width=1920, height=1080, dpr=1, screenWidth=1920, screenHeight=1080)


def save(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data), encoding='utf-8')


def sample(label, workload, long_frame):
    frames = []
    t = 0
    while True:
        interval = None if not frames else (long_frame if len(frames) == 140 else 20)
        if interval is not None:
            t += interval
        frames.append(dict(index=len(frames), raf=t, interval=interval, drawMs=1,
                           measured=t > 2000, visibility='visible', **GEOMETRY))
        if t >= 22000:
            break
    values = [f['interval'] for f in frames if f['measured']]
    return dict(schemaVersion=2, mode=label, utc='synthetic', workload=workload,
                validVisibleRun=True, visibility='visible', visibilityChanges=[dict(state='visible')],
                resizeEvents=[], viewport=GEOMETRY, canvas=dict(width=1920, height=1080),
                webgl=dict(available=True, pixelPass=True, contextLost=False, finalError=0,
                           drawProgram='compiled and linked', centerPixel=[242, 115, 31, 255]),
                frames=frames, frameIntervals=dict(count=len(values), samples=values))


class ABTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name) / 'capture'
        self.root.mkdir()
        self.runs = []
        dll = __import__('hashlib').sha256(b'runtime').hexdigest()
        save(self.root / 'schedule.json', dict(mode='ab', boots=ab.SCHEDULE,
             baseline_sha256=dll, candidate_sha256=dll, xrgb_switch=True))
        save(self.root / 'complete.json', dict(boots=10))
        for index, (round_number, arm) in enumerate(ab.SCHEDULE, 1):
            run = self.root / f'{self.root.name}-{index:02d}-round{round_number}-{arm}'
            self.runs.append(run)
            for name in (ab.VIRGL, 'runtime/bin/qemu-system-x86_64.exe', 'runtime/bin/qemu-img.exe',
                         'runtime/bin/SDL2.dll', 'runtime/firmware/gpu-shmem/OVMF_CODE.fd'):
                path = run / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b'runtime')
            save(run / 'runtime-sha256.json', {p.relative_to(run).as_posix(): ab.sha(p)
                 for p in (run / 'runtime').rglob('*') if p.is_file()})
            save(run / 'collectors-sha256.json', {f'C:\\source\\{name}': 'a'*64 for name in
                 ('stage2-repeat.py', 'stage2-browser-server.py', 'stage2-browser.html', 'p2-kde-guest.py')})
            for name in ('originals-before.json', 'originals-after.json'):
                save(run / name, {key: 'b'*64 for key in ('disk', 'vars', 'original_vars', 'driver')})
            save(run / 'arm.json', dict(arm=arm, sha256=dll, xrgb_switch=True))
            save(run / 'exit.json', dict(exit_code=0, forced=False, shutdown_errors=[]))
            save(run / 'measurement-exit.json', dict(exit_code=0))
            save(run / 'cleanup.json', dict(errors=[], clock_errors=[]))
            save(run / 'clock-errors.json', [])
            save(run / 'overlay-check.json', {'check-errors': 0})
            env = dict(WINQ_VAAPI='1')
            if arm == 'B':
                env['REIMS_XRGB_BLIT'] = '1'
            block = dict(file=dict(filename=str(run / 'vars-copy.fd')))
            base = {'driver': 'qcow2', 'node-name': 'base', 'read-only': True,
                    'file': dict(driver='file', filename=str(self.root.parent / 'original.qcow2'))}
            save(run / 'block-nodes.json', {'return': [
                {'node-name': 'base', 'ro': True, 'image': {'filename': base['file']['filename']}},
                {'node-name': 'osdisk', 'ro': False,
                 'image': {'filename': str(run / 'system-overlay.qcow2')}}]})
            (run / 'qemu.stderr.log').write_bytes(
                b'REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear\n' if arm == 'B' else b'')
            save(run / 'launch.json', dict(argv=[str(run / 'runtime/bin/qemu-system-x86_64.exe'),
                 '-smp', '4', '-blockdev', json.dumps(block), '-blockdev', json.dumps(base)], environment=env,
                 warmup_seconds=2, measurement_seconds=20, pairs_per_boot=1))
            save(run / 'guest-results/context.json', dict(label=run.name, repeat_count=1,
                 boot_id=f'boot-{index}', desktop='plasmashell', startup='same process, mixed then webgl', resolution=SCREEN,
                 environment=dict(XDG_SESSION_TYPE='x11'), glxinfo=dict(stdout='virgl Intel')))
            for order, workload in enumerate(('mixed', 'webgl'), 1):
                trial = run / f'guest-results/{order:02d}-{workload}'
                save(trial / 'browser.json', sample(run.name, workload,
                     (100 + 10*round_number) if workload == 'mixed' else 100))
                save(trial / 'screen-result.json', SCREEN)
            save(run / 'process.json', dict(pid=index))
            save(run / 'qemu-resources.json', dict(pid=index, process_exited=True, errors=[],
                 total_cpu_seconds=round_number, peak_working_set_bytes=1000*round_number,
                 peak_commit_bytes=2000*round_number))

    def change(self, relative, mutate, index=0):
        path = self.runs[index] / relative
        data = ab.read(path)
        mutate(data)
        save(path, data)

    def report(self):
        return ab.analyze(self.root, True)

    def rejected(self, message):
        report = self.report()
        self.assertFalse(report['complete'])
        self.assertIn(message, '\n'.join(report['errors']))
        return report

    def test_complete_separate_workloads_threshold_and_median(self):
        report = self.report()
        self.assertTrue(report['complete'], report['errors'])
        self.assertEqual(report['performance_acceptance'], 'not evaluated')
        self.assertEqual(len(report['boots']), 10)
        mixed, webgl = report['groups'][:2]
        self.assertEqual(mixed['medians']['max'], 130)
        self.assertEqual(mixed['worstIntervalMs'], 150)
        self.assertEqual(report['paired_deltas'][0]['metrics']['max'], 0)
        self.assertEqual(webgl['medians']['max'], 100)
        self.assertEqual(mixed['thresholds']['over100ms']['count'], 5)
        self.assertEqual(webgl['thresholds']['over100ms']['count'], 0)
        denominator = sum(row['trials'][0]['count'] for row in report['boots'] if row['arm'] == 'A')
        self.assertEqual(mixed['thresholds']['over100ms']['denominator'], denominator)
        self.assertEqual(mixed['thresholds']['over100ms']['rate'], 5/denominator)
        self.assertEqual(report['resource_medians'][0]['medians']['total_cpu_seconds'], 3)
        self.assertEqual(report['boots'][0]['trials'][0]['p95'], 20)

    def test_interrupted_and_false_completion(self):
        shutil.rmtree(self.runs[-1])
        report = self.rejected(self.runs[-1].name)
        self.assertEqual(report['groups'][0]['rounds'], 5)
        self.assertEqual(report['groups'][2]['rounds'], 4)
        (self.root / 'complete.json').unlink()
        self.rejected('schedule/completion')

    def test_wrong_order_and_diagnostic_pair_rejected(self):
        path = self.root / 'schedule.json'
        value = ab.read(path)
        value['boots'][2:4] = [[2, 'A'], [2, 'B']]
        save(path, value)
        self.rejected('ten-boot schedule')
        value['mode'] = 'pair'
        save(path, value)
        self.rejected('ten-boot schedule')

    def test_failure_record_preserved_and_exit_rejected(self):
        (self.runs[0] / 'failure.txt').write_text('original failure', encoding='utf-8')
        report = self.rejected('failure or shutdown timeout')
        self.assertEqual(report['boots'][0]['failure_records'][0]['text'], 'original failure')
        (self.runs[0] / 'failure.txt').unlink()
        self.change('exit.json', lambda d: d.update(forced=True))
        self.rejected('unclean QEMU exit')

    def test_runtime_hash_and_unmanifested_file(self):
        (self.runs[0] / ab.VIRGL).write_bytes(b'changed')
        self.rejected('runtime full SHA-256')
        (self.runs[0] / ab.VIRGL).write_bytes(b'runtime')
        (self.runs[0] / 'runtime/unmanifested.dll').write_bytes(b'extra')
        self.rejected('runtime full SHA-256')

    def test_same_dll_xrgb_arm_and_environment_drift(self):
        self.change('launch.json', lambda d: d['environment'].update(REIMS_XRGB_BLIT='1'))
        self.rejected('incorrect REIMS_XRGB_BLIT')
        self.change('launch.json', lambda d: d['environment'].pop('REIMS_XRGB_BLIT'))
        self.change('launch.json', lambda d: d['environment'].update(SDL_HINT='different'), index=1)
        self.rejected('configuration, collectors')

    def test_dll_schedule_mismatch(self):
        value = ab.read(self.root / 'schedule.json')
        value['candidate_sha256'] = 'c'*64
        save(self.root / 'schedule.json', value)
        self.rejected('same DLL')

    def test_diagnostics_rejected(self):
        self.change('launch.json', lambda d: d['environment'].update(REIMS_BLIT_DIAGNOSTICS='0'))
        self.rejected('diagnostic logging')

    def test_configuration_and_collector_drift(self):
        self.change('launch.json', lambda d: d['argv'].__setitem__(2, '8'), index=1)
        self.rejected('configuration, collectors')
        self.change('launch.json', lambda d: d['argv'].__setitem__(2, '4'), index=1)
        self.change('collectors-sha256.json', lambda d: d.update({'C:\\source\\stage2-browser.html': 'c'*64}), index=1)
        self.rejected('configuration, collectors')

    def test_hidden_frame_cannot_hide_behind_valid_flag(self):
        self.change('guest-results/01-mixed/browser.json', lambda d: d['frames'][50].update(visibility='hidden'))
        self.rejected('hidden or resized raw frame')

    def test_pixel_and_resolution(self):
        self.change('guest-results/01-mixed/browser.json', lambda d: d['webgl'].update(centerPixel=[0, 0, 0, 255]))
        self.rejected('incorrect output pixel')
        self.change('guest-results/01-mixed/browser.json', lambda d: d['webgl'].update(centerPixel=[242, 115, 31, 255]))
        self.change('guest-results/01-mixed/screen-result.json', lambda d: d.update(stdout=d['stdout'].replace('60.00*', '59.94*')))
        self.rejected('60.00*')

    def test_missing_or_falsified_timeline(self):
        self.change('guest-results/01-mixed/browser.json', lambda d: d.update(frames=[]))
        self.rejected('raw frames missing')
        path = self.runs[0] / 'guest-results/01-mixed/browser.json'
        save(path, sample(self.runs[0].name, 'mixed', 110))
        self.change('guest-results/01-mixed/browser.json', lambda d: d['frames'][140].update(interval=20))
        self.rejected('raw interval differs')

    def test_shortened_measurement(self):
        def shorten(data):
            data['frames'] = data['frames'][:-100]
            data['frameIntervals']['samples'] = [f['interval'] for f in data['frames'] if f['measured']]
            data['frameIntervals']['count'] = len(data['frameIntervals']['samples'])
        self.change('guest-results/01-mixed/browser.json', shorten)
        self.rejected('shortened 20 second')

    def test_reused_boot_and_original_drift(self):
        self.change('guest-results/context.json', lambda d: d.update(boot_id='boot-1'), index=1)
        self.rejected('boot ID reused')
        self.change('originals-after.json', lambda d: d.update(disk='c'*64))
        self.rejected('protected originals changed')

    def test_resource_optional_and_errors_retained(self):
        (self.runs[0] / 'qemu-resources.json').unlink()
        report = self.report()
        self.assertTrue(report['complete'], report['errors'])
        self.assertIsNone(report['boots'][0]['resources'])
        self.assertEqual(report['resource_medians'][0]['boots'], 4)
        self.change('qemu-resources.json', lambda d: d.update(errors=['query failed']), index=1)
        self.rejected('invalid QEMU resource capture')

    def test_extra_boot_and_missing_workload(self):
        (self.root / 'extra-boot').mkdir()
        self.rejected('unexpected boot directories')
        (self.runs[0] / 'guest-results/02-webgl/browser.json').unlink()
        self.rejected('missing, extra or reordered workloads')

    def test_cli_exit_and_output_no_overwrite(self):
        output = pathlib.Path(self.temp.name) / 'report.json'
        cmd = [sys.executable, '-B', str(SCRIPT), str(self.root), '--xrgb-switch', '--output', str(output)]
        result = subprocess.run(cmd, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        before = ab.sha(output)
        result = subprocess.run(cmd, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(ab.sha(output), before)
        output.unlink()
        (self.root / 'complete.json').unlink()
        result = subprocess.run(cmd, capture_output=True, text=True)
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertFalse(ab.read(output)['complete'])

    def test_normal_dll_comparison(self):
        for run in self.runs:
            meta = ab.read(run / 'arm.json')
            meta['xrgb_switch'] = False
            if meta['arm'] == 'B':
                (run / ab.VIRGL).write_bytes(b'candidate')
                meta['sha256'] = ab.sha(run / ab.VIRGL)
                manifest = ab.read(run / 'runtime-sha256.json')
                manifest[ab.VIRGL] = meta['sha256']
                save(run / 'runtime-sha256.json', manifest)
            save(run / 'arm.json', meta)
            launch = ab.read(run / 'launch.json')
            launch['environment'].pop('REIMS_XRGB_BLIT', None)
            save(run / 'launch.json', launch)
        schedule = ab.read(self.root / 'schedule.json')
        schedule['candidate_sha256'] = ab.sha(self.runs[1] / ab.VIRGL)
        save(self.root / 'schedule.json', schedule)
        report = ab.analyze(self.root)
        self.assertTrue(report['complete'], report['errors'])

    def test_samples_count_and_geometry_rejected(self):
        relative = 'guest-results/01-mixed/browser.json'
        self.change(relative, lambda d: d['frameIntervals'].update(count=1))
        self.rejected('raw samples differ')
        save(self.runs[0] / relative, sample(self.runs[0].name, 'mixed', 110))
        self.change(relative, lambda d: d['frames'][40].update(width=1280))
        self.rejected('hidden or resized raw frame')

    def test_warmup_flag_cannot_filter_long_frame(self):
        self.change('guest-results/01-mixed/browser.json', lambda d: d['frames'][140].update(measured=False))
        self.rejected('measurement flag')

    def test_boolean_exit_not_accepted(self):
        self.change('exit.json', lambda d: d.update(exit_code=False))
        self.rejected('unclean QEMU exit')

    def test_root_failure_and_cleanup_errors(self):
        (self.root / 'failure.txt').write_text('capture interrupted', encoding='utf-8')
        report = self.rejected('root failure records')
        self.assertFalse(report['comparison_eligible'])
        self.assertEqual(report['failure_records'][0]['text'], 'capture interrupted')
        self.change('cleanup.json', lambda d: d.update(errors=['shutdown failed']))
        self.rejected('cleanup or clock errors')

    def test_xrgb_stderr_exactly_one_hit_in_every_b(self):
        marker = b'REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear'
        for index, (_, arm) in enumerate(ab.SCHEDULE):
            if arm != 'B':
                continue
            path = self.runs[index] / 'qemu.stderr.log'
            for contents in (b'', marker + b'\n' + marker + b'\n',
                             marker.replace(b'v=1 ', b'v=2 ') + b'\n'):
                with self.subTest(boot=index+1, contents=contents):
                    path.write_bytes(contents)
                    with self.assertRaisesRegex(ValueError, 'exactly one hit'):
                        ab.isolation_evidence(self.runs[index], arm, True)
            path.write_bytes(b'QEMU startup\n' + marker + b'\r\n')
            self.assertEqual(ab.isolation_evidence(self.runs[index], arm, True)['xrgb_hits'], 1)

    def test_xrgb_a_cannot_log_marker_or_other_xrgb_record(self):
        for contents in (b'REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear\n',
                         b'REIMS_XRGB_BLIT v=1 disabled\n'):
            with self.subTest(contents=contents):
                (self.runs[0] / 'qemu.stderr.log').write_bytes(contents)
                self.rejected('exactly one hit')

    def test_stderr_detail_rejected_in_both_arms(self):
        for index in (0, 1):
            path = self.runs[index] / 'qemu.stderr.log'
            original = path.read_bytes()
            path.write_bytes(original + b'\xff REIMS_BLIT_DETAIL v=1 fallback\r\n')
            with self.subTest(arm=ab.SCHEDULE[index][1]):
                self.rejected('REIMS_BLIT_DETAIL diagnostic')
            path.write_bytes(original)

    def test_missing_stderr_and_block_nodes_rejected(self):
        path = self.runs[1] / 'qemu.stderr.log'
        original = path.read_bytes()
        path.unlink()
        self.rejected('qemu.stderr.log')
        path.write_bytes(original)
        (self.runs[1] / 'block-nodes.json').unlink()
        self.rejected('block-nodes.json')

    def test_base_and_overlay_access_require_real_booleans(self):
        for node_index, invalid in ((0, False), (0, 1), (1, True), (1, 0)):
            with self.subTest(node=node_index, value=invalid):
                path = self.runs[0] / 'block-nodes.json'
                original = ab.read(path)
                value = ab.read(path)
                value['return'][node_index]['ro'] = invalid
                save(path, value)
                self.rejected('QMP block isolation mismatch')
                save(path, original)

    def test_qmp_paths_must_match_launch_base_and_this_boot_overlay(self):
        for node_index, filename in ((0, str(self.root.parent / 'other-base.qcow2')),
                                     (1, str(self.runs[1] / 'system-overlay.qcow2')),
                                     (1, str(self.root.parent / 'original.qcow2')),
                                     (1, 'system-overlay.qcow2')):
            with self.subTest(node=node_index, filename=filename):
                path = self.runs[0] / 'block-nodes.json'
                original = ab.read(path)
                value = ab.read(path)
                value['return'][node_index]['image']['filename'] = filename
                save(path, value)
                self.rejected('QMP block isolation mismatch')
                save(path, original)

    def test_qmp_missing_and_duplicate_nodes_rejected(self):
        path = self.runs[0] / 'block-nodes.json'
        original = ab.read(path)
        self.change('block-nodes.json', lambda d: d['return'].append(d['return'][0]))
        self.rejected('duplicate QMP block node')
        save(path, original)
        self.change('block-nodes.json', lambda d: d['return'].pop(0))
        self.rejected('base')

    def test_duplicate_json_and_nonfinite(self):
        path = self.runs[0] / 'exit.json'
        path.write_text('{"exit_code": 1, "exit_code": 0}', encoding='utf-8')
        self.rejected('duplicate JSON key')
        path.write_text('{"exit_code": NaN}', encoding='utf-8')
        self.rejected('nonfinite JSON')


class RetryTests(unittest.TestCase):
    change = ABTests.change
    def setUp(self):
        ABTests.setUp(self)
        self.retry = self.root.parent / 'retry'
        self.retry.mkdir()
        failed = self.runs[-1]
        self.replacement = self.retry / 'retry-10-round5-B'
        failed.rename(self.replacement)
        for path in self.replacement.rglob('*.json'):
            text = path.read_text(encoding='utf-8')
            text = text.replace(json.dumps(str(failed))[1:-1], json.dumps(str(self.replacement))[1:-1])
            text = text.replace(failed.name, self.replacement.name)
            path.write_text(text, encoding='utf-8')
        launch_path = self.replacement / 'launch.json'
        launch = ab.read(launch_path)
        block = json.loads(launch['argv'][4])
        block['file']['filename'] = str(self.replacement / 'vars-copy.fd')
        launch['argv'][4] = json.dumps(block)
        save(launch_path, launch)
        context = self.replacement / 'guest-results/context.json'
        value = ab.read(context)
        value['boot_id'] = 'retry-boot-10'
        save(context, value)
        failed.mkdir()
        for name in ('runtime', 'arm.json', 'cleanup.json', 'clock-errors.json', 'collectors-sha256.json',
                     'exit.json', 'launch.json', 'originals-after.json', 'originals-before.json',
                     'overlay-check.json', 'process.json', 'runtime-sha256.json'):
            source = self.replacement / name
            if source.is_dir():
                shutil.copytree(source, failed / name)
            else:
                text = source.read_text(encoding='utf-8').replace(
                    json.dumps(str(self.replacement))[1:-1], json.dumps(str(failed))[1:-1])
                (failed / name).write_text(text, encoding='utf-8')
        launch_path = failed / 'launch.json'
        launch = ab.read(launch_path)
        block = json.loads(launch['argv'][4])
        block['file']['filename'] = str(failed / 'vars-copy.fd')
        launch['argv'][4] = json.dumps(block)
        save(launch_path, launch)
        (failed / 'failure.txt').write_text('RuntimeError: QEMU exited before SSH readiness', encoding='utf-8')
        (failed / 'qemu.stderr.log').write_bytes(b'WHPX: Unexpected VP exit code 4\n')
        for i, run in enumerate(self.runs + [self.replacement], 1):
            save(run / 'process.json', dict(pid=i))
            save(run / 'qemu-resources.json', dict(pid=i, process_exited=True, errors=[],
                 total_cpu_seconds=1, peak_working_set_bytes=100, peak_commit_bytes=200,
                 process_times=dict(created_100ns=i*100, exited_100ns=i*100+50)))
        original = ab.read(self.root / 'schedule.json')
        original.update(start_index=1, selected_boots=list(enumerate(ab.SCHEDULE, 1)))
        save(self.root / 'schedule.json', original)
        retry = dict(original, start_index=10, selected_boots=[[10, [5, 'B']]])
        save(self.retry / 'schedule.json', retry)
        (self.root / 'complete.json').unlink()
        save(self.retry / 'complete.json', dict(boots=1, start_index=10, full_schedule_completed=False))

    def review(self):
        report = ab.analyze(self.root, True)
        return ab.retry_review(self.root, self.retry, True, report)

    def test_retry_valid_but_never_complete_or_eligible(self):
        report = self.review()
        audit = report['retry_review']
        self.assertTrue(audit['audit_valid'], audit['errors'])
        self.assertFalse(report['complete'])
        self.assertFalse(report['comparison_eligible'])
        self.assertEqual(report['hardware_cold_boot_acceptance'], 'failed')
        self.assertFalse(report['boots'][-1]['valid'])
        self.assertTrue(report['boots'][-1]['failure_records'])
        self.assertEqual(audit['attempts'], 11)
        self.assertEqual(audit['valid_boots'], 10)
        self.assertTrue(all(g['rounds'] == 5 for g in audit['groups']))
        self.assertTrue(all(p['complete'] for p in audit['paired_deltas']))
        self.assertFalse(report['paired_deltas'][-1]['complete'])
        self.assertIsNone(audit['failed_attempt']['guest_boot_id'])

    def test_retry_rejects_samples_in_failed_boot(self):
        save(self.runs[-1] / 'guest-results/01-mixed/browser.json', {'frames': []})
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('samples or post-SSH', str(audit['errors']))

    def test_retry_rejects_prior_invalid_boot(self):
        self.change('exit.json', lambda d: d.update(forced=True), index=4)
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('only the tenth', str(audit['errors']))

    def test_retry_rejects_failed_startup_signature_drift(self):
        self.change('launch.json', lambda d: d['argv'].__setitem__(2, '8'), index=9)
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('startup signature drift', str(audit['errors']))

    def test_retry_rejects_full_signature_drift(self):
        path = self.replacement / 'guest-results/context.json'
        value = ab.read(path)
        value['desktop'] = 'different'
        save(path, value)
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('full signature drift', str(audit['errors']))

    def test_retry_rejects_boot_id_reuse(self):
        path = self.replacement / 'guest-results/context.json'
        value = ab.read(path)
        value['boot_id'] = 'boot-1'
        save(path, value)
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('boot ID reused', str(audit['errors']))

    def test_retry_rejects_non_whpx_failure_and_original_completion(self):
        (self.runs[-1] / 'qemu.stderr.log').write_bytes(b'other failure')
        self.assertIn('WHPX exit evidence', str(self.review()['retry_review']['errors']))
        save(self.root / 'complete.json', dict(boots=10))
        self.assertIn('completion marker', str(self.review()['retry_review']['errors']))

    def test_retry_failed_boot_cannot_have_even_empty_sampler_file(self):
        (self.runs[-1] / 'host-threads.jsonl').write_bytes(b'')
        self.assertIn('samples or post-SSH', str(self.review()['retry_review']['errors']))

    def test_retry_rejects_incomplete_replacement(self):
        (self.retry / 'complete.json').unlink()
        self.assertFalse(self.review()['retry_review']['audit_valid'])

    def test_retry_rejects_order_and_schedule(self):
        path = self.replacement / 'qemu-resources.json'
        value = ab.read(path)
        value['process_times']['created_100ns'] = 1040
        save(path, value)
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('out of order', str(audit['errors']))
        value = ab.read(self.retry / 'schedule.json')
        value['selected_boots'] = [[9, [5, 'A']], [10, [5, 'B']]]
        save(self.retry / 'schedule.json', value)
        self.assertIn('schedule selection', str(self.review()['retry_review']['errors']))

    def test_retry_keeps_all_existing_replacement_checks(self):
        (self.replacement / 'qemu.stderr.log').write_bytes(b'')
        audit = self.review()['retry_review']
        self.assertFalse(audit['audit_valid'])
        self.assertIn('exactly one hit', str(audit['errors']))

    def test_retry_cli_always_exits_two(self):
        output = self.root.parent / 'review.json'
        cmd = [sys.executable, '-B', str(SCRIPT), str(self.root), '--xrgb-switch',
               '--retry-root', str(self.retry), '--output', str(output)]
        result = subprocess.run(cmd, capture_output=True, text=True)
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertTrue(ab.read(output)['retry_review']['audit_valid'])


if __name__ == '__main__':
    unittest.main()
