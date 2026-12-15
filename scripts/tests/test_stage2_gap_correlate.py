"""Unit tests for read-only browser-gap clock correlation."""

import importlib.util
import json
from pathlib import Path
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


if __name__ == "__main__":
    unittest.main()
