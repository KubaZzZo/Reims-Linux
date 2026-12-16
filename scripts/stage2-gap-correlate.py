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
from pathlib import Path
import sys


def read_json(path: Path):
    return json.loads(path.read_text(encoding="utf-8"))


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
    if any(len({item[key] for item in anchors}) != 1 for key in ("pageId", "guestBootId")):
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
    with path.open(encoding="utf-8") as stream:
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


def correlate_page(run, browser_path, arm, batch, pair, workload):
    browser = read_json(browser_path)
    if not browser["validVisibleRun"] or browser["visibility"] != "visible":
        raise ValueError(f"invalid or hidden browser run: {browser_path}")
    if browser["workload"] != workload:
        raise ValueError(f"browser workload does not match the profile: {browser_path}")
    browser_to_guest, half_rtt = browser_clock(browser)
    sample_gaps = load_gaps(load_sample_times(browser_path.parent / "guest-load.jsonl"))

    frames = browser["frames"]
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
    profile = read_json(root / "profile.json")
    pages = []
    runs = {item["run"]: item for item in profile["runs"]}
    for summary in profile["pages"]:
        run_info = runs[summary["run"]]
        run = root / summary["run"]
        if run.resolve().parent != root:
            raise ValueError(f"run must be an immediate child of the evidence directory: {run}")
        paths = [path for path in (run / "guest-results").glob("*/browser.json")
                 if path.parent.name.partition("-")[2] == summary["load"]]
        if len(paths) != 1:
            raise ValueError(f"expected one {summary['load']} browser result in {run}")
        pages.extend(correlate_page(
            run, paths[0], run_info["arm"], run_info["group"],
            run_info["pair"], summary["load"],
        ))
    return pages


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("evidence_dir", type=Path, help="Directory containing profile.json and run folders")
    args = parser.parse_args(argv)
    try:
        results = analyze(args.evidence_dir.resolve())
    except (OSError, ValueError, KeyError, TypeError) as exc:
        parser.error(str(exc))
    payload = json.dumps(results, indent=2, sort_keys=True) + "\n"
    sys.stdout.write(payload)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
