# A2 XRGB probe and native regression, 2026-12-15

`xrgb-probe-a2.patch` extends the archived Windows `locked4086` probe only.
Both switches remain off by default. `REIMS_P2_TRACE` selects an absolute,
previously unused file. Only `REIMS_XRGB_BLIT=1` allows XRGB execution.
With tracing active, the same 51 ordered metadata predicates run independently
of the switch. They use the cached feature bit directly because `has_feature`
can log. The classifier does no GL work. Existing view creation and blit
preparation still happen before it. With both switches off it is skipped.

## What the long operation establishes

Re-decoded `D:/P2ProfileR6-1215/sync/Repeat-04-round2-A/virgl.bin`
(SHA-256 `6b685711f9f12243c0e3a1c21433ea4c1941a1108439fc02ca701f1a5b4437fd`,
236,188 saved, zero dropped, 10 MHz QPC). Operation 4344 in context 9,
textures 23 to 22, spent 9,108.6858 and 4,834.1273 ms in the two deletes
out of 13,944.1071 ms total. The waits took 7.3 microseconds combined.
The archived reasons 1001 and 2001 establish an unset switch and an ordinary
FBO swizzle rejection. Static eligibility is unknown. Reused names cannot
recover the missing metadata. See [the P2 review](../../docs/stage2-p2-fences.md).

## Trace interpretation

Use `locked4086/schema.txt` and `reason-map.json` with the following additions.
The v1 64-byte header and 80-byte records are unchanged. Join within one run
by operation ID, context and thread. Account for nested durations and check
reserved, saved and dropped counts. A missing event 6 means unknown.
Consumers with an event allowlist need to recognize 6 and 7.

| Event | Reason | Flags | arg0 / arg1 |
| --- | --- | --- | --- |
| 6 XRGB_STATIC | 0 static pass, otherwise first failure 1003–1053 | 1 if switch enabled | source / destination view names |
| 7 XRGB_FBO | 0 complete, 1105 incomplete | 1 if both complete | raw READ / DRAW GL status, DRAW zero when READ failed |
| 2 XRGB_ATTEMPT | 1001 unset, 1002 other disabled value, otherwise static or runtime rejection, 0 hit | 1 hit | source / destination texture names |
| 3 FBO_PREPARE | ordinary FBO rejection or 0 | 1 admitted | source / destination texture names |
| 4 / 5 | ordinary FBO call / shared-context shader fallback | 0 | source / destination texture names |
| 1 BLIT_TOTAL | 0 | 1 XRGB, 2 ordinary FBO, 3 shader fallback | source / destination texture names |

Event 7 exists only when execution reaches the private FBO checks. Actual
format, viewport, allocation and name-generation failures return 1101–1104
before that point. A partial name pair is released and cleared. The existing
short circuit skips DRAW after READ failure. Event 2 encloses 6 and any 7.
A hit means the renderer issued the copy and alpha clear. Correct pixels and
GPU completion require independent evidence. No new GL queries, waits or
readbacks were added to the renderer. Extra records change trace overhead.

## Native build and evidence

Run in `patches/virglrenderer` with an existing native MinGW environment.
Use fresh output paths. The source preparer checks the pinned H.264 and
Windows changes and every renderer stage, including the frozen probe, before
returning the new tree. Supply `$epoxy` as the absolute UCRT64 prefix with
`bin`, `include` and `lib`. The Vulkan include tree here was already staged
under the checkout `.debug/headers` with the Win32 header from `manifest.json`.
The commands use process-local environment settings.

```powershell
$env:CC = 'gcc'
$env:PKG_CONFIG = 'pkgconf'
$env:PKG_CONFIG_LIBDIR = "$epoxy/lib/pkgconfig"
$env:PYTHONDONTWRITEBYTECODE = '1'
$headers = (Resolve-Path ../../.debug/headers).Path.Replace('\','/')
python prepare-xrgb-probe.py D:/reims-p2-1214/.debug/virgl-pinned D:/P2ProfileR3-1214/probe/locked4086 .a2/src
python -m mesonbuild.mesonmain setup .a2/build .a2/src --wrap-mode=nodownload -Dvenus=true -Dvulkan-dload=true -Dvideo=true -Dtests=false -Dplatforms=egl "-Dc_args=-I$headers"
ninja -C .a2/build -j4 src/libvirglrenderer-1.dll
python tests/build-a2-gl.py .a2/build $epoxy .a2/gl2
python tests/run-a2-gl.py .a2/gl2/dispatch.exe .a2/verified
```

GCC 16.1.0, Meson 1.10.1, Ninja 1.13.2 and epoxy 1.5.10 built all 84 steps.
The build produced warnings including DRM/WinSock macro redefinitions and
Venus function casts. The isolated DLL loaded with the local epoxy and MinGW
runtime directories available, including `libgcc_s_seh-1.dll` and
`libwinpthread-1.dll`. The init, submit_cmd and cleanup exports resolved.

| Local artifact | SHA-256 |
| --- | --- |
| `xrgb-probe-a2.patch` | `8e1698256ef9e6d13eaad3777b719555d80cff4f01d82a388fec700300b54ee8` |
| `.a2/src/src/vrend/vrend_renderer.c` | `617a7c1ef3b0f92ef03c1af1e0544c5a50f7ba8d70a95a9086f5b36aeb2278c7` |
| `.a2/build/src/libvirglrenderer-1.dll` | `e23078ded480beb7b7c687773a9f8ee1da1b714650d818494c9c6d6fdb1e654f` |
| `.a2/gl2/libepoxy-0.dll` | `9f591140b368c20cdb6f21241d5b455309246213fe55ea09af7244c34ac7a450` |

[Saved results](tests/a2-results-20261215.json) include executable and trace
hashes, output and exit codes. Raw evidence is in `.a2/verified/` as
`all-index` and `index0` `.bin` and `.log` pairs. Build logs are `.a2/config.log`,
`.a2/build.log` and `.a2/gl2.log`. An earlier manual invocation labeled index0
printed all-index and was excluded. The runner checks each reported mode.

The hidden WGL fixture includes the patched renderer translation unit and
links the native build archives. It constructs resource metadata and calls
`vrend_renderer_blit_int` directly. It runs actual feature and format setup,
view creation, two shared contexts, GL commands and teardown. It does not
exercise guest command decoding or the public DLL API end to end.

Intel Iris Xe GL 4.6 driver 31.0.101.3959 passed both modes. Each covered 524
cases (256 static orientation rejections, 268 dispatched copies), plus an
ordinary RGBA control retaining alpha 83. Each trace saved 1,151 records with
zero drops across 260 XRGB hits, one ordinary FBO and eight shader fallbacks.

* Operations 1–4 distinguish unset and `0` with both pass and scissor rejection.
  Operation 5 checks enabled rejection. Scissor 1033 precedes blend 1034.
* Operation 6 passes statically then rejects real RGBA16 storage. Operations
  8 and 9 force READ and DRAW incompleteness independently using a multisample
  attachment. Each fallback has two ordered fence, make-current, wait and
  delete groups. The trace verifier checks sync names within each group.
* The CPU reference checks every destination byte, including flipped RGB,
  opaque alpha and untouched borders. Snapshots check the context, FBO and
  texture bindings, viewport, mask zero, scissor box zero and 16 enables,
  sRGB, discard and dither. The fixture checks temporary view deletion,
  live base textures, detached and reused private FBOs and deletion before
  owner context destruction. Allocation failure and context loss remain untested.

## Single-pass assessment

A framebuffer copy ignores texture swizzles and cannot guarantee opaque alpha
from the XRGB storage. The existing same-context helper needs the second clear.
A possible single draw would use a private VAO, program, sampler and draw FBO,
fetch integer texels at `(sx + x, sy - 1 - y)` for destination-local `(x,y)`
with `sy` the upper source endpoint, and write `vec4(rgb, 1)`. It would require
verified linear views, equal extents, independent storage and exact orientation.
The current blitter owns a separate context and mutates texture parameters.
Calling it directly in guest state would risk leaking state and affecting
queries or transform feedback. A new path would need to reject such activity,
isolate source sampling, restore program/pipeline, bindings and raster state,
respect renderer caches and clean up per subcontext. Reject before any write
and retain the full synchronized fallback. No evidence yet ties a static pass
to the long operation or attributes delay to the alpha clear. No new draw path
was enabled or implemented. No VM, candidate retry or performance acceptance
was part of this verification.
