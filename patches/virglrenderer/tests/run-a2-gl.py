"""Run the native dispatch fixture in two child processes and audit both P2 files."""
import argparse
from collections import defaultdict, namedtuple
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess

HEADER = struct.Struct('<8sIIQQQQQQ')
RECORD = struct.Struct('<QQQQQQIIIIQQ')
Record = namedtuple('Record', 'seq begin end ctx fence op tid event reason flags a b')
COMPLETE, MULTISAMPLE = 0x8CD5, 0x8D56


def require(condition, detail):
    if not condition:
        raise ValueError(detail)


def audit(raw):
    magic, version, size, freq, pid, capacity, reserved, dropped, saved = HEADER.unpack_from(raw)
    require((magic, version, size) == (b'RMP2TRC1', 1, RECORD.size), 'wrong trace ABI')
    require(freq and pid and saved == reserved <= capacity and not dropped and
            len(raw) == HEADER.size + size * saved, 'partial trace')
    ops = defaultdict(list)
    for index, fields in enumerate(RECORD.iter_unpack(raw[HEADER.size:])):
        r = Record(*fields)
        require(r.seq == index and r.ctx == 9 and r.end >= r.begin > 0, r)
        ops[r.op].append(r)
    require(list(ops) == list(range(1, 270)), 'missing or unexpected operation')
    # First ten cases in xrgb-a2-dispatch.h, then 258 hits and an ordinary RGBA copy.
    failures = {1: 1001, 2: 1002, 3: 1001, 4: 1002, 5: 1033, 6: 1101,
                8: 1105, 9: 1105, 269: 1001}
    for op, rows in ops.items():
        result = failures.get(op, 0)
        path = 2 if op == 269 else 3 if result else 1
        static = 1009 if path == 2 else 1033 if op in (3, 4, 5) else 0
        expected = [(6, static, int(result not in (1001, 1002)))]
        if result in (0, 1105):
            expected.append((7, result, int(not result)))
            status = {8: (MULTISAMPLE, 0), 9: (COMPLETE, MULTISAMPLE)}
            require((rows[1].a, rows[1].b) == status.get(op, (COMPLETE, COMPLETE)), rows[1])
        expected.append((2, result, int(not result)))
        if path == 2:
            expected.extend([(3, 0, 1), (4, 0, 0)])
        if path == 3:
            sync = [(event, 0, 0) for event in (10, 11, 12, 13)]
            expected.extend([(3, 2001, 0), *sync, (5, 0, 0), *sync])
            targets = [r.a for r in rows if r.event == 11]
            require(len(set(targets)) == 2 and all(targets), (op, targets))
            for j, r in enumerate(rows):
                if r.event == 10:
                    group = rows[j:j+4]
                    require(len(group) == 4 and r.a and r.a == group[2].a == group[3].a
                            and all(a.end <= b.begin for a, b in zip(group, group[1:])), group)
        expected.append((1, 0, path))
        require([(r.event, r.reason, r.flags) for r in rows] == expected, (op, rows))
        total = rows[-1]
        require(all(r.tid == total.tid and total.begin <= r.begin <= r.end <= total.end
                    for r in rows), (op, 'operation bounds'))
    return dict(records=saved, dropped=dropped, operations=len(ops),
                paths={name: sum(rows[-1].flags == i for rows in ops.values())
                       for i, name in enumerate(('xrgb', 'ordinary_fbo', 'fallback'), 1)},
                sync_deletes=sum(r.event == 13 for rows in ops.values() for r in rows))


def run(exe, output):
    output.mkdir(parents=True, exist_ok=False)
    report = {'exe_sha256': hashlib.sha256(exe.read_bytes()).hexdigest()}
    for mode, args in [('all-index', []), ('index0', ['--index0-only'])]:
        trace = output / f'{mode}.bin'
        env = dict(os.environ, REIMS_P2_TRACE=str(trace), REIMS_P2_TRACE_RECORDS='4096')
        proc = subprocess.run([exe, *args], cwd=output, env=env, stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, timeout=120)
        (output / f'{mode}.log').write_bytes(proc.stdout)
        proc.check_returncode()
        log = proc.stdout.decode('utf-8')
        require(f'cases=524 failures=0 scissor={mode} ' in log and
                log.count('REIMS_XRGB_BLIT v=1 hit') == 1 and 'teardown passed' in log, log)
        raw = trace.read_bytes()
        report[mode] = dict(audit(raw), trace_sha256=hashlib.sha256(raw).hexdigest(),
                            exit=proc.returncode, log=log.splitlines())
    summary = json.dumps(report, indent=2)
    (output / 'results.json').write_text(summary + '\n', encoding='utf-8')
    print(summary)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('exe', type=Path)
    parser.add_argument('output', type=Path)
    args = parser.parse_args()
    run(args.exe.resolve(), args.output.resolve())
