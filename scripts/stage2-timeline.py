#!/usr/bin/env python3
"""Offline Stage 2 browser / guest / QPC correlation. Exit 1 retains incomplete evidence."""
import argparse
from collections import defaultdict
from fractions import Fraction
import importlib.util
import json
import math
from pathlib import Path
import sys

sys.dont_write_bytecode = True


def sibling(name):
    spec = importlib.util.spec_from_file_location(name, Path(__file__).with_name(name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


stats = sibling('stage2-p2-stats')
profile = sibling('stage2-p2-profile')
gap = sibling('stage2-gap-correlate')
clock = sibling('stage2-clock-correlate')
summary = sibling('stage2-summary')
launch = sibling('stage2-p2-gaps')
present = sibling('stage2-present')
KINDS = {
    'present': {'present', 'present_gap', 'dwm', *present.STATES.values(), *present.SDL_KINDS},
    'whpx': {'irq_request', 'ready', 'delivery'},
}
INVALID = (ValueError, KeyError, TypeError, OSError, AttributeError, OverflowError, ZeroDivisionError)


def require(condition, message):
    if not condition:
        raise ValueError(message)


def positive(value):
    return type(value) is int and value > 0


def identity(value):
    return isinstance(value, str) and bool(value.strip())


def child(parent, name):
    return profile.checked_child(parent, parent / name, name)


def read(parent, name):
    return profile.read_json(child(parent, name), name)


def calibration(run, boot, drift, result):
    rows = []
    directory = child(run, 'clocks')
    for path in sorted(directory.glob('*.json')):
        try:
            doc = read(directory, path.name)
            check_capture(doc)
            require(type(doc['schema']) is int and doc['schema'] == 2 and doc['boot_id'] == boot,
                    'expected schema 2 and matching guest boot')
            batch = clock.anchors(doc, path.name)
            for left, right in zip(batch, batch[1:]):
                require(left['guest_ns'] < right['guest_ns'] and
                        left['sample']['host_counter_after_tick'] <= right['sample']['host_counter_before_tick'],
                        'regressed clock samples')
            rows.extend(batch)
        except INVALID as exc:
            result['errors'].append(f'{path.name}: {exc}')
    require(rows and not result['errors'], 'missing or invalid clock collections')
    epochs = {r['host_epoch'] for r in rows}
    require(len(epochs) == 1, 'mixed host epochs')
    host, epoch, kind, hz = epochs.pop()
    require(kind == 'qpc' and identity(host) and identity(epoch), 'invalid QPC identity')
    times = [r['guest_ns'] for r in rows]
    require(min(times) < max(times), 'insufficient clock range')
    required = clock.minimum_drift(rows)
    result.update(host=host, host_boot_id=epoch, qpc_hz=hz, samples=len(rows),
                  guest_range_ns=[min(times), max(times)], minimum_required_drift_ppm=float(required),
                  drift_bound_consistent=drift >= required)
    result['qpc_range'] = [min(r['sample']['host_counter_before_tick'] for r in rows),
                           max(r['sample']['host_counter_after_tick'] for r in rows)]
    require(drift >= required, 'drift_bound_inconsistent')
    result['valid'] = True
    return rows


def check_capture(row):
    require(row.get('valid', True) is True and row.get('complete', True) is True, 'invalid capture')
    require(all(row.get(key, False) is False for key in ('simulated', 'simulation', 'synthetic', 'mock')),
            'simulated evidence')
    loss = ('events_lost', 'buffers_lost', 'consumer_lost', 'lost_events', 'dropped_events',
            'eventsLost', 'buffersLost', 'lostEvents', 'droppedEvents', 'lost', 'dropped', 'trace_loss')
    require(all(row.get(k, 0) == 0 for k in loss) and 'trace_loss' not in row.get('unknown', []),
            'capture loss')
    require(row.get('identity', True) not in (None, '', False, 'unknown', 'invalid', 'ambiguous'),
            'unknown identity')


def host_events(run, report):
    events = []
    clocks = report['clocks']
    for source in ('present', 'whpx'):
        state = dict(count=0, errors=[])
        report['sources'][source] = state
        try:
            path = run / 'host' / (source + '.jsonl')
            require(not gap.is_redirected(path.parent), 'redirected host directory')
            if not path.exists() and not gap.is_redirected(path):
                state['missing'] = True
                continue
            sidecar = path.with_name('etw-evidence.json')
            if source == 'present' and (sidecar.exists() or gap.is_redirected(sidecar)):
                meta = read(path.parent, sidecar.name)
                check_capture(meta)
                require(positive(meta['pid']) and meta['pid'] == report.get('qemu_pid') and
                        positive(meta['qpc_hz']) and meta['qpc_hz'] == clocks.get('qpc_hz') and
                        meta['host_boot_id'] == clocks.get('host_boot_id'), 'ETW identity mismatch')
                state['unknown'] = meta.get('unknown', [])
                if set(state['unknown']) - present.SDL_KINDS:
                    state['errors'].append(dict(reason='incomplete ETW evidence'))
            with child(path.parent, path.name).open(encoding='utf-8-sig') as stream:
                for number, line in enumerate(stream, 1):
                    try:
                        row = json.loads(line, object_pairs_hook=profile.unique_object,
                                         parse_constant=profile.reject_constant)
                        check_capture(row)
                        a, b = row['qpc_begin'], row['qpc_end']
                        require(stats.integer(a) and stats.integer(b) and b >= a, 'invalid QPC interval')
                        require(row['kind'] in KINDS[source] and positive(row['tid']), 'invalid kind or tid')
                        require(positive(row['pid']) and positive(report.get('qemu_pid')), 'invalid pid')
                        if row['kind'] == 'dwm':
                            require(row.get('scope') == 'desktop' and a == b and row['pid'] != report['qemu_pid'],
                                    'invalid desktop DWM point')
                        else:
                            require(row['pid'] == report['qemu_pid'], 'pid mismatch')
                        require(positive(row['qpc_hz']) and row['qpc_hz'] == clocks.get('qpc_hz') and
                                identity(row['host_boot_id']) and row['host_boot_id'] == clocks.get('host_boot_id'),
                                'QPC frequency or host boot mismatch')
                        require(row.get('guest_boot_id') in (None, report['boot_id']), 'guest boot mismatch')
                        lo, hi = clocks['qpc_range']
                        if b < lo or a > hi or (a < b and (b == lo or a == hi)):
                            state.setdefault('outside_qpc_range', []).append(number)
                            continue
                        events.append(dict(source=source, line=number, kind=row['kind'], tid=row['tid'],
                                           pid=row['pid'], qpc_begin=max(lo, a), qpc_end=min(hi, b)))
                        state['count'] += 1
                    except INVALID as exc:
                        state['errors'].append(dict(line=number, reason=str(exc)))
            require(state['count'], 'no usable events')
        except INVALID as exc:
            state['errors'].append(dict(reason=str(exc)))
        if state['errors']:
            report['errors'].append('invalid_' + source)
    if not any(e['kind'] != 'dwm' for e in events):
        report['errors'].append('no_host_events')
    return events


def coverage(bounds, events, hz):
    """Clip to a half-open window before merging, including across sources."""
    start, end = bounds
    hits, intervals = [], []
    for event in events:
        a, b = max(start, event['qpc_begin']), min(end, event['qpc_end'])
        if event['kind'] == 'delivery' or event['qpc_begin'] == event['qpc_end']:
            if start <= a < end and a <= b:
                hits.append(dict(event, overlap_ticks=0))
        elif a < b:
            hits.append(dict(event, overlap_ticks=b-a))
            intervals.append((a, b))
    merged = []
    for left, right in sorted(intervals):
        if merged and left <= merged[-1][1]:
            merged[-1][1] = max(right, merged[-1][1])
        else:
            merged.append([left, right])
    ticks = sum(b-a for a, b in merged)
    return dict(hits=hits, union_qpc=merged,
                covered_ticks=ticks, covered_ms=ticks*1000/hz,
                unexplained_ticks=end-start-ticks, unexplained_ms=(end-start-ticks)*1000/hz)


def correlate(window, points, half_ms, samples, rows, drift, events):
    x, y = window['browser_start_ms'], window['browser_end_ms']
    window.update(gap.correlate_window(x, y, points, samples or []))
    if samples is None:
        window['guest_load_gaps_over_750_ms'] = None
    require(window['alignment'] == 'aligned', window['alignment'])
    require(rows, 'guest_to_qpc_unavailable')
    # interpolate returns ns. Only the half RTT is in ms. Query both extremes
    # before taking the inner/outer envelopes. correlate refuses extrapolation.
    def endpoint(ms):
        ns = gap.interpolate(points, ms)
        error = half_ms * 1_000_000
        lo, hi = math.floor(ns-error), math.ceil(ns+error)
        first = clock.correlate(rows, lo, drift)['host_qpc_tick_bounds']
        last = clock.correlate(rows, hi, drift)['host_qpc_tick_bounds']
        return [first['lower_tick'], last['upper_tick']]

    start, end = endpoint(x), endpoint(y)
    window.update(start_qpc_bounds=start, end_qpc_bounds=end, alignment='qpc')
    hz = rows[0]['host_epoch'][3]
    qemu = [e for e in events if e['kind'] != 'dwm']
    desktop = [e for e in events if e['kind'] == 'dwm']
    for key, bounds in [('inner', [start[1], end[0]]), ('outer', [start[0], end[1]])]:
        interval = bounds if bounds[0] < bounds[1] else None
        points_in_window = [e for e in desktop if bounds[0] <= e['qpc_begin'] < bounds[1]]
        window[key] = dict(qpc=interval, coverage=coverage(interval, qemu, hz) if interval and qemu else None,
                           dwm_count=len(points_in_window) if interval and desktop else None,
                           dwm_points=points_in_window if interval and desktop else None)


def page_stats(data):
    values = data['frameIntervals']['samples']
    stalls = [v for v in values if v >= 100]
    return dict(count=len(values), averageRAFFrequencyHz=len(values)*1000/sum(values),
                p50=summary.percentile(values, .5), p95=summary.percentile(values, .95),
                p99=summary.percentile(values, .99), max=max(values), atLeast100ms=len(stalls),
                over100ms=sum(v > 100 for v in stalls), atLeast100msTotalMs=sum(stalls),
                atLeast1s=sum(v >= 1000 for v in stalls))


def analyze_page(page, entry, run, guest, report, rows, drift, events, seen):
    path = gap.summary_browser_path(entry, run.name, run, guest)
    index = int(path.parent.name.partition('-')[0])
    page.update(path=path.relative_to(run.parent).as_posix(), page=index, round=(index+1)//2)
    require(path not in seen and index > 0, 'duplicate or invalid page')
    seen.add(path)
    data = read(path.parent, path.name)
    for key in ('page', 'round'):
        require(key not in entry or positive(entry[key]) and entry[key] == page[key], 'wrong ' + key)
    require(entry.get('valid', True) is True, 'invalid profile page')
    for key in ('boot_id', 'label', 'group', 'pair', 'arm'):
        require(entry.get(key, report[key]) == report[key], 'page mismatch: ' + key)
    errors = page['errors']
    errors.extend(stats.validate_page(data, page['load'], report['label']))
    if errors:
        return
    page['stats'] = page_stats(data)
    try:
        require(stats.screen60(read(path.parent, 'screen-result.json')), 'active_display_1080p60')
    except INVALID as exc:
        errors.append(str(exc))
    samples = points = half = None
    try:
        profile.validate_guest_load(path.parent, page['path'])
        samples = gap.load_gaps(gap.load_sample_times(path.with_name('guest-load.jsonl')))
    except INVALID as exc:
        errors.append(str(exc))
    try:
        anchor = profile.validate_anchors(path.parent, data, report['boot_id'], page['path'])
        page_id = anchor['pageId']
        require(identity(page_id) and page_id not in seen, 'missing or duplicate pageId')
        seen.add(page_id)
        for key in ('pageId', 'guestBootId', 'anchors'):
            require(entry.get(key, anchor[key]) == anchor[key], 'anchor mismatch: ' + key)
        points, half = gap.browser_clock(data)
        page.update(pageId=page_id, max_browser_anchor_half_rtt_ms=half,
                    browser_range_ms=[points[0][0], points[-1][0]])
    except INVALID as exc:
        errors.append(str(exc))
    for left, right in zip(data['frames'], data['frames'][1:]):
        callback = right['callbackStart'] - left['callbackStart']
        if not right['measured'] or max(right['interval'], callback) < 100:
            continue
        event = dict(frame=right['index'], raf_ms=right['interval'], callback_ms=callback,
                     draw_before_ms=left['drawMs'])
        page['events'].append(event)
        for name, field in [('raf_window', 'raf'), ('callback_window', 'callbackStart')]:
            window = dict(browser_start_ms=left[field], browser_end_ms=right[field])
            event[name] = window
            try:
                correlate(window, points, half, samples, rows, drift, events)
            except INVALID as exc:
                window['error'] = str(exc)
                if 'incomplete_alignment' not in errors:
                    errors.append('incomplete_alignment')


def analyze_run(root, info, entries, drift):
    report = {key: info.get(key) for key in ('run', 'group', 'pair', 'arm', 'sequence', 'retry', 'repeat_count')}
    clocks = dict(valid=False, errors=[])
    report.update(valid=False, errors=[], sources={}, clocks=clocks)
    pages = [dict(run=info['run'], load=e.get('load'), path=e.get('path'), round=e.get('round'),
                  valid=False, errors=[], events=[]) for e in entries]
    try:
        run, guest = gap.checked_run_directories(root, info['run'])
        context = read(guest, 'context.json') if (guest / 'context.json').exists() else {}
        for key in ('boot_id', 'label'):
            value = info.get(key, context.get(key))
            require(identity(value) and value == context.get(key, value), 'missing or inconsistent ' + key)
            report[key] = value
    except INVALID as exc:
        report['errors'].append(str(exc))
        return report, pages
    if info.get('valid', True) is not True or info.get('anchors', True) is not True:
        report['errors'].append('invalid_run_or_anchors')
    group, pair, arm = report['group'], report['pair'], report['arm']
    if (group, pair, arm) != (None, None, None) and not (
            identity(group) and positive(pair) and arm in ('A', 'B')):
        report['errors'].append('invalid_pair_identity')
    for label in (run.name, report['label']):
        parsed = profile.parse_run_identity(label)
        if parsed and any(info.get(k, v) != v for k, v in parsed.items()):
            report['errors'].append('conflicting_pair_identity')
    evidence = dict(issues=[], exitEvidence=[])
    if any(gap.is_redirected(run / name) for name in ('exit.json', 'measurement-exit.json')):
        report['launch_status'] = 'invalid_metadata'
    else:
        report['launch_status'] = launch.launch_status(run, evidence)
    report['exit_evidence'] = evidence['exitEvidence']
    if report['launch_status'] in ('failed', 'invalid_metadata'):
        report['errors'].append('failed_or_invalid_launch')
    try:
        host_context = read(run, 'context.json')
        check_capture(host_context)
        pid = host_context['qemu_pid']
        require(positive(pid), 'invalid qemu_pid')
        report['qemu_pid'] = pid
    except INVALID as exc:
        report['errors'].append(str(exc))
    rows = []
    try:
        rows = calibration(run, report['boot_id'], drift, clocks)
    except INVALID as exc:
        clocks['errors'].append(str(exc))
        report['errors'].append('clock_failure')
    events = host_events(run, report)
    seen = set()
    for page, entry in zip(pages, entries):
        try:
            analyze_page(page, entry, run, guest, report, rows, drift, events, seen)
        except INVALID as exc:
            page['errors'].append(str(exc))
    repeats = info.get('repeat_count', context.get('repeat_count'))
    if repeats is not None:
        if not positive(repeats) or repeats != context.get('repeat_count', repeats) or len(pages) != 2*repeats:
            report['errors'].append('page_count_mismatch')
        elif {p.get('path') for p in pages if isinstance(p.get('path'), str)} != {
                f'{run.name}/guest-results/{name}/browser.json'
                for name, *_ in profile.expected_pages(repeats)}:
            report['errors'].append('page_order_mismatch')
    if not pages:
        report['errors'].append('no_pages')
    for page in pages:
        page['valid'] = not page['errors'] and not report['errors']
    report['valid'] = bool(pages) and all(p['valid'] for p in pages)
    return report, pages


def comparisons(runs, pages):
    groups = defaultdict(lambda: {'A': [], 'B': []})
    for page in pages:
        run = runs[page['run']]
        if not (identity(run['group']) and positive(run['pair']) and run['arm'] in ('A', 'B')
                and positive(page['round']) and identity(page['load'])):
            continue
        key = run['group'], run['pair'], page['round'], page['load']
        groups[key][run['arm']].append(dict(run=run['run'], path=page['path'], valid=page['valid'],
                                             stats=page.get('stats')))
    for (group, pair, index, load), arms in sorted(groups.items()):
        complete = all(len(rows) == 1 and rows[0]['valid'] for rows in arms.values())
        result = dict(group=group, pair=pair, round=index, load=load, arms=arms, complete=complete)
        if complete:
            a, b = (arms[key][0]['stats'] for key in ('A', 'B'))
            result['delta_B_minus_A'] = {key: b[key]-a[key] for key in a}
        yield result


def analyze(root, drift_ppm):
    root = Path(root).resolve(strict=True)
    drift = Fraction(str(drift_ppm))
    require(0 <= drift < 1_000_000, 'drift-ppm must be in [0, 1000000)')
    data = read(root, 'profile.json')
    require(isinstance(data.get('runs'), list) and isinstance(data.get('pages'), list), 'invalid profile')
    entries = defaultdict(list)
    for entry in data['pages']:
        entries[entry['run']].append(entry)
    runs, pages, errors = {}, [], []
    if not data['runs'] or not data['pages']:
        errors.append('empty_profile')
    if (data.get('complete', True) is not True or data.get('valid', True) is not True
            or type(data.get('schemaVersion', 1)) is not int or data.get('schemaVersion', 1) != 1):
        errors.append('invalid_profile')
    for info in data['runs']:
        name = info['run']
        require(identity(name) and name not in runs, 'invalid or duplicate run')
        runs[name], batch = analyze_run(root, info, entries.pop(name, []), drift)
        pages.extend(batch)
    for name, unknown in entries.items():
        errors.append(f'unknown run: {name}')
        pages.extend(dict(run=name, path=e.get('path'), errors=['unknown_run'], valid=False, events=[])
                     for e in unknown)
    pairs = list(comparisons(runs, [p for p in pages if p['run'] in runs]))
    valid = not errors and all(r['valid'] for r in runs.values()) and all(p['complete'] for p in pairs)
    return dict(schema=1, valid=valid, physical_performance_pass=None, errors=errors,
                drift_ppm=str(drift_ppm), runs=list(runs.values()),
                pages=pages, paired_comparisons=pairs, event_count=sum(len(p['events']) for p in pages),
                limitations=[
                    'Validity concerns offline evidence only. No causation, GPU completion, scanout, '
                    'physical latency or performance acceptance is inferred.',
                    'Inner and outer bound covered and unexplained durations for available sources only. '
                    'Null coverage means unavailable. Never sum rAF and callback windows.',
                    'Bounds assume linear browser interpolation with maximum anchor half RTT and the '
                    'specified guest drift. Browser drift, quantization and scheduling may add error.'])


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=Path)
    parser.add_argument('--drift-ppm', required=True)
    parser.add_argument('--output', required=True, type=Path)
    args = parser.parse_args(argv)
    try:
        result = analyze(args.root, args.drift_ppm)
        payload = json.dumps(result, indent=2, allow_nan=False)
        with args.output.open('x', encoding='utf-8') as stream:
            print(payload, file=stream)
    except INVALID as exc:
        parser.exit(2, f'timeline failed: {exc}\n')
    return 0 if result['valid'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
