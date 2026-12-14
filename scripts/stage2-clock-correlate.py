#!/usr/bin/env python3
"""Correlate Linux monotonic timestamps with bounded host counter intervals.

Example (PowerShell accepts the quoted glob)
  python scripts/stage2-clock-correlate.py 'capture/clock-*.json' \
    --legacy-host-epoch capture-r3 --drift-ppm 1000 --guest-ns 100000000000

Schema 2 records preserve original QPC ticks and frequency. Schema 1 only has
perf_counter_ns and cannot establish a host boot identity or recover raw ticks.
Combining it requires an explicit --legacy-host-epoch assertion from the caller.
Boots are partitioned and never fitted together. No UTC clock is used to align
events. Wall discontinuities are diagnostics, including Linux NTP adjustments.

Each exchange bounds host time at its Linux monotonic instant without assuming
symmetric transport. A caller-supplied relative drift bound r means that offset
host_ns - guest_ns is r-Lipschitz in guest monotonic time. All sample intervals
are intersected with those cones, using exact rational arithmetic. An infeasible
bound is rejected, never widened automatically. The minimum required ppm is a
necessary lower bound observed in these samples, not an upper bound on drift.
The continuous ceiling is the rounded-up exact maximum intersection halfwidth
over the entire sampled range. Its rational value and an attaining guest time
are retained separately, before any outward rounding of event timestamps.
Without a drift assumption there is no finite between-sample error guarantee.
No extrapolation, browser timeOrigin, Present or physical latency is inferred.
"""
import argparse
from fractions import Fraction
import glob
import json
import math
import pathlib


NANOSECONDS = 1_000_000_000


def integer(value, name):
    if type(value) is not int:
        raise ValueError(f'{name} must be an integer')
    return value


def interval(lower, upper):
    # Outward rounding never shrinks a valid bound, including negative offsets.
    lo = lower.numerator // lower.denominator
    hi = -((-upper.numerator) // upper.denominator)
    return dict(lower_ns=lo, upper_ns=hi, midpoint_ns=(lo+hi)//2,
                uncertainty_ns=(hi-lo+1)//2)


def anchors(document, source, legacy_host_epoch=None):
    if document.get('valid') is not True:
        raise ValueError(f'{source}: invalid/incomplete collection')
    schema = document.get('schema')
    if schema not in (1, 2):
        raise ValueError(f'{source}: unsupported schema {schema}')
    boot = document.get('boot_id')
    if not isinstance(boot, str) or not boot:
        raise ValueError(f'{source}: missing guest boot identity')
    counter = document.get('host_counter') if schema == 2 else None
    if counter is not None:
        if counter.get('kind') not in ('qpc', 'monotonic'):
            raise ValueError(f'{source}: unsupported counter kind')
        hz = integer(counter['frequency_hz'], 'frequency_hz')
        if hz <= 0 or not counter.get('boot_id') or not counter.get('host'):
            raise ValueError(f'{source}: incomplete host counter identity')
        host_epoch = (counter['host'], counter['boot_id'], counter['kind'], hz)
    else:
        if schema != 1 or not legacy_host_epoch:
            raise ValueError(f'{source}: legacy data requires explicit legacy_host_epoch')
        hz = NANOSECONDS
        host_epoch = ('caller-asserted-legacy', legacy_host_epoch, 'perf_counter_ns', hz)
    rows = []
    for index, sample in enumerate(document['samples']):
        guest = sample['guest']
        g = integer(guest['monotonic_ns'], 'monotonic_ns')
        wall = integer(guest['unix_ns'], 'unix_ns')
        if counter is not None:
            before = integer(sample['host_counter_before_tick'], 'counter_before')
            after = integer(sample['host_counter_after_tick'], 'counter_after')
            # One counter tick accounts for quantization at either endpoint.
            lo = Fraction((before-1)*NANOSECONDS, hz)
            hi = Fraction((after+1)*NANOSECONDS, hz)
        else:
            before = integer(sample['host_perf_before_ns'], 'perf_before')
            after = integer(sample['host_perf_after_ns'], 'perf_after')
            lo, hi = Fraction(before-1), Fraction(after+1)
        if g < 0 or before < 0 or after < before:
            raise ValueError(f'{source}[{index}]: regressed or negative clock interval')
        # Wall calls are adjacent, not simultaneous. Retain their full brackets.
        if counter is not None:
            wall_lo = Fraction(integer(sample['host_wall_before_tick'], 'wall_before_tick')*NANOSECONDS, hz)
            wall_hi = Fraction(integer(sample['host_wall_before_end_tick'], 'wall_before_end_tick')*NANOSECONDS, hz)
            if not wall_lo <= wall_hi <= lo + Fraction(NANOSECONDS, hz):
                raise ValueError(f'{source}[{index}]: invalid wall/counter brackets')
        else:
            # Legacy wall was read BEFORE perf_before, with no bound on that gap.
            wall_lo = wall_hi = None
        rows.append(dict(source=source, index=index, guest_ns=g, guest_wall_ns=wall,
                         lower=lo, upper=hi, host_epoch=host_epoch, guest_boot_id=boot,
                         host_wall_ns=sample['host_before_ns'], wall_lower=wall_lo,
                         wall_upper=wall_hi, sample=sample))
    if not rows:
        raise ValueError(f'{source}: no clock samples')
    return rows


def minimum_drift(rows):
    required = Fraction(0)
    for i, a in enumerate(rows):
        for b in rows[i+1:]:
            distance = abs(b['guest_ns']-a['guest_ns'])
            alo, ahi = a['lower']-a['guest_ns'], a['upper']-a['guest_ns']
            blo, bhi = b['lower']-b['guest_ns'], b['upper']-b['guest_ns']
            gap = max(alo-bhi, blo-ahi, Fraction(0))
            if not distance:
                if gap:
                    raise ValueError('inconsistent simultaneous monotonic samples')
            else:
                required = max(required, gap*1_000_000/distance)
    return required


def correlate(rows, guest_ns, drift_ppm):
    """Return host nanosecond bounds conditional on the supplied drift bound."""
    if not rows:
        raise ValueError('no clock samples')
    if len({(r['host_epoch'], r['guest_boot_id']) for r in rows}) != 1:
        raise ValueError('cannot correlate across host or guest boots')
    g = integer(guest_ns, 'guest_ns')
    if not min(r['guest_ns'] for r in rows) <= g <= max(r['guest_ns'] for r in rows):
        raise ValueError('event outside sampled monotonic range; extrapolation refused')
    rate = Fraction(str(drift_ppm))
    if rate < 0 or rate >= 1_000_000:
        raise ValueError('drift_ppm must be nonnegative and below 1000000')
    if rate < minimum_drift(rows):
        raise ValueError('drift bound inconsistent with exchange intervals')
    lower = max(r['lower']-r['guest_ns']-rate*abs(g-r['guest_ns'])/1_000_000 for r in rows)
    upper = min(r['upper']-r['guest_ns']+rate*abs(g-r['guest_ns'])/1_000_000 for r in rows)
    result = interval(lower+g, upper+g)
    result['guest_monotonic_ns'] = g
    if rows[0]['host_epoch'][2] == 'qpc':
        hz = rows[0]['host_epoch'][3]
        result['host_qpc_tick_bounds'] = dict(
            lower_tick=math.floor((lower+g)*hz/NANOSECONDS),
            upper_tick=math.ceil((upper+g)*hz/NANOSECONDS),
            frequency_hz=hz)
    return result


def continuous_uncertainty(rows, drift_ppm):
    """Exact maximum all-anchor intersection halfwidth on the sampled range.

    Between consecutive guest anchors every cone has slope +r or -r. Prefix
    and suffix extrema reduce each envelope to at most two lines. Their
    crossings and interval endpoints exhaust the width's linear pieces.
    No midpoint sampling, transport symmetry or wall time enters this bound.
    """
    if not rows:
        raise ValueError('no clock samples')
    if len({(r['host_epoch'], r['guest_boot_id']) for r in rows}) != 1:
        raise ValueError('cannot correlate across host or guest boots')
    ppm = Fraction(str(drift_ppm))
    if ppm < 0 or ppm >= 1_000_000:
        raise ValueError('drift_ppm must be nonnegative and below 1000000')
    if ppm < minimum_drift(rows):
        raise ValueError('drift bound inconsistent with exchange intervals')
    rate = ppm / 1_000_000
    ordered = sorted(rows, key=lambda row: row['guest_ns'])
    # Prefix lower/upper intercepts have slopes -r/+r, respectively.
    left = []
    lo, hi = None, None
    for row in ordered:
        g = row['guest_ns']
        lower = row['lower'] - g + rate*g
        upper = row['upper'] - g - rate*g
        lo = lower if lo is None else max(lo, lower)
        hi = upper if hi is None else min(hi, upper)
        left.append((lo, hi))
    # Suffix lower/upper intercepts have slopes +r/-r.
    right = [None] * len(ordered)
    lo, hi = None, None
    for index in range(len(ordered)-1, -1, -1):
        row = ordered[index]
        g = row['guest_ns']
        lower = row['lower'] - g - rate*g
        upper = row['upper'] - g + rate*g
        lo = lower if lo is None else max(lo, lower)
        hi = upper if hi is None else min(hi, upper)
        right[index] = (lo, hi)
    if len(ordered) == 1:
        return ((ordered[0]['upper']-ordered[0]['lower'])/2,
                Fraction(ordered[0]['guest_ns']))
    best, location = Fraction(-1), None
    for index in range(len(ordered)-1):
        start, end = ordered[index]['guest_ns'], ordered[index+1]['guest_ns']
        llo, lhi = left[index]
        rlo, rhi = right[index+1]
        candidates = {Fraction(start), Fraction(end)}
        if rate:
            candidates.update(x for x in ((llo-rlo)/(2*rate), (rhi-lhi)/(2*rate))
                              if start <= x <= end)
        for guest in sorted(candidates):
            lower = max(llo-rate*guest, rlo+rate*guest)
            upper = min(lhi+rate*guest, rhi-rate*guest)
            halfwidth = (upper-lower)/2
            if halfwidth > best:
                best, location = halfwidth, guest
    return best, location


def wall_discontinuities(rows, threshold_ns=5_000_000):
    result = []
    for a, b in zip(rows, rows[1:]):
        # Includes actual steps and accumulated wall-clock slewing. Never correct
        # a monotonic association using these wall-clock observations.
        guest_change = (b['guest_wall_ns']-b['guest_ns'])-(a['guest_wall_ns']-a['guest_ns'])
        if abs(guest_change) > threshold_ns:
            result.append(dict(clock='guest_wall', source=b['source'], index=b['index'],
                               apparent_offset_change_ns=guest_change))
        if a['wall_lower'] is not None and b['wall_lower'] is not None:
            error_a = a['sample'].get('host_clock_error_ns', 0)
            error_b = b['sample'].get('host_clock_error_ns', 0)
            alo = a['host_wall_ns']-a['wall_upper']-error_a
            ahi = a['host_wall_ns']-a['wall_lower']+error_a
            blo = b['host_wall_ns']-b['wall_upper']-error_b
            bhi = b['host_wall_ns']-b['wall_lower']+error_b
            if max(alo-bhi, blo-ahi) > threshold_ns:
                result.append(dict(clock='host_wall', source=b['source'], index=b['index'],
                                   offset_change=interval(blo-ahi, bhi-alo)))
    # A step during a single exchange also deserves a diagnostic.
    for r in rows:
        s = r['sample']
        if 'host_wall_after_ns' in s:
            hz = r['host_epoch'][3]
            elapsed = Fraction((s['host_wall_after_tick']-s['host_wall_before_tick'])*NANOSECONDS, hz)
            error = s.get('host_clock_error_ns', 0)*2
            # The after-wall call occurred between counter_after and wall_after_tick.
            width = Fraction((s['host_wall_after_tick']-s['host_counter_after_tick']
                              +s['host_wall_before_end_tick']-s['host_wall_before_tick'])*NANOSECONDS, hz)
            if abs(s['host_wall_after_ns']-s['host_before_ns']-elapsed) > threshold_ns+error+width:
                result.append(dict(clock='host_wall_during_exchange', source=r['source'], index=r['index']))
    return result


def analyze(documents, legacy_host_epoch=None, drift_ppm=None, guest_ns=None):
    groups = {}
    for source, document in documents:
        for row in anchors(document, source, legacy_host_epoch):
            key = (row['host_epoch'], row['guest_boot_id'])
            groups.setdefault(key, []).append(row)
    if not groups:
        raise ValueError('no clock collections')
    result = dict(schema=1, groups=[],
                  limitation='bounds conditional on caller drift assumption; legacy host epochs caller asserted; no physical latency')
    for (host, guest_boot), rows in groups.items():
        rows.sort(key=lambda r: r['lower'])
        previous = rows[0]
        for row in rows[1:]:
            if row['lower'] > previous['upper'] and row['guest_ns'] < previous['guest_ns']:
                raise ValueError('guest monotonic regressed within boot identity')
            previous = row
        required = minimum_drift(rows)
        by_file = {}
        for r in rows:
            by_file.setdefault(r['source'], []).append(r)
        # Match the historical clock-analysis choice for independent comparison.
        narrowest = [min(batch, key=lambda r: r['upper']-r['lower']) for batch in by_file.values()]
        offsets = [(r['lower']+r['upper'])/2-r['guest_ns'] for r in narrowest]
        group = dict(host_epoch=list(host), guest_boot_id=guest_boot, sample_count=len(rows),
                     collection_count=len(by_file),
                     guest_range_ns=[min(r['guest_ns'] for r in rows), max(r['guest_ns'] for r in rows)],
                     minimum_required_drift_ppm=float(required),
                     narrowest_exchange_offset_range_ns=float(max(offsets)-min(offsets)),
                     wall_discontinuities=wall_discontinuities(rows))
        if drift_ppm is not None:
            rate = Fraction(str(drift_ppm))
            if rate < 0 or rate >= 1_000_000:
                raise ValueError('drift_ppm must be nonnegative and below 1000000')
            group['assumed_drift_ppm'] = str(drift_ppm)
            group['drift_bound_consistent'] = rate >= required
            # Tight continuous halfwidth of the all-anchor intersection. Keep
            # the existing integer ceiling field, with exact rational evidence.
            if rate >= required:
                halfwidth, location = continuous_uncertainty(rows, drift_ppm)
                group['continuous_uncertainty_ceiling_ns'] = math.ceil(halfwidth)
                group['continuous_uncertainty_exact_ns'] = dict(
                    numerator=halfwidth.numerator, denominator=halfwidth.denominator)
                group['continuous_uncertainty_guest_ns'] = dict(
                    numerator=location.numerator, denominator=location.denominator)
            if guest_ns is not None:
                if len(groups) != 1:
                    raise ValueError('select one boot group before querying an event')
                group['event'] = correlate(rows, guest_ns, drift_ppm)
        elif guest_ns is not None:
            raise ValueError('event association requires explicit drift_ppm')
        result['groups'].append(group)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('inputs', nargs='+', help='clock collection paths or globs, not analysis JSON')
    parser.add_argument('--legacy-host-epoch', help='explicit assertion that schema 1 inputs share one host boot')
    parser.add_argument('--drift-ppm', help='assumed maximum relative offset drift, never inferred from a fit')
    parser.add_argument('--guest-ns', type=int, help='Linux monotonic event timestamp to associate')
    parser.add_argument('--output', type=pathlib.Path, help='new JSON evidence file, existing files refused')
    args = parser.parse_args()
    try:
        paths = []
        for pattern in args.inputs:
            matches = sorted(glob.glob(pattern))
            if not matches:
                raise ValueError(f'no input matches {pattern}')
            paths.extend(pathlib.Path(p).resolve() for p in matches)
        documents = [(str(p), json.loads(p.read_text(encoding='utf-8'))) for p in dict.fromkeys(paths)]
        result = analyze(documents, args.legacy_host_epoch, args.drift_ppm, args.guest_ns)
        payload = json.dumps(result, indent=2, allow_nan=False)
        if args.output:
            with args.output.open('x', encoding='utf-8') as out:
                out.write(payload+'\n')
        else:
            print(payload)
        if any(g.get('drift_bound_consistent') is False for g in result['groups']):
            return 2
    except (ValueError, KeyError, TypeError, OSError) as error:
        parser.exit(2, f'clock correlation failed: {error}\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
