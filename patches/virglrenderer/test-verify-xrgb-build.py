#!/usr/bin/env python3
"""Small synthetic fixtures only. No cross compiler, WSL, VM or DLL execution."""
import argparse
import importlib.util
import json
import os
import pathlib
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
PACKAGE = pathlib.Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("verify_xrgb", PACKAGE / "verify-xrgb-build.py")
V = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(V)


class BuildTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(dir=PACKAGE.parents[1] / ".debug")
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name).resolve()
        self.source, self.build, self.headers = [self.root / n for n in ("source", "build", "headers")]
        self.cross = self.root / "cross.ini"
        self.write(self.cross, b"[host_machine]\nsystem = 'windows'\n")
        self.source.mkdir()
        self.headers.mkdir()
        self.objects = []
        commands = []
        for name in ("vrend_renderer.c", "virgl_video_win32.c"):
            path = self.source / "src/vrend" / name
            self.write(path, b"int synthetic;\n")
            obj = self.build / "src/libvirgl.a.p" / (name + ".obj")
            self.write(obj, b"object")
            self.objects.append(obj)
            commands.append({"directory": str(self.build), "file": str(path),
                             "arguments": ["clang", "-I" + str(self.headers), "-c", str(path), "-o", str(obj)]})
        self.json(self.build / "compile_commands.json", commands)
        self.options = [{"name": k, "value": v} for k, v in {
            "venus": True, "vulkan-dload": True, "video": True, "tests": False,
            "platforms": ["egl"], "tracing": "none"}.items()]
        self.json(self.build / "meson-info/intro-buildoptions.json", self.options)
        self.json(self.build / "meson-info/meson-info.json", {
            "error": False, "directories": {"source": str(self.source), "build": str(self.build)},
            "meson_version": {"full": "1.9.1"}})
        self.json(self.build / "meson-info/intro-machines.json", {
            "host": {"system": "windows", "cpu_family": "x86_64"}})
        self.json(self.build / "meson-info/intro-compilers.json", {
            "host": {"c": {"id": "clang", "version": "21.1.0", "exelist": ["clang"]}}})
        self.json(self.build / "meson-info/intro-dependencies.json", [{"name": "epoxy", "version": "1.5.10"}])
        self.json(self.build / "meson-info/intro-buildsystem_files.json", [])
        self.json(self.build / "meson-info/intro-targets.json", [{"type": "shared library",
                  "filename": [str(self.build / "src" / V.DLL_NAME)]}])
        self.write(self.build / "meson-private/cmd_line.txt",
                   ("[properties]\ncross_file = " + repr([str(self.cross)]) + "\n").encode())
        self.write(self.build / "config.h", b"".join(b"#define " + s + b" 1\n" for s in
                   (b"ENABLE_VENUS", b"ENABLE_VULKAN_DLOAD", b"ENABLE_VIDEO", b"ENABLE_VIDEO_WIN32")))
        for name in ("build.ninja", ".ninja_log", ".ninja_deps", "meson-logs/meson-log.txt"):
            self.write(self.build / name, b"synthetic metadata")
        self.dll = self.root / V.DLL_NAME
        data = bytearray(160)
        data[:2] = b"MZ"
        data[60:64] = (64).to_bytes(4, "little")
        data[64:70] = b"PE\0\0\x64\x86"
        data[86:88] = (0x2000).to_bytes(2, "little")
        data.extend(b"REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear")
        self.write(self.dll, data)
        self.write(self.build / "src" / V.DLL_NAME, data)

    def write(self, path, data):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)

    def json(self, path, value):
        self.write(path, json.dumps(value).encode())

    def read_build(self):
        return V.read_build(self.build, self.source, self.cross, self.headers)

    def test_valid_metadata_and_dll(self):
        info, metadata, outputs = self.read_build()
        self.assertEqual(outputs, set(self.objects))
        self.assertIn(self.build / "meson-private/cmd_line.txt", metadata)
        self.assertEqual(info["intro-dependencies.json"][0]["version"], "1.5.10")
        self.assertEqual(V.check_dll(self.dll, self.build / "src" / V.DLL_NAME)["supplied"]["bytes"],
                         self.dll.stat().st_size)

    def test_wrong_options_rejected(self):
        for key, bad in (("venus", False), ("video", False), ("vulkan-dload", False),
                         ("tests", True), ("platforms", ["glx"]), ("tracing", "stderr")):
            with self.subTest(key=key):
                options = [dict(o, value=bad) if o["name"] == key else o for o in self.options]
                self.json(self.build / "meson-info/intro-buildoptions.json", options)
                with self.assertRaisesRegex(V.VerificationError, "Meson option"):
                    self.read_build()

    def test_diagnostic_compile_define_rejected(self):
        path = self.build / "compile_commands.json"
        entries = json.loads(path.read_text())
        entries[0]["arguments"].append("-DREIMS_BLIT_DIAGNOSTICS=0")
        self.json(path, entries)
        with self.assertRaisesRegex(V.VerificationError, "diagnostic compiler"):
            self.read_build()

    def test_wrong_cross_and_source_rejected(self):
        with self.assertRaisesRegex(V.VerificationError, "cross-file"):
            V.read_build(self.build, self.source, self.root / "other.ini", self.headers)
        with self.assertRaisesRegex(V.VerificationError, "source directory"):
            V.read_build(self.build, self.root / "other", self.cross, self.headers)

    def test_generated_config_rejected(self):
        self.write(self.build / "config.h", b"#define ENABLE_VIDEO 1\n")
        with self.assertRaisesRegex(V.VerificationError, "config does not enable"):
            self.read_build()

    def test_header_include_required(self):
        path = self.build / "compile_commands.json"
        entries = json.loads(path.read_text())
        entries[0]["arguments"][1] = "-Iwrong"
        self.json(path, entries)
        with self.assertRaisesRegex(V.VerificationError, "supplied headers"):
            self.read_build()

    def test_missing_production_compile_rejected(self):
        path = self.build / "compile_commands.json"
        self.json(path, json.loads(path.read_text())[:1])
        with self.assertRaisesRegex(V.VerificationError, "not compiled"):
            self.read_build()

    def test_dll_mismatch_diagnostics_and_pe(self):
        built = self.build / "src" / V.DLL_NAME
        good = self.dll.read_bytes()
        self.dll.write_bytes(good + b"different")
        with self.assertRaisesRegex(V.VerificationError, "differs"):
            V.check_dll(self.dll, built)
        for data, error in ((good + b"REIMS_BLIT_DETAIL", "diagnostic"), (b"invalid", "DOS header"),
                            (good.replace(b"REIMS_XRGB_BLIT", b"OTHER_XRGB_BLIT"), "XRGB path")):
            self.dll.write_bytes(data)
            built.write_bytes(data)
            with self.assertRaisesRegex(V.VerificationError, error):
                V.check_dll(self.dll, built)

    def test_dependencies_and_stale_input(self):
        deps = []
        for obj in self.objects:
            path = self.source / "src/vrend" / obj.name.removesuffix(".obj")
            os.utime(path, ns=(1_000_000_000, 1_000_000_000))
            deps.append(f"{obj}: #deps 1, deps mtime 2000000000 (VALID)\n    {path}\n\n")
        inputs = (str(self.cross) + "\n").encode()
        with mock.patch.object(V, "run", side_effect=[inputs, "".join(deps).encode()]):
            records, raw = V.dependency_inventory(self.build, set(self.objects), "ninja")
        self.assertEqual(len(records), 5)
        self.assertIn("VALID", raw)
        path = self.source / "src/vrend/vrend_renderer.c"
        stamp = self.objects[0].stat().st_mtime_ns + 1_000_000_000
        os.utime(path, ns=(stamp, stamp))
        with mock.patch.object(V, "run", side_effect=[inputs, "".join(deps).encode()]):
            with self.assertRaisesRegex(V.VerificationError, "newer"):
                V.dependency_inventory(self.build, set(self.objects), "ninja")
        with mock.patch.object(V, "run", side_effect=[inputs, "".join(deps).replace("VALID", "STALE").encode()]):
            with self.assertRaisesRegex(V.VerificationError, "stale"):
                V.dependency_inventory(self.build, set(self.objects), "ninja")

    def test_output_never_overwritten(self):
        output = self.root / "manifest.json"
        V.write_new(output, {"original": True})
        original = output.read_bytes()
        with self.assertRaises(FileExistsError):
            V.write_new(output, {"original": False})
        self.assertEqual(output.read_bytes(), original)
        with self.assertRaisesRegex(V.VerificationError, "already exists"):
            V.verify(argparse.Namespace(output=output))

    def test_header_overlay(self):
        protocol = self.source / "src/venus/venus-protocol"
        for name in ("vulkan.h", "vulkan_core.h", "vk_platform.h", "vk_video/test.h"):
            self.write(protocol / name, name.encode())
            self.write(self.headers / "vulkan" / name, name.encode())
        self.write(self.headers / "vulkan/vulkan_win32.h", b"win32")
        base = {"build_support": {"vulkan_win32": {"sha256": V.digest(b"win32")}}}
        self.assertEqual(len(V.headers_inventory(self.headers, self.source, base)), 5)
        self.write(self.headers / "unexpected.h", b"unreviewed")
        with self.assertRaisesRegex(V.VerificationError, "exactly"):
            V.headers_inventory(self.headers, self.source, base)

    def test_patch_bytes_and_context(self):
        V.load_policy()
        patch = b"--- a/test.c\n+++ b/test.c\n@@ -1,3 +1,4 @@\n a\n\n-b\n+B\n+extra\n"
        self.assertEqual(V.patched_bytes(b"a\n\nb\n", patch, "test.c"), b"a\n\nB\nextra\n")
        with self.assertRaisesRegex(V.VerificationError, "context"):
            V.patched_bytes(b"bad\n\nb\n", patch, "test.c")

    def test_source_tree_exact_patch_and_drift(self):
        package = self.root / "policy"
        old = {"video.c": b"a\nb\n", "renderer.c": b"r\ns\n"}
        for name, patch_name in (("video.c", "h264-short-config.patch"),
                                 ("renderer.c", "xrgb-blit.patch")):
            before = old[name]
            after = before.upper()
            patch = (f"--- a/{name}\n+++ b/{name}\n@@ -1,2 +1,2 @@\n".encode() +
                     b"".join(b"-" + line for line in before.splitlines(keepends=True)) +
                     b"".join(b"+" + line for line in after.splitlines(keepends=True)))
            self.write(package / patch_name, patch)
            self.write(self.source / name, after)
        # Exercise historical CRLF-preimage handling with an LF Git blob.
        base = {"path": "video.c", "before_sha256": V.digest(b"a\r\nb\r\n"),
                "after_sha256": V.digest(b"A\nB\n"), "build_support": {"files": []}}
        xrgb = {"input": {"path": "renderer.c", "sha256": V.digest(old["renderer.c"])}}
        tree, batch = b"", b""
        for index, (name, data) in enumerate(old.items()):
            oid = str(index + 1) * 40
            tree += f"100644 blob {oid}\t{name}\0".encode()
            batch += f"{oid} blob {len(data)}\n".encode() + data + b"\n"
        # Remove the unrelated production fixtures for this isolated source tree.
        self.source = self.root / "tree"
        self.source.mkdir()
        for name, data in old.items():
            self.write(self.source / name, data.upper())
        def inventory():
            with mock.patch.object(V, "run", side_effect=[V.BASE_COMMIT.encode(), tree]), \
                 mock.patch.object(V.subprocess, "run", return_value=argparse.Namespace(returncode=0, stdout=batch)):
                return V.source_inventory(self.source, base, xrgb, "git", package)
        self.assertEqual(len(inventory()), 2)
        self.write(self.source / "renderer.c", b"unexpected diagnostic version")
        with self.assertRaisesRegex(V.VerificationError, "production source differs"):
            inventory()
        self.write(self.source / "renderer.c", old["renderer.c"].upper())
        self.write(self.source / "unexpected.inc", b"injected")
        with self.assertRaisesRegex(V.VerificationError, "unexpected source file"):
            inventory()

    def test_complete_manifest_preserves_versions_and_dependencies(self):
        # Keep timestamps ordered without sleeping or running a compiler.
        for path in [self.cross, self.build / "config.h"]:
            os.utime(path, ns=(1_000_000_000, 1_000_000_000))
        for obj in self.objects:
            os.utime(obj, ns=(2_000_000_000, 2_000_000_000))
        built = self.build / "src" / V.DLL_NAME
        self.write(self.headers / "vulkan/vulkan_win32.h", b"header")
        dependency_files = [self.objects[0], self.source / "src/vrend/vrend_renderer.c",
                            self.source / "src/vrend/virgl_video_win32.c", self.build / "config.h",
                            self.headers / "vulkan/vulkan_win32.h"]
        for path in dependency_files:
            os.utime(path, ns=(2_000_000_000, 2_000_000_000))
        os.utime(built, ns=(3_000_000_000, 3_000_000_000))
        args = argparse.Namespace(source=self.source, build=self.build, cross=self.cross,
                                  headers=self.headers, dll=self.dll, output=self.root / "new.json",
                                  git="git", ninja="ninja")
        with mock.patch.object(V, "source_inventory", return_value=[{"sha256": "synthetic"}]), \
             mock.patch.object(V, "headers_inventory", return_value=[]), \
             mock.patch.object(V, "dependency_inventory", return_value=([V.record(p) for p in dependency_files], "raw deps")), \
             mock.patch.object(V, "run", side_effect=[b"git version fixture", b"1.13.1"]):
            manifest = V.verify(args)
        saved = json.loads(args.output.read_text())
        self.assertEqual(saved, manifest)
        self.assertEqual(saved["dependencies"][0]["name"], "epoxy")
        self.assertEqual(saved["tools"]["compilersConfigured"]["host"]["c"]["version"], "21.1.0")
        self.assertFalse(saved["hardwareValidated"])
        self.assertEqual(saved["ninjaDeps"], "raw deps")
        self.assertIn("malicious", saved["limits"][0])


if __name__ == "__main__":
    (PACKAGE.parents[1] / ".debug").mkdir(exist_ok=True)
    unittest.main()
