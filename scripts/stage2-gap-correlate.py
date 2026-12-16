#!/usr/bin/env python3
"""Compare browser gaps of at least 100 ms with guest resource sampling gaps.

Each rAF and callback window reports its own guest clock alignment. A null
gap list means unavailable alignment; an empty list means no overlap.
The report describes temporal overlap only. It does not establish causation.
"""

from __future__ import annotations

import argparse
import bisect
import json
import math
import os
from pathlib import Path
import re
import sys


PAGE_DIRECTORY = re.compile(r"^[0-9]{2}-[A-Za-z0-9][A-Za-z0-9_.-]*$")


def read_json(path: Path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def is_redirected(path: Path):
    return path.is_symlink() or bool(getattr(path, "is_junction", lambda: False)())


def checked_child(parent, name, *, directory=False):
    path = parent / name
    if is_redirected(path):
        raise ValueError(f"evidence must not be a symlink or junction: {path}")
    if not (path.is_dir() if directory else path.is_file()):
        raise ValueError(f"missing evidence or wrong file type: {path}")
    resolved = path.resolve(strict=True)
    if resolved.parent != parent.resolve(strict=True):
        raise ValueError(f"evidence escapes its directory: {path}")
    return resolved


def checked_run_directories(root: Path, run_name):
    if (not isinstance(run_name, str) or not run_name.strip() or run_name in (".", "..")
            or any(char in run_name for char in ("/", "\\", ":", "\x00"))):
        raise ValueError(f"invalid run name in profile: {run_name!r}")
    run = checked_child(root, run_name, directory=True)
    return run, checked_child(run, "guest-results", directory=True)


def summary_browser_path(summary, run_name: str, run: Path, guest_results: Path):
    """Resolve an explicit relative path or a unique legacy workload."""
    load = summary.get("load")
    if not isinstance(load, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", load):
        raise ValueError(f"invalid page load in profile: {load!r}")
    if "path" not in summary:
        candidates = []
        for entry in guest_results.iterdir():
            if entry.name.partition("-")[2] != load:
                continue
            if is_redirected(entry) or (entry.is_dir() and os.path.lexists(entry / "browser.json")):
                page = checked_child(guest_results, entry.name, directory=True)
                candidates.append(checked_child(page, "browser.json"))
        if len(candidates) != 1:
            raise ValueError(f"expected one {load} browser result in {run}")
        return candidates[0]
    raw = summary["path"]
    parts = raw.split("/") if isinstance(raw, str) else []
    if (len(parts) != 4 or parts[:2] != [run_name, "guest-results"] or parts[3] != "browser.json"
            or not PAGE_DIRECTORY.fullmatch(parts[2])):
        raise ValueError(f"invalid browser path in profile: {raw!r}")
    if parts[2].partition("-")[2] != load:
        raise ValueError(f"browser page directory does not match load {load!r}: {parts[2]}")
    index = int(parts[2][:2])
    for key, expected in (("page", index), ("round", (index+1)//2)):
        if not index or (key in summary and (type(summary[key]) is not int or summary[key] != expected)):
            raise ValueError(f"browser path and {key} disagree: {raw!r}")
    page = checked_child(guest_results, parts[2], directory=True)
    return checked_child(page, "browser.json")


def interpolate(points, x):
    """Linearly interpolate (input, output) anchors, rejecting extrapolation."""
    if len(points) < 2:
        raise ValueError("at least two clock anchors are required")
    xs = [point[0] for point in points]
    if not all(math.isfinite(v) for point in points for v in point) or not math.isfinite(x):
        raise ValueError("clock timestamps must be finite")
    if any(b[0] <= a[0] or b[1] <= a[1] for a, b in zip(points, points[1:])):
        raise ValueError("clock anchors must be strictly increasing")
    if x == xs[-1]:
        return points[-1][1]
    index = bisect.bisect_right(xs, x)
    if index == 0 or index == len(points):
        raise ValueError("timestamp falls outside clock anchors")
    x0, y0 = points[index - 1]
    x1, y1 = points[index]
    return y0 + (y1 - y0) * (x - x0) / (x1 - x0)


def browser_clock(browser):
    calibration = browser.get("browserGuestAnchors")
    if not isinstance(calibration, dict) or calibration.get("valid") is not True:
        return None, None
    anchors = calibration["samples"]
    if not isinstance(anchors, list) or not anchors or any(not isinstance(item, dict) for item in anchors):
        raise ValueError("missing browser clock anchors")
    for key in ("pageId", "guestBootId"):
        identity = anchors[0].get(key)
        if (not isinstance(identity, str) or not identity.strip() or calibration.get(key, identity) != identity
                or any(item.get(key) != identity for item in anchors)):
            raise ValueError("browser clock anchors must identify one page and guest boot")
    chosen, half_rtts = [], []
    for phase in ("before-warmup", "measuring", "after-measurement"):
        candidates = [item for item in anchors if item["phase"] == phase]
        if not candidates:
            if phase == "measuring":
                continue
            raise ValueError(f"missing {phase} browser clock anchor")
        if phase != "measuring":
            candidates = [min(candidates, key=lambda item: item["browserRoundTripMs"])]
        for item in candidates:
            before, after = item["browserBeforeMs"], item["browserAfterMs"]
            receive, send = int(item["guestReceiveMonotonicNs"]), int(item["guestSendMonotonicNs"])
            if after < before or send < receive:
                raise ValueError("clock anchor timestamps are reversed")
            chosen.append(((before + after) / 2, (receive + send) / 2))
            half_rtts.append((after - before) / 2)
    return sorted(chosen), max(half_rtts)


def load_sample_times(path):
    path = checked_child(path.parent, path.name)
    with path.open(encoding="utf-8-sig") as stream:
        points = [float(json.loads(line)["monotonic"]) * 1e9 for line in stream]
    if len(points) < 2 or not all(math.isfinite(x) for x in points):
        raise ValueError("missing or invalid guest resource samples")
    if any(right <= left for left, right in zip(points, points[1:])):
        raise ValueError("guest resource samples must be strictly increasing")
    return points


def load_gaps(points):
    return [(left, right, right - left)
            for left, right in zip(points, points[1:])
            if right - left > 750_000_000]


def correlate_window(start_ms, end_ms, clock, sample_gaps):
    window = {
        "browser_start_ms": start_ms,
        "browser_end_ms": end_ms,
        "guest_monotonic_start_ns": None,
        "guest_monotonic_end_ns": None,
        "guest_load_gaps_over_750_ms": None,
    }
    if clock is None:
        window["alignment"] = "invalid_anchors"
    elif start_ms < clock[0][0] or end_ms > clock[-1][0]:
        window["alignment"] = "outside_anchors"
    else:
        start = interpolate(clock, start_ms)
        end = interpolate(clock, end_ms)
        window["alignment"] = "aligned"
        window["guest_monotonic_start_ns"] = round(start)
        window["guest_monotonic_end_ns"] = round(end)
        window["guest_load_gaps_over_750_ms"] = [
            {"start_ns": round(left), "end_ns": round(right),
             "sample_gap_ms": round(gap / 1e6, 3),
             "overlap_ms": round((min(right, end) - max(left, start)) / 1e6, 3)}
            for left, right, gap in sample_gaps if max(left, start) < min(right, end)
        ]
    return window


def correlate_page(run, browser_path, arm, batch, pair, workload, *, summary=None, run_info=None):
    browser = read_json(browser_path)
    if browser["validVisibleRun"] is not True or browser["visibility"] != "visible":
        raise ValueError(f"invalid or hidden browser run: {browser_path}")
    if browser["workload"] != workload:
        raise ValueError(f"browser workload does not match the profile: {browser_path}")
    browser_to_guest, half_rtt = browser_clock(browser)
    if summary is not None:
        for key in ("boot_id", "label", "arm", "group", "pair", "anchors"):
            if key in summary and key in run_info and summary[key] != run_info[key]:
                raise ValueError(f"page and run disagree on {key}")
        label = summary.get("label", run_info.get("label"))
        if label is not None and browser.get("mode") != label:
            raise ValueError("browser mode differs from profile label")
        calibrated = browser_to_guest is not None
        if summary.get("anchors", run_info.get("anchors", calibrated)) is not calibrated:
            raise ValueError("browser calibration differs from profile")
        if browser_to_guest is not None:
            first = browser["browserGuestAnchors"]["samples"][0]
            if (any(summary.get(key, first[key]) != first[key] for key in ("guestBootId", "pageId")) or
                    summary.get("boot_id", run_info.get("boot_id", first["guestBootId"])) != first["guestBootId"]):
                raise ValueError("browser clock identity differs from profile")
    sample_gaps = load_gaps(load_sample_times(browser_path.parent / "guest-load.jsonl"))

    frames = browser["frames"]
    if (not isinstance(frames, list) or len(frames) < 2
            or any(not isinstance(f, dict) or type(f.get("measured")) is not bool for f in frames)
            or not any(f["measured"] for f in frames[1:])):
        raise ValueError("missing measured browser frames")
    results = []
    for left, right in zip(frames, frames[1:]):
        if not right["measured"]:
            continue
        callback_ms = right["callbackStart"] - left["callbackStart"]
        raf_ms = right["raf"] - left["raf"]
        if not all(math.isfinite(x) and x >= 0 for x in (raf_ms, callback_ms)):
            raise ValueError("frame timestamps must be finite and nondecreasing")
        if callback_ms < 100 and raf_ms < 100:
            continue
        results.append({
            "batch": batch,
            "arm": arm,
            "pair": pair,
            "workload": workload,
            "run": run.name,
            "path": browser_path.relative_to(run.parent).as_posix(),
            "frame": right["index"],
            "raf_ms": raf_ms,
            "callback_ms": callback_ms,
            "draw_before_ms": left["drawMs"],
            "max_browser_anchor_half_rtt_ms": half_rtt,
            "raf_window": correlate_window(left["raf"], right["raf"], browser_to_guest, sample_gaps),
            "callback_window": correlate_window(
                left["callbackStart"], right["callbackStart"], browser_to_guest, sample_gaps,
            ),
            "interpretation": "temporal overlap only; cause is undetermined",
        })
    return results


def analyze(root):
    root = Path(root).resolve(strict=True)
    profile = read_json(checked_child(root, "profile.json"))
    if not isinstance(profile, dict):
        raise ValueError("profile must be a JSON object")
    raw_runs = profile.get("runs")
    raw_pages = profile.get("pages")
    if (profile.get("complete", True) is not True or not isinstance(raw_runs, list) or not raw_runs
            or not isinstance(raw_pages, list) or not raw_pages):
        raise ValueError("profile must contain runs and pages lists")
    runs = {}
    for item in raw_runs:
        if not isinstance(item, dict):
            raise ValueError("profile run entry must be an object")
        run_name = item.get("run")
        if not isinstance(run_name, str) or not run_name:
            raise ValueError("profile run entry is missing a run name")
        if run_name in runs:
            raise ValueError(f"duplicate run in profile: {run_name}")
        runs[run_name] = item
    pages = []
    seen_browsers = set()
    page_counts = dict.fromkeys(runs, 0)
    for summary in raw_pages:
        if not isinstance(summary, dict):
            raise ValueError("profile page entry must be an object")
        run_name = summary.get("run")
        if not isinstance(run_name, str) or run_name not in runs:
            raise ValueError(f"profile page references an unknown run: {run_name!r}")
        run_info = runs[run_name]
        run, guest_results = checked_run_directories(root, run_name)
        browser_path = summary_browser_path(summary, run_name, run, guest_results)
        key = os.path.normcase(str(browser_path))
        if key in seen_browsers:
            raise ValueError(f"duplicate browser result in profile: {browser_path}")
        seen_browsers.add(key)
        page_counts[run_name] += 1
        pages.extend(correlate_page(
            run, browser_path, run_info.get("arm"), run_info.get("group"),
            run_info.get("pair"), summary["load"], summary=summary, run_info=run_info,
        ))
    for name, count in page_counts.items():
        repeats = runs[name].get("repeat_count")
        if not count or ("repeat_count" in runs[name] and (type(repeats) is not int or count != 2 * repeats)):
            raise ValueError(f"incomplete page list for run: {name}")
    return pages


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("evidence_dir", type=Path, help="Directory containing profile.json and run folders")
    args = parser.parse_args(argv)
    try:
        results = analyze(args.evidence_dir.resolve())
    except (OSError, ValueError, KeyError, TypeError, OverflowError) as exc:
        parser.error(str(exc))
    payload = json.dumps(results, indent=2, sort_keys=True) + "\n"
    sys.stdout.write(payload)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
