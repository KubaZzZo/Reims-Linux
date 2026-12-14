import ctypes as c
import importlib.util
import pathlib
import sys
import unittest

LIVE = '--live' in sys.argv
if LIVE:
    sys.argv.remove('--live')
spec = importlib.util.spec_from_file_location('adapters',
    pathlib.Path(__file__).with_name('stage2-windows-adapters.py'))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class FakeGdi:
    def __init__(self, fail=False, explode=False, count=1, oversize=False):
        self.oversize = oversize
        self.fail, self.explode, self.count = fail, explode, count
        self.closed, self.kinds = [], []

    def D3DKMTOpenAdapterFromLuid(self, pointer):
        pointer._obj.handle = 123
        return -1073741811 if self.fail else 0

    def D3DKMTQueryAdapterInfo(self, pointer):
        query = pointer._obj
        self.kinds.append(query.kind)
        if self.explode:
            raise RuntimeError('injected query failure')
        if query.kind == 6:
            address = c.cast(query.data, c.POINTER(m.U * 3)).contents
            address[:] = [0xffffffff, 0xffff, 0xffff]
        elif query.kind == 15:
            c.cast(query.data, c.POINTER(m.U)).contents.value = 834
        elif query.kind == 30:
            c.cast(query.data, c.POINTER(m.U)).contents.value = self.count
        elif query.kind == 41:
            pnp = c.cast(query.data, c.POINTER(m.PhysicalPnp)).contents
            if pnp.kind == 0:
                return -1073741811
            text = '\\REGISTRY\\MACHINE\\SYSTEM\\ControlSet001\\Enum\\PCI\\DEV\\INSTANCE\\Device Parameters'
            source = c.create_unicode_buffer(text)
            c.memmove(pnp.dest, source, c.sizeof(source))
            pnp.length.contents.value = 32769 if self.oversize else len(text) + 1
        else:
            raise AssertionError('unexpected query kind')
        return 0

    def D3DKMTCloseAdapter(self, pointer):
        self.closed.append(pointer._obj.value)
        return 0


class AdapterTests(unittest.TestCase):
    def test_luid_native_byte_encoding_and_validation(self):
        value = m.parse_luid('78563412FFFFFFFF')
        self.assertEqual(value.low, 0x12345678)
        self.assertEqual(value.high, -1)
        self.assertEqual(bytes(value).hex(), '78563412ffffffff')
        for bad in ('', 'aa', 'z' * 16, '../1234567890123'):
            with self.assertRaises(ValueError):
                m.parse_luid(bad)

    def test_logical_and_physical_instances_stay_distinct(self):
        path = '\\\\?\\ROOT#DISPLAY#0003#{5b45201d-f2f2-4f3b-85bb-30ff1f953599}'
        physical = '\\REGISTRY\\MACHINE\\SYSTEM\\ControlSet001\\Enum\\PCI\\VEN_8086\\INSTANCE\\Device Parameters'
        self.assertEqual(m.display_instance(path), 'ROOT\\DISPLAY\\0003')
        self.assertEqual(m.physical_instance(physical), 'PCI\\VEN_8086\\INSTANCE')
        for bad in ('', 'ROOT\\DISPLAY\\0003', '\\\\?\\ROOT#DISPLAY#0003'):
            self.assertIsNone(m.display_instance(bad))
            self.assertIsNone(m.physical_instance(bad))

    def test_duplicate_uuid_and_luid_ambiguity_preserved(self):
        vulkan = [dict(uuid='same', luid='aa'), dict(uuid='same', luid='bb'), dict(luid=None)]
        dxgi = [dict(luid='bb', index=0), dict(luid='aa', index=1), dict(luid='aa', index=2)]
        rows = m.correlate(vulkan, dxgi)
        self.assertEqual(len(rows), 3)
        self.assertEqual([x['index'] for x in rows[0]['dxgi_matches']], [1, 2])
        self.assertEqual(rows[1]['dxgi_matches'], [dxgi[0]])
        self.assertEqual(rows[2]['dxgi_matches'], [])

    def test_kernel_queries_and_unsupported_hardware_key(self):
        gdi = FakeGdi()
        row = m.kernel_adapter(gdi, '733c020000000000')
        self.assertEqual(gdi.kinds, [6, 15, 30, 41, 41])
        self.assertEqual(gdi.closed, [123])
        self.assertFalse(row['address']['valid_pci'])
        self.assertTrue(row['type']['flags']['IndirectDisplayDevice'])
        self.assertFalse(row['type']['flags']['RenderSupported'])
        self.assertFalse(row['type']['flags']['SoftwareDevice'])
        self.assertEqual(row['physical'][0]['status'], '0xc000000d')
        self.assertNotIn('key', row['physical'][0])
        self.assertEqual(row['physical'][1]['instance'], 'PCI\\DEV\\INSTANCE')

    def test_oversize_pnp_result_not_accepted(self):
        row = m.kernel_adapter(FakeGdi(oversize=True), '0000000000000000')
        self.assertIn('error', row['physical'][1])
        self.assertNotIn('key', row['physical'][1])
        self.assertNotIn('instance', row['physical'][1])

    def test_open_failure_not_queried_or_closed(self):
        gdi = FakeGdi(fail=True)
        self.assertEqual(m.kernel_adapter(gdi, '0000000000000000'), dict(open_status='0xc000000d'))
        self.assertEqual(gdi.kinds, [])
        self.assertEqual(gdi.closed, [])

    def test_close_on_exception(self):
        gdi = FakeGdi(explode=True)
        with self.assertRaisesRegex(RuntimeError, 'injected'):
            m.kernel_adapter(gdi, '0000000000000000')
        self.assertEqual(gdi.closed, [123])

    def test_excessive_physical_count_bounded_and_closed(self):
        gdi = FakeGdi(count=65)
        row = m.kernel_adapter(gdi, '0000000000000000')
        self.assertIn('error', row['physical_count'])
        self.assertEqual(gdi.closed, [123])
        self.assertNotIn(41, gdi.kinds)

    def test_display_failure_retains_status_and_does_not_read_registry(self):
        class User:
            def DisplayConfigGetDeviceInfo(self, pointer):
                return 87
        def unexpected(_):
            raise AssertionError('registry should not be read')
        self.assertEqual(m.display_adapter(User(), '0000000000000000', unexpected),
                         dict(win32_status=87))

    @unittest.skipUnless(sys.platform == 'win32', 'Windows ABI')
    def test_native_abi(self):
        self.assertEqual(c.sizeof(m.Luid), 8)
        self.assertEqual(c.sizeof(m.Open), 12)
        self.assertEqual(c.sizeof(m.AdapterName), 276)
        if c.sizeof(m.P) == 8:
            self.assertEqual(c.sizeof(m.Query), 24)
            self.assertEqual(c.sizeof(m.PhysicalPnp), 24)
            self.assertEqual(c.sizeof(m.AdapterDesc), 312)

    @unittest.skipUnless(LIVE and sys.platform == 'win32', 'pass --live for read-only host APIs')
    def test_live_luid_correlation_and_handle_cleanup(self):
        result = m.collect()
        self.assertEqual(result['errors'], [])
        self.assertEqual(result['dxgi']['create_status'], '0x00000000')
        self.assertEqual(result['dxgi']['enum_status'], '0x887a0002')
        self.assertGreater(len(result['vulkan']), 0)
        for row in result['vulkan']:
            self.assertEqual(len(row['dxgi_matches']), 1, row)
            self.assertEqual(row['vulkan']['vendor'], row['dxgi_matches'][0]['vendor'])
            self.assertEqual(row['vulkan']['device'], row['dxgi_matches'][0]['device'])
        for row in result['adapters']:
            self.assertEqual(row['kernel']['open_status'], '0x00000000', row)
            self.assertEqual(row['kernel']['close_status'], '0x00000000', row)


if __name__ == '__main__':
    unittest.main()
