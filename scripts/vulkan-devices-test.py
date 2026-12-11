import importlib.util
import pathlib
import unittest

spec=importlib.util.spec_from_file_location('devices',pathlib.Path(__file__).with_name('vulkan-devices.py'))
m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)

class IdentityTests(unittest.TestCase):
    def setUp(self):
        self.nv=dict(index=0,name='Venus NVIDIA',vendor='0x10de',device='0x28e1',uuid='nv',luid=None)
        self.intel=dict(index=1,name='Venus Intel',vendor='0x8086',device='0xa7a0',uuid='same',luid=None)

    def test_reordered_unique_identity(self):
        nv=dict(self.nv,index=4)
        self.assertEqual(m.select_device([self.intel,nv],device_uuid='NV',vendor=0x10de)['index'],4)

    def test_duplicate_uuid_and_name_rejected(self):
        rows=[self.nv,self.intel,dict(self.intel,index=2)]
        for filters in [dict(name='Intel'),dict(device_uuid='same'),dict(vendor=0x8086,device=0xa7a0)]:
            with self.assertRaisesRegex(ValueError,'ambiguous'):m.select_device(rows,**filters)

    def test_luid_can_disambiguate_host_only(self):
        rows=[dict(self.intel,luid='aa'),dict(self.intel,index=2,luid='bb')]
        self.assertEqual(m.select_device(rows,device_uuid='same',luid='BB')['index'],2)

    def test_no_fallback_on_identity_mismatch(self):
        with self.assertRaisesRegex(ValueError,'unavailable'):m.select_device([self.nv],device_uuid='nv',vendor=0x8086)

    def test_no_implicit_first_device(self):
        with self.assertRaisesRegex(ValueError,'required'):m.select_device([self.nv])

if __name__=='__main__':unittest.main()
