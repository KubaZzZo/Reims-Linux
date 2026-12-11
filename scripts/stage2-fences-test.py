import importlib.util
import pathlib
import unittest
spec=importlib.util.spec_from_file_location('fences',pathlib.Path(__file__).with_name('stage2-fences.py'))
m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)

def guest(t,kind,seq=1,fence=42,flags='0x1',vq=0):
    return f' Renderer 12 [001] {t:.6f}: virtio_gpu:virtio_gpu_cmd_{kind}: vdev=1 vq={vq} seqno={seq} fence_id={fence} flags={flags} type=0x207'

class FenceTests(unittest.TestCase):
    def test_exact_fence_join_separates_durations(self):
        g=m.parse_guest([guest(1,'queue'),guest(1.064,'response')])
        h=m.parse_host(['2026-12-11T00:00:00.000000Z virtio_gpu_fence_ctrl fence 0x2a, type 0x207',
                        '2026-12-11T00:00:00.004000Z virtio_gpu_fence_resp fence 0x2a'])
        row=m.correlate(g,h)[0]
        self.assertEqual((row['duration_ms'],row['host_matches'][0]['duration_ms'],row['outside_host_fence_ms']),(64,4,60))

    def test_missing_and_unfenced_are_not_false_matches(self):
        g=m.parse_guest([guest(1,'queue',flags='0x0'),guest(1.1,'response',flags='0x0'),
                         guest(2,'queue',seq=2),guest(2.1,'response',seq=2),guest(3,'queue',seq=3)])
        self.assertEqual(len(g['unmatched']),1)
        rows=m.correlate(g,dict(fences=[]))
        self.assertEqual(len(rows),1);self.assertEqual(rows[0]['join_status'],'missing')

    def test_queue_identity_includes_device_and_virtqueue(self):
        g=m.parse_guest([guest(1,'queue',vq=0),guest(2,'queue',vq=1),
                        guest(2.1,'response',vq=1),guest(2.2,'response',vq=0)])
        self.assertEqual([x['duration_ms'] for x in g['commands']],[100,1200])

    def test_untimestamped_host_and_loss_are_retained(self):
        h=m.parse_host(['virtio_gpu_fence_resp fence 0x2a'])
        self.assertEqual(len(h['issues']),1)
        g=m.parse_guest(['LOST 20 events'])
        self.assertEqual(len(g['issues']),1)

    def test_reused_completed_id_is_ambiguous(self):
        g=m.parse_guest([guest(1,'queue'),guest(1.1,'response')])
        self.assertEqual(m.correlate(g,dict(fences=[dict(fence=42),dict(fence=42)]))[0]['join_status'],'ambiguous-reused-id')

    def test_no_percentile_tail_loss(self):
        self.assertEqual(m.distribution([1,1,1515])['max_ms'],1515)

if __name__=='__main__':unittest.main()
