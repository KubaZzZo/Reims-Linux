#!/usr/bin/env python3
"""Bound host/guest clock offset over an already authenticated SSH connection.

Pass the full SSH argv after --. No credentials or host-key policy are changed.
Intervals include network, scheduling and serialization delay; they do not
assume symmetric latency. Collect before and after each workload, on one boot.
"""
import argparse
import ctypes
import json
import os
import pathlib
import subprocess
import threading
import time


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


def collect(ssh, output, count, timeout=30):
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
        evidence = dict(schema=1, samples=samples,
            limitation='offset bounds at collection only; bracket workload to detect drift; no physical latency')
        try:
            now, resolution = host_clock()
            boot = json.loads(p.stdout.readline())
            evidence['boot_id'] = boot['boot_id']
            for _ in range(count):
                before_wall, before = now(), time.perf_counter_ns()
                p.stdin.write('sample\n'); p.stdin.flush()
                row = json.loads(p.stdout.readline())
                after, after_wall = time.perf_counter_ns(), now()
                # Map the exchange to host UTC using its monotonic duration.
                # Reject wall steps instead of silently aligning unrelated times.
                if abs((after_wall-before_wall)-(after-before)) > 5_000_000:
                    raise ValueError('host wall clock stepped during exchange')
                samples.append(dict(host_before_ns=before_wall, host_after_ns=before_wall+after-before,
                                    host_perf_before_ns=before, host_perf_after_ns=after, guest=row,
                                    host_clock_error_ns=resolution))
            p.stdin.close()
            if p.wait(timeout=10):
                raise RuntimeError('SSH clock probe failed')
            evidence['offsets'] = bounds(samples)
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
    parser.add_argument('--timeout', type=int, choices=range(1,121), default=30)
    parser.add_argument('ssh', nargs=argparse.REMAINDER)
    args = parser.parse_args()
    ssh = args.ssh[1:] if args.ssh[:1] == ['--'] else args.ssh
    if not ssh:
        parser.error('full SSH command required after --')
    collect(ssh, args.output, args.samples, args.timeout)
