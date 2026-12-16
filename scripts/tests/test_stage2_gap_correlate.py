"""Unit tests for read-only browser-gap clock correlation."""

import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / "stage2-gap-correlate.py"
SPEC = importlib.util.spec_from_file_location("stage2_gap_correlate", SCRIPT)
ANALYZER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ANALYZER)


class InterpolationTests(unittest.TestCase):
    def test_interpolates_between_anchors(self):
        self.assertEqual(ANALYZER.interpolate([(0, 10), (20, 50)], 5), 20)
        self.assertEqual(ANALYZER.interpolate([(0, 10), (20, 50)], 20), 50)

    def test_rejects_extrapolation(self):
        with self.assertRaisesRegex(ValueError, "outside clock anchors"):
            ANALYZER.interpolate([(0, 10), (20, 50)], 21)

    def test_rejects_duplicate_anchor_inputs(self):
        with self.assertRaisesRegex(ValueError, "strictly increasing"):
            ANALYZER.interpolate([(0, 10), (0, 20), (2, 30)], 1)


class LoadGapTests(unittest.TestCase):
    def test_finds_monitor_gaps_and_ignores_normal_samples(self):
        points = [0, 500_000_000, 1_800_000_000]
        self.assertEqual(
            ANALYZER.load_gaps(points),
            [(500_000_000, 1_800_000_000, 1_300_000_000)],
        )

    def test_ignores_gaps_at_the_resource_sampling_tolerance(self):
        self.assertEqual(ANALYZER.load_gaps([0, 750_000_000]), [])


class EvidenceTests(unittest.TestCase):
    def analyze_frames(self, timestamps, valid=True):
        run = "Probe-06-round3-B-retry1"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            trial = root / run / "guest-results" / "02-webgl"
            trial.mkdir(parents=True)
            (root / "profile.json").write_text(json.dumps({
                "runs": [{"run": run, "arm": "B", "pair": 3, "group": "Probe"}],
                "pages": [{"run": run, "load": "webgl"}],
            }), encoding="utf-8")
            anchors = [dict(phase=phase, browserBeforeMs=ms - 2, browserAfterMs=ms + 2,
                            browserRoundTripMs=4, guestReceiveMonotonicNs=ns,
                            guestSendMonotonicNs=ns, pageId="page", guestBootId="boot")
                       for phase, ms, ns in [("before-warmup", 100, 1_100_000_000),
                                             ("after-measurement", 1400, 2_400_000_000)]]
            frames = [dict(index=i, measured=True, raf=raf, callbackStart=callback, drawMs=0)
                      for i, (raf, callback) in enumerate(timestamps)]
            calibration = {"samples": anchors}
            if valid is not None:
                calibration["valid"] = valid
            (trial / "browser.json").write_text(json.dumps({
                "workload": "webgl", "validVisibleRun": True, "visibility": "visible",
                "browserGuestAnchors": calibration, "frames": frames,
            }), encoding="utf-8")
            (trial / "guest-load.jsonl").write_text(
                '\n'.join(json.dumps({"monotonic": s}) for s in [0.7, 1.2, 2.5, 3.0]),
                encoding="utf-8",
            )
            return ANALYZER.analyze(root)

    def test_keeps_unaligned_gap_and_reports_overlap_in_retry(self):
        unaligned, aligned = self.analyze_frames([(0, 0), (200, 200), (216, 216), (1250, 1250)])
        self.assertEqual(unaligned["frame"], 1)
        self.assertEqual(aligned["run"], "Probe-06-round3-B-retry1")
        self.assertEqual(aligned["frame"], 3)
        self.assertEqual(aligned["max_browser_anchor_half_rtt_ms"], 2)
        for key in ("raf_window", "callback_window"):
            self.assertEqual(unaligned[key]["alignment"], "outside_anchors")
            self.assertIsNone(unaligned[key]["guest_load_gaps_over_750_ms"])
            self.assertEqual(aligned[key]["alignment"], "aligned")
            self.assertEqual(aligned[key]["guest_load_gaps_over_750_ms"], [{
                "start_ns": 1_200_000_000, "end_ns": 2_500_000_000,
                "sample_gap_ms": 1300, "overlap_ms": 1034,
            }])

    def test_raf_only_stall_has_independent_overlaps(self):
        event, = self.analyze_frames([(150, 368), (372, 372)])
        self.assertEqual((event["raf_ms"], event["callback_ms"]), (222, 4))
        self.assertNotIn("guest_load_gaps_over_750_ms", event)
        for key, start_ns, overlap_ms in [("raf_window", 1_150_000_000, 172),
                                          ("callback_window", 1_368_000_000, 4)]:
            window = event[key]
            self.assertEqual(window["guest_monotonic_start_ns"], start_ns)
            self.assertEqual(window["guest_monotonic_end_ns"], 1_372_000_000)
            gap, = window["guest_load_gaps_over_750_ms"]
            self.assertEqual(gap["overlap_ms"], overlap_ms)

    def test_one_unbracketed_window_does_not_hide_the_other(self):
        event, = self.analyze_frames([(0, 120), (180, 190)])
        self.assertEqual(event["raf_window"]["alignment"], "outside_anchors")
        self.assertIsNone(event["raf_window"]["guest_load_gaps_over_750_ms"])
        self.assertEqual(event["callback_window"]["alignment"], "aligned")
        self.assertEqual(event["callback_window"]["guest_load_gaps_over_750_ms"], [])

    def test_invalid_or_missing_valid_flag_preserves_only_raw_timing(self):
        for valid in (False, None, "false"):
            with self.subTest(valid=valid):
                event, = self.analyze_frames([(220, 230), (420, 450)], valid)
                self.assertEqual((event["raf_ms"], event["callback_ms"]), (200, 220))
                self.assertIsNone(event["max_browser_anchor_half_rtt_ms"])
                for key in ("raf_window", "callback_window"):
                    window = event[key]
                    self.assertEqual(window["alignment"], "invalid_anchors")
                    self.assertIsNone(window["guest_monotonic_start_ns"])
                    self.assertIsNone(window["guest_monotonic_end_ns"])
                    self.assertIsNone(window["guest_load_gaps_over_750_ms"])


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


class ProfilePathTests(unittest.TestCase):
    RUN = "Probe-06-round3-B"

    def write_page(self, root, directory, workload, gap_ms, run=None):
        run_name = run or self.RUN
        trial = root / run_name / "guest-results" / directory
        trial.mkdir(parents=True, exist_ok=True)
        anchors = [dict(phase=phase, browserBeforeMs=ms - 2, browserAfterMs=ms + 2,
                        browserRoundTripMs=4, guestReceiveMonotonicNs=ns,
                        guestSendMonotonicNs=ns, pageId="page", guestBootId="boot")
                   for phase, ms, ns in [("before-warmup", 100, 1_100_000_000),
                                         ("after-measurement", 1400, 2_400_000_000)]]
        frames = [dict(index=index, measured=True, raf=timestamp, callbackStart=timestamp, drawMs=0)
                  for index, timestamp in enumerate((100, 110, 110 + gap_ms))]
        (trial / "browser.json").write_text(json.dumps({
            "workload": workload, "validVisibleRun": True, "visibility": "visible",
            "browserGuestAnchors": {"valid": True, "samples": anchors},
            "frames": frames,
        }), encoding="utf-8")
        (trial / "guest-load.jsonl").write_text(
            "\n".join(json.dumps({"monotonic": value}) for value in (0.7, 1.2, 2.5, 3.0)),
            encoding="utf-8",
        )
        return trial

    def write_profile(self, root, pages, runs=None):
        if runs is None:
            runs = [{"run": self.RUN, "arm": "B", "pair": 3, "group": "Probe"}]
        (root / "profile.json").write_text(
            json.dumps({"runs": runs, "pages": pages}), encoding="utf-8",
        )

    def test_summary_path_selects_exact_repeated_load_pages(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            layout = [("01-mixed", "mixed", 101), ("02-webgl", "webgl", 102),
                      ("03-webgl", "webgl", 103), ("04-mixed", "mixed", 104)]
            pages = []
            for directory, load, gap in layout:
                self.write_page(root, directory, load, gap)
                pages.append({
                    "run": self.RUN,
                    "load": load,
                    "path": f"{self.RUN}/guest-results/{directory}/browser.json",
                })
            self.write_profile(root, pages)
            events = ANALYZER.analyze(root)
            self.assertEqual([event["raf_ms"] for event in events], [101, 102, 103, 104])
            self.assertEqual([event["path"] for event in events], [page["path"] for page in pages])
            self.assertEqual([event["workload"] for event in events],
                             ["mixed", "webgl", "webgl", "mixed"])
            self.assertTrue(all(event["raf_window"]["alignment"] == "aligned" for event in events))

    def test_page_identity_and_guest_load_are_checked_against_selected_path(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            trial = self.write_page(root, "01-mixed", "mixed", 101)
            page = dict(run=self.RUN, load="mixed", path=f"{self.RUN}/guest-results/01-mixed/browser.json")
            for change in (dict(boot_id="other"), dict(pageId="other"), dict(guestBootId="other"),
                           dict(page=2), dict(round=2), dict(anchors=False), dict(label="other")):
                with self.subTest(change=change):
                    self.write_profile(root, [dict(page, **change)])
                    with self.assertRaises(ValueError):
                        ANALYZER.analyze(root)
            self.write_profile(root, [page], runs=[dict(run=self.RUN, repeat_count=1)])
            with self.assertRaisesRegex(ValueError, "incomplete page list"):
                ANALYZER.analyze(root)
            self.write_profile(root, [page])
            load = trial / "guest-load.jsonl"
            load.rename(root / "outside.jsonl")
            make_redirect(load, root / "outside.jsonl", False)
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)

    def test_summary_path_rejects_escape_and_wrong_shape(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            self.write_page(root, "01-mixed", "mixed", 101)
            self.write_page(root, "01-mixed", "mixed", 102, run="other-run")
            absolute = (root / self.RUN / "guest-results" / "01-mixed" / "browser.json").resolve()
            cases = [
                f"../{self.RUN}/guest-results/01-mixed/browser.json",
                f"{self.RUN}/guest-results/../guest-results/01-mixed/browser.json",
                str(absolute),
                f"other-run/guest-results/01-mixed/browser.json",
                f"{self.RUN}/guest-results/01-mixed/other.json",
                f"{self.RUN}/guest-results/01-mixed/sub/browser.json",
                f"{self.RUN}/guest-results/browser.json",
                f"{self.RUN}/guest-results/1-mixed/browser.json",
                f"{self.RUN}/guest-results/001-mixed/browser.json",
                f"{self.RUN}\\guest-results\\01-mixed\\browser.json",
            ]
            for raw_path in cases:
                with self.subTest(raw_path=raw_path):
                    self.write_profile(root, [{
                        "run": self.RUN, "load": "mixed", "path": raw_path,
                    }])
                    with self.assertRaises(ValueError):
                        ANALYZER.analyze(root)
            self.write_profile(root, [{
                "run": self.RUN, "load": "mixed",
                "path": f"{self.RUN}/guest-results/01-mixed/browser.json",
            }, {
                "run": self.RUN, "load": "webgl",
                "path": f"{self.RUN}/guest-results/01-mixed/browser.json",
            }])
            with self.assertRaisesRegex(ValueError, "does not match load"):
                self.write_page(root, "01-webgl", "webgl", 103)
                ANALYZER.analyze(root)

    def test_summary_path_rejects_duplicate_resolution(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            self.write_page(root, "01-mixed", "mixed", 101)
            path = f"{self.RUN}/guest-results/01-mixed/browser.json"
            self.write_profile(root, [
                {"run": self.RUN, "load": "mixed", "path": path},
                {"run": self.RUN, "load": "mixed", "path": path},
            ])
            with self.assertRaisesRegex(ValueError, "duplicate browser result"):
                ANALYZER.analyze(root)
            self.write_profile(root, [
                {"run": self.RUN, "load": "mixed", "path": path},
                {"run": self.RUN, "load": "mixed"},
            ])
            with self.assertRaisesRegex(ValueError, "duplicate browser result"):
                ANALYZER.analyze(root)

    def test_legacy_profile_lookup_rejects_repeated_load_ambiguity(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            self.write_page(root, "02-webgl", "webgl", 101)
            self.write_profile(root, [{"run": self.RUN, "load": "webgl"}])
            self.assertEqual(len(ANALYZER.analyze(root)), 1)
            self.write_page(root, "03-webgl", "webgl", 102)
            with self.assertRaisesRegex(ValueError, "expected one webgl browser result"):
                ANALYZER.analyze(root)

    def test_rejects_symlinked_paths_in_new_and_legacy_profiles(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            run = root / self.RUN
            guest = run / "guest-results"
            guest.mkdir(parents=True)

            self.write_page(root, "real-mixed", "mixed", 101)
            os.rename(guest / "real-mixed", guest / "target-mixed")
            make_redirect(guest / "01-mixed", guest / "target-mixed", True)
            new_page = {
                "run": self.RUN, "load": "mixed",
                "path": f"{self.RUN}/guest-results/01-mixed/browser.json",
            }
            self.write_profile(root, [new_page])
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)
            self.write_profile(root, [{"run": self.RUN, "load": "mixed"}])
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)

            os.unlink(guest / "01-mixed")
            self.write_page(root, "01-mixed", "mixed", 101)
            trial = guest / "01-mixed"
            os.rename(trial / "browser.json", trial / "real-browser.json")
            make_redirect(trial / "browser.json", trial / "real-browser.json", False)
            self.write_profile(root, [new_page])
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)
            self.write_profile(root, [{"run": self.RUN, "load": "mixed"}])
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)

            outside = root / "outside-run"
            self.write_page(root, "01-mixed", "mixed", 101, run="outside-run")
            self.write_profile(root, [new_page],
                               runs=[{"run": self.RUN, "arm": "B", "pair": 3, "group": "Probe"}])
            make_redirect(root / "linked-run", outside, True)
            self.write_profile(root, [{
                "run": "linked-run", "load": "mixed",
                "path": "linked-run/guest-results/01-mixed/browser.json",
            }], runs=[{"run": "linked-run", "arm": "B", "pair": 3, "group": "Probe"}])
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)

            profile_target = root / "profile-target.json"
            (root / "profile.json").rename(profile_target)
            make_redirect(root / "profile.json", profile_target, False)
            with self.assertRaisesRegex(ValueError, "symlink or junction"):
                ANALYZER.analyze(root)


if __name__ == "__main__":
    unittest.main()
