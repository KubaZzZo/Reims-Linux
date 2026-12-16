#!/usr/bin/env python3
"""Offline fixture tests for stage2-p2-profile.py and gap correlation."""
from __future__ import annotations

import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parents[1]
SCRIPTS = ROOT / "scripts"
PROFILE_SCRIPT = SCRIPTS / "stage2-p2-profile.py"
GAP_SCRIPT = SCRIPTS / "stage2-gap-correlate.py"

SPEC = importlib.util.spec_from_file_location("stage2_p2_profile", PROFILE_SCRIPT)
PROFILE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PROFILE)


def make_redirect(link, target, target_is_directory):
    try:
        os.symlink(str(target), str(link), target_is_directory=target_is_directory)
        return
    except OSError:
        if os.name != "nt" or not target_is_directory:
            raise
    subprocess.run(
        ["cmd", "/c", "mklink", "/J", str(link), str(target)],
        check=True, capture_output=True, text=True,
    )


def rewrite_json(path, mutate):
    data = json.loads(path.read_text(encoding="utf-8"))
    result = mutate(data)
    if result is not None:
        data = result
    path.write_text(json.dumps(data, indent=2), encoding="utf-8")


def run_script(*args):
    return subprocess.run(
        [sys.executable, "-B", *[str(arg) for arg in args]],
        capture_output=True, text=True, timeout=30,
    )


def make_anchor_samples(boot_id, page_id):
    phases = [
        ("before-warmup", (100, 140, 180)),
        ("measuring", (600, 1000, 1040)),
        ("after-measurement", (1340, 1380, 1420)),
    ]
    samples = []
    for phase, mids in phases:
        for mid in mids:
            guest_mid = 1_100_000_000 + (mid - 100) * 1_000_000
            receive, send = guest_mid - 50_000, guest_mid + 50_000
            samples.append({
                "pageId": page_id,
                "phase": phase,
                "sequence": len(samples),
                "guestBootId": boot_id,
                "browserBeforeMs": mid - 2,
                "browserAfterMs": mid + 2,
                "browserRoundTripMs": 4,
                "guestReceiveMonotonicNs": str(receive),
                "guestSendMonotonicNs": str(send),
                "guestProcessingNs": str(send - receive),
            })
    return samples


def write_page(root, run_name, directory, workload, page_index, label,
               boot_id="boot-1", anchors=True, page_id=None):
    trial = root / run_name / "guest-results" / directory
    trial.mkdir(parents=True, exist_ok=True)
    page_id = page_id or f"{run_name}-page-{page_index}"
    end = 1250 + (page_index - 1) * 10
    frames = [dict(index=index, measured=True, raf=raf, callbackStart=callback, drawMs=0)
              for index, (raf, callback) in enumerate([(0, 0), (200, 200), (216, 216), (end, end)])]
    browser = {
        "schemaVersion": 2,
        "mode": label,
        "workload": workload,
        "timeOrigin": 1000.0 + page_index,
        "utc": "2026-12-16T00:00:00+00:00",
        "visibility": "visible",
        "validVisibleRun": True,
        "frames": frames,
        "frameIntervals": {"count": 1, "samples": [16.6]},
    }
    if anchors:
        samples = make_anchor_samples(boot_id, page_id)
        browser["browserGuestAnchors"] = {
            "schemaVersion": 1,
            "pageId": page_id,
            "guestBootId": boot_id,
            "timeOrigin": browser["timeOrigin"],
            "samples": samples,
            "errors": [],
            "valid": True,
        }
        log_rows = [
            {key: sample[key] for key in (
                "pageId", "phase", "sequence", "guestBootId",
                "guestReceiveMonotonicNs", "guestSendMonotonicNs",
            )}
            for sample in samples
        ]
        (trial / "browser-anchors.jsonl").write_text(
            "".join(json.dumps(row) + "\n" for row in log_rows), encoding="utf-8",
        )
        first_measuring = samples[3]
        injection = {
            "source": "guest XTEST via xdotool, software injection",
            "unix": 1.0,
            "pageId": page_id,
            "sequence": first_measuring["sequence"],
            "guestBootId": boot_id,
            "measuringAnchor": {
                key: first_measuring[key] for key in (
                    "pageId", "phase", "sequence", "guestBootId",
                    "guestReceiveMonotonicNs", "guestSendMonotonicNs",
                )
            },
            "attempts": 1,
            "sent": True,
            "results": [],
        }
        (trial / "input-injection.json").write_text(
            json.dumps(injection, indent=2), encoding="utf-8",
        )
    (trial / "browser.json").write_text(json.dumps(browser, indent=2), encoding="utf-8")
    (trial / "guest-load.jsonl").write_text(
        "".join(
            json.dumps({"unix": float(index), "monotonic": value}) + "\n"
            for index, value in enumerate((0.7, 1.2, 2.5, 3.0))
        ),
        encoding="utf-8",
    )
    return trial


def make_run(root, run_name, label=None, repeat_count=1, boot_id="boot-1", anchors=True):
    label = label or run_name
    guest = root / run_name / "guest-results"
    guest.mkdir(parents=True, exist_ok=False)
    context = {
        "utc": "2026-12-16T00:00:00+00:00",
        "boot_id": boot_id,
        "label": label,
        "repeat_count": repeat_count,
    }
    (guest / "context.json").write_text(json.dumps(context, indent=2), encoding="utf-8")
    for page_index, (directory, workload, _, _) in enumerate(
            PROFILE.expected_pages(repeat_count), 1):
        write_page(root, run_name, directory, workload, page_index, label,
                   boot_id=boot_id, anchors=anchors)
    return guest


class ProfileTests(unittest.TestCase):
    def assert_profile_rejected(self, root, match=None):
        with self.assertRaisesRegex(PROFILE.ProfileError, match) if match else \
                self.assertRaises(PROFILE.ProfileError):
            PROFILE.build_profile(root)
        self.assertFalse((root / "profile.json").exists())

    def test_cli_single_repeat_and_gap_correlate_end_to_end(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            run = "Probe-06-round3-B"
            make_run(root, run, label=run, repeat_count=1, anchors=True)
            result = run_script(PROFILE_SCRIPT, root)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertEqual(json.loads(result.stdout), {"profile": "profile.json", "runs": 1, "pages": 2})
            profile_path = root / "profile.json"
            original_profile = profile_path.read_bytes()
            profile = json.loads(original_profile)
            self.assertEqual(profile["schemaVersion"], 1)
            self.assertIs(profile["complete"], True)
            self.assertEqual(len(profile["runs"]), 1)
            self.assertEqual(len(profile["pages"]), 2)
            run_info = profile["runs"][0]
            self.assertEqual(run_info["run"], run)
            self.assertEqual(run_info["group"], "Probe")
            self.assertEqual(run_info["sequence"], 6)
            self.assertEqual(run_info["pair"], 3)
            self.assertEqual(run_info["arm"], "B")
            self.assertIsNone(run_info["retry"])
            self.assertIs(run_info["anchors"], True)
            self.assertEqual(run_info["repeat_count"], 1)
            self.assertEqual(run_info["boot_id"], "boot-1")
            self.assertEqual(
                [page["path"] for page in profile["pages"]],
                [
                    f"{run}/guest-results/01-mixed/browser.json",
                    f"{run}/guest-results/02-webgl/browser.json",
                ],
            )
            for page in profile["pages"]:
                self.assertEqual(page["run"], run)
                self.assertEqual(page["boot_id"], "boot-1")
                self.assertEqual(page["guestBootId"], "boot-1")
                self.assertTrue(page["pageId"])
                self.assertIs(page["anchors"], True)

            repeated = run_script(PROFILE_SCRIPT, root)
            self.assertNotEqual(repeated.returncode, 0)
            self.assertEqual(profile_path.read_bytes(), original_profile)

            correlated = run_script(GAP_SCRIPT, root)
            self.assertEqual(correlated.returncode, 0, correlated.stdout + correlated.stderr)
            events = json.loads(correlated.stdout)
            aligned = [event for event in events
                       if event["raf_window"]["alignment"] == "aligned"]
            self.assertEqual([event["workload"] for event in aligned], ["mixed", "webgl"])
            self.assertEqual([event["raf_ms"] for event in aligned], [1034, 1044])
            self.assertEqual({event["run"] for event in aligned}, {run})
            self.assertEqual({event["arm"] for event in aligned}, {"B"})
            self.assertEqual({event["pair"] for event in aligned}, {3})
            self.assertEqual(aligned[0]["raf_window"]["guest_load_gaps_over_750_ms"], [{
                "start_ns": 1_200_000_000,
                "end_ns": 2_500_000_000,
                "sample_gap_ms": 1300,
                "overlap_ms": 1034,
            }])

    def test_multiple_repeats_keep_distinct_paths_and_correlate(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            run = "Probe-06-round3-B"
            make_run(root, run, label=run, repeat_count=3, anchors=True)
            result = run_script(PROFILE_SCRIPT, root)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            profile = json.loads((root / "profile.json").read_text(encoding="utf-8"))
            expected_pages = [
                ("01-mixed", "mixed", 1, 1),
                ("02-webgl", "webgl", 2, 1),
                ("03-webgl", "webgl", 3, 2),
                ("04-mixed", "mixed", 4, 2),
                ("05-mixed", "mixed", 5, 3),
                ("06-webgl", "webgl", 6, 3),
            ]
            self.assertEqual(len(profile["pages"]), 6)
            self.assertEqual(len({page["path"] for page in profile["pages"]}), 6)
            for page, (directory, workload, number, round_number) in zip(profile["pages"], expected_pages):
                self.assertEqual(page["path"], f"{run}/guest-results/{directory}/browser.json")
                self.assertEqual(page["load"], workload)
                self.assertEqual(page["page"], number)
                self.assertEqual(page["round"], round_number)

            correlated = run_script(GAP_SCRIPT, root)
            self.assertEqual(correlated.returncode, 0, correlated.stdout + correlated.stderr)
            aligned = [event for event in json.loads(correlated.stdout)
                       if event["raf_window"]["alignment"] == "aligned"]
            self.assertEqual([event["raf_ms"] for event in aligned],
                             [1034, 1044, 1054, 1064, 1074, 1084])
            self.assertEqual([event["workload"] for event in aligned],
                             ["mixed", "webgl", "webgl", "mixed", "mixed", "webgl"])

    def test_identity_and_anchor_mismatches_are_rejected(self):
        cases = {}
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()

            def fresh(name):
                root = base / name
                root.mkdir(parents=True)
                return root

            root = fresh("label-mismatch")
            make_run(root, "Probe-06-round3-A", label="Probe-06-round3-B")
            cases["run label identity mismatch"] = (root, "pairing identities differ")

            root = fresh("mode-mismatch")
            make_run(root, "Probe-06-round3-B")
            rewrite_json(root / "Probe-06-round3-B/guest-results/01-mixed/browser.json",
                         lambda data: data.update(mode="different"))
            cases["browser mode mismatch"] = (root, "browser mode differs")

            root = fresh("workload-mismatch")
            make_run(root, "Probe-06-round3-B")
            rewrite_json(root / "Probe-06-round3-B/guest-results/01-mixed/browser.json",
                         lambda data: data.update(workload="webgl"))
            cases["browser workload mismatch"] = (root, "browser workload differs")

            root = fresh("boot-mismatch")
            make_run(root, "Probe-06-round3-B", boot_id="boot-1")
            rewrite_json(root / "Probe-06-round3-B/guest-results/context.json",
                         lambda data: data.update(boot_id="boot-2"))
            cases["boot identity mismatch"] = (root, "guestBootId differs from context")

            root = fresh("sample-page-mismatch")
            make_run(root, "Probe-06-round3-B")
            rewrite_json(root / "Probe-06-round3-B/guest-results/01-mixed/browser.json",
                         lambda data: data["browserGuestAnchors"]["samples"][0].update(pageId="other"))
            cases["anchor sample page mismatch"] = (root, "pageId mismatch")

            root = fresh("log-mismatch")
            make_run(root, "Probe-06-round3-B")
            log_path = root / "Probe-06-round3-B/guest-results/01-mixed/browser-anchors.jsonl"
            rows = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines()]
            rows[0]["guestSendMonotonicNs"] = str(int(rows[0]["guestSendMonotonicNs"]) + 1)
            log_path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")
            cases["anchor log mismatch"] = (root, "anchor log timestamp mismatch")

            root = fresh("injection-page-mismatch")
            make_run(root, "Probe-06-round3-B")
            rewrite_json(root / "Probe-06-round3-B/guest-results/01-mixed/input-injection.json",
                         lambda data: data.update(pageId="other-page"))
            cases["input injection page mismatch"] = (root, "input injection page identity mismatch")

            root = fresh("injection-phase-mismatch")
            make_run(root, "Probe-06-round3-B")
            trial = root / "Probe-06-round3-B/guest-results/01-mixed"
            browser = json.loads((trial / "browser.json").read_text(encoding="utf-8"))
            before = browser["browserGuestAnchors"]["samples"][0]
            injection = json.loads((trial / "input-injection.json").read_text(encoding="utf-8"))
            injection.update(sequence=0, measuringAnchor={
                key: before[key] for key in (
                    "pageId", "phase", "sequence", "guestBootId",
                    "guestReceiveMonotonicNs", "guestSendMonotonicNs",
                )
            })
            (trial / "input-injection.json").write_text(json.dumps(injection), encoding="utf-8")
            cases["input injection non-measuring anchor"] = (root, "must reference a measuring anchor")

            root = fresh("duplicate-page-id")
            make_run(root, "Probe-06-round3-B")
            first = json.loads((root / "Probe-06-round3-B/guest-results/01-mixed/browser.json")
                               .read_text(encoding="utf-8"))["browserGuestAnchors"]["pageId"]
            trial = root / "Probe-06-round3-B/guest-results/02-webgl"
            second_browser = json.loads((trial / "browser.json").read_text(encoding="utf-8"))
            old_id = second_browser["browserGuestAnchors"]["pageId"]
            second_browser["browserGuestAnchors"]["pageId"] = first
            for sample in second_browser["browserGuestAnchors"]["samples"]:
                sample["pageId"] = first
            (trial / "browser.json").write_text(json.dumps(second_browser), encoding="utf-8")
            log_path = trial / "browser-anchors.jsonl"
            log_rows = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines()]
            for row in log_rows:
                row["pageId"] = first
            log_path.write_text("".join(json.dumps(row) + "\n" for row in log_rows), encoding="utf-8")
            rewrite_json(trial / "input-injection.json", lambda data: data.update(
                pageId=first,
                measuringAnchor=dict(data["measuringAnchor"], pageId=first),
            ))
            self.assertNotEqual(first, old_id)
            cases["duplicate pageId within run"] = (root, "duplicate browser anchor pageId")

            root = fresh("duplicate-json-key")
            make_run(root, "Probe-06-round3-B")
            path = root / "Probe-06-round3-B/guest-results/01-mixed/browser.json"
            text = path.read_text(encoding="utf-8")
            path.write_text(text[:-1] + ',\n  "workload": "mixed"\n}\n', encoding="utf-8")
            cases["duplicate JSON key"] = (root, "duplicate JSON key")

            root = fresh("nonfinite-json")
            make_run(root, "Probe-06-round3-B")
            path = root / "Probe-06-round3-B/guest-results/01-mixed/browser.json"
            path.write_text(path.read_text(encoding="utf-8").replace(
                '"drawMs": 0', '"drawMs": NaN', 1,
            ), encoding="utf-8")
            cases["nonfinite JSON value"] = (root, "nonfinite JSON value")

            for name, (case_root, match) in cases.items():
                with self.subTest(case=name):
                    self.assert_profile_rejected(case_root, match)

    def test_legacy_no_anchors_and_explicit_opt_in(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            guest = make_run(root, "legacy", anchors=False)
            _, profile = PROFILE.build_profile(root)
            self.assertIs(profile["runs"][0]["anchors"], False)
            self.assertTrue(all(page["pageId"] is None for page in profile["pages"]))
            rewrite_json(guest / "context.json", lambda data: data.update(anchors=True))
            self.assert_profile_rejected(root, "inconsistent anchor evidence")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            guest = make_run(root, "new")
            rewrite_json(guest / "context.json", lambda data: data.update(anchors=True))
            self.assert_profile_rejected(root, "missing anchored input evidence")
            for path in guest.glob("*/browser.json"):
                rewrite_json(path, lambda data: data.update(inputSamples=[dict(key=k) for k in "abcde"]))
            _, profile = PROFILE.build_profile(root)
            self.assertTrue(profile["runs"][0]["anchors"])
            (guest / "01-mixed/input-injection.json").unlink()
            self.assert_profile_rejected(root, "missing anchored input evidence")

    def test_missing_or_incomplete_evidence_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            run = "Probe-06-round3-B"

            def fresh(name, repeat_count=1, anchors=True):
                root = base / name
                root.mkdir(parents=True)
                make_run(root, run, label=run, repeat_count=repeat_count, anchors=anchors)
                return root, root / run / "guest-results"

            root, guest = fresh("missing-run")
            (root / "Probe-07-round4-A").mkdir()
            self.assert_profile_rejected(root, "missing path")

            root, guest = fresh("missing-context")
            (guest / "context.json").unlink()
            self.assert_profile_rejected(root)

            root, guest = fresh("context-missing-boot")
            rewrite_json(guest / "context.json", lambda data: {k:v for k,v in data.items() if k != "boot_id"})
            self.assert_profile_rejected(root)

            root, guest = fresh("context-bad-repeat")
            rewrite_json(guest / "context.json", lambda data: data.update(repeat_count=7))
            self.assert_profile_rejected(root)

            root, guest = fresh("missing-page-dir")
            (guest / "02-webgl/browser.json").unlink()
            (guest / "02-webgl/guest-load.jsonl").unlink()
            (guest / "02-webgl/browser-anchors.jsonl").unlink()
            (guest / "02-webgl/input-injection.json").unlink()
            (guest / "02-webgl").rmdir()
            self.assert_profile_rejected(root, "page directories differ")

            root, guest = fresh("extra-page-dir")
            (guest / "03-extra").mkdir()
            self.assert_profile_rejected(root, "page directories differ")

            root, guest = fresh("missing-browser")
            (guest / "01-mixed/browser.json").unlink()
            self.assert_profile_rejected(root)

            root, guest = fresh("empty-frames")
            rewrite_json(guest / "01-mixed/browser.json", lambda data: data.update(frames=[]))
            self.assert_profile_rejected(root, "frames missing")

            root, guest = fresh("no-measured-intervals")
            rewrite_json(guest / "01-mixed/browser.json", lambda data: data.update(frames=data["frames"][:1]))
            self.assert_profile_rejected(root, "no measured interval")

            root, guest = fresh("missing-round-trip")
            rewrite_json(guest / "01-mixed/browser.json", lambda data:
                         data["browserGuestAnchors"]["samples"][0].update(browserRoundTripMs=None))
            self.assert_profile_rejected(root, "round-trip mismatch")

            root, guest = fresh("missing-load")
            (guest / "01-mixed/guest-load.jsonl").unlink()
            self.assert_profile_rejected(root, "missing guest-load")

            root, guest = fresh("short-load")
            (guest / "01-mixed/guest-load.jsonl").write_text(
                json.dumps({"monotonic": 0.5}) + "\n", encoding="utf-8")
            self.assert_profile_rejected(root, "insufficient guest resource samples")

            root, guest = fresh("unordered-load")
            (guest / "01-mixed/guest-load.jsonl").write_text(
                json.dumps({"monotonic": 1.0}) + "\n" +
                json.dumps({"monotonic": 1.0}) + "\n", encoding="utf-8")
            self.assert_profile_rejected(root, "strictly increase")

            root, guest = fresh("missing-anchor-log")
            (guest / "01-mixed/browser-anchors.jsonl").unlink()
            self.assert_profile_rejected(root, "missing browser-anchors")

            root, guest = fresh("short-anchors")
            rewrite_json(guest / "01-mixed/browser.json",
                         lambda data: data["browserGuestAnchors"].update(
                             samples=data["browserGuestAnchors"]["samples"][:6]))
            self.assert_profile_rejected(root, "samples incomplete")

            root, guest = fresh("truncated-anchor-log")
            log_path = guest / "01-mixed/browser-anchors.jsonl"
            lines = log_path.read_text(encoding="utf-8").splitlines()
            log_path.write_text("\n".join(lines[:-1]) + "\n", encoding="utf-8")
            self.assert_profile_rejected(root, "count mismatch")

            root, guest = fresh("hidden-browser")
            rewrite_json(guest / "01-mixed/browser.json",
                         lambda data: data.update(visibility="hidden"))
            self.assert_profile_rejected(root, "not a valid visible run")

            root = base / "no-runs"
            root.mkdir()
            self.assert_profile_rejected(root, "no run directories")

    def test_probes_metadata_directory_is_only_allowed_extra_directory(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            run = "Probe-06-round3-B"

            def fresh(name):
                root = base / name
                root.mkdir(parents=True)
                guest = make_run(root, run, label=run)
                return root, guest

            root, guest = fresh("allowed")
            probes = guest / "probes"
            (probes / "nested").mkdir(parents=True)
            (probes / "session.json").write_text('{"ok": true}\n', encoding="utf-8")
            (probes / "nested" / "glxinfo.json").write_text('{"ok": true}\n', encoding="utf-8")
            _, profile = PROFILE.build_profile(root)
            self.assertEqual({page["path"] for page in profile["pages"]}, {
                f"{run}/guest-results/01-mixed/browser.json",
                f"{run}/guest-results/02-webgl/browser.json",
            })

            root, guest = fresh("probes-browser-json")
            (guest / "probes").mkdir()
            (guest / "probes" / "browser.json").write_text("{}", encoding="utf-8")
            self.assert_profile_rejected(root, "must not contain browser.json")

            root, guest = fresh("probes-nested-browser-json")
            (guest / "probes" / "nested").mkdir(parents=True)
            (guest / "probes" / "nested" / "browser.json").write_text("{}", encoding="utf-8")
            self.assert_profile_rejected(root, "must not contain browser.json")

            root, guest = fresh("probes-symlink")
            target = base / "probes-target"
            target.mkdir()
            (target / "session.json").write_text("{}", encoding="utf-8")
            make_redirect(guest / "probes", target, True)
            self.assert_profile_rejected(root, "redirected path")

            root, guest = fresh("probes-inner-link")
            (guest / "probes").mkdir()
            (guest / "probes" / "session.json").write_text("{}", encoding="utf-8")
            make_redirect(guest / "probes" / "linked", guest / "probes" / "session.json", False)
            self.assert_profile_rejected(root, "must not contain links")

            root, guest = fresh("extra-directory")
            (guest / "extra").mkdir()
            self.assert_profile_rejected(root, "page directories differ")

            root, guest = fresh("probes-prefix-directory")
            (guest / "probes-copy").mkdir()
            self.assert_profile_rejected(root, "page directories differ")

            root, guest = fresh("probes-file")
            (guest / "probes").write_text("not a directory", encoding="utf-8")
            self.assert_profile_rejected(root, "must be a directory")

    def test_does_not_fabricate_pairing_identity(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            make_run(root, "run-01", label="alpha", repeat_count=1)
            make_run(root, "run-02", label="beta", repeat_count=1)
            _, profile = PROFILE.build_profile(root)
            self.assertEqual(len(profile["runs"]), 2)
            for item in profile["runs"]:
                for key in ("group", "pair", "arm", "sequence", "retry"):
                    self.assertIsNone(item[key], (item["run"], key))
            self.assertNotIn("paired", profile)
            self.assertNotIn("pairs", profile)
            self.assertEqual({page["run"] for page in profile["pages"]}, {"run-01", "run-02"})

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            make_run(root, "Probe-06-round3-A", label="Probe-06-round3-A", repeat_count=1)
            make_run(root, "run-generic", label="generic-label", repeat_count=1)
            _, profile = PROFILE.build_profile(root)
            by_run = {item["run"]: item for item in profile["runs"]}
            explicit = by_run["Probe-06-round3-A"]
            self.assertEqual(
                (explicit["group"], explicit["sequence"], explicit["pair"], explicit["arm"]),
                ("Probe", 6, 3, "A"),
            )
            generic = by_run["run-generic"]
            for key in ("group", "pair", "arm", "sequence", "retry"):
                self.assertIsNone(generic[key])
            self.assertFalse(any(
                item["run"] == "Probe-06-round3-B" for item in profile["runs"]
            ))

    def test_links_outside_page_paths_and_existing_profile_are_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            run = "Probe-06-round3-B"

            root = base / "run-symlink"
            root.mkdir()
            outside = base / "outside-run"
            make_run(base / "run-symlink-holder", run, label=run)
            os.rename(base / "run-symlink-holder" / run, outside)
            make_redirect(root / run, outside, True)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "guest-symlink"
            root.mkdir()
            holder = base / "guest-symlink-holder"
            make_run(holder, run, label=run)
            (root / run).mkdir()
            make_redirect(root / run / "guest-results", holder / run / "guest-results", True)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "context-symlink"
            root.mkdir()
            guest = make_run(root, run, label=run)
            os.rename(guest / "context.json", guest / "real-context.json")
            make_redirect(guest / "context.json", guest / "real-context.json", False)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "page-symlink"
            root.mkdir()
            guest = make_run(root, run, label=run)
            os.rename(guest / "02-webgl", base / "real-webgl")
            make_redirect(guest / "02-webgl", base / "real-webgl", True)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "browser-symlink"
            root.mkdir()
            guest = make_run(root, run, label=run)
            trial = guest / "01-mixed"
            os.rename(trial / "browser.json", trial / "real-browser.json")
            make_redirect(trial / "browser.json", trial / "real-browser.json", False)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "anchor-log-symlink"
            root.mkdir()
            guest = make_run(root, run, label=run)
            trial = guest / "01-mixed"
            os.rename(trial / "browser-anchors.jsonl", trial / "real-anchors.jsonl")
            make_redirect(trial / "browser-anchors.jsonl", trial / "real-anchors.jsonl", False)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "input-symlink"
            root.mkdir()
            guest = make_run(root, run, label=run)
            trial = guest / "01-mixed"
            os.rename(trial / "input-injection.json", trial / "real-injection.json")
            make_redirect(trial / "input-injection.json", trial / "real-injection.json", False)
            self.assert_profile_rejected(root, "redirected path")

            root = base / "nested-browser"
            root.mkdir()
            guest = make_run(root, run, label=run)
            nested = guest / "01-mixed" / "nested"
            nested.mkdir()
            (nested / "browser.json").write_text("{}", encoding="utf-8")
            self.assert_profile_rejected(root, "outside an immediate page directory")

            root = base / "existing-profile"
            root.mkdir()
            make_run(root, run, label=run)
            profile_path = root / "profile.json"
            profile_path.write_text('{"sentinel": true}\n', encoding="utf-8")
            result = run_script(PROFILE_SCRIPT, root)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(profile_path.read_text(encoding="utf-8"), '{"sentinel": true}\n')


if __name__ == "__main__":
    unittest.main()
