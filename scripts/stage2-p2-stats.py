"""Read-only P2 baseline statistics. Failed evidence remains in the report."""
import argparse
import importlib.util
import json
import math
import pathlib
import re
import statistics
import sys

sys.dont_write_bytecode = True
ORDER = ('mixed', 'webgl', 'webgl', 'mixed', 'mixed',
         'webgl', 'webgl', 'mixed', 'mixed', 'webgl')
METRICS = ('averageRAFFrequencyHz', 'p50', 'p95', 'p99', 'max',
           'atLeast100ms', 'over100ms', 'count')


def read_json(path):
    return json.loads(path.read_text(encoding='utf-8-sig'))


def number(value):
    return type(value) in (int, float) and math.isfinite(value) and value >= 0


def integer(value):
    return type(value) is int and value >= 0


def geometry(value):
    return (isinstance(value, dict)
            and all(number(value.get(k)) and value[k] == v for k, v in
                    dict(width=1920, height=1080, dpr=1,
                         screenWidth=1920, screenHeight=1080).items()))


def screen60(value):
    """Use the active xrandr mode, never the list of supported modes."""
    if not isinstance(value, dict) or type(value.get('code')) is not int or value['code'] != 0:
        return False
    text = value.get('stdout')
    if not isinstance(text, str):
        return False
    active = []
    for line in text.splitlines():
        fields = line.split()
        if fields and re.fullmatch(r'\d+x\d+', fields[0]):
            active.extend((fields[0], rate.rstrip('*+')) for rate in fields[1:] if '*' in rate)
    return active == [('1920x1080', '60.00')]


def validate_page(data, workload, mode):
    errors = []
    if data.get('schemaVersion') != 2 or data.get('workload') != workload or data.get('mode') != mode:
        errors.append('schema_workload_or_mode')
    changes = data.get('visibilityChanges')
    if (data.get('validVisibleRun') is not True or data.get('visibility') != 'visible'
            or not isinstance(changes, list) or not changes
            or any(not isinstance(e, dict) or e.get('state') != 'visible'
                   or not number(e.get('time')) for e in changes)):
        errors.append('visibility')
    if not geometry(data.get('viewport')) or data.get('canvas') != dict(width=1920, height=1080):
        errors.append('geometry')
    resize = data.get('resizeEvents')
    if (not isinstance(resize, list)
            or any(not geometry(e) or not number(e.get('time')) for e in resize)):
        errors.append('resize_geometry')
    gl = data.get('webgl', {})
    pixel = gl.get('centerPixel') if isinstance(gl, dict) else None
    if (not isinstance(gl, dict) or gl.get('available') is not True
            or gl.get('pixelPass') is not True or gl.get('contextLost') is not False
            or type(gl.get('finalError')) is not int or gl['finalError'] != 0
            or not isinstance(pixel, list) or len(pixel) != 4
            or any(type(v) is not int or not 0 <= v <= 255 for v in pixel)
            or any(abs(a-b) > tolerance for a, b, tolerance in
                   zip(pixel or [], (242, 115, 31, 255), (2, 2, 2, 0)))):
        errors.append('pixel')
    intervals = data.get('frameIntervals', {})
    samples = intervals.get('samples') if isinstance(intervals, dict) else None
    if (not isinstance(samples, list) or not samples
            or any(not number(v) or v == 0 for v in samples)
            or not integer(intervals.get('count')) or intervals['count'] != len(samples)):
        errors.append('interval_array')
    frames = data.get('frames')
    if not isinstance(frames, list) or not frames:
        return errors + ['frame_array']
    previous = None
    measured = []
    for index, frame in enumerate(frames):
        if (not isinstance(frame, dict) or type(frame.get('index')) is not int
                or frame['index'] != index or type(frame.get('measured')) is not bool
                or any(not number(frame.get(k)) for k in ('raf', 'callbackStart', 'drawMs'))
                or frame.get('visibility') != 'visible' or not geometry(frame)):
            errors.append('frame_fields')
            break
        if previous is None:
            if frame.get('interval') is not None or frame['measured']:
                errors.append('first_frame')
        elif (not number(frame.get('interval')) or frame['interval'] <= 0
              or frame['raf'] <= previous['raf']
              or frame['callbackStart'] < previous['callbackStart']
              or not math.isclose(frame['interval'], frame['raf']-previous['raf'],
                                  rel_tol=0, abs_tol=1e-6)):
            errors.append('frame_timeline')
        if frame['measured'] != (frame['raf']-frames[0]['raf'] > 2000):
            errors.append('measurement_window')
        if frame['measured']:
            measured.append(frame.get('interval'))
        previous = frame
    if measured != samples:
        errors.append('timeline_differs_from_samples')
    if (isinstance(frames[0], dict) and isinstance(frames[-1], dict)
            and number(frames[0].get('raf')) and number(frames[-1].get('raf'))
            and frames[-1]['raf']-frames[0]['raf'] < 22000):
        errors.append('truncated_22_second_window')
    if not number(data.get('timeOrigin')) or not isinstance(data.get('utc'), str):
        errors.append('browser_time')
    return sorted(set(errors))


def page(path, root, workload, mode, summary):
    row = dict(path=path.relative_to(root).as_posix(), workload=workload, valid=False, errors=[])
    try:
        data = read_json(path)
        row['errors'] = validate_page(data, workload, mode)
        if not screen60(read_json(path.with_name('screen-result.json'))):
            row['errors'].append('active_display_1080p60')
        if row['errors']:
            return row
        # Whitelist fields. summarize() includes absolute paths and input details.
        result = summary.summarize(path)
        row['stats'] = {key: result[key] for key in METRICS if key in result}
        samples = data['frameIntervals']['samples']
        row['stats']['atLeast100ms'] = sum(v >= 100 for v in samples)
        row['anomalousFrames'] = [
            {key: frame[key] for key in ('index', 'raf', 'callbackStart', 'interval', 'drawMs')}
            for frame in data['frames'] if frame['measured'] and frame['interval'] >= 100]
        row['browserTime'] = dict(timeOriginMs=data['timeOrigin'], utc=data['utc'],
                                  firstRafMs=data['frames'][0]['raf'], lastRafMs=data['frames'][-1]['raf'])
        row['valid'] = True
    except (OSError, ValueError, KeyError, TypeError, AttributeError, OverflowError, ZeroDivisionError) as error:
        # Exception messages may contain local paths, commands or raw evidence.
        row['errors'].append('unreadable_or_invalid_' + type(error).__name__)
    return row


def bounds(points):
    lower = max(p['offsetLowerNs'] for p in points)
    upper = min(p['offsetUpperNs'] for p in points)
    return dict(lowerNs=lower, upperNs=upper, consistent=lower <= upper)


def clocks_report(root, boot):
    report = dict(valid=False, files=[], invalidPoints=[], gaps=[], drift=None)
    groups = []
    paths = sorted(root.glob('clock-*.json'))
    if not paths:
        report['errors'] = ['missing_clock_files']
    for path in paths:
        item = dict(path=path.relative_to(root).as_posix(), valid=False, errors=[], points=[])
        report['files'].append(item)
        try:
            data = read_json(path)
            if data.get('boot_id') != boot or not boot:
                item['errors'].append('boot_mismatch')
            if data.get('valid') is not True:
                item['errors'].append('collection_invalid')
            samples = data.get('samples')
            if not isinstance(samples, list) or not samples:
                item['errors'].append('missing_samples')
                continue
            previous = None
            for index, sample in enumerate(samples):
                try:
                    before, after = sample['host_perf_before_ns'], sample['host_perf_after_ns']
                    guest = sample['guest']['monotonic_ns']
                    if not all(integer(v) for v in (before, after, guest)) or after < before:
                        raise ValueError()
                    if previous and (before < previous[0] or guest <= previous[1]):
                        raise ValueError()
                    previous = (after, guest)
                    item['points'].append(dict(index=index, hostPerfBeforeNs=before,
                                               hostPerfAfterNs=after, guestMonotonicNs=guest,
                                               offsetLowerNs=before-guest, offsetUpperNs=after-guest))
                except (KeyError, TypeError, ValueError):
                    report['invalidPoints'].append(dict(path=item['path'], index=index,
                                                        reason='invalid_or_nonmonotonic_point'))
            if item['points']:
                item['offsetInterval'] = bounds(item['points'])
                if not item['offsetInterval']['consistent']:
                    item['errors'].append('no_shared_offset_interval')
            item['valid'] = not item['errors'] and len(item['points']) == len(samples)
            if not item['errors'] and item['points']:
                groups.append(item)
        except (OSError, ValueError, KeyError, TypeError, AttributeError) as error:
            item['errors'].append('unreadable_or_invalid_' + type(error).__name__)
    groups.sort(key=lambda g: g['points'][0]['hostPerfBeforeNs'])
    for left, right in zip(groups, groups[1:]):
        first, last = right['points'][0], left['points'][-1]
        report['gaps'].append(dict(before=left['path'], after=right['path'],
                                  hostUnobservedNs=max(0, first['hostPerfBeforeNs']-last['hostPerfAfterNs']),
                                  guestSampleGapNs=first['guestMonotonicNs']-last['guestMonotonicNs']))
        if (first['guestMonotonicNs'] <= last['guestMonotonicNs']
                or first['hostPerfBeforeNs'] < last['hostPerfAfterNs']):
            report.setdefault('errors', []).append('cross_file_nonmonotonic_or_overlapping')
    if groups:
        points = [p for group in groups for p in group['points']]
        report['sharedOffsetInterval'] = bounds(points)
        first, last = groups[0], groups[-1]
        delta = last['points'][-1]['guestMonotonicNs']-first['points'][0]['guestMonotonicNs']
        a, b = first['points'][0], last['points'][-1]
        if len(groups) > 1 and delta > 0:
            lower = b['offsetLowerNs']-a['offsetUpperNs']
            upper = b['offsetUpperNs']-a['offsetLowerNs']
            report['drift'] = dict(before=first['path'], after=last['path'],
                                   offsetChangeLowerNs=lower, offsetChangeUpperNs=upper,
                                   guestElapsedNs=delta, lowerPpm=lower/delta*1e6,
                                   upperPpm=upper/delta*1e6)
        report['maxUnobservedNs'] = max((g['hostUnobservedNs'] for g in report['gaps']), default=0)
    report['valid'] = (len(groups) >= 2 and not report.get('errors')
                       and not report['invalidPoints'] and all(f['valid'] for f in report['files']))
    report['limitations'] = ('Offsets are host perf_counter_ns minus guest monotonic_ns, bounded by each exchange. '
                             'Intervals apply at collection only. Drift uses first and last exchange bounds. '
                             'Gaps between collections are unobserved. Browser UTC/timeOrigin and rAF are separate '
                             'clock domains with no measured mapping to guest monotonic_ns or host perf_counter_ns. '
                             'No browser-frame alignment, GPU completion, scanout or physical latency is inferred.')
    return report


def load_summary(path):
    spec = importlib.util.spec_from_file_location('p2_external_summary', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def build_report(root, summary, clocks):
    report = dict(schema=1, valid=False, errors=[], pages=[], workloads={})
    try:
        context = read_json(root/'context.json')
        boot, mode = context.get('boot_id'), context.get('label')
        if not isinstance(boot, str) or not boot or not isinstance(mode, str) or not mode:
            report['errors'].append('missing_context_boot_or_mode')
        if type(context.get('repeat_count')) is not int or context['repeat_count'] != 5:
            report['errors'].append('expected_five_rounds')
        if not screen60(context.get('resolution')):
            report['errors'].append('context_active_display_1080p60')
        environment = context.get('environment', {})
        if (context.get('desktop') != 'plasmashell' or not isinstance(environment, dict)
                or environment.get('XDG_SESSION_TYPE') != 'x11'
                or environment.get('XDG_CURRENT_DESKTOP') != 'KDE'):
            report['errors'].append('context_desktop_not_kde_x11')
    except (OSError, ValueError, AttributeError):
        boot = mode = None
        report['errors'].append('invalid_context')
    expected = [f'{i:02d}-{w}/browser.json' for i, w in enumerate(ORDER, 1)]
    actual = sorted(p.relative_to(root).as_posix() for p in root.rglob('browser.json'))
    if actual != expected:
        report['errors'].append('page_sequence_or_count')
    for i, workload in enumerate(ORDER, 1):
        row = page(root/f'{i:02d}-{workload}'/'browser.json', root, workload, mode, summary)
        row.update(page=i, round=(i+1)//2)
        report['pages'].append(row)
    for extra in sorted(set(actual)-set(expected)):
        report['pages'].append(dict(path=extra, valid=False, errors=['unexpected_page']))
    complete = not report['errors'] and all(p['valid'] for p in report['pages'])
    for workload in ('mixed', 'webgl'):
        rows = [p['stats'] for p in report['pages'] if p.get('workload') == workload and p['valid']]
        item = dict(validPages=len(rows), expectedPages=5, complete=complete)
        if complete:
            item['fiveRound'] = {key: dict(median=statistics.median(r[key] for r in rows),
                                          min=min(r[key] for r in rows), max=max(r[key] for r in rows))
                                 for key in METRICS}
            item['totals'] = {key: sum(r[key] for r in rows) for key in ('count', 'atLeast100ms', 'over100ms')}
        report['workloads'][workload] = item
    if complete:
        report['totals'] = {key: sum(p['stats'][key] for p in report['pages'])
                            for key in ('count', 'atLeast100ms', 'over100ms')}
    report['clocks'] = clocks_report(clocks, boot)
    report['valid'] = complete and report['clocks']['valid']
    report['units'] = dict(averageRAFFrequencyHz='Hz = count * 1000 / sum(interval_ms)',
                           p50='ms', p95='ms', p99='ms', max='ms', drawMs='ms',
                           raf='browser relative ms', callbackStart='browser relative ms')
    report['limitations'] = ('P50/P95/P99 are per-page nearest-rank interval percentiles from summary.summarize. '
                             'Five-round median/min/max summarize page metrics, without pooling intervals. '
                             'Anomalous frames are measured intervals >=100 ms. Invalid pages remain listed. '
                             'Aggregate statistics require all ten pages to pass validation.')
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('results', 'summary-script', 'clocks', 'output'):
        parser.add_argument('--'+name, required=True, type=pathlib.Path)
    args = parser.parse_args(argv)
    try:
        summary = load_summary(args.summary_script)
        report = build_report(args.results, summary, args.clocks)
        payload = json.dumps(report, indent=2, allow_nan=False) + '\n'
        with args.output.open('x', encoding='utf-8') as stream:
            stream.write(payload)
    except (OSError, ValueError, ImportError, AttributeError, TypeError):
        print('Report failed. Check arguments, summary script and new output path.', file=sys.stderr)
        return 2
    return 0 if report['valid'] else 1


if __name__ == '__main__':
    sys.exit(main())
