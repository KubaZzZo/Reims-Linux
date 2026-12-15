# P2 prepare_blit diagnostics

This diagnostic patch attributes FBO rejection at the existing decision branches.
It preserves rendering decisions, context switches, synchronization and
`glDeleteSync`. It does not implement a rendering optimization.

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
- Emit the first four details per rejection reason and the first four FBO details.
- Additionally emit fallback details at fallback counts 64/65, 128/129, and so on.
  Adjacent samples cover both phases of alternating fallback operations.
- Emit cumulative summaries at total count 1 and every 256 observed blits.
- At 65,536 the final summary has `done=1`, then observation stops. There is no
  shutdown summary for a partial final interval.

Each thread emits at most 2,356 lines. The observation window starts at the first
blit, so confirm that measurement overlaps the window using QPC timestamps and
`done`. A completed window requires a fresh process to observe a later workload.

`REIMS_BLIT_DETAIL` includes Windows thread ID, QPC ticks and frequency, context
and subcontext, selected path, rejection mask, base and requested format names
and IDs, allocation metadata, dimensions, levels, boxes, sample counts, storage
bits, texture and view IDs, orientation, scissor, swizzle and manual sRGB flags.
The internal-format fields describe renderer allocation tables and overrides.
They do not query driver GL state. No new GL calls, waits or GPU readbacks are
introduced.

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
Counts cover the FBO-versus-shader decision inside `blit_int`, excluding earlier
copy-image or other fast paths. A summary is scoped to its Windows thread ID.

Synchronous stderr writes may perturb scheduling. Use this DLL to identify
format/state populations during the actual measurement window. Performance
acceptance requires a separate controlled run without diagnostic logging.
Neither fallback counts nor format metadata prove that a same-context FBO or
copy would preserve pixels, sRGB conversion and synchronization.

The delegated build was stopped at the user's request after the modified
renderer compiled successfully. No complete DLL or VM acceptance is claimed by
this change. The independently built DLL reported by the user must retain its
own binary identity and hardware validation results. Rollback consists of using
the unchanged stable runtime. Isolated build sources can also reverse-apply the
patch after `git apply --reverse --check` succeeds.
