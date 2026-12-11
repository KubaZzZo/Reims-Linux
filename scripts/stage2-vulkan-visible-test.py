"""Device-identity regressions observed in real Vulkan visibility probes."""
import importlib.util
import pathlib
import unittest

spec = importlib.util.spec_from_file_location('visible', pathlib.Path(__file__).with_name('stage2-vulkan-visible.py'))
visible = importlib.util.module_from_spec(spec)
spec.loader.exec_module(visible)


class DeviceIdentityTests(unittest.TestCase):
    def test_ubuntu_vkcube_selection_on_stderr(self):
        nvidia = 'Selected GPU 0: Virtio-GPU Venus (NVIDIA GeForce RTX 4050 Laptop GPU), type: DiscreteGpu'
        self.assertEqual(visible.selected_device('', nvidia + '\n'), nvidia)

    def test_stdout_with_loader_diagnostics_on_stderr(self):
        intel = 'Selected GPU 3: Virtio-GPU Venus (Intel(R) Iris(R) Xe Graphics), type: IntegratedGpu'
        self.assertEqual(visible.selected_device(intel + '\n', 'loader: message\n'), intel)

    def test_conflicting_devices_do_not_return_first_success(self):
        with self.assertRaisesRegex(RuntimeError, 'Ambiguous'):
            visible.selected_device('Selected GPU 0: NVIDIA\n', 'Selected GPU 0: Intel\n')

    def test_enumeration_is_not_selection(self):
        self.assertIsNone(visible.selected_device('GPU0:\n deviceName = NVIDIA\n', ''))


if __name__ == '__main__':
    unittest.main()
