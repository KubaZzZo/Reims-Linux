#!/usr/bin/env python3
"""Read-only, offline provenance checks for the pinned Windows XRGB build.

Only Git reads and Ninja metadata tools are executed. No compiler, build rule,
DLL, VM, network request or Meson regeneration is run.
"""
import argparse
import ast
import configparser
import datetime
import hashlib
import json
import os
import pathlib
import platform
import re
import shlex
import subprocess
import sys

PACKAGE = pathlib.Path(__file__).resolve().parent
XRGB_PATCH_SHA256 = "82e8e4cc4f36a99000ecabd431406c2b9c73bdb3ad7a7e4103f9569e0424d549"
BASE_COMMIT = "e80354b8f5a0dedc62374b905a181874682659cc"
DLL_NAME = "libvirglrenderer-1.dll"
DIAGNOSTICS = (b"REIMS_BLIT_DIAGNOSTICS", b"REIMS_BLIT_DETAIL",
               b"REIMS_BLIT_SUMMARY", b"REIMS_FENCE_TIMING")


class VerificationError(ValueError):
    pass


def require(condition, message):
    if not condition:
        raise VerificationError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def regular(path):
    path = pathlib.Path(path).absolute()
    for item in (path, *path.parents):
        require(not item.is_symlink() and not item.is_junction(),
                f"redirected input refused: {item}")
    require(path.is_file(), f"missing regular file: {path}")
    return path


def record(path):
    path = regular(path)
    data = path.read_bytes()
    return {"path": str(path), "bytes": len(data), "sha256": digest(data)}


def read_json(path):
    return json.loads(regular(path).read_text(encoding="utf-8"))


def run(args, cwd):
    result = subprocess.run(args, cwd=cwd, capture_output=True, timeout=60,
                            env={**os.environ, "GIT_OPTIONAL_LOCKS": "0", "LC_ALL": "C"})
    require(result.returncode == 0,
            f"metadata command failed ({args[0]}): {result.stderr.decode(errors='replace')}")
    return result.stdout


def patched_bytes(before, patch, relative):
    """Apply exact unified hunks in memory, including this patch's bare context blanks."""
    lines = patch.splitlines(keepends=True)
    old = before.splitlines(keepends=True)
    out, position, found, active = [], 0, False, False
    i = 0
    while i < len(lines):
        line = lines[i]
        if line.startswith(b"+++ "):
            active = line.rstrip(b"\r\n") == b"+++ b/" + relative.encode()
            found |= active
        match = re.match(rb"@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@", line)
        if active and match:
            start, count = int(match[1]), int(match[2] or b"1")
            target_count = int(match[4] or b"1")
            offset = start - 1 if start else 0
            require(position <= offset <= len(old), f"invalid patch offset: {relative}")
            out.extend(old[position:offset])
            position, removed, added = offset, 0, 0
            i += 1
            while removed < count or added < target_count:
                require(i < len(lines), f"truncated patch: {relative}")
                hunk = lines[i]
                # The reviewed XRGB diff omits the leading space on blank context.
                tag, text = (b" ", hunk) if hunk in (b"\n", b"\r\n") else (hunk[:1], hunk[1:])
                require(tag in (b" ", b"-", b"+"), f"invalid patch hunk: {relative}")
                if tag != b"+":
                    require(position < len(old) and old[position] == text,
                            f"patch context mismatch: {relative}:{position + 1}")
                    position += 1
                    removed += 1
                if tag != b"-":
                    out.append(text)
                    added += 1
                i += 1
            require(removed == count and added == target_count,
                    f"patch hunk counts differ: {relative}")
            continue
        i += 1
    require(found, f"patch does not contain {relative}")
    out.extend(old[position:])
    return b"".join(out)


def load_policy(package=None):
    package = PACKAGE if package is None else package
    base = read_json(package / "manifest.json")
    xrgb = read_json(package / "xrgb-blit-manifest.json")
    require(base["commit"] == BASE_COMMIT, "unexpected upstream commit in manifest")
    require(xrgb["patch"]["sha256"] == XRGB_PATCH_SHA256, "unexpected XRGB patch revision")
    patches = [("h264-short-config.patch", base["patch_sha256"]),
               ("windows-build-support.patch", base["build_support"]["patch_sha256"]),
               ("xrgb-blit.patch", XRGB_PATCH_SHA256)]
    records = []
    for name, sha in patches:
        item = record(package / name)
        require(item["sha256"] == sha, f"patch digest mismatch: {name}")
        records.append(item)
    return base, xrgb, records


def source_inventory(source, base, xrgb, git, package=None):
    package = PACKAGE if package is None else package
    head = run([git, "-C", str(source), "rev-parse", "HEAD"], source).decode().strip()
    require(head == BASE_COMMIT, f"unexpected source HEAD: {head}")
    tree = run([git, "-C", str(source), "ls-tree", "-rz", "HEAD"], source)
    entries = []
    for entry in tree.split(b"\0"):
        if not entry:
            continue
        metadata, name = entry.split(b"\t", 1)
        mode, kind, oid = metadata.decode().split()
        require(kind == "blob", "submodule source requires separate pinned verification")
        entries.append((mode, oid, name.decode("utf-8")))
    require(entries, "empty source tree")
    # Batch Git reads avoid filters, worktree conversion and one process per file.
    result = subprocess.run([git, "-C", str(source), "cat-file", "--batch"],
                            input="".join(oid + "\n" for _, oid, _ in entries).encode(),
                            capture_output=True, timeout=60,
                            env={**os.environ, "GIT_OPTIONAL_LOCKS": "0"})
    require(result.returncode == 0, "cannot read pinned Git blobs")
    blobs, cursor = {}, 0
    for _, oid, name in entries:
        end = result.stdout.index(b"\n", cursor)
        header = result.stdout[cursor:end].split()
        require(header[:2] == [oid.encode(), b"blob"], "unexpected Git blob response")
        size = int(header[2])
        blobs[name] = result.stdout[end + 1:end + 1 + size]
        cursor = end + 2 + size
    changes = {base["path"]: ("h264-short-config.patch", base)}
    for item in base["build_support"]["files"]:
        changes[item["path"]] = ("windows-build-support.patch", item)
    changes[xrgb["input"]["path"]] = ("xrgb-blit.patch", {
        "before_sha256": xrgb["input"]["sha256"]})
    expected = dict(blobs)
    for name, (patch, policy) in changes.items():
        before = blobs.get(name, b"")
        preimages = {digest(before)} if name in blobs else {None}
        # Historical H.264 preimage was recorded from a CRLF Windows checkout.
        if patch == "h264-short-config.patch":
            preimages.add(digest(before.replace(b"\n", b"\r\n")))
        require(policy["before_sha256"] in preimages,
                f"pinned preimage mismatch: {name}")
        after = patched_bytes(before, regular(package / patch).read_bytes(), name)
        if "after_sha256" in policy:
            require(digest(after) == policy["after_sha256"], f"patch postimage mismatch: {name}")
        expected[name] = after
    inventory = []
    symlinks = {name for mode, _, name in entries if mode == "120000"}
    for name, want in sorted(expected.items()):
        path = source / name
        if name in symlinks and path.is_symlink():
            actual = os.readlink(path).replace("\\", "/").encode()
        else:
            actual = regular(path).read_bytes()
        allowed = {digest(want)}
        if name in changes:
            policy = changes[name][1]
            allowed.add(policy.get("built_bytes_sha256", digest(want)))
        require(digest(actual) in allowed, f"production source differs: {name}")
        inventory.append({"path": name, "bytes": len(actual), "sha256": digest(actual),
                          "git_mode": next((m for m, _, n in entries if n == name), "100644")})
    for directory, dirs, files in os.walk(source, followlinks=False):
        dirs[:] = [name for name in dirs if name != ".git"]
        for name in dirs:
            path = pathlib.Path(directory) / name
            require(not path.is_symlink() and not path.is_junction(),
                    f"source directory redirect refused: {path}")
        for name in files:
            if directory == str(source) and name == ".git":
                continue  # Git worktree metadata file, not a production source.
            path = pathlib.Path(directory) / name
            rel = path.relative_to(source)
            require(rel.as_posix() in expected, f"unexpected source file: {rel}")
    return inventory


def resolve_input(name, directory):
    path = pathlib.Path(name)
    return (directory / path).resolve() if not path.is_absolute() else path.resolve()


def headers_inventory(headers, source, base):
    required = {"vulkan/vulkan_win32.h": base["build_support"]["vulkan_win32"]["sha256"]}
    protocol = source / "src/venus/venus-protocol"
    for name in ("vulkan.h", "vulkan_core.h", "vk_platform.h"):
        required["vulkan/" + name] = record(protocol / name)["sha256"]
    video = protocol / "vk_video"
    require(video.is_dir(), "missing pinned vk_video headers")
    for path in sorted(video.glob("*.h")):
        required["vulkan/vk_video/" + path.name] = record(path)["sha256"]
    found = {}
    for path in headers.rglob("*"):
        require(not path.is_symlink() and not path.is_junction(), "redirected header refused")
        if path.is_file():
            found[path.relative_to(headers).as_posix()] = record(path)
    require(set(found) == set(required), "headers must contain exactly the pinned Vulkan overlay")
    for name, sha in required.items():
        require(found[name]["sha256"] == sha, f"header digest mismatch: {name}")
    return list(found.values())


def read_build(build, source, cross, headers):
    names = ["intro-buildoptions.json", "intro-dependencies.json", "intro-targets.json",
             "intro-compilers.json", "intro-machines.json", "intro-buildsystem_files.json",
             "meson-info.json"]
    info = {name: read_json(build / "meson-info" / name) for name in names}
    meta = info["meson-info.json"]
    require(meta.get("error") is False, "Meson reports an introspection error")
    for key, path in (("source", source), ("build", build)):
        require(resolve_input(meta["directories"][key], build) == path, f"Meson {key} directory differs")
    options = {item["name"]: item["value"] for item in info["intro-buildoptions.json"]}
    required = {"venus": True, "vulkan-dload": True, "video": True,
                "tests": False, "platforms": ["egl"], "tracing": "none"}
    for key, value in required.items():
        require(options.get(key) == value, f"unexpected Meson option {key}: {options.get(key)!r}")
    machine = info["intro-machines.json"]["host"]
    require(machine["system"] == "windows" and machine["cpu_family"] == "x86_64",
            "build must target Windows x86_64")
    compiler = info["intro-compilers.json"].get("host", {}).get("c", {})
    require(compiler.get("version") and compiler.get("exelist"), "missing configured C compiler identity")
    require(meta.get("meson_version", {}).get("full"), "missing configured Meson version")
    config = regular(build / "config.h").read_bytes()
    for flag in ("ENABLE_VENUS", "ENABLE_VULKAN_DLOAD", "ENABLE_VIDEO", "ENABLE_VIDEO_WIN32"):
        require(re.search(rb"^#define\s+" + flag.encode() + rb"\s+1\s*$", config, re.M),
                f"generated config does not enable {flag}")
    require(not re.search(rb"^#define\s+ENABLE_TRACING\b", config, re.M), "tracing enabled in config.h")
    system_files = [resolve_input(p, build) for p in info["intro-buildsystem_files.json"]]
    # Cross files are recorded in cmd_line.txt rather than in def_files on some Meson versions.
    command_line = configparser.ConfigParser(interpolation=None)
    command_line.read(regular(build / "meson-private/cmd_line.txt"), encoding="utf-8")
    cross_files = ast.literal_eval(command_line.get("properties", "cross_file"))
    require(isinstance(cross_files, list) and len(cross_files) == 1 and
            resolve_input(cross_files[0], build) == cross,
            "supplied cross file differs from Meson cross-file configuration")
    targets = info["intro-targets.json"]
    require(any(t.get("type") == "shared library" and
                any(resolve_input(p, build) == build / "src" / DLL_NAME for p in t.get("filename", []))
                for t in targets), "Meson has no expected renderer DLL target")
    commands = read_json(build / "compile_commands.json")
    require(commands, "empty compilation database")
    compiled = set()
    output_paths = set()
    header_include = False
    for entry in commands:
        directory = resolve_input(entry["directory"], build)
        require(directory == build, "compilation directory differs from supplied build")
        file = resolve_input(entry["file"], directory)
        args = entry.get("arguments")
        if args is None:
            args = shlex.split(entry["command"])
        require(args and not any(a.startswith("@") for a in args), "unsupported response-file compilation")
        require(args[:len(compiler["exelist"])] == compiler["exelist"],
                "compilation command differs from configured compiler")
        encoded = " ".join(args).encode()
        require(not any(token in encoded for token in DIAGNOSTICS), "diagnostic compiler flag present")
        includes = []
        for i, arg in enumerate(args):
            if arg in ("-I", "-isystem") and i + 1 < len(args):
                includes.append(resolve_input(args[i + 1], directory))
            elif arg.startswith("-I") and len(arg) > 2:
                includes.append(resolve_input(arg[2:], directory))
        output = entry.get("output")
        if output is None and "-o" in args:
            output = args[args.index("-o") + 1]
        require(output is not None, "compile command has no output")
        output = resolve_input(output, directory)
        # compile_commands can also describe unbuilt tools. Require deps for the
        # two shipping library targets, without demanding a build of unrelated tools.
        if output.parent in (build / "src/libvirgl.a.p", build / "src/libvirglrenderer-1.dll.p"):
            compiled.add(file)
            output_paths.add(output)
            if file == source / "src/vrend/vrend_renderer.c":
                header_include = headers in includes
    for name in ("src/vrend/vrend_renderer.c", "src/vrend/virgl_video_win32.c"):
        require(source / name in compiled, f"production source is not compiled: {name}")
    require(header_include, "renderer compile command does not use supplied headers")
    require(output_paths, "no production library objects found")
    for path in compiled:
        require(path.is_relative_to(source) or path.is_relative_to(build), f"external compilation unit: {path}")
    metadata = [build / "meson-info" / name for name in names]
    metadata += [build / "compile_commands.json", build / "build.ninja", build / "config.h",
                 build / ".ninja_log", build / ".ninja_deps", build / "meson-logs/meson-log.txt",
                 build / "meson-private/cmd_line.txt", *system_files]
    for path in metadata:
        data = regular(path).read_bytes()
        if path.name in ("build.ninja", "config.h"):
            require(not any(token in data for token in DIAGNOSTICS), f"diagnostics present in {path.name}")
    return info, metadata, output_paths


def dependency_inventory(build, outputs, ninja):
    target = "src/" + DLL_NAME
    # -t tools read Ninja metadata without evaluating build rules or regenerating Meson.
    inputs = run([ninja, "-C", str(build), "-t", "inputs", "-E", target], build).decode().splitlines()
    raw = run([ninja, "-C", str(build), "-t", "deps"], build).decode()
    paths = {resolve_input(name, build) for name in inputs if name.strip()}
    sections, current = {}, None
    for line in raw.splitlines():
        if not line.strip():
            continue
        if line.startswith("    "):
            require(current is not None, "malformed Ninja dependency record")
            sections[current][1].append(resolve_input(line[4:], build))
        else:
            match = re.fullmatch(r"(.+): #deps (\d+), deps mtime \d+ \((VALID|STALE)\)", line)
            require(match is not None, f"unknown Ninja deps: {line}")
            current = resolve_input(match[1], build)
            require(current not in outputs or match[3] == "VALID", f"stale Ninja deps: {line}")
            sections[current] = (int(match[2]), [])
    require(outputs <= sections.keys(), "compiled objects missing from Ninja dependency log")
    for output in outputs:
        count, dependencies = sections[output]
        require(count == len(dependencies) and count > 0, f"incomplete dependency list: {output}")
        regular(output)
        for path in dependencies:
            regular(path)
            require(path.stat().st_mtime_ns <= output.stat().st_mtime_ns,
                    f"dependency newer than compiled object: {path}")
        paths.add(output)
        paths.update(dependencies)
    require(paths, "empty Ninja inputs")
    return [record(path) for path in sorted(paths)], raw


def check_dll(dll, built):
    supplied, original = record(dll), record(built)
    require(supplied["sha256"] == original["sha256"] and supplied["bytes"] == original["bytes"],
            "supplied DLL differs from build/src DLL")
    data = regular(dll).read_bytes()
    require(data[:2] == b"MZ" and len(data) > 64, "DLL has no DOS header")
    pe = int.from_bytes(data[60:64], "little")
    require(data[pe:pe + 6] == b"PE\0\0\x64\x86", "DLL is not x86_64 PE")
    require(len(data) >= pe + 24 and int.from_bytes(data[pe + 22:pe + 24], "little") & 0x2000,
            "PE is not marked as a DLL")
    require(b"REIMS_XRGB_BLIT v=1 hit same-context blit+alpha-clear" in data,
            "DLL lacks the expected XRGB path marker")
    require(not any(token in data for token in DIAGNOSTICS), "DLL contains diagnostic markers")
    return {"supplied": supplied, "build_src": original}


def write_new(output, manifest):
    # Exclusive create also handles a concurrently created output and dangling links.
    with output.open("x", encoding="utf-8", newline="\n") as stream:
        json.dump(manifest, stream, indent=2, ensure_ascii=False)
        stream.write("\n")


def verify(args):
    output = args.output.absolute()
    require(not os.path.lexists(output), f"output already exists: {output}")
    require(output.parent.is_dir(), "output parent must already exist")
    source, build, cross, headers, dll = [p.absolute() for p in
                                        (args.source, args.build, args.cross, args.headers, args.dll)]
    require(source.is_dir() and build.is_dir() and headers.is_dir(), "missing input directory")
    require(not source.is_relative_to(build) and not build.is_relative_to(source),
            "source and build must be isolated sibling trees")
    require(not output.is_relative_to(source) and not output.is_relative_to(headers),
            "output must be outside source and headers")
    require(output.resolve() == output, "output path must not contain redirects or '..'")
    regular(cross)
    base, xrgb, patches = load_policy()
    sources = source_inventory(source, base, xrgb, args.git)
    header_records = headers_inventory(headers, source, base)
    info, metadata, outputs = read_build(build, source, cross, headers)
    metadata_records = [record(p) for p in metadata]
    cross_record = record(cross)
    deps, raw_deps = dependency_inventory(build, outputs, args.ninja)
    dependency_paths = {pathlib.Path(item["path"]) for item in deps}
    for path in [source / "src/vrend/vrend_renderer.c", source / "src/vrend/virgl_video_win32.c",
                 build / "config.h", headers / "vulkan/vulkan_win32.h"]:
        require(path in dependency_paths, f"production input absent from Ninja dependencies: {path}")
    built = build / "src" / DLL_NAME
    dll_record = check_dll(dll, built)
    for item in deps:
        require(pathlib.Path(item["path"]).stat().st_mtime_ns <= built.stat().st_mtime_ns,
                f"build input newer than build/src DLL: {item['path']}")
    for path in (cross, build / "config.h"):
        require(all(path.stat().st_mtime_ns <= obj.stat().st_mtime_ns for obj in outputs),
                f"configuration newer than compiled objects: {path}")
    # Keep recorded versions from the actual Meson configuration, not a replacement compiler on PATH.
    manifest = {
        "schemaVersion": 1,
        "verifiedAtUTC": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "scope": "Offline consistency and provenance checks of supplied local files",
        "limits": ["Hashes do not establish absence of malicious code or a trusted build chain",
                   "Metadata and timestamps do not prove this DLL was compiled from these bytes",
                   "No VM, GPU, pixel correctness or performance acceptance is performed",
                   "External dependencies are recorded, not independently authenticated",
                   "Inputs must remain quiescent during verification"],
        "upstreamCommit": BASE_COMMIT,
        "policy": [record(PACKAGE / name) for name in ("manifest.json", "xrgb-blit-manifest.json")],
        "verifier": record(pathlib.Path(__file__)),
        "patches": patches,
        "sourceRoot": str(source), "sourceFiles": sources,
        "headers": header_records, "crossFile": cross_record,
        "buildRoot": str(build), "buildMetadata": metadata_records,
        "buildOptions": info["intro-buildoptions.json"],
        "machines": info["intro-machines.json"],
        "dependencies": info["intro-dependencies.json"],
        "targets": info["intro-targets.json"],
        "dependencyFiles": deps, "ninjaDeps": raw_deps,
        "tools": {"python": platform.python_version(),
                  "git": run([args.git, "--version"], source).decode().strip(),
                  "ninja": run([args.ninja, "--version"], build).decode().strip(),
                  "mesonConfigured": info["meson-info.json"]["meson_version"],
                  "compilersConfigured": info["intro-compilers.json"]},
        "dll": dll_record,
        "diagnosticsEnabled": False,
        "requiredRuntimeEnvironment": {"REIMS_XRGB_BLIT": "1"},
        "hardwareValidated": False,
    }
    for item in [*metadata_records, cross_record, *header_records, *deps,
                 *dll_record.values(), *patches]:
        require(record(item["path"]) == item, f"input changed during verification: {item['path']}")
    require(source_inventory(source, base, xrgb, args.git) == sources,
            "source changed during verification")
    write_new(output, manifest)
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("source", "build", "cross", "headers", "dll", "output"):
        parser.add_argument("--" + name, type=pathlib.Path, required=True)
    parser.add_argument("--git", default="git", help="trusted Git executable, read operations only")
    parser.add_argument("--ninja", default="ninja", help="trusted Ninja executable, metadata tools only")
    args = parser.parse_args()
    try:
        result = verify(args)
    except (VerificationError, OSError, ValueError, KeyError, IndexError, TypeError,
            configparser.Error,
            subprocess.SubprocessError) as error:
        print(f"verification refused: {error}", file=sys.stderr)
        return 1
    print(f"wrote {args.output}\nDLL SHA-256 {result['dll']['supplied']['sha256']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
