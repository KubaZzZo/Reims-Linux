#!/usr/bin/env python3
"""Offline ETL -> exclusive present.jsonl and etw-evidence.json.

Use --etl FILE --pid N --output HOST/present.jsonl. --tid, --begin-qpc and
--end-qpc restrict export. The native reader scans rundown before the window.
Only a matching live capture record supplies the host boot UUID. Historical
traces retain a null boot ID. To link a completed --sdl-csv, supply --capture
and --sdl-binding with pid, created_filetime, host_boot_id, qpc_hz and sha256
of the complete CSV. Only whole intervals inside the ETL window are exported.
Present denotes DxgKrnl submissions. DWM is independent desktop activity.
"""
import argparse
from collections import Counter, defaultdict
import csv
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import uuid


STATES = {1: 'ready', 2: 'running', 3: 'standby', 5: 'waiting',
          6: 'transition', 7: 'deferred_ready'}
SDL_HEADER = ['qpc_begin', 'qpc_end', 'qpc_hz', 'pid', 'tid', 'kind']
SDL_KINDS = {'sdl_swap', 'sdl_present', 'pump_gap', 'gl_delete'}


def build(directory):
    gcc = shutil.which('gcc.exe')
    if not gcc:
        raise FileNotFoundError('x64 MinGW gcc.exe required on PATH')
    exe = directory / 'decode.exe'
    env = dict(os.environ, TEMP=str(directory), TMP=str(directory))
    subprocess.run([gcc, '-O2', '-Wall', '-Wextra', '-Werror', '-municode',
                    Path(__file__).with_name('stage2-etw-decode.c').resolve(),
                    '-ladvapi32', '-o', exe], env=env, check=True)
    return exe


def decode(exe, etl, pid, tid, lower, upper, raw):
    with raw.open('xb') as stream:
        subprocess.run([exe, etl, *map(str, (pid, tid, lower, upper))],
                       stdout=stream, check=True)


def read_record(path):
    def unique(pairs):
        data = dict(pairs)
        if len(data) != len(pairs):
            raise ValueError(f'duplicate JSON key in {path}')
        return data

    data = json.loads(path.read_text(encoding='utf-8-sig'), object_pairs_hook=unique)
    if not isinstance(data, dict):
        raise ValueError(f'expected JSON object in {path}')
    return data


def bind_sdl(binding, capture, source, snapshot):
    # Parse only the exact bytes whose digest was verified, including BOM and CRLF.
    for field in ('pid', 'created_filetime', 'qpc_hz', 'host_boot_id'):
        expected = str if field == 'host_boot_id' else int
        if (type(binding.get(field)) is not expected or type(capture.get(field)) is not expected
                or binding[field] != capture[field]):
            raise ValueError(f'SDL binding mismatch for {field}')
    digest = hashlib.sha256()
    with source.open('rb') as src, snapshot.open('xb') as dest:
        while block := src.read(1024 * 1024):
            digest.update(block)
            dest.write(block)
    sha = digest.hexdigest()
    if not isinstance(binding.get('sha256'), str) or binding['sha256'].lower() != sha:
        raise ValueError('SDL binding sha256 mismatch')
    return sha


def sdl_rows(path, pid, hz, lower, upper, lives, skipped):
    with path.open(encoding='utf-8-sig', newline='') as stream:
        rows = csv.reader(stream, strict=True)
        if next(rows, None) != SDL_HEADER:
            raise ValueError('unexpected SDL CSV header')
        for row in rows:
            if len(row) != 6 or row[5] not in SDL_KINDS or not all(
                    v.isascii() and v.isdecimal() for v in row[:5]):
                raise ValueError(f'invalid SDL row {rows.line_num}')
            a, b, frequency, owner, tid = map(int, row[:5])
            if (owner != pid or frequency != hz or not 0 < tid < 0xffffffff
                    or not 0 < a <= b < 2**63):
                raise ValueError(f'SDL identity or timestamp mismatch at {rows.line_num}')
            if a < lower or b > upper:
                skipped['before' if b < lower else 'after' if a > upper else 'crossing'] += 1
                continue
            if not any(x <= a <= b < y for x, y in lives.get(tid, ())):
                raise ValueError(f'SDL thread lifetime mismatch at {rows.line_num}')
            yield row[5], a, b, tid


def convert(raw, stream, pid, lower=0, upper=0, capture=None, sdl=None, clock=None,
            sdl_sha256=None):
    """Read private decoder records. Never extend the last scheduler state."""
    fields = next(raw, '').strip().split(',')
    if fields[0] != 'H':
        raise ValueError('missing ETL header')
    hz, boot, start, end, flags, lost, buffers = map(int, fields[1:])
    if flags != 1 or hz <= 0 or not 0 < boot < start < end or min(lost, buffers) < 0:
        raise ValueError('invalid ETL clock, loss or time range')
    boot_id = None
    if capture is not None:
        boot_id = str(uuid.UUID(capture['host_boot_id']))
        if (not uuid.UUID(boot_id).int or capture['pid'] != pid or capture['qpc_hz'] != hz
                or not capture['instance'] or capture['start']['code'] != 0 or capture['stop']['code'] != 0
                or capture['created_filetime'] <= 0 or capture['created_filetime'] > start
                or not capture['before_filetime'] <= start < end <= capture['after_filetime']
                or not 0 < capture['before_qpc'] < capture['after_qpc']):
            raise ValueError('capture and ETL identity mismatch')
    if clock is not None:
        if not boot_id or not isinstance(clock, dict):
            raise ValueError('clock needs a capture with a known boot UUID')
        host_counter = clock.get('host_counter')
        if (not isinstance(host_counter, dict) or host_counter.get('kind') != 'qpc' or
                host_counter.get('boot_id') != boot_id or
                host_counter.get('frequency_hz') != hz):
            raise ValueError('capture and clock host_boot_id UUID or QPC mismatch')
    counts = Counter()
    states, previous, active = {}, {}, {}
    lives = defaultdict(list)
    process_start = process_end = trailer = None
    missing = set()
    if not boot_id:
        missing.add('host_boot_id')
    if lost or buffers:
        missing.add('trace_loss')

    def emit(kind, a, b, tid, owner=pid, **extra):
        if not 0 < a <= b or not 0 < tid < 0xffffffff or not 0 < owner < 0xffffffff:
            raise ValueError('invalid event identity or timestamp')
        row = dict(kind=kind, qpc_begin=a, qpc_end=b, qpc_hz=hz, pid=owner,
                   tid=tid, host_boot_id=extra.pop('host_boot_id', boot_id), **extra)
        stream.write(json.dumps(row, separators=(',', ':')) + '\n')
        counts[kind] += 1

    last = 0
    for line in raw:
        tag, *items = line.strip().split(',')
        values = list(map(int, items))
        if trailer:
            raise ValueError('trailing decoder data')
        if tag == 'Z':
            if len(values) != 4:
                raise ValueError('invalid decoder trailer')
            trailer = values
            continue
        t, tid, *data = values
        if t < last or t <= 0:
            raise ValueError('out-of-order QPC')
        last = t
        if tag == 'L':
            op = tid
            if op in (1, 3) and process_start is None and process_end is None:
                process_start = t
            elif op == 4:
                # DCEnd is a rundown snapshot, not process termination.
                continue
            elif op == 2 and process_end is None:
                process_end = t
            else:
                raise ValueError('ambiguous or reused PID')
        elif tag == 'T':
            if tid in active:
                raise ValueError('ambiguous thread lifetime')
            active[tid] = t
        elif tag == 'E':
            lives[tid].append((active.pop(tid), t))
            states.pop(tid, None)
            previous.pop(tid, None)
        elif tag == 'D':
            if data[0] == pid:
                raise ValueError('DWM point has target PID')
            emit('dwm', t, t, tid, data[0], event_id=15, scope='desktop')
        elif tag == 'U':
            previous.pop(tid, None)
            missing.add('present_identity_or_schema')
        elif tid not in active or (process_end and t > process_end):
            raise ValueError('event outside target lifetime')
        elif tag == 'P':
            context, window, status = data
            details = dict(context=context, window=window, event_id=184, return_status=status)
            emit('present', t, t, tid, **details)
            prior = previous.pop(tid, None)
            if status or not window or not context:
                missing.add('present_stream')
                continue
            if prior and prior[1:] == (context, window) and t > prior[0] and not (lost or buffers):
                emit('present_gap', prior[0], t, tid, **details)
            previous[tid] = (t, context, window)
        elif tag in ('I', 'O', 'R'):
            # CSwitch.NewThreadId, CSwitch.OldThreadState, ReadyThread.TThreadId.
            # Preserve intermediate states separately, as in the R3 analysis.
            prior = states.get(tid)
            if prior and t > prior[0] and not (lost or buffers):
                emit(prior[1], prior[0], t, tid, **prior[2])
            if tag == 'O':
                state, reason = data
                states[tid] = t, STATES.get(state, 'unknown'), dict(old_state=state, wait_reason=reason)
            else:
                states[tid] = t, ('running' if tag == 'I' else 'ready'), {}
        else:
            raise ValueError('unknown decoder record')
    if not trailer:
        raise ValueError('missing decoder trailer')
    first, final, runtime_lost, bounded = trailer
    if not 0 < first <= final or last > final or (bounded and not upper):
        raise ValueError('invalid trace bounds')
    if capture:
        if not capture['before_qpc'] <= first <= final <= capture['after_qpc']:
            raise ValueError('ETL outside capture QPC')
        if not lower and not upper and final - first < capture['duration_seconds'] * hz:
            missing.add('short_trace')
    if runtime_lost:
        missing.add('trace_loss')
    if not process_start:
        missing.add('process_start')
    if capture and process_end:
        missing.add('process_exited')
    for tid, t in active.items():
        lives[tid].append((t, final + 1))
    skipped = Counter()
    association = 'unknown'
    if sdl and 'trace_loss' not in missing:
        if sdl_sha256 and boot_id:
            association = 'bound'
        for kind, a, b, tid in sdl_rows(sdl, pid, hz, max(lower, first), final, lives, skipped):
            emit(kind, a, b, tid, source='sdl_csv', identity=association,
                 host_boot_id=boot_id if association == 'bound' else None)
    missing.update(k for k in ('present_gap', 'ready', 'running', 'waiting', 'dwm', *SDL_KINDS)
                   if not counts[k])
    return dict(pid=pid, host_boot_id=boot_id, qpc_hz=hz, boot_filetime=boot,
                start_filetime=start, end_filetime=end, first_qpc=first, last_qpc=final,
                process_start_qpc=process_start, process_end_qpc=process_end,
                events_lost=lost, buffers_lost=buffers, consumer_lost=runtime_lost,
                bounded=bool(bounded), counts=dict(counts), unknown=sorted(missing),
                scanout='unknown', sdl_association=association, sdl_sha256=sdl_sha256,
                sdl_outside_range=sum(skipped.values()), sdl_skipped=dict(skipped))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--etl', type=Path, required=True)
    parser.add_argument('--pid', type=int, required=True)
    parser.add_argument('--tid', type=int, default=0)
    parser.add_argument('--begin-qpc', type=int, default=0)
    parser.add_argument('--end-qpc', type=int, default=0)
    parser.add_argument('--capture', type=Path, help='live etw-capture.json')
    parser.add_argument('--clock', type=Path, help='stage2-clock JSON with host_counter')
    parser.add_argument('--sdl-csv', type=Path)
    parser.add_argument('--sdl-binding', type=Path, help='same-run SDL CSV binding JSON')
    parser.add_argument('--output', required=True, type=Path)
    args = parser.parse_args()
    if args.sdl_binding and not (args.capture and args.sdl_csv):
        parser.error('--sdl-binding requires --capture and --sdl-csv')
    if not (0 < args.pid < 0xffffffff and 0 <= args.tid < 0xffffffff and
            0 <= args.begin_qpc < (args.end_qpc or 2**63) <= 2**63):
        parser.error('invalid PID, TID or bounds')
    try:
        output = args.output.absolute()
        evidence = output.with_name('etw-evidence.json')
        if output == evidence or output.exists() or evidence.exists():
            raise FileExistsError('output or evidence already exists')
        capture = None
        clock = None
        if args.capture:
            capture = read_record(args.capture)
            if not args.etl.samefile(capture['etl']) or args.etl.stat().st_size != capture['bytes']:
                raise ValueError('ETL path or size mismatch')
        if args.clock:
            clock = read_record(args.clock)
        output.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=output.parent) as temp:
            work = Path(temp)
            sdl, sha = args.sdl_csv, None
            if args.sdl_binding:
                sdl = work / 'bound.csv'
                sha = bind_sdl(read_record(args.sdl_binding), capture, args.sdl_csv, sdl)
            raw = work / 'records.csv'
            decode(build(work), args.etl, args.pid, args.tid, args.begin_qpc, args.end_qpc, raw)
            pending = work / 'rows.jsonl'
            with raw.open(encoding='ascii') as events, pending.open('x', encoding='utf-8') as rows:
                summary = convert(events, rows, args.pid, args.begin_qpc, args.end_qpc,
                                  capture, sdl, clock, sha)
            summary.update(tid_filter=args.tid or None, begin_qpc=args.begin_qpc or None,
                           end_qpc=args.end_qpc or None, etl=str(args.etl.resolve()))
            status = work / 'summary.json'
            with status.open('x', encoding='utf-8') as f:
                json.dump(summary, f, indent=2)
            # Windows rename fails if the destination already exists.
            incomplete = set(summary['unknown']) - SDL_KINDS
            if 'trace_loss' in incomplete or (capture and incomplete):
                status.rename(evidence)
                parser.exit(2, f'ETW JSONL withheld. See etw-evidence.json for {sorted(incomplete)}\n')
            pending.rename(output)
            status.rename(evidence)
            print(json.dumps(summary))
    except (OSError, ValueError, KeyError, TypeError, csv.Error, subprocess.CalledProcessError) as exc:
        parser.exit(2, f'ETL decode failed: {exc}\n')


if __name__ == '__main__':
    main()
