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
This correction has been tested with the expanded model only.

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
