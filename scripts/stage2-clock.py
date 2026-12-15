#!/usr/bin/env python3
"""Bound host/guest clock offset over an already authenticated SSH connection.

Pass the full SSH argv after --. No credentials or host-key policy are changed.
Intervals include network, scheduling and serialization delay; they do not
assume symmetric latency. Collect before, during and after each workload.

Use --rounds N --interval SECONDS for periodic batches on one SSH process and
set --timeout to cover the full collection. Schema 2 adds host_counter metadata
and raw host_counter_before_tick/after_tick. Legacy wall/perf fields remain.
valid means the monotonic exchanges completed. offsets_error or wall_warnings
means the legacy constant UTC-offset view must not be used. Analyze monotonic
exchanges with stage2-clock-correlate.py and an explicit drift assumption.
"""
import argparse
import ctypes
import json
import math
import os
import pathlib
import subprocess
import threading
import time
import uuid


REMOTE = "python3 -u -c 'import json,time,pathlib; print(json.dumps(dict(boot_id=pathlib.Path(\"/proc/sys/kernel/random/boot_id\").read_text().strip())),flush=True); exec(\"for line in __import__(\\\"sys\\\").stdin:\\n print(json.dumps(dict(unix_ns=time.time_ns(),monotonic_ns=time.monotonic_ns())),flush=True)\")'"


def host_clock():
    if os.name != 'nt':
        return time.time_ns, max(1, int(time.get_clock_info('time').resolution*1e9))
    precise = ctypes.WinDLL('kernel32').GetSystemTimePreciseAsFileTime
    precise.argtypes = [ctypes.POINTER(ctypes.c_uint64)]
    precise.restype = None
    def now():
        value = ctypes.c_uint64()
        precise(ctypes.byref(value))
        return (value.value-116444736000000000)*100
    # Conservative floor; exchange bounds also contain call and transport delay.
    return now, 100_000


def bounds(samples):
    if not samples:
        raise ValueError('no clock samples')
    result = {}
    for clock in ('unix_ns', 'monotonic_ns'):
        lower = max(s['host_before_ns'] - s['guest'][clock] - s.get('host_clock_error_ns', 0) for s in samples)
        upper = min(s['host_after_ns'] - s['guest'][clock] + s.get('host_clock_error_ns', 0) for s in samples)
        if lower > upper:
            raise ValueError('clock step/drift or inconsistent samples; no shared offset interval')
        result[clock] = dict(lower_ns=lower, upper_ns=upper, midpoint_ns=(lower+upper)//2,
                             uncertainty_ns=(upper-lower+1)//2)
    return result


def counter_clock():
    """Return raw counter, frequency and a boot identity shared across processes."""
    if os.name != 'nt':
        boot = pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip()
        return time.perf_counter_ns, dict(kind='monotonic', frequency_hz=1_000_000_000,
                                          boot_id=boot, host=os.uname().nodename)
    kernel = ctypes.WinDLL('kernel32', use_last_error=True)
    query = kernel.QueryPerformanceCounter
    frequency = kernel.QueryPerformanceFrequency
    for function in (query, frequency):
        function.argtypes = [ctypes.POINTER(ctypes.c_int64)]
        function.restype = ctypes.c_int
    value = ctypes.c_int64()
    if not frequency(ctypes.byref(value)) or value.value <= 0:
        raise ctypes.WinError(ctypes.get_last_error())
    hz = value.value

    class BootEnvironment(ctypes.Structure):
        _fields_ = [('identifier', ctypes.c_ubyte * 16), ('firmware_type', ctypes.c_uint32),
                    ('boot_flags', ctypes.c_uint64)]

    boot = BootEnvironment()
    query_boot = ctypes.WinDLL('ntdll').NtQuerySystemInformation
    query_boot.argtypes = [ctypes.c_uint32, ctypes.c_void_p, ctypes.c_uint32,
                           ctypes.POINTER(ctypes.c_uint32)]
    query_boot.restype = ctypes.c_int32
    # SystemBootEnvironmentInformation is read-only and needs no token adjustment.
    status = query_boot(90, ctypes.byref(boot), ctypes.sizeof(boot), None)
    if status < 0:
        raise OSError(f'cannot identify QPC boot epoch (NTSTATUS {status & 0xffffffff:#x})')

    def now():
        ticks = ctypes.c_int64()
        if not query(ctypes.byref(ticks)):
            raise ctypes.WinError(ctypes.get_last_error())
        return ticks.value

    return now, dict(kind='qpc', frequency_hz=hz,
                     boot_id=str(uuid.UUID(bytes_le=bytes(boot.identifier))),
                     host=os.environ.get('COMPUTERNAME', ''))


def collect(ssh, output, count, timeout=30, *, rounds=1, interval=0):
    if count < 1 or rounds < 1 or not math.isfinite(interval) or not math.isfinite(timeout) or interval < 0 or timeout <= 0:
        raise ValueError('positive count, rounds and timeout, nonnegative interval required')
    output.parent.mkdir(parents=True, exist_ok=True)
    # Reserve output before starting the client. Existing evidence is immutable.
    with output.open('x', encoding='utf-8') as out:
        p = subprocess.Popen(ssh+[REMOTE], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                             stderr=None, text=True, bufsize=1)
        samples = []
        expired = threading.Event()
        def deadline():
            expired.set()
            if p.poll() is None:
                p.terminate()
        timer = threading.Timer(timeout, deadline)
        timer.daemon = True
        timer.start()
        evidence = dict(schema=2, samples=samples, wall_warnings=[],
            limitation='exchange bounds at sampled instants; continuous correlation requires an explicit drift bound; no physical latency')
        try:
            now, resolution = host_clock()
            counter, counter_info = counter_clock()
            evidence['host_counter'] = counter_info
            boot = json.loads(p.stdout.readline())
            evidence['boot_id'] = boot['boot_id']
            for batch in range(rounds):
                if batch and expired.wait(interval):
                    raise TimeoutError('SSH clock probe total deadline expired')
                for _ in range(count):
                    wall_begin_tick = counter()
                    before_wall = now()
                    wall_end_tick = counter()
                    before = time.perf_counter_ns()
                    tick_before = counter()
                    p.stdin.write('sample\n'); p.stdin.flush()
                    row = json.loads(p.stdout.readline())
                    tick_after = counter()
                    after = time.perf_counter_ns()
                    after_wall = now()
                    wall_after_tick = counter()
                    if tick_after < tick_before:
                        raise ValueError('host counter regressed')
                    hz = counter_info['frequency_hz']
                    duration = (tick_after-tick_before)*1_000_000_000//hz
                    wall_duration = (wall_after_tick-wall_begin_tick)*1_000_000_000//hz
                    wall_slack = (wall_after_tick-tick_after+wall_end_tick-wall_begin_tick)*1_000_000_000//hz
                    if abs(after_wall-before_wall-wall_duration) > 5_000_000+2*resolution+wall_slack:
                        evidence['wall_warnings'].append(dict(sample_index=len(samples),
                                                              reason='host wall clock discontinuity during exchange'))
                    samples.append(dict(host_before_ns=before_wall, host_after_ns=before_wall+duration,
                                        host_perf_before_ns=before, host_perf_after_ns=after,
                                        host_counter_before_tick=tick_before,
                                        host_counter_after_tick=tick_after,
                                        host_wall_before_tick=wall_begin_tick,
                                        host_wall_before_end_tick=wall_end_tick,
                                        host_wall_after_tick=wall_after_tick,
                                        host_wall_after_ns=after_wall, batch=batch, guest=row,
                                        host_clock_error_ns=resolution+1+(tick_before-wall_begin_tick)*1_000_000_000//hz))
            p.stdin.close()
            if p.wait(timeout=10):
                raise RuntimeError('SSH clock probe failed')
            if expired.is_set():
                raise TimeoutError('SSH clock probe total deadline expired')
            # A wall step invalidates the legacy constant-offset view, while
            # raw monotonic exchanges remain useful. Preserve both outcomes.
            try:
                if evidence['wall_warnings']:
                    raise ValueError('host wall clock discontinuity during exchange')
                evidence['offsets'] = bounds(samples)
            except ValueError as error:
                evidence['offsets_error'] = str(error)
            evidence['valid'] = True
        except Exception as error:
            evidence.update(valid=False, error='SSH clock probe total deadline expired' if expired.is_set() else str(error))
            if expired.is_set():
                raise TimeoutError(evidence['error']) from error
            raise
        finally:
            timer.cancel()
            json.dump(evidence, out, indent=2)
            if p.poll() is None:
                p.terminate(); p.wait(timeout=10)
            for stream in (p.stdin,p.stdout):
                if stream is not None:
                    stream.close()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=pathlib.Path, required=True)
    parser.add_argument('--samples', type=int, choices=range(3, 51), default=12)
    parser.add_argument('--timeout', type=int, default=30, help='total deadline including periodic waits')
    parser.add_argument('--rounds', type=int, default=1, help='batches over one authenticated SSH process')
    parser.add_argument('--interval', type=float, default=0, help='seconds between batches')
    parser.add_argument('ssh', nargs=argparse.REMAINDER)
    args = parser.parse_args()
    ssh = args.ssh[1:] if args.ssh[:1] == ['--'] else args.ssh
    if not ssh:
        parser.error('full SSH command required after --')
    collect(ssh, args.output, args.samples, args.timeout, rounds=args.rounds, interval=args.interval)
