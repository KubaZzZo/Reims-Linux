"""Strict ten-boot AB BA AB BA AB checks and browser rAF summaries.

ROOT --xrgb-switch --output NEW.json selects same-DLL XRGB experiments.
Exit 0 means evidence integrity only. Exit 2 means incomplete/invalid evidence.
Use --retry-root DIR only for a sample-free tenth WHPX failure and tenth-B retry.
Retry review always retains failure status and exit 2, with exploratory results separate.
No performance acceptance is inferred. Existing output is never overwritten.
"""
import argparse
import hashlib
import importlib.util
import json
import math
import pathlib
import re
import statistics
import sys

sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location('stage2_summary', pathlib.Path(__file__).with_name('stage2-summary.py'))
summary = importlib.util.module_from_spec(spec)
spec.loader.exec_module(summary)
SCHEDULE = [[i+1, arm] for i in range(5) for arm in (('A', 'B') if i % 2 == 0 else ('B', 'A'))]
VIRGL = 'runtime/bin/libvirglrenderer-1.dll'


def require(condition, message):
    if not condition:
        raise ValueError(message)


def read(path):
    def pairs(items):
        result = {}
        for key, value in items:
            require(key not in result, 'duplicate JSON key ' + key)
            result[key] = value
        return result
    def invalid(value):
        raise ValueError('nonfinite JSON ' + value)
    return json.loads(path.read_text(encoding='utf-8-sig'), object_pairs_hook=pairs, parse_constant=invalid)


def number(value):
    return type(value) in (int, float) and math.isfinite(value) and value >= 0


def sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def hashes(data, basenames=False):
    require(isinstance(data, dict) and data, 'missing hash manifest')
    result = {}
    for name, value in data.items():
        name = name.replace('\\', '/')
        if basenames:
            name = name.rsplit('/', 1)[-1]
        require(name not in result, 'duplicate normalized hash path')
        require(isinstance(value, str) and re.fullmatch('[0-9a-f]{64}', value), 'invalid SHA-256')
        result[name] = value
    return result


def resolution(row):
    require(type(row['code']) is int and row['code'] == 0, 'xrandr failed')
    output = None
    for line in row['stdout'].splitlines():
        if line and not line[0].isspace():
            output = line.split()[0]
        elif output == 'Virtual-1' and re.match(r'^\s+1920x1080\s', line):
            if re.search(r'(?<!\S)60\.00\*\+?(?=\s|$)', line):
                return
    raise ValueError('missing active Virtual-1 1920x1080 60.00*')


def geometry(row):
    return all(row.get(k) == v for k, v in dict(width=1920, height=1080, dpr=1,
                                              screenWidth=1920, screenHeight=1080).items())


def trial(path, workload, label):
    data = read(path)
    require(data['schemaVersion'] == 2 and data['workload'] == workload and data['mode'] == label,
            'browser schema, workload or label mismatch')
    require(data['validVisibleRun'] is True and data['visibility'] == 'visible', 'hidden trial')
    require(data['visibilityChanges'] and all(e['state'] == 'visible' for e in data['visibilityChanges']),
            'visibility transition')
    require(geometry(data['viewport']) and data['canvas'] == dict(width=1920, height=1080),
            'viewport or canvas mismatch')
    require(all(geometry(e) for e in data['resizeEvents']), 'resize changed geometry')
    gl = data['webgl']
    pixel = gl['centerPixel']
    require(gl['available'] is True and gl['pixelPass'] is True and gl['contextLost'] is False
            and type(gl['finalError']) is int and gl['finalError'] == 0
            and gl['drawProgram'] == 'compiled and linked', 'WebGL failed')
    require(len(pixel) == 4 and all(type(v) is int and 0 <= v <= 255 for v in pixel)
            and all(abs(a-b) <= 2 for a, b in zip(pixel[:3], (242, 115, 31)))
            and pixel[3] == 255, 'incorrect output pixel')
    frames = data['frames']
    require(len(frames) > 1, 'raw frames missing')
    first = frames[0]['raf']
    require(number(first), 'invalid first rAF')
    previous = None
    for index, frame in enumerate(frames):
        t = frame['raf']
        require(number(t) and frame['index'] == index and type(frame['index']) is int,
                'invalid raw frame index/time')
        require(frame['visibility'] == 'visible' and geometry(frame), 'hidden or resized raw frame')
        require(type(frame['measured']) is bool and frame['measured'] == (t-first > 2000),
                'measurement flag differs from warmup')
        require(number(frame['drawMs']), 'invalid draw time')
        if previous is None:
            require(frame['interval'] is None, 'first interval must be null')
        else:
            require(t > previous and number(frame['interval']) and
                    math.isclose(frame['interval'], t-previous, rel_tol=0, abs_tol=1e-7),
                    'raw interval differs from rAF timestamps')
            require(previous-first < 22000, 'frames after completion')
        previous = t
    require(previous-first >= 22000, 'shortened 20 second measurement')
    values = [f['interval'] for f in frames if f['measured']]
    require(values and data['frameIntervals']['samples'] == values and
            data['frameIntervals']['count'] == len(values), 'raw samples differ or count mismatch')
    resolution(read(path.parent / 'screen-result.json'))
    result = summary.summarize(path)
    result['over100msRate'] = result['over100ms']/result['count']
    result['sampleDurationMs'] = sum(values)
    return result


def launch_signature(run, arm, xrgb_switch):
    data = read(run / 'launch.json')
    require((data['warmup_seconds'], data['measurement_seconds'], data['pairs_per_boot']) == (2, 20, 1),
            'measurement configuration changed')
    argv = data['argv']
    require(len(argv) % 2 == 1, 'invalid QEMU option pairs')
    # Normalize only this boot's isolated paths, after decoding blockdev JSON.
    def normalize(value):
        return value.replace('\\', '/').replace(run.as_posix(), '$BOOT')
    require(normalize(argv[0]) == '$BOOT/runtime/bin/qemu-system-x86_64.exe', 'QEMU outside isolated runtime')
    normalized = []
    for key, value in zip(argv[1::2], argv[2::2]):
        if key == '-blockdev':
            block = json.loads(value)
            block['file']['filename'] = normalize(block['file']['filename'])
            value = json.dumps(block, sort_keys=True)
        else:
            value = normalize(value)
        normalized.append([key, value])
    env = {key.upper(): value for key, value in data['environment'].items()}
    require(len(env) == len(data['environment']), 'duplicate environment key')
    require('REIMS_BLIT_DIAGNOSTICS' not in env, 'diagnostic logging in A/B')
    if xrgb_switch:
        require(env.pop('REIMS_XRGB_BLIT', None) == ('1' if arm == 'B' else None),
                'incorrect REIMS_XRGB_BLIT arm')
    else:
        require('REIMS_XRGB_BLIT' not in env, 'use --xrgb-switch for XRGB experiment')
    return dict(argv=normalized, environment=env)


def isolation_evidence(run, arm, xrgb_switch):
    marker = b'REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear'
    hits = switches = 0
    with (run / 'qemu.stderr.log').open('rb') as stream:
        for line in stream:
            require(b'WHPX: Unexpected VP exit code' not in line, 'WHPX unexpected VP exit in measured boot')
            require(b'REIMS_BLIT_DETAIL' not in line, 'REIMS_BLIT_DETAIL diagnostic in stderr')
            hits += line.count(marker)
            switches += line.count(b'REIMS_XRGB_BLIT')
    if xrgb_switch:
        expected = 1 if arm == 'B' else 0
        require(hits == expected and switches == expected,
                'XRGB stderr requires exactly one hit for B and none for A')

    rows = read(run / 'block-nodes.json')['return']
    nodes = {row['node-name']: row for row in rows}
    require(len(nodes) == len(rows), 'duplicate QMP block node')
    argv = read(run / 'launch.json')['argv']
    blocks = [json.loads(value) for key, value in zip(argv[1::2], argv[2::2]) if key == '-blockdev']
    bases = [block for block in blocks if block.get('node-name') == 'base']
    require(len(bases) == 1, 'requires one launch base block node')
    base_path = pathlib.Path(bases[0]['file']['filename'])
    require(base_path.is_absolute(), 'launch base path must be absolute')
    for name, path, readonly in (('base', base_path, True),
                                  ('osdisk', run / 'system-overlay.qcow2', False)):
        node = nodes[name]
        actual = pathlib.Path(node['image']['filename'])
        require(node['ro'] is readonly and actual.is_absolute() and actual.resolve() == path.resolve(),
                'QMP block isolation mismatch ' + name)
    require(base_path.resolve() != (run / 'system-overlay.qcow2').resolve(),
            'base must differ from this boot overlay')
    return dict(xrgb_hits=hits, xrgb_records=switches, block_isolation=True)


def startup_signature(run, arm, expected_hash, xrgb_switch):
    protected = hashes(read(run / 'originals-before.json'))
    require(set(protected) == {'disk', 'vars', 'original_vars', 'driver'} and
            protected == hashes(read(run / 'originals-after.json')), 'protected originals changed')
    metadata = read(run / 'arm.json')
    require(metadata['arm'] == arm and metadata['sha256'] == expected_hash and
            metadata.get('xrgb_switch', False) is xrgb_switch, 'arm manifest mismatch')
    manifest = hashes(read(run / 'runtime-sha256.json'))
    files = list((run / 'runtime').rglob('*'))
    require(not any(p.is_symlink() or (hasattr(p, 'is_junction') and p.is_junction()) for p in files),
            'runtime contains redirected paths')
    actual = {p.relative_to(run).as_posix(): sha(p) for p in files if p.is_file()}
    require(actual == manifest, 'runtime full SHA-256 manifest differs from files')
    require(manifest.get(VIRGL) == expected_hash and all(k in manifest for k in (
        'runtime/bin/qemu-system-x86_64.exe', 'runtime/bin/qemu-img.exe',
        'runtime/bin/SDL2.dll', 'runtime/firmware/gpu-shmem/OVMF_CODE.fd')), 'required runtime files missing')
    collectors = hashes(read(run / 'collectors-sha256.json'), basenames=True)
    require(set(collectors) == {'stage2-repeat.py', 'stage2-browser-server.py',
                               'stage2-browser.html', 'p2-kde-guest.py'}, 'collector manifest incomplete')
    return dict(protected=protected, collectors=collectors,
                runtime={k: v for k, v in manifest.items() if k != VIRGL},
                launch=launch_signature(run, arm, xrgb_switch))


def boot(run, arm, expected_hash, xrgb_switch):
    require(not list(run.rglob('failure.txt')) and not (run / 'shutdown-timeout.json').exists(),
            'failure or shutdown timeout record present')
    exit_row = read(run / 'exit.json')
    require(type(exit_row['exit_code']) is int and exit_row['exit_code'] == 0 and exit_row['forced'] is False and exit_row['shutdown_errors'] == [],
            'unclean QEMU exit')
    measurement = read(run / 'measurement-exit.json')['exit_code']
    require(type(measurement) is int and measurement == 0, 'measurement failed')
    cleanup = read(run / 'cleanup.json')
    require(cleanup['errors'] == [] and cleanup['clock_errors'] == [] and read(run / 'clock-errors.json') == [],
            'cleanup or clock errors')
    overlay = read(run / 'overlay-check.json')
    require(type(overlay.get('check-errors')) is int and overlay['check-errors'] == 0 and not overlay.get('corruptions', 0)
            and not overlay.get('leaks', 0), 'overlay check failed')
    signature = startup_signature(run, arm, expected_hash, xrgb_switch)
    evidence = isolation_evidence(run, arm, xrgb_switch)
    context = read(run / 'guest-results/context.json')
    require(type(context['repeat_count']) is int and context['repeat_count'] == 1 and context['label'] == run.name, 'guest repeat count or label mismatch')
    require(isinstance(context['boot_id'], str) and context['boot_id'], 'guest boot identity missing')
    require(context['environment']['XDG_SESSION_TYPE'] == 'x11', 'guest requires X11')
    resolution(context['resolution'])
    paths = sorted((run / 'guest-results').rglob('browser.json'))
    require([p.relative_to(run / 'guest-results').as_posix() for p in paths] ==
            ['01-mixed/browser.json', '02-webgl/browser.json'], 'missing, extra or reordered workloads')
    trials = [trial(p, workload, run.name) for p, workload in zip(paths, ('mixed', 'webgl'))]
    resources = read(run / 'qemu-resources.json') if (run / 'qemu-resources.json').exists() else None
    if resources is not None:
        require(resources['errors'] == [] and resources['process_exited'] is True
                and resources['pid'] == read(run / 'process.json')['pid'], 'invalid QEMU resource capture')
        require(all(number(resources[k]) for k in ('total_cpu_seconds', 'peak_working_set_bytes', 'peak_commit_bytes')),
                'invalid QEMU resource counters')
    signature.update(desktop=context['desktop'], environment=context['environment'],
                     startup=context['startup'], glxinfo=context['glxinfo']['stdout'])
    return dict(trials=trials, resources=resources, boot_id=context['boot_id'],
                evidence=evidence, signature=signature)


def aggregate(rows):
    groups = []
    for arm in ('A', 'B'):
        for workload in ('mixed', 'webgl'):
            trials = [t for row in rows if row.get('valid') and row['arm'] == arm
                      for t in row['trials'] if t['workload'] == workload]
            count = sum(t['count'] for t in trials)
            groups.append(dict(arm=arm, workload=workload, rounds=len(trials),
                five_rounds=len(trials) == 5,
                worstIntervalMs=max((t['max'] for t in trials), default=None),
                medians={key: statistics.median(t[key] for t in trials) if trials else None
                         for key in ('p95', 'p99', 'max', 'averageRAFFrequencyHz')},
                thresholds={key: dict(count=sum(t[key] for t in trials), denominator=count,
                    rate=sum(t[key] for t in trials)/count if count else None)
                    for key in ('over33_333ms', 'over100ms', 'over1000ms')}))
    return groups


def paired_deltas(rows):
    deltas = []
    for round_number in range(1, 6):
        pair = {r['arm']: r for r in rows if r['round'] == round_number and r['valid']}
        for workload in ('mixed', 'webgl'):
            delta = dict(round=round_number, workload=workload, complete=len(pair) == 2,
                         direction='B minus A', metrics=None)
            if len(pair) == 2:
                a, b = [next(t for t in pair[arm]['trials'] if t['workload'] == workload) for arm in ('A', 'B')]
                delta['metrics'] = {k: b[k]-a[k] for k in
                                    ('p95', 'p99', 'max', 'averageRAFFrequencyHz', 'over100msRate')}
            deltas.append(delta)
    return deltas


def analyze(root, xrgb_switch=False):
    root = root.resolve()
    report = dict(schemaVersion=1, root=str(root), complete=False, errors=[], boots=[],
        metric='browser rAF scheduling intervals', performance_acceptance='not evaluated',
        unavailable_metrics=['compositor frame timing', 'actual Present', 'physical display', 'GPU utilization'],
        limitations=['Manifests verify retained runtime files, not modules loaded at capture time.',
                     'QEMU counters cover process lifetime, not per-workload utilization.',
                     'Partial aggregates use valid boots only and cannot establish a complete A/B comparison.'])
    expected = dict(A='', B='')
    try:
        schedule = read(root / 'schedule.json')
        require(schedule['mode'] == 'ab' and schedule['boots'] == SCHEDULE, 'requires AB BA AB BA AB ten-boot schedule')
        expected = hashes(dict(A=schedule['baseline_sha256'], B=schedule['candidate_sha256']))
        if xrgb_switch:
            require(expected['A'] == expected['B'], 'XRGB A/B must use the same DLL')
        completion = read(root / 'complete.json')['boots']
        require(type(completion) is int and completion == 10, 'missing ten-boot completion marker')
    except (OSError, ValueError, KeyError, TypeError) as error:
        report['errors'].append('schedule/completion: ' + str(error))
    root_failures = [p for p in root.iterdir() if p.is_file() and
                     (p.name == 'failure.txt' or p.name == 'shutdown-timeout.json')]
    if root_failures:
        report['errors'].append('root failure records present')
    report['failure_records'] = [dict(path=str(p), text=p.read_text(encoding='utf-8', errors='replace'))
                                 for p in root_failures]
    reference = None
    identities = set()
    names = set()
    for index, (round_number, arm) in enumerate(SCHEDULE, 1):
        name = f'{root.name}-{index:02d}-round{round_number}-{arm}'
        names.add(name)
        run = root / name
        row = dict(round=round_number, arm=arm, path=str(run), valid=False, failure_records=[])
        try:
            row['failure_records'] = [dict(path=str(p), text=p.read_text(encoding='utf-8', errors='replace'))
                                      for p in run.rglob('failure.txt')]
            result = boot(run, arm, expected[arm], xrgb_switch)
            row.update(trials=result['trials'], resources=result['resources'], boot_id=result['boot_id'],
                       evidence=result['evidence'])
            require(result['boot_id'] not in identities, 'guest boot ID reused; not ten cold boots')
            identities.add(result['boot_id'])
            if reference is None:
                reference = result['signature']
            differences = [key for key in reference if reference[key] != result['signature'][key]]
            require(not differences, 'configuration, collectors, originals or runtime drift: ' + ', '.join(differences))
            row['valid'] = True
        except (OSError, ValueError, KeyError, TypeError, IndexError, AttributeError) as error:
            row['error'] = str(error)
            report['errors'].append(name + ': ' + str(error))
        report['boots'].append(row)
    extras = [str(p) for p in root.iterdir() if p.is_dir() and p.name not in names]
    if extras:
        report['errors'].append('unexpected boot directories: ' + str(extras))
    report['complete'] = not report['errors'] and all(row['valid'] for row in report['boots'])
    report['groups'] = aggregate(report['boots'])
    report['comparison_eligible'] = report['complete']
    report['paired_deltas'] = paired_deltas(report['boots'])
    report['resource_medians'] = []
    for arm in ('A', 'B'):
        values = [r['resources'] for r in report['boots'] if r['valid'] and r['arm'] == arm and r['resources'] is not None]
        report['resource_medians'].append(dict(arm=arm, boots=len(values), scope='QEMU process lifetime',
            medians={key: statistics.median(v[key] for v in values) if values else None
                     for key in ('total_cpu_seconds', 'peak_working_set_bytes', 'peak_commit_bytes')}))
    return report


def retry_review(root, retry_root, xrgb_switch, report):
    """Only audit a sample-free tenth WHPX failure followed by one tenth-B retry."""
    audit = dict(label='exploratory ten valid cold boots with a replacement tenth boot',
                 audit_valid=False, hardware_cold_boot_acceptance='failed',
                 complete=False, comparison_eligible=False, errors=[], boots=[], groups=[], paired_deltas=[])
    report['retry_review'] = audit
    report['hardware_cold_boot_acceptance'] = 'failed'
    report['complete'] = report['comparison_eligible'] = False
    try:
        require(xrgb_switch, '--retry-root requires --xrgb-switch')
        root, retry_root = root.resolve(), retry_root.resolve()
        require(root != retry_root and root not in retry_root.parents and retry_root not in root.parents,
                'retry root must be independent')
        original, retry = read(root / 'schedule.json'), read(retry_root / 'schedule.json')
        for schedule, start, selected in ((original, 1, list(enumerate(SCHEDULE, 1))),
                                          (retry, 10, [(10, SCHEDULE[-1])])):
            require(schedule['mode'] == 'ab' and schedule['boots'] == SCHEDULE
                    and type(schedule['start_index']) is int and schedule['start_index'] == start
                    and schedule['xrgb_switch'] is True
                    and schedule['selected_boots'] == json.loads(json.dumps(selected)),
                    'invalid original or retry schedule selection')
        require(original['baseline_sha256'] == original['candidate_sha256'] ==
                retry['baseline_sha256'] == retry['candidate_sha256'], 'retry DLL schedule drift')
        require(not (root / 'complete.json').exists(), 'failed original cannot have a completion marker')
        completion = read(retry_root / 'complete.json')
        require(type(completion['boots']) is int and completion['boots'] == 1
                and type(completion['start_index']) is int and completion['start_index'] == 10
                and completion['full_schedule_completed'] is False, 'invalid retry completion marker')
        expected_names = {f'{root.name}-{i:02d}-round{r}-{a}' for i, (r, a) in enumerate(SCHEDULE, 1)}
        require({p.name for p in root.iterdir() if p.is_dir()} == expected_names,
                'original boot directory set differs')
        retry_run = retry_root / f'{retry_root.name}-10-round5-B'
        require({p.name for p in retry_root.iterdir() if p.is_dir()} == {retry_run.name},
                'retry must contain only the tenth B boot')
        require(not report['failure_records'] and all(row['valid'] for row in report['boots'][:9])
                and report['boots'][9]['valid'] is False, 'only the tenth original boot may fail')
        require(not (retry_root / 'failure.txt').exists() and not (retry_root / 'shutdown-timeout.json').exists(),
                'retry root has failure records')
        failed = root / f'{root.name}-10-round5-B'
        # An allowlist proves that the failed attempt never reached any capture phase.
        allowed = {'runtime', 'arm.json', 'cleanup.json', 'clock-errors.json', 'collectors-sha256.json',
                   'exit.json', 'failure.txt', 'firmware.log', 'launch.json', 'originals-after.json',
                   'originals-before.json', 'overlay-check.json', 'process.json', 'qemu-img-create.log',
                   'qemu-resources.json', 'qemu-trace.log', 'qemu.stderr.log', 'qemu.stdout.log',
                   'runtime-sha256.json', 'serial.log', 'system-overlay.qcow2', 'vars-copy.fd'}
        require({p.name for p in failed.iterdir()} <= allowed
                and all(not p.is_dir() for p in failed.iterdir() if p.name != 'runtime'),
                'failed tenth boot contains samples or post-SSH artifacts')
        failure = (failed / 'failure.txt').read_text(encoding='utf-8')
        require('QEMU exited before SSH readiness' in failure, 'failure must precede SSH readiness')
        stderr = (failed / 'qemu.stderr.log').read_bytes()
        require(stderr.count(b'WHPX: Unexpected VP exit code 4') == 1
                and b'REIMS_XRGB_BLIT' not in stderr and b'REIMS_BLIT_DETAIL' not in stderr,
                'failed tenth boot lacks the sample-free WHPX exit evidence')
        exit_row = read(failed / 'exit.json')
        require(type(exit_row['exit_code']) is int and exit_row['exit_code'] == 0
                and exit_row['forced'] is False and exit_row['shutdown_errors'] == [], 'failed boot exit record differs')
        cleanup, overlay = read(failed / 'cleanup.json'), read(failed / 'overlay-check.json')
        require(cleanup['errors'] == [] and cleanup['clock_errors'] == []
                and read(failed / 'clock-errors.json') == [], 'failed boot cleanup errors')
        require(type(overlay.get('check-errors')) is int and overlay['check-errors'] == 0
                and not overlay.get('corruptions', 0) and not overlay.get('leaks', 0), 'failed boot overlay errors')
        expected = original['baseline_sha256']
        results = [boot(pathlib.Path(row['path']), row['arm'], expected, True) for row in report['boots'][:9]]
        failed_signature = startup_signature(failed, 'B', expected, True)
        replacement = boot(retry_run, 'B', expected, True)
        reference = results[0]['signature']
        require(all(result['signature'] == reference for result in results + [replacement]),
                'retry or original full signature drift')
        require(failed_signature == {key: reference[key] for key in failed_signature},
                'failed tenth boot startup signature drift')
        ids = [result['boot_id'] for result in results + [replacement]]
        require(len(set(ids)) == 10, 'retry guest boot ID reused')
        # OS lifetime times establish nine boots, failed attempt, then retry.
        paths = [pathlib.Path(row['path']) for row in report['boots'][:9]] + [failed, retry_run]
        previous_exit = 0
        for run in paths:
            resource = read(run / 'qemu-resources.json')
            require(resource['errors'] == [] and resource['process_exited'] is True
                    and resource['pid'] == read(run / 'process.json')['pid'], 'missing process order evidence')
            created, exited = [resource['process_times'][key] for key in ('created_100ns', 'exited_100ns')]
            require(type(created) is int and type(exited) is int and 0 < created < exited
                    and previous_exit < created, 'QEMU attempts overlap or run out of order')
            previous_exit = exited
        replacement_row = dict(round=5, arm='B', path=str(retry_run), valid=True,
                               exploratory_replacement=True, **replacement)
        replacement_row.pop('signature')
        audit['boots'] = report['boots'][:9] + [replacement_row]
        audit['groups'] = aggregate(audit['boots'])
        audit['paired_deltas'] = paired_deltas(audit['boots'])
        audit['audit_valid'] = True
        audit['attempts'] = 11
        audit['valid_boots'] = 10
        audit['failed_attempt'] = dict(path=str(failed), failure=failure, stderr=stderr.decode('utf-8', errors='replace'),
                                      guest_boot_id=None, samples_absent=True,
                                      note='No guest boot ID was collected before SSH readiness.')
    except (OSError, ValueError, KeyError, TypeError, IndexError, AttributeError) as error:
        audit['errors'].append(str(error))
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=pathlib.Path)
    parser.add_argument('--xrgb-switch', action='store_true')
    parser.add_argument('--retry-root', type=pathlib.Path, help='Audit only a sample-free tenth failure and tenth-B replacement')
    parser.add_argument('--output', type=pathlib.Path, required=True)
    args = parser.parse_args(argv)
    require(args.root.is_dir(), 'capture root must exist')
    require(not args.output.exists(), 'output already exists')
    report = analyze(args.root, args.xrgb_switch)
    if args.retry_root is not None:
        retry_review(args.root, args.retry_root, args.xrgb_switch, report)
    with args.output.open('x', encoding='utf-8') as stream:
        json.dump(report, stream, indent=2, allow_nan=False)
    print(json.dumps(dict(complete=report['complete'], errors=report['errors'])))
    return 0 if report['complete'] else 2


if __name__ == '__main__':
    sys.exit(main())
