import importlib.util
import pathlib
import sys
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True

spec = importlib.util.spec_from_file_location("cache", pathlib.Path(__file__).with_name("guest-gpu-cache.py"))
# fcntl is used only by the Linux entry point, keep pure planning tests portable.
if sys.platform == "win32":
    sys.modules["fcntl"] = type(sys)("fcntl")
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class CachePlan(unittest.TestCase):
    def test_transaction_restores_after_workload_failure(self):
        original = [dict(index=0, base=0x80000000, size=0x80000000, kind="uncachable", count=1),
                    dict(index=1, base=0x800000000, size=0x800000000, kind="uncachable", count=1)]
        current = [e.copy() for e in original]
        old, replacements = m.plan(original, 0x800000000, 0x100000000)
        class MTRR:
            def read_text(self):
                return "\n".join(f"reg{e['index']:02}: base={e['base']:#x} (0MB), size={e['size'] >> 20}MB, count={e['count']}: {e['kind']}" for e in current)
        def write(path, command):
            if command.startswith("disable="):
                index = int(command.split("=")[1])
                current[:] = [e for e in current if e['index'] != index]
            else:
                values = dict(v.split("=") for v in command.split())
                base, size = int(values['base'], 0), int(values['size'], 0)
                # Model kernel same-type containment coalescing. Adding before
                # removal would change the count and fail restoration.
                for e in current:
                    if e['base'] <= base and base + size <= e['base'] + e['size']:
                        e['count'] += 1
                        return
                index = next(i for i in range(8) if i not in [e['index'] for e in current])
                current.append(dict(index=index, base=base, size=size, kind=values['type'], count=1))
        with patch.object(m, 'write_mtrr', write):
            with self.assertRaisesRegex(RuntimeError, 'workload'):
                with m.repair(MTRR(), original, old, replacements, lambda *args: None):
                    self.assertEqual(len(current), 4)
                    raise RuntimeError('workload failed')
        self.assertEqual(m.semantic(current), m.semantic(original))

    def test_split_excludes_only_gpu_and_preserves_other_mmio(self):
        text = "reg00: base=0x080000000 ( 2048MB), size= 2048MB, count=1: uncachable\nreg01: base=0x800000000 (32768MB), size=32768MB, count=1: uncachable"
        entries = m.parse_mtrr(text)
        old, replacements = m.plan(entries, 0x800000000, 0x100000000)
        self.assertEqual(replacements, [(0x900000000, 0x100000000), (0xa00000000, 0x200000000), (0xc00000000, 0x400000000)])
        self.assertEqual(sum(s for _, s in replacements) + 0x100000000, old["size"])
        for base, size in replacements:
            self.assertEqual(base % size, 0)
            self.assertGreaterEqual(base, 0x900000000)

    def test_refuse_ambiguous_or_shared_mtrrs(self):
        old = dict(index=1, base=0x800000000, size=0x800000000, kind="uncachable", count=1)
        for entries in [[{**old, "count": 2}], [old, {**old, "index": 2}], [{**old, "kind": "write-back"}], [{**old, "index": 8}]]:
            with self.assertRaises(ValueError):
                m.plan(entries, 0x800000000, 0x100000000)

    def test_unaligned_hole_is_covered_without_gaps(self):
        for start, end in [(0, 0x3000), (0x3000, 0x11000), (0x900000000, 0x1000000000)]:
            cursor = start
            for base, size in m.ranges(start, end):
                self.assertEqual(base, cursor)
                self.assertEqual(base % size, 0)
                self.assertEqual(size & (size - 1), 0)
                cursor += size
            self.assertEqual(cursor, end)


if __name__ == "__main__":
    unittest.main()
