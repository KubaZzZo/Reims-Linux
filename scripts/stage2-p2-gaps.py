#!/usr/bin/env python3
"""Report adjacent QEMU ctrl/resp gaps independently for each launch directory.

Usage: python -B scripts/stage2-p2-gaps.py BOOT [BOOT ...] --output NEW.json
Optional: --threshold-ms 50 (positive, at most three decimal places).
Exit codes are 0 for valid traces, 1 for retained invalid evidence, 2 for CLI or
output errors. Output is created exclusively before scanning and never removed.
Only qemu-trace.log and optional exit.json / measurement-exit.json are read.
failure.txt is checked for existence only. Its presence takes precedence and
marks the launch failed even with exit_code 0 and a nonempty, consistent trace.
Without failure.txt, missing exit metadata means unknown launch status.
Statistics describe the observed trace only, without rAF/GL or GPU attribution.
"""
import argparse
import datetime
import json
import pathlib
import re
import sys

EVENT = re.compile(
    r'(\S+)\s+virtio_gpu_fence_(ctrl|resp)\s+fence\s+(0[xX][0-9a-fA-F]+)'
    r'(?:,\s*type\s+0[xX][0-9a-fA-F]+)?\s*')
TIMESTAMP = re.compile(
    r'\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,6})?(?:Z|[+-]\d{2}:\d{2})')
UTC = datetime.timezone.utc
EPOCH = datetime.datetime(1970, 1, 1, tzinfo=UTC)
CATEGORIES = ('zero_inflight', 'nonzero_inflight')


def threshold_us(text):
    if not re.fullmatch(r'\d+(?:\.\d{1,3})?', text):
        raise argparse.ArgumentTypeError('Use positive milliseconds with up to three decimal places.')
    whole, _, fraction = text.partition('.')
    value = int(whole) * 1000 + int(fraction.ljust(3, '0'))
    if value <= 0:
        raise argparse.ArgumentTypeError('Threshold must be positive.')
    return value


def event(line, number):
    match = EVENT.fullmatch(line.strip())
    if not match or not TIMESTAMP.fullmatch(match[1]):
        raise ValueError('invalid_event_or_timestamp')
    time = datetime.datetime.fromisoformat(match[1].replace('Z', '+00:00')).astimezone(UTC)
    delta = time - EPOCH
    return dict(line=number, time=match[1], utc=time.isoformat(timespec='microseconds'),
                utcUs=(delta.days * 86400 + delta.seconds) * 1_000_000 + delta.microseconds,
                kind=match[2], id=hex(int(match[3], 16)))


def scan(lines, report, minimum_us):
    """Consume the log once, preserving file order and state after the left event."""
    pending, controls, responses = {}, set(), set()
    previous = None
    try:
        for number, line in enumerate(lines, 1):
            report['lineCount'] = number
            if not any('virtio_gpu_fence_' + kind in line for kind in ('ctrl', 'resp')):
                continue
            try:
                current = event(line, number)
            except (ValueError, OverflowError):
                report['issues'].append(dict(line=number, reason='invalid_event_or_timestamp',
                                             raw=line.rstrip('\r\n')))
                # A malformed event can separate valid events. Never bridge it.
                previous = None
                continue
            report['eventCount'] += 1
            if report['firstEvent'] is None:
                report['firstEvent'] = current
            report['lastEvent'] = current
            if previous is not None:
                report['adjacentPairs'] += 1
                duration = current['utcUs'] - previous['utcUs']
                if duration < 0:
                    report['issues'].append(dict(reason='backwards_time', left=previous,
                                                 right=current, durationUs=duration))
                else:
                    category = CATEGORIES[bool(pending)]
                    bucket = report['stats'][category]
                    # The fixed 100 ms statistic is independent of the listing threshold.
                    if duration >= 100_000:
                        bucket['atLeast100msCount'] += 1
                        bucket['atLeast100msTotalUs'] += duration
                    if duration >= minimum_us:
                        bucket['count'] += 1
                        bucket['totalUs'] += duration
                        report['gaps'].append(dict(left=previous, right=current,
                                                  durationUs=duration, category=category,
                                                  inflightIds=sorted(pending, key=lambda k: int(k, 16))))
            ident = current['id']
            reason = None
            if current['kind'] == 'ctrl':
                if ident in pending:
                    reason = 'duplicate_ctrl'
                else:
                    if ident in controls or ident in responses:
                        reason = 'reused_id'
                    pending[ident] = current
                controls.add(ident)
            else:
                if ident not in pending:
                    reason = 'duplicate_resp' if ident in responses else 'orphan_resp'
                else:
                    del pending[ident]
                responses.add(ident)
            if reason:
                report['issues'].append(dict(reason=reason, event=current))
            previous = current
    finally:
        report['unfinished'] = list(pending.values())


def launch_status(root, report):
    evidence = report['exitEvidence']
    try:
        if (root / 'failure.txt').exists():
            evidence.append(dict(file='failure.txt', failed=True))
            report['issues'].append(dict(reason='failed_launch', file='failure.txt'))
    except OSError as error:
        report['issues'].append(dict(reason='invalid_exit_metadata', file='failure.txt',
                                     error=type(error).__name__))
    for name in ('exit.json', 'measurement-exit.json'):
        try:
            with (root / name).open(encoding='utf-8-sig') as stream:
                data = json.load(stream)
        except FileNotFoundError:
            continue
        except (OSError, ValueError, UnicodeError) as error:
            report['issues'].append(dict(reason='invalid_exit_metadata', file=name,
                                         error=type(error).__name__))
            continue
        if (not isinstance(data, dict) or type(data.get('exit_code')) is not int
                or ('forced' in data and type(data['forced']) is not bool)
                or ('shutdown_errors' in data and not isinstance(data['shutdown_errors'], list))):
            report['issues'].append(dict(reason='invalid_exit_metadata', file=name))
            continue
        failed = data['exit_code'] != 0 or data.get('forced', False) or bool(data.get('shutdown_errors'))
        evidence.append(dict(file=name, exitCode=data['exit_code'], failed=failed))
        if failed:
            report['issues'].append(dict(reason='failed_launch', file=name))
    if any(e['failed'] for e in evidence):
        return 'failed'
    if any(e['reason'] == 'invalid_exit_metadata' for e in report['issues']):
        return 'invalid_metadata'
    return 'success_reported' if evidence else 'unknown'


def analyze_boot(root, minimum_us=50_000):
    root = pathlib.Path(root)
    report = dict(directory=str(root), valid=False, classificationReliable=False,
                  lineCount=0, eventCount=0, adjacentPairs=0, firstEvent=None, lastEvent=None,
                  gaps=[], unfinished=[], issues=[], exitEvidence=[],
                  stats={category: dict(count=0, totalUs=0, atLeast100msCount=0,
                                        atLeast100msTotalUs=0) for category in CATEGORIES})
    report['launchStatus'] = launch_status(root, report)
    try:
        with (root / 'qemu-trace.log').open(encoding='utf-8-sig') as stream:
            scan(stream, report, minimum_us)
    except (OSError, UnicodeError) as error:
        report['issues'].append(dict(reason='unreadable_trace', error=type(error).__name__))
    if not report['eventCount']:
        report['issues'].append(dict(reason='no_events'))
    if report['unfinished']:
        report['issues'].append(dict(reason='unfinished_ctrl', count=len(report['unfinished'])))
    report['valid'] = report['classificationReliable'] = not report['issues']
    # A late anomaly invalidates even earlier classifications. Retain observations.
    for gap in report['gaps']:
        gap['valid'] = gap['classificationReliable'] = report['valid']
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('boots', nargs='+', type=pathlib.Path, metavar='BOOT')
    parser.add_argument('--threshold-ms', type=threshold_us, default=50_000,
                        dest='minimum_us', metavar='MS', help='Gap listing threshold in ms (default 50).')
    parser.add_argument('--output', required=True, type=pathlib.Path, metavar='NEW.json')
    args = parser.parse_args(argv)
    report = dict(schema=1, valid=False, thresholdUs=args.minimum_us, longGapThresholdUs=100_000,
                  boots=[], limitations=(
                      'Each directory is an independent trace. Only adjacent parsed ctrl/resp events '
                      'in file order are compared, with UTC integer microseconds. State is the observed '
                      'ID set after the left event. No duration is inferred outside trace boundaries '
                      'or across malformed events. All statistics on invalid boots are provisional. '
                      'count/totalUs use thresholdUs, while atLeast100msCount/atLeast100msTotalUs '
                      'always use 100000 us. The existence of failure.txt overrides exit codes '
                      'and trace contents and marks the launch failed, without reading the marker. '
                      'Without that marker, missing exit metadata leaves launch success unknown. '
                      'Validity checks trace consistency and available exit metadata, without proving '
                      'trace completeness. No rAF/GL alignment, GPU timing or cause is inferred.'))
    try:
        with args.output.open('x', encoding='utf-8') as stream:
            for root in args.boots:
                report['boots'].append(analyze_boot(root, args.minimum_us))
            report['valid'] = all(boot['valid'] for boot in report['boots'])
            json.dump(report, stream, indent=2, allow_nan=False)
            stream.write('\n')
    except OSError as error:
        print('Output error (' + type(error).__name__ + '). Existing or partial output is retained.',
              file=sys.stderr)
        return 2
    return 0 if report['valid'] else 1


if __name__ == '__main__':
    sys.exit(main())
