# Windows XRGB real GL regression

This test extracts the three production functions added by `xrgb-blit.patch`
and compiles a Windows PE executable. The executable tests desktop OpenGL
when invoked separately. The build entry point never executes it.
The type seam supplies resource metadata and capability predicates. The
extracted eligibility checks and GL commands run unchanged. CPU pixel
expectations come independently from random BGRA bytes with alpha below 255.

## Portable isolated build

Use Python 3.9 or newer, Git, WSL, an existing LLVM MinGW toolchain and a
Windows epoxy installation. Run from the checkout containing this script.
Supply paths for the read-only pinned source tree, patch, WSL toolchain prefix
and epoxy installation prefix. The epoxy prefix directly contains `include`,
`lib` and `bin`, including `bin/libepoxy-0.dll`. Paths passed to the two WSL
prefix options must be absolute Linux paths. Shell variables such as `$HOME`
and `~` are not expanded by the script.

```powershell
python patches/virglrenderer/tests/run-xrgb-real-gl.py `
  --source '<pinned-source-checkout>' `
  --patch '<xrgb-blit.patch>' `
  --output .debug/gl-new `
  --wsl-toolchain '/opt/llvm-mingw' `
  --epoxy-root '/opt/windows-deps/ucrt64'
```

The angle-bracket values are placeholders for local input paths. Optionally
select a distribution with `--wsl-distribution Ubuntu`. The script uses that
distribution for both drive-path translation and compilation. It asks
`wslpath` for the output mapping, supporting customized WSL drive mounts.
Toolchain and dependency paths are shell-quoted as literal arguments.

The output must be a new directory inside this checkout `.debug`. Overlapping
source and output trees are rejected before launching WSL. Sources and the
patch are copied before applying changes. The compiler and epoxy installation
are only read. A failed build leaves its isolated output for inspection.
`build-manifest.json` records input and output digests and explicit build
parameters. The script installs no runtime and starts no VM.

To inspect arguments without launching WSL, use the following command.

```powershell
python patches/virglrenderer/tests/run-xrgb-real-gl.py --help
```

Actual GL execution is a separate, explicit hardware test. When the machine
is available for GL testing, invoke the generated executable in each mode.

```powershell
& .debug/gl-new/xrgb-real-gl.exe --index0-only
& .debug/gl-new/xrgb-real-gl.exe
```

The executable uses a hidden WGL window and the adapter selected by Windows.
It prints the GL vendor, renderer and version. Unsupported GL fails.

## Coverage

The 512 small-image cases cross UNORM versus SRGB allocation with a real UNORM
texture view, flipped versus nonflipped requests, NEAREST versus LINEAR,
16 ambient color masks, ambient scissor off/on and framebuffer SRGB off/on.
There are 256 nonflipped rejection cases and 256 accepted flipped cases.
Two additional accepted cases reproduce diagnostic geometries, 1920x194 with
host source Y endpoints 886/1080 and destination 194/0, and 1920x44 with source
1036/1080 and destination 44/0. All destination bytes are compared, including
those outside the rectangle. Ambient rasterizer discard is also toggled.
Fifteen additional invalid metadata cases check rejection.

State checks cover context identity, read/draw framebuffer bindings, viewport,
texture binding, color mask, framebuffer SRGB, rasterizer discard and all
16 scissor enable indices, plus scissor box zero. Pixel failures are reported
while execution continues through the remaining cases, then exits nonzero.
State failures stop immediately. `--index0-only` sets only scissor index zero.
The default reproduces global `glEnable(GL_SCISSOR_TEST)` state.

## Recorded Windows results on 2026-12-14

All recorded runs used Intel Iris Xe, OpenGL 4.6.0 and driver 31.0.101.3959.

| Patch and mode | Cases | Pixel failures | Exit |
| --- | ---: | ---: | ---: |
| Original patch, index zero | 514 | 0 | 0 |
| Original patch, all indices | 514 | 130 | 1 |
| Fixed patch, index zero | 514 | 0 | 0 reported by operator |
| Fixed patch, all indices | 514 | 0 | 0 reported by operator |

The original patch SHA-256 was
`313efc0288b7751a48787070f0c020261379a93f340f20d08e3113a7e58e520d`,
and its patched renderer SHA-256 was
`ac6ddbfc9746bd2040a6c5d72ce58cab24b56e7ddd00506a5c7e602d90495f21`.
Its evidence remains in the original test checkout under `.debug/gl-pinned`,
including `build-manifest.json`, both result logs and `exit-codes.json`.
Earlier controls used patch
`176534ea0903059e37d8f282db345afa1b14d4f2c4d3f5f2797b471ed7f258c5`,
which produced identical renderer bytes. The controls isolated interaction
with other enabled scissor indices on this Intel driver. Those experiments
remain preserved and are superseded by the fixed-patch verification below.

The fixed patch SHA-256 is
`82e8e4cc4f36a99000ecabd431406c2b9c73bdb3ad7a7e4103f9569e0424d549`.
The existing `gl-fixed` evidence directory, located under
`.debug/runs/gl-fixed` in the separate performance checkout, contains
`input.patch`, `build-manifest.json`, `index0-results.txt`,
`all-index-results.txt`, the generated source and executable. These evidence
files may be kept separately. They are not build dependencies.
The following digests were checked against that existing evidence.

| Artifact | SHA-256 |
| --- | --- |
| Patched renderer | `dd8b8968170d12efbc7e27c137302e72b9f61bdf97247a8144a928e8f30995b8` |
| Windows executable | `328d7c8acd1466b635b841ad9ed253c793a66008b417f094b17c3ec9c996baa3` |
| GL test C source | `5ce312df6fad5a956a3ee434d3c0232f7b2fb9f8c2634d179321c920f311b842` |
| Epoxy DLL | `9f591140b368c20cdb6f21241d5b455309246213fe55ea09af7244c34ac7a450` |

Both existing logs record `cases=514 failures=0`, one per scissor mode.
The operator supplied exit codes of zero for both. No separate exit-code
artifact was present in the fixed evidence directory when inspected.
This portability update only read those records. It did not rerun GL, WSL,
compilation or a VM, and it does not certify a newly rebuilt binary.

This function-level regression does not cover renderer command dispatch,
actual capability/format-table construction, complete DLL loading, guest
composition, timing performance, NVIDIA hardware or Stage 2 acceptance.
The C test and production patch are unchanged by this documentation and
build-entry update.
