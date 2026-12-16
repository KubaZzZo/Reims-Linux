#!/usr/bin/env python3
"""Read-only Windows timer, wake, process, window and QPC sampler.

Example:
  python scripts/stage2-timer.py --pid 1234 --seconds 180 \
    --output run/host/timer.jsonl

The target process is opened with query rights only. Each sample records the
system timer resolution and time adjustment, a burst of periodic high-resolution
waitable-timer wakes measured with QPC, the target process creation identity,
and a snapshot of its top-level windows. JSONL rows carry kind, qpc_begin,
qpc_end, qpc_hz, pid, tid and host_boot_id plus sample details. Existing output
files are refused. A final timer_summary row is written only after a complete
run; process identity loss, QPC regression or missing window data cannot pass.

In every row, pid is the observed target process. timer_sample tid is the
collector thread that produced the sample and is also written explicitly as
sampler_tid, alongside sampler_pid. These are never QEMU target TIDs.
"""

from __future__ import annotations

import argparse
import ctypes
from fractions import Fraction
import importlib.util
import json
import math
import os
import pathlib
import sys
import time


sys.dont_write_bytecode = True

DWORD = ctypes.c_uint32
ULONG = ctypes.c_uint32
LONG = ctypes.c_int32
BOOL = ctypes.c_int32
HANDLE = ctypes.c_void_p
HWND = ctypes.c_void_p
HRESULT = ctypes.c_int32
LPWSTR = ctypes.c_wchar_p
LPCWSTR = ctypes.c_wchar_p
LPVOID = ctypes.c_void_p

PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
SYNCHRONIZE = 0x00100000
TIMER_ALL_ACCESS = 0x001F0003
CREATE_WAITABLE_TIMER_HIGH_RESOLUTION = 0x00000002
WAIT_OBJECT_0 = 0
WAIT_TIMEOUT = 0x00000102
WAIT_FAILED = 0xFFFFFFFF
DWMWA_CLOAKED = 14


class FILETIME(ctypes.Structure):
    _fields_ = [('low', ctypes.c_uint32), ('high', ctypes.c_uint32)]


class ProcessIdentityError(RuntimeError):
    pass


def _load_clock_module():
    path = pathlib.Path(__file__).with_name('stage2-clock.py')
    spec = importlib.util.spec_from_file_location('stage2_clock', path)
    if spec is None or spec.loader is None:
        raise ImportError(f'cannot load {path}')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


CLOCK = _load_clock_module()


def strict_int(value, name, minimum=None):
    if type(value) is not int:
        raise ValueError(f'{name} must be an integer')
    if minimum is not None and value < minimum:
        raise ValueError(f'{name} must be >= {minimum}')
    return value


def process_id(value):
    if strict_int(value, 'pid', 1) > 0xffffffff:
        raise ValueError('pid exceeds Windows DWORD range')
    return value


def finite_number(value, name):
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise ValueError(f'{name} must be a finite number')
    number = float(value)
    if not math.isfinite(number):
        raise ValueError(f'{name} must be finite')
    return number


def round_fraction(value):
    if value >= 0:
        return (2 * value.numerator + value.denominator) // (2 * value.denominator)
    positive = -value
    return -((2 * positive.numerator + positive.denominator) // (2 * positive.denominator))


def ceil_fraction(value):
    return -((-value.numerator) // value.denominator)


def nearest_rank(values, fraction):
    if not values:
        return None
    ordered = sorted(values)
    return ordered[max(0, math.ceil(len(ordered) * fraction) - 1)]


def wake_error_stats(errors):
    if not errors:
        return dict(count=0)
    absolute = [abs(value) for value in errors]
    return dict(
        count=len(errors),
        min_ns=min(errors),
        max_ns=max(errors),
        max_abs_ns=max(absolute),
        p50_abs_ns=nearest_rank(absolute, 0.50),
        p95_abs_ns=nearest_rank(absolute, 0.95),
        mean_abs_ns=round_fraction(Fraction(sum(absolute), len(absolute))),
    )


def filetime_value(value):
    return (value.high << 32) | value.low


class LiveWindows:
    """Minimal Win32 backend. All calls are read-only except timer state."""

    def __init__(self, pid):
        if os.name != 'nt' or ctypes.sizeof(ctypes.c_void_p) != 8:
            raise RuntimeError('64-bit Python on Windows is required')
        self.pid = process_id(pid)
        self.process_handle = None
        self.timer_handle = None
        self.kernel32 = ctypes.WinDLL('kernel32', use_last_error=True)
        self.ntdll = ctypes.WinDLL('ntdll', use_last_error=True)
        self.user32 = ctypes.WinDLL('user32', use_last_error=True)
        try:
            self.dwmapi = ctypes.WinDLL('dwmapi', use_last_error=True)
        except OSError:
            self.dwmapi = None
        self._configure_signatures()
        self._qpc, counter_info = CLOCK.counter_clock()
        if counter_info.get('kind') != 'qpc':
            raise RuntimeError('Windows QPC counter identity unavailable')
        self.qpc_hz = strict_int(counter_info['frequency_hz'], 'qpc_hz', 1)
        self.host_boot_id = counter_info['boot_id']
        if not isinstance(self.host_boot_id, str) or not self.host_boot_id:
            raise RuntimeError('Windows host boot identity unavailable')
        self.process_handle = self.kernel32.OpenProcess(
            PROCESS_QUERY_LIMITED_INFORMATION | SYNCHRONIZE, False, self.pid)
        if not self.process_handle:
            raise ctypes.WinError(ctypes.get_last_error())
        try:
            self.initial_created, self.initial_executable = self._process_state()
            self.timer_handle = self.kernel32.CreateWaitableTimerExW(
                None, None, CREATE_WAITABLE_TIMER_HIGH_RESOLUTION, TIMER_ALL_ACCESS)
            if not self.timer_handle:
                raise ctypes.WinError(ctypes.get_last_error())
        except Exception:
            self.close()
            raise

    def _configure_signatures(self):
        kernel = self.kernel32
        kernel.OpenProcess.argtypes = [DWORD, BOOL, DWORD]
        kernel.OpenProcess.restype = HANDLE
        kernel.CloseHandle.argtypes = [HANDLE]
        kernel.CloseHandle.restype = BOOL
        kernel.GetProcessTimes.argtypes = [HANDLE] + [ctypes.POINTER(FILETIME)] * 4
        kernel.GetProcessTimes.restype = BOOL
        kernel.QueryFullProcessImageNameW.argtypes = [
            HANDLE, DWORD, LPWSTR, ctypes.POINTER(DWORD)]
        kernel.QueryFullProcessImageNameW.restype = BOOL
        kernel.WaitForSingleObject.argtypes = [HANDLE, DWORD]
        kernel.WaitForSingleObject.restype = DWORD
        kernel.GetExitCodeProcess.argtypes = [HANDLE, ctypes.POINTER(DWORD)]
        kernel.GetExitCodeProcess.restype = BOOL
        kernel.GetCurrentThreadId.argtypes = []
        kernel.GetCurrentThreadId.restype = DWORD
        kernel.CreateWaitableTimerExW.argtypes = [LPVOID, LPCWSTR, DWORD, DWORD]
        kernel.CreateWaitableTimerExW.restype = HANDLE
        kernel.SetWaitableTimer.argtypes = [
            HANDLE, ctypes.POINTER(ctypes.c_int64), LONG, LPVOID, LPVOID, BOOL]
        kernel.SetWaitableTimer.restype = BOOL
        kernel.CancelWaitableTimer.argtypes = [HANDLE]
        kernel.CancelWaitableTimer.restype = BOOL
        kernel.GetSystemTimeAdjustment.argtypes = [
            ctypes.POINTER(DWORD), ctypes.POINTER(DWORD), ctypes.POINTER(BOOL)]
        kernel.GetSystemTimeAdjustment.restype = BOOL

        ntdll = self.ntdll
        ntdll.NtQueryTimerResolution.argtypes = [
            ctypes.POINTER(ULONG), ctypes.POINTER(ULONG), ctypes.POINTER(ULONG)]
        ntdll.NtQueryTimerResolution.restype = ctypes.c_int32

        user = self.user32
        user.GetWindowThreadProcessId.argtypes = [HWND, ctypes.POINTER(DWORD)]
        user.GetWindowThreadProcessId.restype = DWORD
        user.IsWindowVisible.argtypes = [HWND]
        user.IsWindowVisible.restype = BOOL
        user.IsIconic.argtypes = [HWND]
        user.IsIconic.restype = BOOL
        user.IsHungAppWindow.argtypes = [HWND]
        user.IsHungAppWindow.restype = BOOL
        user.GetWindowTextLengthW.argtypes = [HWND]
        user.GetWindowTextLengthW.restype = ctypes.c_int
        user.GetWindowTextW.argtypes = [HWND, LPWSTR, ctypes.c_int]
        user.GetWindowTextW.restype = ctypes.c_int
        user.GetClassNameW.argtypes = [HWND, LPWSTR, ctypes.c_int]
        user.GetClassNameW.restype = ctypes.c_int
        user.GetForegroundWindow.argtypes = []
        user.GetForegroundWindow.restype = HWND

        if self.dwmapi is not None:
            self.dwmapi.DwmGetWindowAttribute.argtypes = [HWND, DWORD, LPVOID, DWORD]
            self.dwmapi.DwmGetWindowAttribute.restype = HRESULT

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, traceback):
        self.close()
        return False

    def close(self):
        timer = getattr(self, 'timer_handle', None)
        if timer:
            self.kernel32.CancelWaitableTimer(timer)
            self.kernel32.CloseHandle(timer)
            self.timer_handle = None
        process = getattr(self, 'process_handle', None)
        if process:
            self.kernel32.CloseHandle(process)
            self.process_handle = None

    def qpc(self):
        value = self._qpc()
        if type(value) is not int or value < 0:
            raise RuntimeError('invalid QPC value')
        return value

    def current_thread_id(self):
        value = int(self.kernel32.GetCurrentThreadId())
        if value <= 0:
            raise RuntimeError('cannot read sampler thread ID')
        return value

    def _process_state(self):
        wait = self.kernel32.WaitForSingleObject(self.process_handle, 0)
        if wait == WAIT_OBJECT_0:
            exit_code = DWORD()
            self.kernel32.GetExitCodeProcess(self.process_handle, ctypes.byref(exit_code))
            raise ProcessIdentityError(
                f'process {self.pid} exited (exit code {exit_code.value})')
        if wait != WAIT_TIMEOUT:
            if wait == WAIT_FAILED:
                raise ProcessIdentityError(
                    f'WaitForSingleObject failed: {ctypes.get_last_error()}')
            raise ProcessIdentityError(
                f'WaitForSingleObject returned unexpected status {wait}')
        times = [FILETIME() for _ in range(4)]
        if not self.kernel32.GetProcessTimes(
                self.process_handle, *[ctypes.byref(item) for item in times]):
            raise ProcessIdentityError(
                f'GetProcessTimes failed: {ctypes.get_last_error()}')
        created = filetime_value(times[0])
        image = ctypes.create_unicode_buffer(32768)
        length = DWORD(len(image))
        if not self.kernel32.QueryFullProcessImageNameW(
                self.process_handle, 0, image, ctypes.byref(length)):
            raise ProcessIdentityError(
                f'QueryFullProcessImageNameW failed: {ctypes.get_last_error()}')
        executable = image.value
        if not executable:
            raise ProcessIdentityError('process executable path is empty')
        return created, executable

    def process_identity(self):
        created, executable = self._process_state()
        if created != self.initial_created:
            raise ProcessIdentityError('process creation identity changed')
        if executable.casefold() != self.initial_executable.casefold():
            raise ProcessIdentityError('process executable identity changed')
        return dict(
            pid=self.pid,
            executable=executable,
            created_100ns=created,
            alive=True,
            identity_matches=True,
        )

    def query_timer_resolution(self):
        minimum = ULONG()
        maximum = ULONG()
        current = ULONG()
        status = self.ntdll.NtQueryTimerResolution(
            ctypes.byref(minimum), ctypes.byref(maximum), ctypes.byref(current))
        status_hex = f'0x{status & 0xffffffff:08x}'
        if status < 0:
            raise OSError(f'NtQueryTimerResolution failed: {status_hex}')
        return dict(
            status=status_hex,
            minimum_100ns=minimum.value,
            maximum_100ns=maximum.value,
            current_100ns=current.value,
            current_ns=current.value * 100,
        )

    def query_system_time_adjustment(self):
        adjustment = DWORD()
        increment = DWORD()
        disabled = BOOL()
        if not self.kernel32.GetSystemTimeAdjustment(
                ctypes.byref(adjustment), ctypes.byref(increment), ctypes.byref(disabled)):
            raise ctypes.WinError(ctypes.get_last_error())
        return dict(
            time_adjustment_100ns=adjustment.value,
            time_increment_100ns=increment.value,
            disabled=bool(disabled.value),
            time_increment_ns=increment.value * 100,
        )

    def measure_periodic_wakes(self, period_ms, count):
        period_ms = strict_int(period_ms, 'period_ms', 1)
        count = strict_int(count, 'wake_count', 1)
        if not self.timer_handle:
            raise RuntimeError('waitable timer is closed')
        set_begin = self.qpc()
        due_time = ctypes.c_int64(-period_ms * 10_000)
        if not self.kernel32.SetWaitableTimer(
                self.timer_handle, ctypes.byref(due_time), period_ms,
                None, None, False):
            raise ctypes.WinError(ctypes.get_last_error())
        set_end = self.qpc()
        if set_end < set_begin:
            raise RuntimeError('QPC regressed while arming waitable timer')
        anchor = Fraction(set_begin + set_end, 2)
        period_ns = period_ms * 1_000_000
        timeout_ms = max(5000, period_ms * 4)
        wakes = []
        try:
            for index in range(1, count + 1):
                status = self.kernel32.WaitForSingleObject(self.timer_handle, timeout_ms)
                if status == WAIT_TIMEOUT:
                    raise TimeoutError('periodic waitable timer wake timed out')
                if status == WAIT_FAILED:
                    raise ctypes.WinError(ctypes.get_last_error())
                if status != WAIT_OBJECT_0:
                    raise RuntimeError(f'WaitForSingleObject returned {status}')
                actual = self.qpc()
                if actual < (wakes[-1]['qpc'] if wakes else set_end):
                    raise RuntimeError('QPC regressed while waiting for wake')
                elapsed_ns = (Fraction(actual) - anchor) * 1_000_000_000 / self.qpc_hz
                scheduled_ns = index * period_ns
                wakes.append(dict(
                    index=index,
                    qpc=actual,
                    scheduled_ns=scheduled_ns,
                    error_ns=round_fraction(elapsed_ns - scheduled_ns),
                ))
        finally:
            self.kernel32.CancelWaitableTimer(self.timer_handle)
        return dict(
            mode='high-resolution',
            period_ms=period_ms,
            requested_count=count,
            completed_count=len(wakes),
            set_qpc_begin=set_begin,
            set_qpc_end=set_end,
            wakes=wakes,
        )

    def windows(self, pid):
        if pid != self.pid:
            raise ValueError('window query pid mismatch')
        foreground = self.user32.GetForegroundWindow()
        foreground_value = int(foreground or 0)
        windows = []
        errors = []
        failure = []
        callback_type = ctypes.WINFUNCTYPE(ctypes.c_int32, HWND, ctypes.c_ssize_t)
        self.user32.EnumWindows.argtypes = [callback_type, ctypes.c_ssize_t]
        self.user32.EnumWindows.restype = BOOL

        def visit(hwnd, lparam):
            try:
                hwnd_value = int(hwnd or 0)
                owner = DWORD()
                owner_tid = self.user32.GetWindowThreadProcessId(hwnd, ctypes.byref(owner))
                if not owner_tid:
                    errors.append(f'hwnd {hwnd_value}: unknown window owner')
                    return 1
                if owner.value != pid:
                    return 1
                length = max(0, min(4096, int(
                    self.user32.GetWindowTextLengthW(hwnd))))
                title_buffer = ctypes.create_unicode_buffer(length + 1)
                title_length = self.user32.GetWindowTextW(
                    hwnd, title_buffer, length + 1)
                title = title_buffer.value if title_length >= 0 else ''
                class_buffer = ctypes.create_unicode_buffer(256)
                class_length = self.user32.GetClassNameW(hwnd, class_buffer, 256)
                class_name = class_buffer.value
                if class_length == 0:
                    errors.append(f'hwnd {hwnd_value}: empty window class name')
                cloaked = None
                if self.dwmapi is not None:
                    cloak_value = DWORD()
                    hr = self.dwmapi.DwmGetWindowAttribute(
                        hwnd, DWMWA_CLOAKED, ctypes.byref(cloak_value),
                        ctypes.sizeof(cloak_value))
                    if hr == 0:
                        cloaked = bool(cloak_value.value)
                    else:
                        errors.append(
                            f'hwnd {hwnd_value}: DwmGetWindowAttribute '
                            f'0x{hr & 0xffffffff:08x}')
                windows.append(dict(
                    hwnd=hwnd_value,
                    pid=pid,
                    title=title,
                    class_name=class_name,
                    visible=bool(self.user32.IsWindowVisible(hwnd)),
                    minimized=bool(self.user32.IsIconic(hwnd)),
                    foreground=hwnd_value == foreground_value,
                    hung=bool(self.user32.IsHungAppWindow(hwnd)),
                    cloaked=cloaked,
                ))
                if (self.user32.GetWindowThreadProcessId(hwnd, ctypes.byref(owner)) != owner_tid
                        or owner.value != pid):
                    errors.append(f'hwnd {hwnd_value}: window owner changed')
                return 1
            except Exception as error:
                failure.append(error)
                return 0

        callback = callback_type(visit)
        if not self.user32.EnumWindows(callback, 0):
            if failure:
                raise failure[0]
            raise ctypes.WinError(ctypes.get_last_error())
        return dict(windows=windows, errors=errors)


def validate_collection_arguments(seconds, interval, wake_period_ms, wake_count):
    seconds = finite_number(seconds, 'seconds')
    interval = finite_number(interval, 'interval')
    if seconds <= 0:
        raise ValueError('seconds must be positive')
    if interval <= 0:
        raise ValueError('interval must be positive')
    if seconds > 86400:
        raise ValueError('seconds exceeds safety limit 86400')
    wake_period_ms = strict_int(wake_period_ms, 'wake_period_ms', 1)
    wake_count = strict_int(wake_count, 'wake_count', 1)
    if wake_period_ms > 1000:
        raise ValueError('wake_period_ms must be <= 1000')
    if wake_count > 1000:
        raise ValueError('wake_count must be <= 1000')
    estimated_samples = math.floor(seconds / interval) + 2
    if estimated_samples > 100000:
        raise ValueError('sample count exceeds safety limit 100000')
    return seconds, interval, wake_period_ms, wake_count


def validate_wake_result(result, requested_period_ms, requested_count):
    if not isinstance(result, dict):
        raise ValueError('periodic wake result must be an object')
    if result.get('mode') != 'high-resolution':
        raise ValueError('periodic wake mode mismatch')
    if result.get('period_ms') != requested_period_ms:
        raise ValueError('periodic wake period mismatch')
    set_begin = strict_int(result.get('set_qpc_begin'), 'set_qpc_begin', 0)
    previous_qpc = strict_int(result.get('set_qpc_end'), 'set_qpc_end', set_begin)
    wakes = result.get('wakes')
    if not isinstance(wakes, list) or len(wakes) != requested_count:
        raise ValueError('incomplete periodic wake measurements')
    if (result.get('requested_count') != requested_count or
            result.get('completed_count') != requested_count):
        raise ValueError('periodic wake count mismatch')
    errors = []
    for index, wake in enumerate(wakes, 1):
        if not isinstance(wake, dict):
            raise ValueError('invalid periodic wake entry')
        if wake.get('index') != index:
            raise ValueError('periodic wake index mismatch')
        qpc_value = strict_int(wake.get('qpc'), 'wake qpc', 0)
        scheduled = strict_int(wake.get('scheduled_ns'), 'scheduled_ns', 0)
        error_ns = strict_int(wake.get('error_ns'), 'wake error_ns')
        if qpc_value < previous_qpc:
            raise ValueError('QPC regressed between periodic wakes')
        if scheduled != index * requested_period_ms * 1_000_000:
            raise ValueError('periodic wake schedule mismatch')
        previous_qpc = qpc_value
        errors.append(error_ns)
    return errors


def validate_timer_resolution(value):
    if not isinstance(value, dict):
        raise ValueError('timer resolution query is missing')
    if value.get('status') != '0x00000000':
        raise ValueError('timer resolution query did not succeed')
    for key in ('minimum_100ns', 'maximum_100ns', 'current_100ns', 'current_ns'):
        strict_int(value.get(key), key, 1)
    if value['current_ns'] != value['current_100ns'] * 100:
        raise ValueError('inconsistent timer resolution units')
    return value


def validate_time_adjustment(value):
    if not isinstance(value, dict):
        raise ValueError('system time adjustment query is missing')
    for key in ('time_adjustment_100ns', 'time_increment_100ns', 'time_increment_ns'):
        strict_int(value.get(key), key, 0)
    if (not value['time_increment_100ns'] or
            value['time_increment_ns'] != value['time_increment_100ns'] * 100):
        raise ValueError('invalid time increment')
    if type(value.get('disabled')) is not bool:
        raise ValueError('system time adjustment disabled flag is missing')
    return value


def validate_process_identity(value, pid):
    if not isinstance(value, dict):
        raise ProcessIdentityError('process identity is missing')
    if type(value.get('pid')) is not int or value['pid'] != pid:
        raise ProcessIdentityError('process identity pid mismatch')
    if value.get('identity_matches') is not True or value.get('alive') is not True:
        raise ProcessIdentityError('process identity is not verified')
    strict_int(value.get('created_100ns'), 'created_100ns', 1)
    executable = value.get('executable')
    if not isinstance(executable, str) or not executable.strip():
        raise ProcessIdentityError('process executable identity is missing')
    return value


def collect_sample(backend, pid, wake_period_ms, wake_count, sequence,
                   start_tick, qpc_begin, common, previous_identity):
    identity_before = validate_process_identity(backend.process_identity(), pid)
    if previous_identity and identity_before != previous_identity:
        raise ProcessIdentityError('process identity changed between samples')
    timer_resolution = validate_timer_resolution(backend.query_timer_resolution())
    time_adjustment = validate_time_adjustment(backend.query_system_time_adjustment())
    wake_result = backend.measure_periodic_wakes(wake_period_ms, wake_count)
    wake_errors = validate_wake_result(wake_result, wake_period_ms, wake_count)
    if wake_result['set_qpc_begin'] < qpc_begin:
        raise RuntimeError('QPC regressed before periodic wakes')
    window_result = backend.windows(pid)
    identity_after = validate_process_identity(backend.process_identity(), pid)
    if identity_after != identity_before:
        raise ProcessIdentityError('process identity changed during sample')
    qpc_end = strict_int(backend.qpc(), 'qpc_end', 0)
    last_wake_qpc = wake_result['wakes'][-1]['qpc']
    if qpc_end < max(qpc_begin, last_wake_qpc):
        raise RuntimeError('QPC regressed during sample')
    windows = window_result.get('windows')
    if not isinstance(windows, list):
        raise ValueError('window snapshot is missing')
    window_errors = list(window_result['errors'])
    for window in windows:
        if window.get('pid') != pid or not window.get('hwnd'):
            raise ProcessIdentityError('window identity mismatch')
        for key in ('visible', 'minimized', 'foreground', 'hung', 'cloaked'):
            if type(window.get(key)) is not bool:
                window_errors.append(f'hwnd {window["hwnd"]}: missing {key}')
    wake_result['error_summary_ns'] = wake_error_stats(wake_errors)
    elapsed_ns = round_fraction(Fraction((qpc_end - start_tick) * 1_000_000_000, common['qpc_hz']))
    return dict(
        **common, kind='timer_sample', qpc_begin=qpc_begin, qpc_end=qpc_end,
        sequence=sequence,
        elapsed_ns=elapsed_ns,
        timer_resolution=timer_resolution,
        system_time_adjustment=time_adjustment,
        periodic_wake=wake_result,
        process=identity_after,
        windows=windows,
        window_count=len(windows),
        visible_window_count=sum(1 for item in windows if item.get('visible')),
        window_errors=window_errors,
        valid=not window_errors,
        errors=window_errors,
    )


def collect(backend, pid, seconds, output, interval=1.0, wake_period_ms=10,
            wake_count=5, sleeper=time.sleep):
    pid = process_id(pid)
    seconds, interval, wake_period_ms, wake_count = validate_collection_arguments(
        seconds, interval, wake_period_ms, wake_count)
    output = pathlib.Path(output)
    qpc_hz = strict_int(backend.qpc_hz, 'qpc_hz', 1)
    host_boot_id = backend.host_boot_id
    if not isinstance(host_boot_id, str) or not host_boot_id.strip():
        raise ValueError('host boot identity is missing')
    if output.exists():
        raise FileExistsError(f'output already exists: {output}')
    start_tick = strict_int(backend.qpc(), 'start_tick', 0)
    deadline_tick = start_tick + ceil_fraction(Fraction(str(seconds)) * qpc_hz)
    interval_ticks = max(1, round_fraction(Fraction(str(interval)) * qpc_hz))
    sampler_pid = strict_int(os.getpid(), 'sampler_pid', 1)
    sampler_tid = strict_int(backend.current_thread_id(), 'sampler_tid', 1)
    common = dict(schema=1, pid=pid, tid=sampler_tid, sampler_pid=sampler_pid,
                  sampler_tid=sampler_tid, tid_role='sampler', qpc_hz=qpc_hz,
                  host_boot_id=host_boot_id)
    previous_identity = None
    output.parent.mkdir(parents=True, exist_ok=True)
    stream = output.open('x', encoding='utf-8', newline='\n')
    samples = 0
    sample_errors = []
    all_wake_errors = []
    last_tick = start_tick

    def write_row(row):
        stream.write(json.dumps(row, allow_nan=False) + '\n')
        stream.flush()

    def write_error(error):
        nonlocal last_tick
        try:
            now = backend.qpc()
        except Exception:
            now = last_tick
        begin = max(0, min(last_tick, now))
        end = max(begin, max(now, last_tick))
        last_tick = end
        row = dict(
            **common, kind='timer_error', qpc_begin=begin, qpc_end=end,
            valid=False,
            complete=False,
            error=f'{type(error).__name__}: {error}',
        )
        write_row(row)

    try:
        while True:
            loop_tick = backend.qpc()
            if loop_tick < last_tick:
                raise RuntimeError('QPC regressed during collection')
            last_tick = loop_tick
            if loop_tick >= deadline_tick:
                break
            row = collect_sample(
                backend, pid, wake_period_ms, wake_count, samples,
                start_tick, loop_tick, common, previous_identity)
            previous_identity = row['process']
            write_row(row)
            samples += 1
            sample_errors.extend(row['errors'])
            all_wake_errors.extend(
                item['error_ns'] for item in row['periodic_wake']['wakes'])
            last_tick = backend.qpc()
            if last_tick < row['qpc_end']:
                raise RuntimeError('QPC regressed after sample')
            remaining = deadline_tick - last_tick
            if remaining <= 0:
                break
            sleeper(min(interval_ticks, remaining) / qpc_hz)
        final_identity = validate_process_identity(backend.process_identity(), pid)
        if previous_identity and final_identity != previous_identity:
            raise ProcessIdentityError('process identity changed before summary')
        if backend.host_boot_id != host_boot_id or backend.qpc_hz != qpc_hz:
            raise RuntimeError('QPC identity changed during collection')
        end_tick = backend.qpc()
        if end_tick < last_tick:
            raise RuntimeError('QPC regressed before summary')
        last_tick = end_tick
        if samples == 0:
            sample_errors.append('no timer samples were collected')
        if end_tick < deadline_tick:
            sample_errors.append('collection ended before the requested duration')
        summary = dict(
            **common, kind='timer_summary', qpc_begin=start_tick, qpc_end=end_tick,
            complete=not sample_errors,
            identity_stable=previous_identity is not None,
            sample_count=samples,
            requested_seconds=seconds,
            interval_seconds=interval,
            observed_ns=round_fraction(
                Fraction((end_tick - start_tick) * 1_000_000_000, qpc_hz)),
            periodic_wake=dict(
                mode='high-resolution',
                period_ms=wake_period_ms,
                requested_count_per_sample=wake_count,
                total_completed=len(all_wake_errors),
                error_summary_ns=wake_error_stats(all_wake_errors),
            ),
            errors=sample_errors,
            limitations=(
                'Read-only samples on one Windows boot. Period wake errors use '
                'a high-resolution waitable timer and include timer arming, '
                'scheduling and QPC quantization. Window data is a snapshot; '
                'headless processes legitimately have zero windows. Results do '
                'not establish guest frame latency or physical display timing.'
            ),
        )
        write_row(summary)
        return summary
    except (Exception, KeyboardInterrupt) as error:
        try:
            write_error(error)
        except Exception:
            pass
        raise
    finally:
        stream.close()


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--pid', type=int, required=True,
                        help='existing target process ID')
    parser.add_argument('--seconds', type=float, required=True,
                        help='collection duration in seconds')
    parser.add_argument('--output', type=pathlib.Path, required=True,
                        help='new JSONL path; existing files are refused')
    parser.add_argument('--interval', type=float, default=1.0,
                        help='seconds between samples (default 1.0)')
    parser.add_argument('--wake-period-ms', type=int, default=10,
                        help='periodic waitable-timer period in milliseconds')
    parser.add_argument('--wake-count', type=int, default=5,
                        help='periodic wake observations per sample')
    args = parser.parse_args(argv)
    try:
        validate_collection_arguments(
            args.seconds, args.interval, args.wake_period_ms, args.wake_count)
        process_id(args.pid)
        if args.output.exists():
            raise FileExistsError(f'output already exists: {args.output}')
    except (ValueError, OSError) as error:
        parser.error(str(error))
    try:
        with LiveWindows(args.pid) as backend:
            summary = collect(
                backend, args.pid, args.seconds, args.output,
                interval=args.interval, wake_period_ms=args.wake_period_ms,
                wake_count=args.wake_count)
    except (OSError, ValueError, RuntimeError, OverflowError) as error:
        print(f'timer collection failed: {error}', file=sys.stderr)
        return 2
    print(json.dumps({
        'kind': 'timer_summary',
        'complete': summary['complete'],
        'samples': summary['sample_count'],
        'output': str(args.output),
    }, allow_nan=False))
    return 0 if summary['complete'] else 2


if __name__ == '__main__':
    raise SystemExit(main())
