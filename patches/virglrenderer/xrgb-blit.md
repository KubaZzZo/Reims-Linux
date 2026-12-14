This experimental patch adds an explicitly enabled same-context path for the
KWin XRGB vertical blits observed on 2026-12-14. Apply `xrgb-blit.patch` to the
controlled source that already contains the Windows build and H.264 patches.
The input renderer SHA-256 is recorded in `xrgb-blit-manifest.json`.

Set `REIMS_XRGB_BLIT=1` in the QEMU process environment to enable the path.
Every other value, including an unset variable, retains the existing dispatch.
The first successful path execution per process emits the following stderr line.

```text
REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear
```

The admitted operation is desktop GL, single-level, single-layer, single-sample
2D B8G8R8X8_UNORM to R8G8B8A8_UNORM with equal extents and vertical inversion.
An R8G8B8A8_SRGB destination allocation is admitted only through a distinct
UNORM view. Both actual GL view internal formats must be GL_RGBA8. The path
rejects external/imported storage, red/blue conversions, manual gamma,
scaling, scissors, alpha blending and configured conditional rendering.
The request's render-condition-enable flag can be set when no condition is
configured, matching the observed 194-row operation. Viewport-array support is
required to query and restore every indexed scissor enable bit.

A framebuffer blit copies color in the current context. A scissored clear then
writes alpha=1 only inside the destination rectangle, leaving its RGB intact.
Private per-subcontext FBOs preserve guest and general-blitter attachments and
buffer selections. The helper restores separate read/draw FBO bindings, the
current texture binding, color mask index zero, scissor box index zero, every
scissor enable bit, framebuffer-sRGB enable and rasterizer-discard enable. It
queries GL_MAX_VIEWPORTS and allocates the enable array to that exact size,
falling back if the count is invalid or allocation fails. Before the blit it
calls global glDisable(GL_SCISSOR_TEST), then enables only index zero for the
alpha clear. Afterwards it explicitly enables or disables each saved index.
Other scissor boxes and color masks are never changed. Temporary views
are detached before the existing caller deletes them. Private FBOs are deleted
with the owning subcontext. No fence or context synchronization calls change.
Incomplete FBOs or unexpected actual formats use the existing fallback.

Run the admission and GL-state model tests with a native C compiler.

```sh
python3 scripts/tests/xrgb_blit_test.py --cc cc
```

The test compiles the C helper extracted from the shipping patch with warnings
as errors and undefined-behavior sanitization. It covers the 44-row UNORM and
194-row SRGB-allocation/UNORM-view cases, 60 rejection conditions and 5,120
state combinations. These span 1/4/16/37/65 viewport counts, all-on, all-off,
index-zero-only and mixed scissor enables, color masks and relevant enables.
The test also covers a non-origin destination rectangle, fallback state
preservation and the once-only marker. It rejects a mutation that restores
the previous indexed-only disable.
It models GL calls. Actual driver pixel correctness, GL errors, DLL compilation
and performance require separate validation of the final candidate binary.

Disable the variable or restore the prior candidate DLL to roll back. The
stable runtime is outside the scope of this patch. Performance acceptance
requires interleaved A/B sampling and validation of RGB, opaque alpha, vertical
orientation and untouched pixels outside the destination rectangle.

The scissor correction follows the user's Intel GL test of candidate 9edbde7.
With global scissor enabled that candidate failed 130 of 514 pixels, while
index-zero mode passed. A global disable made the control test pass. The
previous model covered only index zero and missed this driver-sensitive case.
The correction passed the expanded model. Subsequent recorded Intel real-GL
results and the rejected VM experiment are documented below.

The supplied p2probe-01-round1-B qemu.stderr.log lines 9 and 10 were checked
against admission. Both have storage 0x43, nonimported GL_TEXTURE_2D resources,
one layer, no mipmaps or samples, no allocation override, no manual gamma,
identity RGB swizzle and in-bounds vertically flipped equal-size rectangles.
Line 9 uses source texture 7 and destination texture 22 with distinct UNORM
view 56 over SRGB storage. Line 10 uses source 7 and UNORM destination/view 49.
These logged resource and request fields are eligible. The request condition
flag on line 9 is allowed only when no conditional render is configured.
The log omits cond_render_q_id, cond_render_gl_mode and the actual GL format
queries, so it cannot establish that the full runtime guard will pass.


The 2026-12-14 candidate experiment is rejected for strict acceptance. The
review source is `D:/reims-p2-1214/.debug/runs/xrgb-review.json`, specifically
`retry_review`. It records audit_valid=true, complete=false,
comparison_eligible=false and hardware_cold_boot_acceptance=failed. There are
11 cold-boot attempts and 10 complete valid measurements, each containing
Mixed and WebGL trials, for 20 workload trials. Original attempt 10 failed in
PEI with `WHPX: Unexpected VP exit code 4` before SSH readiness and produced
no measurement. The replacement supplies exploratory round-5 B data and does
not erase the failed cold boot. The failure cause remains unestablished.

The actual supplied candidate DLL is
`D:/reims-p2-1214/.debug/runs/xrgb/libvirglrenderer-1.dll`, 3,386,368 bytes,
with SHA-256 `1afb386f4a287128899e32f14c3f36da449d9abf285707ed1c0ad887bf33fde3`.
`xrgb/verified.json` records equal supplied/build-output hashes and the current
patch hash. Its scope is offline consistency and provenance checks. It does
not independently establish that the DLL was compiled from those source bytes.
The manifest retains its original fields and types. binaryBuilt=true records
the supplied candidate, while hardwareValidated=false retains the overall
acceptance failure.

The recorded `gl-fixed/all-index-results.txt` and `gl-fixed/index0-results.txt`
each report 514 cases and zero failures, with byte-exact CPU-reference pixels
and ambient-state checks on Intel Iris Xe, GL 4.6, driver 31.0.101.3959.
`gl-fixed/build-manifest.json` binds the extracted helper to the current patch
SHA-256. These pixel tests do not establish complete VM or performance acceptance.

All five B boots have a hit marker and all five A boots have none. The marker
is once per process and does not quantify the number or timing of fast blits.
B rounds 2 and 3 show substantial regressions. The complete valid trial data
are retained below. Rates are browser rAF frequency, and all intervals are ms.
These measurements do not establish compositor FPS or actual displayed FPS.

| Boot | Workload | rAF Hz | P95 ms | P99 ms | Max ms | >100 ms / intervals |
|---|---|---:|---:|---:|---:|---:|
| xrgbAB-01-round1-A | mixed | 58.250 | 17.32 | 33.78 | 101.28 | 1/1166 |
| xrgbAB-01-round1-A | webgl | 57.979 | 17.36 | 33.42 | 134.62 | 2/1161 |
| xrgbAB-02-round1-B | mixed | 59.252 | 17.30 | 17.50 | 116.98 | 1/1186 |
| xrgbAB-02-round1-B | webgl | 59.950 | 17.28 | 17.44 | 33.02 | 0/1200 |
| xrgbAB-03-round2-B | mixed | 19.426 | 112.62 | 150.74 | 174.02 | 28/389 |
| xrgbAB-03-round2-B | webgl | 23.943 | 84.10 | 117.72 | 307.68 | 12/480 |
| xrgbAB-04-round2-A | mixed | 59.240 | 17.26 | 17.48 | 82.04 | 0/1185 |
| xrgbAB-04-round2-A | webgl | 59.193 | 17.28 | 17.56 | 70.00 | 0/1185 |
| xrgbAB-05-round3-A | mixed | 57.711 | 17.38 | 37.36 | 99.90 | 0/1155 |
| xrgbAB-05-round3-A | webgl | 58.427 | 17.32 | 33.54 | 83.32 | 0/1170 |
| xrgbAB-06-round3-B | mixed | 24.682 | 88.42 | 165.82 | 263.60 | 15/497 |
| xrgbAB-06-round3-B | webgl | 33.922 | 66.68 | 83.56 | 99.86 | 0/680 |
| xrgbAB-07-round4-B | mixed | 59.499 | 17.28 | 17.48 | 66.92 | 0/1191 |
| xrgbAB-07-round4-B | webgl | 60.001 | 17.24 | 17.36 | 17.56 | 0/1202 |
| xrgbAB-08-round4-A | mixed | 58.686 | 17.34 | 33.30 | 75.60 | 0/1175 |
| xrgbAB-08-round4-A | webgl | 54.965 | 17.38 | 67.60 | 230.34 | 3/1101 |
| xrgbAB-09-round5-A | mixed | 58.750 | 17.34 | 33.30 | 85.66 | 0/1176 |
| xrgbAB-09-round5-A | webgl | 59.024 | 17.28 | 32.94 | 60.04 | 0/1182 |
| xrgbRetry-10-round5-B | mixed | 59.649 | 17.28 | 17.46 | 50.06 | 0/1194 |
| xrgbRetry-10-round5-B | webgl | 59.999 | 17.26 | 17.42 | 17.54 | 0/1200 |

Across all intervals, Mixed >100 ms events are A 1/5857 and B 44/4457.
WebGL >100 ms events are A 5/5799 and B 12/4762. These are threshold counts
with their full denominators. Group medians must not hide the poor B rounds.
The observations associate regressions with these B runs. They do not establish
whether the fast path, driver behavior, host scheduling or another factor caused
them. No same-run ETW, compositor frame-time, actual Present or physical output
measurement was collected.

The experiment context reports 19/20 about:support captures, with
`xrgbAB-06-round3-B` Mixed missing. This documentation update has not separately
audited those captures. `xrgb-clocks.json` contains 10 boot groups. Eight are
consistent with the explicitly assumed 1000 ppm drift bound, with conditional
continuous uncertainty ceilings from 2.928968 to 5.427868 ms.
Round-4 A and replacement round-5 B reject that bound, requiring at least
1515.938 and 1202.906 ppm respectively. All groups record guest wall-clock
discontinuities. Those conditional QPC/monotonic bounds do not supply the
missing cross-layer causal evidence or physical latency measurements.

The complete result index uses the following read-only evidence root.
`D:/reims-p2-1214/.debug/runs/`

- `xrgb-review.json#/retry_review` contains all valid boots, per-trial results,
  group aggregates, paired deltas and the original failed attempt.
- `xrgb-clocks.json` contains clock correlation assumptions and consistency checks.
- `gl-fixed/build-manifest.json`, `gl-fixed/all-index-results.txt` and
  `gl-fixed/index0-results.txt` contain the real-GL helper provenance and results.
- `xrgb/verified.json` contains offline candidate provenance and DLL hashes.
- Each valid boot below contains `guest-results/01-mixed/browser.json` and
  `guest-results/02-webgl/browser.json`. The manifest lists every full result path.

- `xrgbAB/xrgbAB-01-round1-A/`
- `xrgbAB/xrgbAB-02-round1-B/`
- `xrgbAB/xrgbAB-03-round2-B/`
- `xrgbAB/xrgbAB-04-round2-A/`
- `xrgbAB/xrgbAB-05-round3-A/`
- `xrgbAB/xrgbAB-06-round3-B/`
- `xrgbAB/xrgbAB-07-round4-B/`
- `xrgbAB/xrgbAB-08-round4-A/`
- `xrgbAB/xrgbAB-09-round5-A/`
- `xrgbRetry/xrgbRetry-10-round5-B/` supplies the exploratory replacement.
- `xrgbAB/xrgbAB-10-round5-B/` retains the failed original attempt.

Keep this experiment disabled by default. The evidence does not authorize
stable-runtime promotion or a Stage 2 completion claim. Unsetting
REIMS_XRGB_BLIT retains the existing dispatch and is the feature rollback.
