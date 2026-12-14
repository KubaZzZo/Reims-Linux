#!/usr/bin/env python3
"""Compile the shipping patch's C helper against the admission/state fixture.

Run with a native C compiler, for example under WSL using --cc cc.
This does not build a DLL or establish GPU/pixel/performance acceptance.
"""
import argparse
import os
import pathlib
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cc", default="cc")
    args = parser.parse_args()
    root = pathlib.Path(__file__).resolve().parents[2]
    patch = (root / "patches/virglrenderer/xrgb-blit.patch").read_text(encoding="utf-8")
    added = "\n".join(line[1:] for line in patch.splitlines()
                      if line.startswith("+") and not line.startswith("+++"))
    start = added.index("/* Opt-in same-context XRGB blit.")
    end = added.index("   if (vrend_renderer_try_xrgb_blit(ctx, src_res", start)
    helper = added[start:end]
    for forbidden in ("glDeleteSync", "glFenceSync", "glFlush", "glFinish",
                      "vrend_sync_make_current", "vrend_renderer_blit_gl"):
        assert forbidden not in helper, forbidden
    assert "glDeleteFramebuffers(2, sub->xrgb_blit_fb_ids)" in added
    fixture = (root / "scripts/tests/xrgb_blit_fixture.c").read_text(encoding="utf-8")
    debug = root / ".debug"
    debug.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="xrgb-test-", dir=debug) as temporary:
        directory = pathlib.Path(temporary)
        source = directory / "fixture.c"
        binary = directory / "fixture"
        source.write_text(fixture.replace("/* PATCH_HELPER */", helper), encoding="utf-8")
        subprocess.run([args.cc, "-std=gnu11", "-Wall", "-Wextra", "-Werror",
                        "-fsanitize=undefined", "-fno-sanitize-recover=all",
                        str(source), "-o", str(binary)], check=True)
        environment = dict(os.environ)
        environment.pop("REIMS_XRGB_BLIT", None)
        result = subprocess.run([str(binary)], capture_output=True, text=True,
                                check=True, env=environment)
        marker = "REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear"
        assert result.stderr.splitlines() == [marker], result.stderr
        print(result.stdout, end="")
        print("PASS one stderr hit marker and no synchronization/context calls")
        # Reintroducing the previous index-zero-only disable must fail even
        # though index zero itself is disabled successfully.
        regression = helper.replace("glDisable(GL_SCISSOR_TEST);",
                                    "glDisablei(GL_SCISSOR_TEST, 0);")
        assert regression != helper
        source.write_text(fixture.replace("/* PATCH_HELPER */", regression), encoding="utf-8")
        subprocess.run([args.cc, "-std=gnu11", "-Wall", "-Wextra", "-Werror",
                        str(source), "-o", str(binary)], check=True)
        result = subprocess.run([str(binary)], capture_output=True, text=True,
                                env=environment, cwd=directory)
        assert result.returncode != 0 and "global_scissor_disabled" in result.stderr, result
        print("PASS regression fixture rejects the previous indexed-only disable")


if __name__ == "__main__":
    main()
