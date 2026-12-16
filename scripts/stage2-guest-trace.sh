#!/usr/bin/env bash
# Collect only as the invoking user, without changing tracefs or perf policy.
set -eu
export LC_ALL=C
exec python3 -B - "$@" <<'PY'
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import threading
import time
import uuid

CATALOG = {
    'sched': 'sched_switch sched_wakeup sched_wakeup_new sched_migrate_task',
    'drm': 'drm_vblank_event drm_vblank_event_queued drm_vblank_event_delivered',
    'virtio_gpu': 'virtio_gpu_cmd_queue virtio_gpu_cmd_response virtio_gpu_fence_emit virtio_gpu_fence_signaled',
    'irq': 'irq_handler_entry irq_handler_exit softirq_entry softirq_exit softirq_raise',
}
EVENT = re.compile(r'\b([\w]+:[\w]+)\b')
LOSS = re.compile(r'PERF_RECORD_LOST|\b(lost|dropped|overwritten|overrun|throttled)\b', re.I)


def discover(text):
    available = set(EVENT.findall(text))
    groups, missing = {}, []
    for system, names in CATALOG.items():
        wanted = {f'{system}:{name}' for name in names.split()}
        found = available & wanted
        if system in ('virtio_gpu', 'drm'):
            prefixes = ('virtio_gpu:', 'virtio:', 'virtqueue:') if system == 'virtio_gpu' else ('drm:',)
            found.update(e for e in available if e.startswith(prefixes))
        groups['virtio' if system == 'virtio_gpu' else system] = sorted(found)
        missing.extend(sorted(wanted - found))
    return dict(categories=groups, missing=missing,
                missing_categories=[k for k, v in groups.items() if not v],
                selected=sorted(e for group in groups.values() for e in group))


def stop(process):
    try:
        if os.name == 'posix':
            os.killpg(process.pid, signal.SIGKILL)
        else:
            process.kill()
    except ProcessLookupError:
        pass
    process.wait(timeout=3)


def command(argv, timeout, folder, name, markers, samples=None):
    # Stream the potentially very large decoded trace. Keep only event counts
    # and explicit loss markers. Drain stderr too, even after the log cap.
    errors = []
    with (folder/(name+'.log')).open('xb') as log:
        proc = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, start_new_session=(os.name == 'posix'))
        def drain():
            try:
                with proc.stdout as stream:
                    for raw in iter(lambda: stream.readline(65536), b''):
                        line = raw.decode(errors='replace').strip()
                        if LOSS.search(line) and len(markers) < 30:
                            markers.append(line[:500])
                        if samples is not None and line.rstrip(':') in samples:
                            samples[line.rstrip(':')] += 1
                        elif log.tell() < 8*1024*1024:
                            log.write(raw)
                        elif not errors:
                            errors.append('diagnostic output truncated')
            except Exception as error:
                errors.append(str(error))
        reader = threading.Thread(target=drain, daemon=True)
        reader.start()
        end = time.monotonic() + timeout
        try:
            proc.wait(timeout=timeout)
            reader.join(max(0, end - time.monotonic()))
            if reader.is_alive():
                raise subprocess.TimeoutExpired(argv, timeout)
        finally:
            if proc.poll() is None or reader.is_alive():
                stop(proc)
                reader.join(2)
        if errors or proc.returncode:
            raise RuntimeError(f'{name} exit {proc.returncode}, {errors}, see {name}.log')
    return (folder/(name+'.log')).read_text(errors='replace')


def capture(args):
    folder = args.output
    folder.mkdir(mode=0o700, parents=True, exist_ok=False)
    markers, reasons = [], []
    loss = dict(audit_complete=False, markers=markers, status='unknown', losslessness_proven=False)
    result = dict(schema=1, label=args.label, started_ns=time.time_ns(), duration_requested_seconds=args.seconds,
                  identity={}, events=discover(''), loss=loss, acceptance=dict(passed=False, reasons=reasons))
    try:
        perf = shutil.which(args.perf)
        if not perf:
            raise RuntimeError('perf executable unavailable')
        result['perf'] = perf
        result['identity'] = dict(uid=os.geteuid(), boot_id=str(uuid.UUID(
            Path('/proc/sys/kernel/random/boot_id').read_text().strip())))
        listing = command([perf, 'list', 'tracepoint'], 15, folder, 'list', [])
        events = result['events'] = discover(listing)
        selected = events['selected']
        if events['missing_categories']:
            reasons.append('Missing categories: ' + ', '.join(events['missing_categories']))
        if not selected:
            raise RuntimeError('No requested tracepoints available')
        data = folder/'perf.data'
        if os.path.lexists(data):
            raise FileExistsError(data)
        argv = [perf, 'record', '-a', '-e', ','.join(selected), '-o', str(data), '--', 'sleep', str(args.seconds)]
        result['capture'] = dict(command=argv, timeout_seconds=args.seconds+10, start_monotonic_ns=time.monotonic_ns())
        try:
            command(argv, args.seconds+10, folder, 'record', markers)
        finally:
            result['capture']['end_monotonic_ns'] = time.monotonic_ns()
        if not data.is_file() or data.is_symlink() or not data.stat().st_size:
            raise RuntimeError('Missing or empty perf.data')
        evlist = command([perf, 'evlist', '-i', str(data)], 12, folder, 'evlist', markers)
        events['missing_after_record'] = sorted(set(selected) - set(EVENT.findall(evlist)))
        if events['missing_after_record']:
            reasons.append('Recorded event list incomplete')
        counts = events['samples'] = dict.fromkeys(selected, 0)
        command([perf, 'script', '--show-lost-events', '-F', 'event', '-i', str(data)],
                45, folder, 'audit', markers, counts)
        events['empty_categories'] = [k for k, group in events['categories'].items()
                                      if not any(counts[e] for e in group)]
        if events['empty_categories']:
            reasons.append('No samples: ' + ', '.join(events['empty_categories']))
        loss['audit_complete'] = True
    except (Exception, KeyboardInterrupt) as error:
        reasons.append(repr(error))
    if markers:
        loss['status'] = 'observed'
        reasons.append('Loss indicators observed')
    elif loss['audit_complete']:
        loss['status'] = 'none_observed'
    else:
        reasons.append('Loss audit incomplete')
    result['finished_ns'] = time.time_ns()
    result['acceptance']['passed'] = not reasons
    with (folder/'result.json').open('x', encoding='utf-8') as stream:
        json.dump(result, stream, indent=2)
    return result


def main():
    parser = argparse.ArgumentParser(description='Bounded sched, DRM, VirtIO and IRQ trace. No privilege changes.')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--seconds', type=int, default=30)
    parser.add_argument('--label', default='')
    parser.add_argument('--perf', default='perf')
    args = parser.parse_args()
    if not 1 <= args.seconds <= 600:
        parser.error('--seconds must be 1..600')
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    try:
        result = capture(args)
    except OSError as error:
        sys.exit(str(error))
    print(json.dumps(result['acceptance']))
    return 0 if result['acceptance']['passed'] else 1


if __name__ == '__main__':
    sys.exit(main())
PY
