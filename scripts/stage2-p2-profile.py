#!/usr/bin/env python3
"""Build an exclusive, identity-checked ROOT/profile.json from guest results.

Only immediate ROOT/<run>/guest-results directories are indexed. Existing
profile.json is never overwritten, missing or mismatched identity evidence
does not produce a profile, and pairing fields are retained only when they are
explicitly encoded by the run or context label.
"""
from __future__ import annotations

import argparse
import json
import math
import os
import pathlib
import re
import sys
import tempfile

RUN_IDENTITY = re.compile(
    r'^(?P<group>[A-Za-z0-9][A-Za-z0-9_.-]*)-(?P<sequence>[0-9]+)-'
    r'round(?P<pair>[0-9]+)-(?P<arm>[AB])(?:-retry(?P<retry>[0-9]+))?$'
)
MISSING = object()


class ProfileError(ValueError):
    pass


def reject_constant(value):
    raise ProfileError('nonfinite JSON value: ' + value)


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ProfileError('duplicate JSON key: ' + key)
        result[key] = value
    return result


def read_json(path, label):
    try:
        text = path.read_text(encoding='utf-8-sig')
    except (OSError, UnicodeError):
        raise ProfileError('unreadable JSON file: ' + label) from None
    try:
        return json.loads(text, object_pairs_hook=unique_object, parse_constant=reject_constant)
    except ProfileError:
        raise
    except (ValueError, TypeError):
        raise ProfileError('invalid JSON file: ' + label) from None


def read_jsonl(path, label):
    try:
        raw = path.read_bytes()
    except OSError:
        raise ProfileError('unreadable JSONL file: ' + label) from None
    try:
        text = raw.decode('utf-8-sig')
    except UnicodeError:
        raise ProfileError('invalid UTF-8 JSONL file: ' + label) from None
    if not text:
        return []
    if not text.endswith('\n'):
        raise ProfileError('incomplete trailing JSONL line: ' + label)
    rows = []
    for number, line in enumerate(text.splitlines(), 1):
        if not line.strip():
            raise ProfileError(f'blank JSONL line {number}: {label}')
        try:
            rows.append(json.loads(line, object_pairs_hook=unique_object, parse_constant=reject_constant))
        except ProfileError:
            raise
        except (ValueError, TypeError):
            raise ProfileError(f'invalid JSONL line {number}: {label}') from None
    return rows


def finite_number(value):
    return type(value) in (int, float) and math.isfinite(value)


def is_int(value):
    return type(value) is int


def is_redirected(path):
    return path.is_symlink() or bool(getattr(path, 'is_junction', lambda: False)())


def checked_child(parent, child, label):
    if is_redirected(child):
        raise ProfileError('redirected path is not allowed: ' + label)
    try:
        resolved_parent = parent.resolve(strict=True)
        resolved_child = child.resolve(strict=True)
    except OSError:
        raise ProfileError('missing path: ' + label) from None
    if resolved_child.parent != resolved_parent:
        raise ProfileError('path escapes its evidence directory: ' + label)
    return resolved_child


def validate_probe_metadata(guest, run_name):
    """Allow only guest-results/probes as an extra metadata directory."""
    probes = guest / 'probes'
    if not os.path.lexists(probes):
        return
    label = f'{run_name}/guest-results/probes'
    checked = checked_child(guest, probes, label)
    if not checked.is_dir():
        raise ProfileError('probes metadata path must be a directory: ' + label)
    pending = [checked]
    while pending:
        current = pending.pop()
        try:
            entries = sorted(current.iterdir(), key=lambda path: path.name)
        except OSError:
            raise ProfileError('unreadable probes metadata directory: ' + label) from None
        for entry in entries:
            relative = entry.relative_to(guest).as_posix()
            if is_redirected(entry):
                raise ProfileError('probes metadata must not contain links: ' + relative)
            if entry.is_dir():
                pending.append(entry)
            elif entry.name.lower() == 'browser.json':
                raise ProfileError('probes metadata must not contain browser.json: ' + relative)


def parse_run_identity(name):
    match = RUN_IDENTITY.fullmatch(name)
    if not match:
        return None
    return {
        'group': match['group'],
        'sequence': int(match['sequence']),
        'pair': int(match['pair']),
        'arm': match['arm'],
        'retry': int(match['retry']) if match['retry'] is not None else None,
    }


def expected_pages(repeat_count):
    pages = []
    for repeat in range(repeat_count):
        loads = ('mixed', 'webgl') if repeat % 2 == 0 else ('webgl', 'mixed')
        for load in loads:
            index = len(pages) + 1
            pages.append((f'{index:02d}-{load}', load, index, (index + 1) // 2))
    return pages


def parse_monotonic_ns(value, label):
    if is_int(value) and value >= 0:
        number = value
    elif isinstance(value, str) and value.isascii() and value.isdecimal():
        number = int(value)
    else:
        raise ProfileError('invalid monotonic timestamp: ' + label)
    return number


def validate_context(context, label):
    if not isinstance(context, dict):
        raise ProfileError('context must be an object: ' + label)
    boot_id = context.get('boot_id')
    mode = context.get('label')
    repeats = context.get('repeat_count')
    if not isinstance(boot_id, str) or not boot_id.strip():
        raise ProfileError('context boot_id missing or invalid: ' + label)
    if not isinstance(mode, str) or not mode.strip():
        raise ProfileError('context label missing or invalid: ' + label)
    if not is_int(repeats) or not 1 <= repeats <= 6:
        raise ProfileError('context repeat_count must be an integer from 1 to 6: ' + label)
    return boot_id, mode, repeats


def validate_browser(browser, workload, mode, label):
    if not isinstance(browser, dict):
        raise ProfileError('browser result must be an object: ' + label)
    if browser.get('mode') != mode:
        raise ProfileError('browser mode differs from context label: ' + label)
    if browser.get('workload') != workload:
        raise ProfileError('browser workload differs from page directory: ' + label)
    if 'schemaVersion' in browser and (not is_int(browser['schemaVersion']) or browser['schemaVersion'] != 2):
        raise ProfileError('unsupported browser schemaVersion: ' + label)
    if browser.get('validVisibleRun') is not True or browser.get('visibility') != 'visible':
        raise ProfileError('browser run is not a valid visible run: ' + label)
    if 'timeOrigin' in browser and (not finite_number(browser['timeOrigin']) or browser['timeOrigin'] < 0):
        raise ProfileError('invalid browser timeOrigin: ' + label)
    if 'utc' in browser and not isinstance(browser['utc'], str):
        raise ProfileError('invalid browser utc timestamp: ' + label)
    frames = browser.get('frames')
    if not isinstance(frames, list) or not frames:
        raise ProfileError('browser frames missing: ' + label)
    previous_raf = previous_callback = None
    for index, frame in enumerate(frames):
        if not isinstance(frame, dict):
            raise ProfileError('browser frame must be an object: ' + label)
        if not is_int(frame.get('index')) or frame['index'] != index:
            raise ProfileError('browser frame index mismatch: ' + label)
        if type(frame.get('measured')) is not bool:
            raise ProfileError('browser frame measured flag missing: ' + label)
        for key in ('raf', 'callbackStart', 'drawMs'):
            value = frame.get(key)
            if not finite_number(value) or value < 0:
                raise ProfileError(f'invalid browser frame {key}: ' + label)
        if previous_raf is not None and frame['raf'] <= previous_raf:
            raise ProfileError('browser rAF timestamps must strictly increase: ' + label)
        if previous_callback is not None and frame['callbackStart'] < previous_callback:
            raise ProfileError('browser callback timestamps regressed: ' + label)
        previous_raf, previous_callback = frame['raf'], frame['callbackStart']
    if not any(frame['measured'] for frame in frames[1:]):
        raise ProfileError('browser has no measured interval: ' + label)
    intervals = browser.get('frameIntervals')
    samples = intervals.get('samples') if isinstance(intervals, dict) else None
    if not isinstance(samples, list) or not samples or any(not finite_number(v) or v <= 0 for v in samples):
        raise ProfileError('browser interval samples missing or invalid: ' + label)
    if 'count' in intervals and (not is_int(intervals['count']) or intervals['count'] != len(samples)):
        raise ProfileError('browser interval count mismatch: ' + label)


def validate_guest_load(page_dir, label):
    path = page_dir / 'guest-load.jsonl'
    if not path.is_file():
        raise ProfileError('missing guest-load.jsonl: ' + label)
    checked_child(page_dir, path, label + '/guest-load.jsonl')
    rows = read_jsonl(path, label + '/guest-load.jsonl')
    if len(rows) < 2:
        raise ProfileError('insufficient guest resource samples: ' + label)
    previous = None
    for index, row in enumerate(rows):
        if not isinstance(row, dict):
            raise ProfileError(f'guest load sample {index} must be an object: ' + label)
        value = row.get('monotonic')
        if not finite_number(value) or value < 0:
            raise ProfileError(f'invalid guest monotonic sample {index}: ' + label)
        if previous is not None and value <= previous:
            raise ProfileError('guest resource samples must strictly increase: ' + label)
        previous = value


def validate_anchors(page_dir, browser, context_boot, label):
    anchors = browser.get('browserGuestAnchors', MISSING)
    log_path = page_dir / 'browser-anchors.jsonl'
    if anchors is MISSING:
        if os.path.lexists(log_path):
            raise ProfileError('anchor log present without browser calibration: ' + label)
        return dict(pageId=None, guestBootId=None, anchors=False, samples=[])
    if not isinstance(anchors, dict):
        raise ProfileError('browserGuestAnchors must be an object: ' + label)
    if 'schemaVersion' in anchors and (not is_int(anchors['schemaVersion']) or anchors['schemaVersion'] != 1):
        raise ProfileError('unsupported browser anchor schemaVersion: ' + label)
    if anchors.get('valid') is not True:
        raise ProfileError('browser anchor calibration is not valid: ' + label)
    if anchors.get('errors') != []:
        raise ProfileError('browser anchor calibration contains errors: ' + label)
    page_id = anchors.get('pageId')
    boot_id = anchors.get('guestBootId')
    if not isinstance(page_id, str) or not page_id.strip():
        raise ProfileError('browser anchor pageId missing: ' + label)
    if not isinstance(boot_id, str) or not boot_id:
        raise ProfileError('browser anchor guestBootId missing: ' + label)
    if boot_id != context_boot:
        raise ProfileError('browser anchor guestBootId differs from context boot_id: ' + label)
    if 'timeOrigin' in anchors:
        if not finite_number(anchors['timeOrigin']) or anchors['timeOrigin'] < 0:
            raise ProfileError('invalid browser anchor timeOrigin: ' + label)
        if ('timeOrigin' in browser and finite_number(browser['timeOrigin']) and
                anchors['timeOrigin'] != browser['timeOrigin']):
            raise ProfileError('browser anchor timeOrigin differs from result: ' + label)
    samples = anchors.get('samples')
    if not isinstance(samples, list) or not 9 <= len(samples) <= 64:
        raise ProfileError('browser anchor samples incomplete: ' + label)
    normalized = []
    previous_browser_mid = previous_guest_mid = None
    for index, sample in enumerate(samples):
        if not isinstance(sample, dict):
            raise ProfileError('browser anchor sample must be an object: ' + label)
        expected_phase = 'before-warmup' if index < 3 else (
            'after-measurement' if index >= len(samples) - 3 else 'measuring')
        if sample.get('phase') != expected_phase:
            raise ProfileError('browser anchor phase order mismatch: ' + label)
        if not is_int(sample.get('sequence')) or sample['sequence'] != index:
            raise ProfileError('browser anchor sequence mismatch: ' + label)
        if sample.get('pageId') != page_id:
            raise ProfileError('browser anchor pageId mismatch: ' + label)
        if sample.get('guestBootId') != context_boot:
            raise ProfileError('browser anchor sample guestBootId mismatch: ' + label)
        before, after = sample.get('browserBeforeMs'), sample.get('browserAfterMs')
        if not finite_number(before) or not finite_number(after) or before < 0 or after < before:
            raise ProfileError('browser anchor timestamps invalid or reversed: ' + label)
        round_trip = sample.get('browserRoundTripMs')
        if (not finite_number(round_trip) or round_trip < 0 or
                not math.isclose(round_trip, after - before, rel_tol=0, abs_tol=1e-3)):
            raise ProfileError('browser anchor round-trip mismatch: ' + label)
        receive = parse_monotonic_ns(sample.get('guestReceiveMonotonicNs'), label)
        send = parse_monotonic_ns(sample.get('guestSendMonotonicNs'), label)
        if send < receive:
            raise ProfileError('guest anchor timestamps reversed: ' + label)
        if 'guestProcessingNs' in sample:
            processing = parse_monotonic_ns(sample['guestProcessingNs'], label)
            if processing != send - receive:
                raise ProfileError('guest anchor processing duration mismatch: ' + label)
        browser_mid = (before + after) / 2
        guest_mid = (receive + send) / 2
        if (previous_browser_mid is not None and browser_mid <= previous_browser_mid) or (
                previous_guest_mid is not None and guest_mid <= previous_guest_mid):
            raise ProfileError('browser/Guest clock anchors are not strictly increasing: ' + label)
        previous_browser_mid, previous_guest_mid = browser_mid, guest_mid
        normalized.append(dict(pageId=page_id, phase=sample['phase'], sequence=index,
                               guestBootId=context_boot, receive=receive, send=send))
    if not log_path.is_file():
        raise ProfileError('missing browser-anchors.jsonl: ' + label)
    checked_child(page_dir, log_path, label + '/browser-anchors.jsonl')
    log_rows = read_jsonl(log_path, label + '/browser-anchors.jsonl')
    if len(log_rows) != len(normalized):
        raise ProfileError('anchor log/browser sample count mismatch: ' + label)
    for index, (row, expected) in enumerate(zip(log_rows, normalized)):
        if not isinstance(row, dict):
            raise ProfileError('anchor log row must be an object: ' + label)
        if (row.get('pageId') != expected['pageId'] or row.get('phase') != expected['phase'] or
                not is_int(row.get('sequence')) or row['sequence'] != expected['sequence'] or
                row.get('guestBootId') != expected['guestBootId']):
            raise ProfileError(f'anchor log identity mismatch at line {index + 1}: ' + label)
        receive = parse_monotonic_ns(row.get('guestReceiveMonotonicNs'), label)
        send = parse_monotonic_ns(row.get('guestSendMonotonicNs'), label)
        if receive != expected['receive'] or send != expected['send']:
            raise ProfileError(f'anchor log timestamp mismatch at line {index + 1}: ' + label)
    return dict(pageId=page_id, guestBootId=boot_id, anchors=True, samples=normalized)


def validate_input_injection(page_dir, anchor_info, context_boot, label):
    path = page_dir / 'input-injection.json'
    if not os.path.lexists(path):
        return
    if not path.is_file():
        raise ProfileError('input-injection.json is not a file: ' + label)
    checked_child(page_dir, path, label + '/input-injection.json')
    data = read_json(path, label + '/input-injection.json')
    if not isinstance(data, dict):
        raise ProfileError('input-injection.json must be an object: ' + label)
    if not anchor_info['anchors']:
        if any(key in data for key in ('pageId', 'guestBootId', 'measuringAnchor')):
            raise ProfileError('anchored input injection present without browser calibration: ' + label)
        return
    if data.get('sent') is not True:
        raise ProfileError('anchored input injection was not sent: ' + label)
    if data.get('pageId') != anchor_info['pageId'] or data.get('guestBootId') != context_boot:
        raise ProfileError('input injection page identity mismatch: ' + label)
    if not is_int(data.get('attempts')) or data['attempts'] != 1:
        raise ProfileError('input injection must be a single attempt: ' + label)
    sequence = data.get('sequence')
    if not is_int(sequence) or not 0 <= sequence < len(anchor_info['samples']):
        raise ProfileError('input injection anchor sequence invalid: ' + label)
    expected = anchor_info['samples'][sequence]
    if expected['phase'] != 'measuring' or sequence != 3:
        raise ProfileError('input injection must reference a measuring anchor: ' + label)
    measuring = data.get('measuringAnchor')
    if not isinstance(measuring, dict):
        raise ProfileError('input injection measuringAnchor missing: ' + label)
    if (measuring.get('pageId') != expected['pageId'] or measuring.get('phase') != expected['phase'] or
            not is_int(measuring.get('sequence')) or measuring['sequence'] != expected['sequence'] or
            measuring.get('guestBootId') != expected['guestBootId']):
        raise ProfileError('input injection measuring anchor identity mismatch: ' + label)
    receive = parse_monotonic_ns(measuring.get('guestReceiveMonotonicNs'), label)
    send = parse_monotonic_ns(measuring.get('guestSendMonotonicNs'), label)
    if receive != expected['receive'] or send != expected['send']:
        raise ProfileError('input injection measuring anchor timestamp mismatch: ' + label)


def build_profile(root):
    root = pathlib.Path(root)
    if is_redirected(root):
        raise ProfileError('redirected path is not allowed: ROOT')
    if not root.is_dir():
        raise ProfileError('ROOT must be an existing directory')
    root = root.resolve(strict=True)
    output = root / 'profile.json'
    if os.path.lexists(output):
        raise ProfileError('profile.json already exists; refusing to overwrite')

    candidates = []
    for child in sorted(root.iterdir(), key=lambda path: path.name):
        if is_redirected(child):
            raise ProfileError('redirected path is not allowed: ' + child.name)
        if child.is_dir() and (parse_run_identity(child.name) or os.path.lexists(child / 'guest-results')):
            candidates.append(child)
    if not candidates:
        raise ProfileError('no run directories containing guest-results were found')

    runs = []
    pages = []
    seen_page_ids = set()
    for run in candidates:
        run_name = run.name
        checked_run = checked_child(root, run, run_name)
        guest = checked_child(checked_run, checked_run / 'guest-results', run_name + '/guest-results')
        if not guest.is_dir():
            raise ProfileError('guest-results must be a directory: ' + run_name)
        context_path = checked_child(guest, guest / 'context.json', run_name + '/guest-results/context.json')
        context = read_json(context_path, run_name + '/guest-results/context.json')
        boot_id, mode, repeat_count = validate_context(context, run_name)

        run_identity = parse_run_identity(run_name)
        label_identity = parse_run_identity(mode)
        if run_identity and label_identity and run_identity != label_identity:
            raise ProfileError('run directory and context label pairing identities differ: ' + run_name)
        identity = run_identity or label_identity or dict(
            group=None, sequence=None, pair=None, arm=None, retry=None)

        expected = expected_pages(repeat_count)
        validate_probe_metadata(guest, run_name)
        actual_names = []
        for path in guest.iterdir():
            if is_redirected(path):
                raise ProfileError('redirected path is not allowed: ' + str(path))
            if path.is_dir() and path.name != 'probes':
                actual_names.append(path.name)
        expected_names = [item[0] for item in expected]
        if sorted(actual_names) != expected_names:
            raise ProfileError('page directories differ from expected repeat order: ' + run_name)
        if any(path.parent.parent != guest for path in guest.rglob('browser.json')):
            raise ProfileError('browser.json found outside an immediate page directory: ' + run_name)

        anchored = context.get('anchors', MISSING)
        for directory_name, workload, page_number, round_number in expected:
            page_dir = checked_child(guest, guest / directory_name,
                                     f'{run_name}/guest-results/{directory_name}')
            if not page_dir.is_dir():
                raise ProfileError('page path is not a directory: ' + run_name + '/' + directory_name)
            page_label = f'{run_name}/guest-results/{directory_name}'
            browser_path = checked_child(page_dir, page_dir / 'browser.json', page_label + '/browser.json')
            browser = read_json(browser_path, page_label + '/browser.json')
            validate_browser(browser, workload, mode, page_label)
            validate_guest_load(page_dir, page_label)
            anchor_info = validate_anchors(page_dir, browser, boot_id, page_label)
            if anchored is MISSING:
                anchored = anchor_info['anchors']
            if anchored is not anchor_info['anchors']:
                raise ProfileError('inconsistent anchor evidence: ' + page_label)
            if context.get('anchors') is True:
                inputs = browser.get('inputSamples')
                if (not (page_dir / 'input-injection.json').is_file() or not isinstance(inputs, list) or
                        [item.get('key') if isinstance(item, dict) else None for item in inputs] != list('abcde')):
                    raise ProfileError('missing anchored input evidence: ' + page_label)
            validate_input_injection(page_dir, anchor_info, boot_id, page_label)
            if anchor_info['pageId'] is not None:
                if anchor_info['pageId'] in seen_page_ids:
                    raise ProfileError('duplicate browser anchor pageId: ' + run_name)
                seen_page_ids.add(anchor_info['pageId'])
            entry = dict(
                run=run_name,
                load=workload,
                page=page_number,
                round=round_number,
                path=page_label + '/browser.json',
                label=mode,
                boot_id=boot_id,
                pageId=anchor_info['pageId'],
                guestBootId=anchor_info['guestBootId'],
                anchors=anchor_info['anchors'],
            )
            if isinstance(browser.get('utc'), str):
                entry['utc'] = browser['utc']
            pages.append(entry)

        runs.append(dict(
            run=run_name,
            label=mode,
            boot_id=boot_id,
            repeat_count=repeat_count,
            group=identity['group'],
            pair=identity['pair'],
            arm=identity['arm'],
            sequence=identity['sequence'],
            retry=identity['retry'],
            anchors=anchored,
        ))

    return root, dict(
        schemaVersion=1,
        complete=True,
        runs=runs,
        pages=pages,
        limitations=(
            'Profile indexes validated guest-results only. Pair/group/arm are retained solely when '
            'explicitly encoded in run/label names; unknown identities stay null and missing paired '
            'runs are never synthesized. Browser rAF intervals are scheduling observations, not GPU '
            'completion, scanout or physical input-to-photon latency.'
        ),
    )


def write_profile_exclusive(root, profile):
    output = root / 'profile.json'
    if os.path.lexists(output):
        raise ProfileError('profile.json already exists; refusing to overwrite')
    temporary = None
    try:
        with tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=root,
                                         prefix='.profile-', suffix='.json', delete=False) as stream:
            temporary = pathlib.Path(stream.name)
            json.dump(profile, stream, indent=2, allow_nan=False)
            stream.write('\n')
            stream.flush()
            os.fsync(stream.fileno())
        try:
            os.link(temporary, output)
        except FileExistsError:
            raise ProfileError('profile.json already exists; refusing to overwrite') from None
        except OSError:
            raise ProfileError('could not publish profile.json exclusively') from None
    finally:
        if temporary is not None:
            temporary.unlink(missing_ok=True)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=pathlib.Path, help='Evidence root containing <run>/guest-results')
    args = parser.parse_args(argv)
    try:
        root, profile = build_profile(args.root)
        write_profile_exclusive(root, profile)
    except (OSError, ValueError, TypeError, KeyError, OverflowError, RecursionError) as error:
        print('profile failed: ' + str(error), file=sys.stderr)
        return 2
    print(json.dumps({'profile': 'profile.json', 'runs': len(profile['runs']),
                      'pages': len(profile['pages'])}))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
