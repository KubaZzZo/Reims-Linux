# P2 prepare_blit diagnostics

The default build attributes FBO rejection and slow calls without changing
rendering, context switches or synchronization. A separate build flag includes
an experimental compute path. Both observation and execution default to off.
The [A2 binary probe](XRGB-PROBE-A2.md) has a different input and trace ABI.
Apply these patches to separate trees. The historic XRGB switch has no effect here.

Apply `blit-diagnostics.patch` to a separate copy of the combined VirGL source
at the renderer and header hashes in `blit-diagnostics-manifest.json`.
The upstream revision is `e80354b8f5a0dedc62374b905a181874682659cc`, with the
existing H.264 and Windows build support patches applied. The patch changes
only `src/vrend/vrend_renderer.c` and `src/vrend/vrend_renderer.h`.

```sh
git apply --check /path/to/blit-diagnostics.patch
git apply /path/to/blit-diagnostics.patch
```

Build using the existing Windows cross compiler, Meson, Ninja, epoxy sysroot and
Vulkan headers. Supply their locations through the environment and arguments,
as for `build-isolated.sh`. `SOURCE` must already contain the diagnostic patch.

```sh
export REIMS_VIRGL_CROSS_FILE=/path/to/windows-cross.ini
bash patches/virglrenderer/build-blit-diagnostics.sh "$SOURCE" "$OUTPUT" "$HEADERS"
```

The entry point requires a new `OUTPUT` directory and checks patched renderer,
renderer header, patch and pinned Vulkan Win32 header hashes before creating it.
It enables `REIMS_BLIT_DIAGNOSTICS` at compile time and verifies that the built
DLL contains `REIMS_BLIT_DETAIL` before copying it to the output root and writing
`build-manifest.json`. It retains `OUTPUT/build` for subsequent manual incremental
Ninja builds. Re-running this entry point requires another new output directory.
An existing directory is rejected even when it is empty. It does not install
the DLL or launch QEMU. The build manifest records source and header hashes,
cross-file hash, tool versions and DLL SHA-256. Local build manifests can contain
absolute paths and remain outside tracked files.

Enable observation with `REIMS_BLIT_DIAGNOSTICS=1` in the environment inherited
by QEMU, and capture raw stderr. The value is read once per rendering thread.
Without it, the diagnostic build records no observations. A build without the
compile-time define removes diagnostic counters and logging entirely.

Sampling is independently bounded for each rendering thread.

- Observe at most 65,536 calls through `vrend_renderer_blit_int`.
- Emit the first four details per rejection reason and the first four ordinary FBO and compute details.
- Always emit a detail for a completed Windows call lasting at least 100 ms within this window.
- Additionally emit fallback details at fallback counts 64/65, 128/129, and so on.
  Adjacent samples cover both phases of alternating fallback operations.
- Emit cumulative summaries at total count 1 and every 256 observed blits.
- At 65,536 the final summary has `done=1`, then observation stops. There is no
  shutdown summary for a partial final interval.

Each thread emits at most 65,536 details and 257 summaries. The observation window starts at the first
blit, so confirm that measurement overlaps the window using QPC timestamps and
`done`. A completed window requires a fresh process to observe a later workload.

`REIMS_BLIT_DETAIL` includes Windows thread ID, QPC ticks and frequency, context
and subcontext, selected path, rejection mask, base and requested format names
and IDs, allocation metadata, dimensions, levels, boxes, sample counts, storage
bits, texture and view IDs, orientation, scissor, swizzle and manual sRGB flags.
The internal-format fields describe renderer allocation tables and overrides.
The observer and static classifier use cached metadata only. They add no GL calls.
Version 2 records `start_qpc` before temporary view creation and `qpc` after
view deletion, including the original synchronized return from the blitter.
`slow=1` is inclusive at 100 ms. Missing QPC samples cannot establish duration.
A blocked call must return to emit a detail. `path` records `fbo`, `gl_fallback`
or `compute` after dispatch. `reject` concerns ordinary FBO admission even on a
compute hit. The three summary counts partition the observed calls.

`compute_requested` requires both build and runtime opt-in. `xrgb_static` and
`xrgb_reason` are evaluated independently on every emitted detail. Codes 0–8
mean pass, profile, storage, format, view identity, conversion, state, box and
prepared endpoints respectively. A pass does not establish actual GL formats,
FBO completeness, successful GPU execution or the eligibility of a past stall.

The rejection mask uses these bits.

| Bit | Summary field | Existing condition |
| --- | --- | --- |
| 0 | format_swizzle | Format conversion swizzle |
| 1 | external_redblue | External resource red/blue swizzle |
| 2 | scaled_ms_no_extension | Scaled MSAA resolve without extension |
| 3 | manual_srgb_decode | Manual source sRGB decode |
| 4 | manual_srgb_encode | Manual destination sRGB encode |
| 5 | can_fbo_unexplained | FBO disabled without another recorded reason |
| 6 | src_not_renderable | Source format cannot render and is not depth/stencil |
| 7 | depth_format | Incompatible depth/stencil formats |
| 8 | depth_filter | Depth/stencil filter is not nearest |
| 9 | gles_rgbx_import_ms | GLES imported RGBX multisample restriction |
| 10 | gles_ms_restriction | Other GLES multisample restriction |
| 11 | layer_depth | Source and destination box depths differ |

Extra-info preparation may set several bits. The later decision tree records
the first reached rejection. Reason totals can consequently exceed fallback
totals. The original duplicate source-renderability check is preserved.
Counts cover the dispatch decision inside `blit_int`, excluding earlier
copy-image or other fast paths. A summary is scoped to its Windows thread ID.

Synchronous stderr writes may perturb scheduling. Use this DLL to identify
format/state populations during the actual measurement window. Performance
acceptance requires a separate controlled run without diagnostic logging.
Neither fallback counts nor format metadata prove that a same-context FBO or
copy would preserve pixels, sRGB conversion and synchronization.

## Single-pass experiment

Use `REIMS_BUILD_COMPUTE=1` on the build command above with a fresh output.
Only `REIMS_XRGB_COMPUTE=1` in that binary's process enables execution.
Omit the runtime switch for rollback. The default build excludes the shader.
Both builds retain the original FBO decision first. A static or driver rejection
uses the shared blitter with both fence, make-current, wait and delete sequences.
No worker, deferred deletion, forced finish or alpha-clear retry is involved.

The compute shader reads immutable desktop GL 4.5 RGBA8 images in 8×8 groups.
For destination-local `(x,y)` it reads `(src.x+x, src.y-1-y)` and writes RGB
and opaque alpha together. Equal extents and integer texel centers allow both
filters. The only admitted conversion is B8G8R8X8_UNORM to R8G8B8A8_UNORM,
including a distinct linear view over SRGB storage. The caller constructs and
deletes temporary views. The guard trusts the renderer's 2D target and view
provenance, checks actual dimensions, immutable level count and internal formats,
and excludes imports, configured conditions, stream output, active compute
statistics, occupied image units and a delete-pending current program.
The program belongs to the subcontext. The helper restores program and image
bindings and uses an image-access barrier before dispatch and all barriers after.
These barriers, driver queries and first-use compilation can cost time. No GPU
completion wait or per-call GL error polling is added. Context loss, allocation
failure and concurrent external mutation remain outside the tested contract.

## Reproduction and evidence, 2026-12-15

Run `python3 patches/virglrenderer/tests/test-blit-dispatch.py --source "$SOURCE"`
with a native GNU C compiler and UBSan. It extracts the patched dispatcher,
preparation and observation code. Four configurations exercise 59 rejection
mutations, switch handling, 99/100 ms sampling, view cleanup, dispatch counts,
synchronized fallback and observation cutoff using stubbed rendering and QPC.

For the [hidden WGL helper fixture](tests/README.md) add `--compute` and select
`blit-diagnostics.patch`. For actual dispatch, use the compute build's compile
database and archives in the original build environment.

```sh
python3 patches/virglrenderer/tests/build-a2-gl.py "$OUTPUT/build" "$EPOXY" "$NEW_TEST_DIR"
```

Provide the matching x64 `libwinpthread-1.dll` beside `dispatch.exe` if needed.
Run `dispatch.exe` and `dispatch.exe --index0-only` in separate Windows processes
with `REIMS_BLIT_DIAGNOSTICS=1`. The fixture sets its own compute switch. The A2
binary trace decoder applies only to the A2 build. Check the reported modes,
zero exit and teardown line. The first two details must show `xrgb_static=1`,
`compute_requested=0` and `path=gl_fallback`. Cases 3 and 4 reject statically.
Operation 8 uses compute, 9 tests a busy second image unit after caching the
program, and 270 uses ordinary FBO with alpha 83 preserved.

On 2026-12-16 both WGL modes passed 525 cases each on Intel Iris Xe
31.0.101.3959 with 261 hits and eight synchronized fallbacks. For occupied
units 0 and 1 respectively, renderer calls to glIsTexture fell from 3/3 to
0/0 and glGetIntegeri_v from 1/7 to 1/2 relative to 6cf775b. The fixture
forwards both queries to epoxy. Hits retain the full binding checks. Invalid
textures with free units now pay two earlier name queries. These counts do
not establish VM frame-time changes.

[Previous results](tests/compute-results-20261215.json) identify both DLLs,
executables and logs. Local roots are `.debug/diag-final`, `.debug/compute-final`,
`.debug/gl3` and `.debug/int1`. Both DLLs loaded and resolved init, submit_cmd
and cleanup. The integration executable includes the renderer translation unit
and links the build archives. It exercises format registration and real WGL
contexts. It bypasses public command decoding. Each mode passed 524 cases
including 256 orientation rejections, 261 compute hits without context switches
and seven fallbacks with two switches apiece, plus an ordinary FBO control.
The extracted helper passed 516 cases per mode and nine program lifetimes.
The first prototype's target query raised GL_INVALID_ENUM on Intel and was
removed. Final tests used Intel Iris Xe 31.0.101.3959. No VM, performance,
other adapter, full device reset or stable-runtime acceptance was tested.
