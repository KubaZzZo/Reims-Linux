#!/usr/bin/env python3
"""Inspect or temporarily repair a Venus blob BAR / UC MTRR conflict in a guest.

Only for an isolated x86 QEMU/WHPX Linux guest with a verified virtio GPU
shared-memory capability. This never edits host registers, boot configuration
or system files. `run` restores the original MTRRs in finally; no resident agent.
Use --output to retain the before/plan/applied/restored evidence and command log.
"""
import argparse
from contextlib import contextmanager
import fcntl
import json
import os
import pathlib
import re
import signal
import subprocess


def ranges(start, end):
    """Cover [start, end) with aligned power-of-two MTRR ranges."""
    result = []
    while start < end:
        size = min(start & -start if start else 1 << (end.bit_length() - 1),
                   1 << ((end - start).bit_length() - 1))
        result.append((start, size))
        start += size
    return result


def parse_mtrr(text):
    result = []
    pattern = r"reg(\d+): base=(0x[0-9a-f]+).*size=\s*(\d+)([KMG])B, count=(\d+): (\S+)"
    for line in text.splitlines():
        m = re.fullmatch(pattern, line.strip())
        if not m:
            raise ValueError("unrecognized MTRR entry: " + line)
        index, base, size, unit, count, kind = m.groups()
        result.append(dict(index=int(index), base=int(base, 16),
                           size=int(size) << {"K": 10, "M": 20, "G": 30}[unit],
                           count=int(count), kind=kind))
    return result


def shared_bar(device):
    if (device / "vendor").read_text().strip() != "0x1af4" or (device / "device").read_text().strip() != "0x1050":
        raise ValueError("expected modern virtio GPU 1af4:1050")
    config = (device / "config").read_bytes()
    if len(config) < 256:
        raise ValueError("PCI config requires root read access")
    # Walk conventional capabilities; type 8 is virtio shared memory. Check
    # the BAR, offset and length from the capability rather than guessing BAR4.
    pos, seen, caps = config[0x34], set(), []
    while pos:
        if pos in seen or pos < 0x40 or pos + 4 > 256:
            raise ValueError("invalid PCI capability list")
        seen.add(pos)
        ident, nxt, length, kind = config[pos:pos + 4]
        if ident == 9 and kind == 8:
            if length != 24 or pos + length > 256:
                raise ValueError("unexpected shared-memory capability")
            bar = config[pos + 4]
            offset = int.from_bytes(config[pos + 8:pos + 12], "little") | int.from_bytes(config[pos + 16:pos + 20], "little") << 32
            size = int.from_bytes(config[pos + 12:pos + 16], "little") | int.from_bytes(config[pos + 20:pos + 24], "little") << 32
            caps.append((bar, offset, size))
        pos = nxt
    if len(caps) != 1:
        raise ValueError("expected exactly one GPU shared-memory capability")
    bar, offset, size = caps[0]
    if bar > 5 or offset != 0:
        raise ValueError("only whole shared-memory BARs are supported")
    start, end, flags = [int(s, 16) for s in (device / "resource").read_text().splitlines()[bar].split()]
    if not flags & 0x200 or not flags & 0x2000 or end + 1 - start != size or size < 256 << 20:
        raise ValueError("shared-memory BAR must be prefetchable memory >=256 MiB")
    return start, size, bar


def plan(entries, base, size):
    end = base + size
    overlaps = [e for e in entries if e["base"] < end and base < e["base"] + e["size"]]
    if len(overlaps) != 1:
        raise ValueError("requires exactly one covering MTRR, no overlaps")
    old = overlaps[0]
    if old["kind"] != "uncachable" or old["count"] != 1 or old["base"] > base or old["base"] + old["size"] < end:
        raise ValueError("requires one exclusively owned covering UC MTRR")
    replacements = ranges(old["base"], base) + ranges(end, old["base"] + old["size"])
    # x86 architectural minimum is 8 variable MTRRs; don't assume more slots.
    if any(e["index"] >= 8 for e in entries) or len(entries) - 1 + len(replacements) > 8:
        raise ValueError("insufficient conservatively available MTRR slots")
    return old, replacements


def write_mtrr(path, command):
    with path.open("w") as stream:
        stream.write(command + "\n")


def semantic(entries):
    return sorted((e["base"], e["size"], e["kind"], e["count"]) for e in entries)


@contextmanager
def repair(path, before, old, replacements, record):
    added = []
    removed = False
    try:
        # Linux merges same-type contained ranges into the covering entry and
        # increments its reference count. Remove that entry before splitting.
        # Run only in the isolated test guest. Existing MMIO PTEs retain UC-.
        write_mtrr(path, f"disable={old['index']}")
        removed = True
        for base, size in replacements:
            write_mtrr(path, f"base={base:#x} size={size:#x} type=uncachable")
            added.append((base, size))
        applied = parse_mtrr(path.read_text())
        expected = [e for e in before if e != old] + [dict(base=b, size=s, kind="uncachable", count=1) for b, s in replacements]
        if semantic(applied) != semantic(expected):
            raise RuntimeError("applied MTRR layout mismatch")
        record("applied", path.read_text())
        yield
    finally:
        for base, size in reversed(added):
            current = parse_mtrr(path.read_text())
            match = [e for e in current if (e["base"], e["size"], e["kind"], e["count"]) == (base, size, "uncachable", 1)]
            if len(match) != 1:
                raise RuntimeError("cannot identify a temporary MTRR for rollback")
            write_mtrr(path, f"disable={match[0]['index']}")
        if removed:
            write_mtrr(path, f"base={old['base']:#x} size={old['size']:#x} type=uncachable")
        restored = path.read_text()
        record("restored", restored)
        if semantic(parse_mtrr(restored)) != semantic(before):
            raise RuntimeError("original MTRR layout was not restored")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["inspect", "run"])
    parser.add_argument("--device", default="0000:00:02.0")
    parser.add_argument("--output", type=pathlib.Path, required=True)
    import sys
    arguments = sys.argv[1:]
    separator = arguments.index("--") if "--" in arguments else len(arguments)
    args = parser.parse_args(arguments[:separator])
    if not re.fullmatch(r"[0-9a-f]{4}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]", args.device):
        parser.error("invalid PCI device address")
    command = arguments[separator + 1:]
    if args.action == "run" and not command:
        parser.error("run requires -- command [args]")
    if os.geteuid() != 0:
        parser.error("root inside the verified test guest is required")
    if pathlib.Path('/sys/class/dmi/id/sys_vendor').read_text().strip() != "QEMU":
        parser.error("refusing to change cache attributes outside a QEMU guest")
    args.output.mkdir(parents=True, exist_ok=False)
    def record(name, text):
        (args.output / (name + ".txt")).write_text(text)
    path = pathlib.Path("/proc/mtrr")
    with path.open("r") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        base, size, bar = shared_bar(pathlib.Path("/sys/bus/pci/devices") / args.device)
        text = path.read_text()
        before = parse_mtrr(text)
        old, replacements = plan(before, base, size)
        record("before", text)
        (args.output / "plan.json").write_text(json.dumps(dict(device=args.device, bar=bar, base=base, size=size,
                                                                  old=old, replacements=replacements, command=command), indent=2))
        if args.action == "inspect":
            print((args.output / "plan.json").read_text())
            return 0
        def interrupted(signum, frame):
            raise KeyboardInterrupt(f"received signal {signum}")
        signal.signal(signal.SIGTERM, interrupted)
        with repair(path, before, old, replacements, record):
            with (args.output / "command.log").open("xb") as log:
                result = subprocess.run(command, stdout=log, stderr=subprocess.STDOUT)
            record("exit", str(result.returncode))
        print("Command completed; original guest MTRRs restored; evidence:", args.output)
        return result.returncode


if __name__ == "__main__":
    raise SystemExit(main())
