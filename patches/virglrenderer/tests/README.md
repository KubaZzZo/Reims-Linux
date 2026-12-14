# Windows XRGB real GL regression

This test extracts the three production functions added by `xrgb-blit.patch`,
compiles them into a Windows PE executable, and runs against desktop OpenGL.
The type seam supplies metadata and capability predicates. It does not replace
eligibility checks or any GL command inside the three extracted functions.
The test uses CPU pixel expectations derived independently from random BGRA
source bytes. Source alpha is always below 255.

Build from this worktree in PowerShell with Python 3.12 and the existing
read-only WSL toolchain and epoxy dependency.

```powershell
Set-Location -LiteralPath 'D:/reims-p2-gltest-1214'
python patches/virglrenderer/tests/run-xrgb-real-gl.py `
  --source D:/reims-p2-1214/.debug/virgl-pinned `
  --patch D:/reims-p2-fast-1214/patches/virglrenderer/xrgb-blit.patch `
  --output D:/reims-p2-gltest-1214/.debug/gl-new
& .debug/gl-new/xrgb-real-gl.exe --index0-only
& .debug/gl-new/xrgb-real-gl.exe
```

The output directory must be new and inside this worktree `.debug`. Sources
are copied before applying the patch. Builds never install a runtime or start
a VM. Execution uses a hidden WGL window and the adapter chosen by Windows.
The GL vendor, renderer and version are printed. Unsupported GL fails.

The 512 small-image cases cross UNORM versus SRGB allocation with a real UNORM
texture view, flipped versus nonflipped requests, NEAREST versus LINEAR,
16 ambient color masks, ambient scissor off/on, and framebuffer SRGB off/on.
Nonflipped requests must be rejected without modifying pixels or state.
The remaining 258 accepted cases include the two real diagnostic geometries,
1920x194 with host source Y endpoints 886/1080 and destination 194/0, and
1920x44 with source 1036/1080 and destination 44/0. All destination bytes are
compared, including those outside the rectangle. Ambient rasterizer discard
is also toggled. Fifteen additional invalid metadata cases check rejection.

State checks cover context identity, read/draw framebuffer bindings, viewport,
texture binding, color mask, framebuffer SRGB, rasterizer discard and all
16 scissor enable indices, plus scissor box zero. A pixel failure is reported
and execution continues through the remaining cases, then exits nonzero.
State failures stop immediately. `--index0-only` sets only scissor index zero.
The default reproduces ordinary global `glEnable(GL_SCISSOR_TEST)` state.

## Actual Windows results on 2026-12-14

Intel Iris Xe, GL 4.6.0, driver 31.0.101.3959 was tested directly on Windows.
The final run used patch SHA-256
`313efc0288b7751a48787070f0c020261379a93f340f20d08e3113a7e58e520d`.
Earlier controls used patch `176534ea0903059e37d8f282db345afa1b14d4f2c4d3f5f2797b471ed7f258c5`.
Both generated identical patched renderer bytes, SHA-256
`ac6ddbfc9746bd2040a6c5d72ce58cab24b56e7ddd00506a5c7e602d90495f21`.

| Run | Cases | Pixel failures | Exit |
| --- | ---: | ---: | ---: |
| Original patch, only scissor index zero enabled | 514 | 0 | 0 |
| Original patch, global scissor enabled | 514 | 130 | 1 |

Both real diagnostic geometries fail in the second run. A control confined to
`.debug/gl-scissor-control` replaced the production `glDisablei` with global
`glDisable`, and all 514 original cases passed. A second control confined to
`.debug/gl-index0-control` changed only ambient setup to index zero, and all
514 original cases passed. These controls isolate the interaction with other
enabled scissor indices on this Intel driver. The global-disable control does
not establish full indexed-state preservation and is not a deliverable fix.

Final evidence is in `.debug/gl-pinned/build-manifest.json`,
`.debug/gl-pinned/index0-results.txt`, `.debug/gl-pinned/all-index-results.txt`,
and `.debug/gl-pinned/exit-codes.json`. The manifest binds input renderer,
patch, extracted source, executable and epoxy DLL digests. Failed first runs
and both local controls remain in their original new `.debug` directories.

This is a function-level GL regression. It does not validate renderer command
dispatch, actual capability/format-table construction, DLL loading, guest
composition, timing performance, NVIDIA hardware, or Stage 2 acceptance.
The patch remains unmodified by this test delivery. The failing global
scissor result needs resolution in the production path before approval.
