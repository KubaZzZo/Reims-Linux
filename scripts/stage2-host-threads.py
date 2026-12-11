"""Read-only Windows QEMU thread/time/affinity sampler; no suspend or tuning."""
import argparse
import ctypes as c
from ctypes import wintypes as w
import json
import pathlib
import time


class ThreadEntry(c.Structure):
    _fields_ = [("size", w.DWORD), ("usage", w.DWORD), ("tid", w.DWORD),
                ("pid", w.DWORD), ("priority", w.LONG), ("delta", w.LONG), ("flags", w.DWORD)]


class GroupAffinity(c.Structure):
    _fields_ = [("mask", c.c_size_t), ("group", w.WORD), ("reserved", w.WORD * 3)]


def filetime(value):
    return value.dwHighDateTime << 32 | value.dwLowDateTime


def sample(pid, output, seconds, interval):
    k = c.WinDLL("kernel32", use_last_error=True)
    signatures = {
        "OpenProcess": ([w.DWORD, w.BOOL, w.DWORD], w.HANDLE),
        "OpenThread": ([w.DWORD, w.BOOL, w.DWORD], w.HANDLE),
        "CloseHandle": ([w.HANDLE], w.BOOL),
        "CreateToolhelp32Snapshot": ([w.DWORD, w.DWORD], w.HANDLE),
        "Thread32First": ([w.HANDLE, c.POINTER(ThreadEntry)], w.BOOL),
        "Thread32Next": ([w.HANDLE, c.POINTER(ThreadEntry)], w.BOOL),
        "GetThreadTimes": ([w.HANDLE] + [c.POINTER(w.FILETIME)] * 4, w.BOOL),
        "GetProcessTimes": ([w.HANDLE] + [c.POINTER(w.FILETIME)] * 4, w.BOOL),
        "GetThreadDescription": ([w.HANDLE, c.POINTER(w.LPWSTR)], w.LONG),
        "GetThreadGroupAffinity": ([w.HANDLE, c.POINTER(GroupAffinity)], w.BOOL),
        "LocalFree": ([w.HANDLE], w.HANDLE),
        "QueryFullProcessImageNameW": ([w.HANDLE, w.DWORD, w.LPWSTR, c.POINTER(w.DWORD)], w.BOOL),
        "GetExitCodeProcess": ([w.HANDLE, c.POINTER(w.DWORD)], w.BOOL),
        "GetSystemCpuSetInformation": ([c.c_void_p, w.DWORD, c.POINTER(w.DWORD), w.HANDLE, w.DWORD], w.BOOL),
    }
    for name, (args, result) in signatures.items():
        getattr(k, name).argtypes, getattr(k, name).restype = args, result
    required = w.DWORD()
    k.GetSystemCpuSetInformation(None, 0, c.byref(required), None, 0)
    topology = []
    if required.value:
        data = c.create_string_buffer(required.value)
        if k.GetSystemCpuSetInformation(data, required, c.byref(required), None, 0):
            import struct
            offset = 0
            while offset + 8 <= required.value:
                size, kind = struct.unpack_from("<II", data.raw, offset)
                if size < 8 or offset + size > required.value:
                    raise RuntimeError("invalid CPU set information")
                if kind == 0 and size >= 24:
                    cpu_id, group, logical, core, llc, numa, efficiency, flags = struct.unpack_from("<IH6B", data.raw, offset + 8)
                    topology.append(dict(cpu_id=cpu_id, group=group, logical=logical, core=core,
                                         llc=llc, numa=numa, efficiency=efficiency, flags=flags))
                offset += size

    def times(handle, api):
        values = [w.FILETIME() for _ in range(4)]
        if not api(handle, *[c.byref(x) for x in values]):
            raise c.WinError(c.get_last_error())
        return dict(created_100ns=filetime(values[0]), kernel_100ns=filetime(values[2]), user_100ns=filetime(values[3]))

    process = k.OpenProcess(0x1000, False, pid)
    if not process:
        raise c.WinError(c.get_last_error())
    try:
        image, length = c.create_unicode_buffer(32768), w.DWORD(32768)
        if not k.QueryFullProcessImageNameW(process, 0, image, c.byref(length)):
            raise c.WinError(c.get_last_error())
        if pathlib.Path(image.value).name.lower() not in ("qemu-system-x86_64.exe", "qemu-system-x86_64w.exe"):
            raise RuntimeError("specified process is not QEMU")
        identity = times(process, k.GetProcessTimes)["created_100ns"]
        deadline = time.perf_counter() + seconds
        with output.open("x", encoding="utf-8") as out:
            while time.perf_counter() < deadline:
                exit_code = w.DWORD()
                if not k.GetExitCodeProcess(process, c.byref(exit_code)) or exit_code.value != 259:
                    break
                row = dict(unix_ns=time.time_ns(), monotonic_ns=time.perf_counter_ns(), pid=pid,
                           executable=image.value, process=times(process, k.GetProcessTimes), topology=topology, threads=[])
                if row["process"]["created_100ns"] != identity:
                    raise RuntimeError("process identity changed")
                snapshot = k.CreateToolhelp32Snapshot(4, 0)
                if snapshot == c.c_void_p(-1).value:
                    raise c.WinError(c.get_last_error())
                try:
                    entry = ThreadEntry(size=c.sizeof(ThreadEntry))
                    exists = k.Thread32First(snapshot, c.byref(entry))
                    while exists:
                        if entry.pid == pid:
                            handle = k.OpenThread(0x40 | 0x800, False, entry.tid)
                            thread = dict(tid=entry.tid, priority=entry.priority)
                            if handle:
                                try:
                                    thread.update(times(handle, k.GetThreadTimes))
                                    name = w.LPWSTR()
                                    if k.GetThreadDescription(handle, c.byref(name)) == 0:
                                        thread["name"] = name.value
                                        k.LocalFree(c.cast(name, w.HANDLE))
                                    affinity = GroupAffinity()
                                    if k.GetThreadGroupAffinity(handle, c.byref(affinity)):
                                        thread.update(group=affinity.group, affinity_mask=affinity.mask)
                                    else:
                                        thread["affinity_error"] = c.get_last_error()
                                finally:
                                    k.CloseHandle(handle)
                            else:
                                thread["open_error"] = c.get_last_error()
                            row["threads"].append(thread)
                        exists = k.Thread32Next(snapshot, c.byref(entry))
                finally:
                    k.CloseHandle(snapshot)
                out.write(json.dumps(row) + "\n")
                out.flush()
                time.sleep(interval)
    finally:
        k.CloseHandle(process)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pid", type=int, required=True)
    parser.add_argument("--output", type=pathlib.Path, required=True)
    parser.add_argument("--seconds", type=int, default=30, choices=range(1, 1801))
    parser.add_argument("--interval", type=float, default=.1)
    args = parser.parse_args()
    if not .02 <= args.interval <= 5:
        parser.error("interval must be 0.02–5 seconds")
    sample(args.pid, args.output, args.seconds, args.interval)
