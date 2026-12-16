import contextlib
import importlib.util
import io
import json
import pathlib
import sys
import tempfile
import unittest


sys.dont_write_bytecode = True
SPEC = importlib.util.spec_from_file_location(
    'stage2_whpx', pathlib.Path(__file__).with_name('stage2-whpx.py'))
m = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(m)

ROOT = pathlib.Path(__file__).resolve().parents[1] / '.debug' / 'tmp' / 'stage2-whpx-tests'
ROOT.mkdir(parents=True, exist_ok=True)
REQUIRED = {'kind', 'qpc_begin', 'qpc_end', 'qpc_hz', 'pid', 'tid', 'host_boot_id'}
IRQ_HEADER = 'qpc_begin,qpc_end,qpc_hz,pid,tid,kind,vector,destination,hresult'


def clock_document(host_boot='host-A', guest_boot='guest-A', hz=10_000_000,
                   drift_ticks=0):
    base = 1000
    samples = []
    for guest_ns, tick in (
            (0, base),
            (1_000_000_000, base + hz + drift_ticks)):
        samples.append(dict(
            host_before_ns=tick * 100,
            host_after_ns=(tick + 5) * 100,
            host_perf_before_ns=tick * 100,
            host_perf_after_ns=(tick + 5) * 100,
            host_counter_before_tick=tick,
            host_counter_after_tick=tick + 5,
            host_wall_before_tick=tick - 2,
            host_wall_before_end_tick=tick - 1,
            host_wall_after_tick=tick + 6,
            host_wall_after_ns=(tick + 7) * 100,
            host_clock_error_ns=0,
            guest=dict(unix_ns=1_700_000_000_000_000_000 + guest_ns,
                       monotonic_ns=guest_ns),
        ))
    return dict(
        schema=2,
        valid=True,
        boot_id=guest_boot,
        host_counter=dict(kind='qpc', frequency_hz=hz, boot_id=host_boot,
                          host='test-host'),
        samples=samples,
    )


def qmp_document(mapping):
    return {'return': [
        {'cpu-index': vcpu, 'thread-id': tid, 'arch': 'x86'}
        for vcpu, tid in mapping]}


def clock_bounds(clock, guest_ns=500_000_000, drift_ppm='10'):
    anchors = m.CLOCK.anchors(clock, 'fixture')
    return m.CLOCK.correlate(
        anchors, guest_ns, drift_ppm)['host_qpc_tick_bounds']


class WhpxTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=ROOT)
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)

    def write_json(self, name, value):
        path = self.root / name
        path.write_text(json.dumps(value), encoding='utf-8')
        return path

    def write_text(self, name, value):
        path = self.root / name
        path.write_text(value, encoding='utf-8')
        return path

    def write_jsonl(self, name, values):
        return self.write_text(
            name, '\n'.join(json.dumps(item) for item in values) + '\n')

    def write_csv(self, name, rows, header=IRQ_HEADER):
        lines = [header]
        lines.extend(','.join(str(item) for item in row) for row in rows)
        return self.write_text(name, '\n'.join(lines) + '\n')

    def irq_record(self, lower_tick, **overrides):
        record = dict(
            qpc_begin=lower_tick - 200,
            qpc_end=lower_tick - 100,
            qpc_hz=10_000_000,
            pid=4242,
            tid=100,
            kind='irq_request',
            vector=33,
            destination='fixed',
            hresult=0,
            request_id='req-1',
            guest_boot_id='guest-A',
        )
        record.update(overrides)
        return record

    def guest_record(self, **overrides):
        record = dict(
            cpu=1,
            monotonic_ns=500_000_000,
            vector=33,
            irq=42,
            request_id='req-1',
            guest_boot_id='guest-A',
            name='test-irq',
        )
        record.update(overrides)
        return record

    def base_files(self, *, drift_ticks=0, clock_overrides=None,
                   request_overrides=None, guest_overrides=None,
                   mapping=None, fixture_drift_ppm='10'):
        clock = clock_document(drift_ticks=drift_ticks)
        if clock_overrides:
            clock.update(clock_overrides)
        bounds = clock_bounds(clock, drift_ppm=fixture_drift_ppm)
        lower_tick = bounds['lower_tick']
        upper_tick = bounds['upper_tick']
        request = self.irq_record(lower_tick, **(request_overrides or {}))
        guest = self.guest_record(**(guest_overrides or {}))
        ready = self.write_jsonl('ready.jsonl', [
            dict(tid=100, qpc_begin=lower_tick + 50,
                 qpc_end=min(upper_tick, lower_tick + 70), qpc_hz=10_000_000),
            dict(tid=200, qpc_begin=lower_tick + 5,
                 qpc_end=min(upper_tick, lower_tick + 20), qpc_hz=10_000_000),
        ])
        return dict(
            qmp=self.write_json(
                'qmp.json', qmp_document(mapping or [(0, 100), (1, 200)])),
            ready=ready,
            irq=self.write_jsonl('irq.jsonl', [request]),
            guest=self.write_jsonl('guest.jsonl', [guest]),
            clock=self.write_json('clock.json', clock),
            lower_tick=lower_tick,
            upper_tick=upper_tick,
        )

    def build(self, files, drift_ppm='10'):
        return m.build_rows(
            qmp=[files['qmp']], ready=[files['ready']], irq=[files['irq']],
            guest_irq=[files['guest']], clock=[files['clock']],
            drift_ppm=drift_ppm)

    def read_jsonl(self, path):
        return [json.loads(line) for line in
                path.read_text(encoding='utf-8').splitlines() if line]

    @staticmethod
    def semantic(rows):
        return [
            {key: value for key, value in row.items()
             if key not in ('source', 'source_line')}
            for row in rows
        ]

    def test_unique_explicit_id_uses_guest_target_not_requester(self):
        files = self.base_files()
        rows, summary = self.build(files)
        self.assertEqual(summary['irq_requests'], 1)
        self.assertEqual(summary['ready_intervals'], 2)
        self.assertEqual(summary['delivery_bounds'], 1)
        self.assertEqual(summary['api_only_irq_requests'], 0)
        self.assertEqual({row['kind'] for row in rows},
                         {'ready', 'irq_request', 'delivery'})
        for row in rows:
            self.assertTrue(REQUIRED.issubset(row), row)
            m.validate_output_row(row)

        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['tid'], 100)
        self.assertEqual(request['requester_tid'], 100)
        self.assertEqual(request['request_id'], 'req-1')
        self.assertEqual(request['guest_boot_id'], 'guest-A')
        self.assertEqual(request['delivery_status'], 'unique')
        self.assertEqual(request['api_duration_ticks'], 100)
        self.assertEqual(request['api_duration_ns'], 10_000)
        self.assertTrue(request['hresult_success'])
        self.assertNotIn('vcpu', request)

        delivery = next(row for row in rows if row['kind'] == 'delivery')
        expected = clock_bounds(clock_document())
        self.assertEqual(delivery['vcpu'], 1)
        self.assertEqual(delivery['tid'], 200)
        self.assertEqual(delivery['target_tid'], 200)
        self.assertEqual(delivery['requester_tid'], 100)
        self.assertEqual(delivery['request_id'], 'req-1')
        self.assertEqual(delivery['guest_boot_id'], 'guest-A')
        self.assertEqual(
            delivery['association'],
            'explicit_unique_request_id_and_guest_boot_id')
        self.assertEqual(delivery['qpc_begin'], expected['lower_tick'])
        self.assertEqual(delivery['qpc_end'], expected['upper_tick'])
        self.assertEqual(
            delivery['delivery_lower_ticks'],
            expected['lower_tick'] - (files['lower_tick'] - 100))
        self.assertEqual(
            delivery['delivery_upper_ticks'],
            expected['upper_tick'] - (files['lower_tick'] - 200))
        self.assertEqual(delivery['ready_status'], 'unique')
        self.assertEqual(delivery['ready']['qpc_begin'],
                         files['lower_tick'] + 5)
        self.assertEqual(delivery['ready']['qpc_end'],
                         files['lower_tick'] + 20)

        output = self.root / 'host' / 'whpx.jsonl'
        m.write_rows_exclusive(output, rows)
        on_disk = self.read_jsonl(output)
        self.assertEqual(len(on_disk), 4)
        before = output.read_bytes()
        with self.assertRaises(FileExistsError):
            m.write_rows_exclusive(output, rows)
        self.assertEqual(output.read_bytes(), before)

    def test_fixed_csv_without_request_id_always_remains_api_only(self):
        clock = clock_document()
        bounds = clock_bounds(clock)
        lower_tick = bounds['lower_tick']
        files = self.base_files()
        csv = self.write_csv('irq.csv', [(
            lower_tick - 200, lower_tick - 100, 10_000_000, 4242, 100,
            'irq_request', 33, 'fixed', 0)])
        rows, summary = m.build_rows(
            qmp=[files['qmp']], irq=[csv], guest_irq=[files['guest']],
            clock=[files['clock']], drift_ppm='10')
        requests = [row for row in rows if row['kind'] == 'irq_request']
        self.assertEqual(len(requests), 1)
        self.assertEqual(requests[0]['delivery_status'], 'missing_request_id')
        self.assertIsNone(requests[0]['request_id'])
        self.assertEqual(requests[0]['requester_tid'], 100)
        self.assertEqual(requests[0]['api_duration_ticks'], 100)
        self.assertEqual(summary['delivery_bounds'], 0)
        self.assertEqual(summary['api_only_irq_requests'], 1)
        self.assertFalse(any(row['kind'] == 'delivery' for row in rows))

        # Without a request ID the guest timestamps cannot be associated, so
        # API duration remains usable without clock or QMP inputs.
        rows, summary = m.build_rows(
            irq=[csv], guest_irq=[files['guest']], host_boot_id='host-A')
        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['delivery_status'], 'missing_request_id')
        self.assertEqual(request['api_duration_ticks'], 100)
        self.assertEqual(summary['delivery_bounds'], 0)

        extra_header = IRQ_HEADER + ',request_id'
        with self.assertRaisesRegex(ValueError, 'header must be exactly'):
            m.load_irq_csv([self.write_text(
                'extra.csv',
                extra_header + '\n1,2,10000000,4242,100,irq_request,33,fixed,0,r1\n')])

    def test_duplicate_request_id_blocks_delivery_on_either_side(self):
        files = self.base_files()
        lower_tick = files['lower_tick']
        duplicate_host = self.write_jsonl('duplicate-host.jsonl', [
            self.irq_record(lower_tick),
            self.irq_record(lower_tick, qpc_begin=lower_tick - 300,
                            qpc_end=lower_tick - 250),
        ])
        rows, summary = m.build_rows(
            qmp=[files['qmp']], irq=[duplicate_host],
            guest_irq=[files['guest']], clock=[files['clock']], drift_ppm='10')
        requests = [row for row in rows if row['kind'] == 'irq_request']
        self.assertEqual(len(requests), 2)
        self.assertEqual({row['delivery_status'] for row in requests},
                         {'ambiguous'})
        self.assertEqual(summary['ambiguous_irq_requests'], 2)
        self.assertEqual(summary['delivery_bounds'], 0)
        self.assertFalse(any(row['kind'] == 'delivery' for row in rows))

        duplicate_guest = self.write_jsonl('duplicate-guest.jsonl', [
            self.guest_record(cpu=0, monotonic_ns=500_000_000),
            self.guest_record(cpu=1, monotonic_ns=510_000_000),
        ])
        rows, summary = m.build_rows(
            qmp=[files['qmp']], irq=[files['irq']],
            guest_irq=[duplicate_guest], clock=[files['clock']],
            drift_ppm='10')
        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['delivery_status'], 'ambiguous')
        self.assertEqual(summary['ambiguous_irq_requests'], 1)
        self.assertEqual(summary['delivery_bounds'], 0)
        self.assertFalse(any(row['kind'] == 'delivery' for row in rows))

    def test_missing_request_id_or_guest_boot_id_blocks_delivery(self):
        cases = [
            ('host-no-request-id',
             dict(request_overrides=dict(request_id=None)),
             'missing_request_id'),
            ('host-no-guest-boot',
             dict(request_overrides=dict(guest_boot_id=None)),
             'missing_guest_boot_id'),
            ('guest-no-request-id',
             dict(guest_overrides=dict(request_id=None)),
             'unmatched'),
            ('guest-no-guest-boot',
             dict(guest_overrides=dict(guest_boot_id=None)),
             'missing_guest_boot_id'),
        ]
        for name, kwargs, expected_status in cases:
            with self.subTest(name=name):
                files = self.base_files(**kwargs)
                rows, summary = self.build(files)
                request = next(
                    row for row in rows if row['kind'] == 'irq_request')
                self.assertEqual(request['delivery_status'], expected_status)
                self.assertEqual(request['api_duration_ticks'], 100)
                self.assertEqual(summary['delivery_bounds'], 0)
                self.assertFalse(any(
                    row['kind'] == 'delivery' for row in rows))

    def test_cross_boot_is_rejected_before_output(self):
        files = self.base_files(
            request_overrides=dict(guest_boot_id='guest-B'))
        with self.assertRaisesRegex(ValueError, 'cross-boot guest'):
            self.build(files)

        files = self.base_files(
            guest_overrides=dict(guest_boot_id='guest-B'))
        with self.assertRaisesRegex(ValueError, 'cross-boot guest'):
            self.build(files)

        other_host = self.write_json(
            'other-host.json', clock_document(host_boot='host-B'))
        with self.assertRaisesRegex(ValueError, 'cross-boot'):
            m.load_clocks([files['clock'], other_host])
        other_guest = self.write_json(
            'other-guest.json', clock_document(guest_boot='guest-B'))
        with self.assertRaisesRegex(ValueError, 'cross-boot'):
            m.load_clocks([files['clock'], other_guest])

        with self.assertRaisesRegex(ValueError, 'cross-boot host'):
            m.build_rows(
                qmp=[files['qmp']], irq=[files['irq']],
                guest_irq=[files['guest']], clock=[files['clock']],
                drift_ppm='10', host_boot_id='host-B')

        output = self.root / 'cross-boot.jsonl'
        with self.assertRaises(SystemExit) as raised:
            m.main([
                '--qmp', str(files['qmp']), '--irq', str(files['irq']),
                '--guest-irq', str(files['guest']),
                '--clock', str(files['clock']), '--drift-ppm', '10',
                '--output', str(output)])
        self.assertEqual(raised.exception.code, 2)
        self.assertFalse(output.exists())

    def test_multiple_explicit_ids_ignore_order_and_vector(self):
        qmp = self.write_json(
            'qmp-three.json', qmp_document([(0, 100), (1, 200), (2, 300)]))
        clock = self.write_json('clock.json', clock_document())
        bounds_a = clock_bounds(clock_document(), 400_000_000, '10')
        bounds_b = clock_bounds(clock_document(), 600_000_000, '10')
        request_a = self.irq_record(
            bounds_a['lower_tick'], tid=100, vector=33, request_id='req-a')
        request_b = self.irq_record(
            bounds_b['lower_tick'], tid=300, vector=33, request_id='req-b')
        guest_a = self.guest_record(
            cpu=2, monotonic_ns=400_000_000, vector=33, request_id='req-a')
        guest_b = self.guest_record(
            cpu=1, monotonic_ns=600_000_000, vector=33, request_id='req-b')
        outputs = []
        for index, (requests, guests) in enumerate((
                ([request_a, request_b], [guest_a, guest_b]),
                ([request_b, request_a], [guest_b, guest_a]))):
            irq = self.write_jsonl(f'irq-{index}.jsonl', requests)
            guest = self.write_jsonl(f'guest-{index}.jsonl', guests)
            rows, summary = m.build_rows(
                qmp=[qmp], irq=[irq], guest_irq=[guest], clock=[clock],
                drift_ppm='10')
            self.assertEqual(summary['delivery_bounds'], 2)
            deliveries = [
                (row['request_id'], row['requester_tid'],
                 row['vcpu'], row['target_tid'])
                for row in rows if row['kind'] == 'delivery'
            ]
            self.assertEqual(sorted(deliveries), [
                ('req-a', 100, 2, 300),
                ('req-b', 300, 1, 200),
            ])
            outputs.append(self.semantic(rows))
        self.assertEqual(outputs[0], outputs[1])

    def test_target_conflict_and_duplicate_json_keys_never_associate(self):
        for target in (dict(target_vcpu=0), dict(target_tid=100)):
            files = self.base_files(request_overrides=target)
            rows, summary = self.build(files)
            self.assertEqual(summary['delivery_bounds'], 0)
            request = next(row for row in rows if row['kind'] == 'irq_request')
            self.assertEqual(request['delivery_status'], 'target_mismatch')
        duplicate = self.write_text('duplicate.json', '{"request_id":1,"request_id":2}')
        with self.assertRaisesRegex(ValueError, 'duplicate JSON key'):
            m.load_irq([duplicate])

    def test_exit_event_and_regressed_clock_are_rejected(self):
        with self.assertRaisesRegex(ValueError, 'expected guest IRQ entry'):
            self.build(self.base_files(guest_overrides=dict(kind='irq_handler_exit')))
        clock = clock_document()
        clock['samples'].reverse()
        with self.assertRaisesRegex(ValueError, 'regressed clock samples'):
            m.load_clocks([self.write_json('regressed.json', clock)])

    def test_bounds_include_clock_error_and_round_outward(self):
        hz = 3_000_000
        clock = self.write_json('fractional.json', clock_document(hz=hz))
        qmp = self.write_json('map.json', qmp_document([(1, 200)]))
        # At 0 ppm and 0.5 s the 5-tick exchange is padded by one tick
        # on each side by clock-correlate. The API occupies 101 ticks.
        lower = 1000 + hz // 2 - 1
        irq = self.write_json('request.json', self.irq_record(
            lower, qpc_begin=lower - 201, qpc_hz=hz, target_vcpu=1))
        guest = self.write_json('entry.json', self.guest_record())
        rows, summary = m.build_rows(qmp=[qmp], irq=[irq], guest_irq=[guest],
                                     clock=[clock], drift_ppm='0')
        self.assertEqual(summary['delivery_bounds'], 1)
        event = next(row for row in rows if row['kind'] == 'delivery')
        self.assertEqual((event['qpc_begin'], event['qpc_end']), (lower, lower + 7))
        self.assertEqual(event['delivery_lower_ticks'], 100)
        self.assertEqual(event['delivery_upper_ticks'], 208)
        self.assertEqual(event['delivery_lower_ns'], 33_333)
        self.assertEqual(event['delivery_upper_ns'], 69_334)

    def test_drift_failure_extrapolation_and_missing_drift_are_rejected(self):
        # Build the rest of the fixture under a consistent wide bound. The
        # assertion below then checks rejection of the tighter invalid bound.
        files = self.base_files(drift_ticks=1_000, fixture_drift_ppm='1000')
        with self.assertRaisesRegex(ValueError, 'drift bound inconsistent'):
            self.build(files, drift_ppm='50')
        output = self.root / 'drift.jsonl'
        with self.assertRaises(SystemExit) as raised:
            m.main([
                '--qmp', str(files['qmp']), '--irq', str(files['irq']),
                '--guest-irq', str(files['guest']),
                '--clock', str(files['clock']), '--drift-ppm', '50',
                '--output', str(output)])
        self.assertEqual(raised.exception.code, 2)
        self.assertFalse(output.exists())

        files = self.base_files()
        guest = self.write_jsonl(
            'outside.jsonl', [self.guest_record(monotonic_ns=2_000_000_000)])
        with self.assertRaisesRegex(ValueError, 'extrapolation'):
            m.build_rows(
                qmp=[files['qmp']], irq=[files['irq']], guest_irq=[guest],
                clock=[files['clock']], drift_ppm='10')
        with self.assertRaisesRegex(ValueError, 'requires an explicit --drift-ppm'):
            m.build_rows(
                qmp=[files['qmp']], irq=[files['irq']],
                guest_irq=[files['guest']], clock=[files['clock']])

    def test_non_causal_failed_and_unmapped_target_stay_api_only(self):
        files = self.base_files()
        lower_tick = files['lower_tick']
        noncausal = self.write_jsonl('noncausal.jsonl', [
            self.irq_record(
                lower_tick, qpc_begin=lower_tick + 10,
                qpc_end=lower_tick + 20)])
        rows, summary = m.build_rows(
            qmp=[files['qmp']], irq=[noncausal],
            guest_irq=[files['guest']], clock=[files['clock']], drift_ppm='10')
        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['delivery_status'], 'noncausal')
        self.assertEqual(summary['delivery_bounds'], 0)

        failed = self.write_jsonl('failed.jsonl', [
            self.irq_record(lower_tick, hresult='0x80070057')])
        rows, _ = m.build_rows(
            qmp=[files['qmp']], irq=[failed],
            guest_irq=[files['guest']], clock=[files['clock']], drift_ppm='10')
        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['delivery_status'], 'request_failed')
        self.assertFalse(request['hresult_success'])
        self.assertEqual(request['hresult_hex'], '0x80070057')
        self.assertEqual(request['api_duration_ns'], 10_000)
        self.assertFalse(any(row['kind'] == 'delivery' for row in rows))

        unmapped_guest = self.write_jsonl(
            'unmapped-guest.jsonl', [self.guest_record(cpu=9)])
        rows, summary = m.build_rows(
            qmp=[files['qmp']], irq=[files['irq']],
            guest_irq=[unmapped_guest], clock=[files['clock']], drift_ppm='10')
        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['delivery_status'], 'unmapped')
        self.assertEqual(summary['delivery_bounds'], 0)
        self.assertFalse(any(row['kind'] == 'delivery' for row in rows))

        csv = self.write_csv('only.csv', [(
            lower_tick - 200, lower_tick - 100, 10_000_000, 4242, 100,
            'irq_request', 33, 'fixed', 0)])
        rows, summary = m.build_rows(irq=[csv], host_boot_id='host-A')
        request = next(row for row in rows if row['kind'] == 'irq_request')
        self.assertEqual(request['delivery_status'], 'not_provided')
        self.assertEqual(request['api_duration_ticks'], 100)
        self.assertEqual(summary['delivery_bounds'], 0)

    def test_qmp_ambiguity_and_explicit_mapping_conflict_rejected(self):
        with self.assertRaisesRegex(ValueError, 'ambiguous QMP'):
            m.load_qmp([self.write_json(
                'bad-qmp-tid.json', qmp_document([(0, 100), (1, 100)]))])
        with self.assertRaisesRegex(ValueError, 'ambiguous QMP'):
            m.load_qmp([self.write_json(
                'bad-qmp-vcpu.json', qmp_document([(0, 100), (0, 101)]))])

        files = self.base_files()
        ready = self.write_text(
            'conflict-ready.jsonl',
            json.dumps(dict(
                tid=100, vcpu=1, qpc_begin=1, qpc_end=2,
                qpc_hz=10_000_000)) + '\n')
        with self.assertRaisesRegex(ValueError, 'ambiguous ETW ready'):
            m.build_rows(
                qmp=[files['qmp']], ready=[ready], pid=4242,
                host_boot_id='host-A')

        guest = self.write_jsonl(
            'conflict-guest.jsonl', [self.guest_record(tid=999)])
        with self.assertRaisesRegex(ValueError, 'ambiguous guest IRQ'):
            m.build_rows(
                qmp=[files['qmp']], irq=[files['irq']], guest_irq=[guest],
                clock=[files['clock']], drift_ppm='10')

    def test_qmp_jsonl_metadata_and_cli_exclusive_output(self):
        files = self.base_files()
        qmp = self.write_text(
            'qmp.jsonl',
            json.dumps(dict(host_boot_id='host-A', pid=4242,
                            qpc_hz=10_000_000)) + '\n' +
            json.dumps({'return': {}}) + '\n' +
            json.dumps({'return': [
                {'cpu-index': 0, 'thread-id': 100},
                {'cpu-index': 1, 'thread-id': 200}]}) + '\n')
        output = self.root / 'host' / 'ready.jsonl'
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            code = m.main([
                '--qmp', str(qmp), '--ready', str(files['ready']),
                '--output', str(output)])
        self.assertEqual(code, 0)
        rows = self.read_jsonl(output)
        self.assertEqual([row['kind'] for row in rows], ['ready', 'ready'])
        self.assertEqual({row['vcpu'] for row in rows}, {0, 1})
        self.assertTrue(all(row['pid'] == 4242 for row in rows))
        self.assertTrue(all(row['host_boot_id'] == 'host-A' for row in rows))
        self.assertTrue(all(REQUIRED.issubset(row) for row in rows))
        before = output.read_bytes()
        with self.assertRaises(SystemExit) as raised:
            m.main([
                '--qmp', str(qmp), '--ready', str(files['ready']),
                '--output', str(output)])
        self.assertEqual(raised.exception.code, 2)
        self.assertEqual(output.read_bytes(), before)

    def test_input_validation_rejects_bad_csv_json_and_clock_schema(self):
        bad_header = self.write_text(
            'bad-header.csv', 'kind,qpc_begin\nirq_request,1\n')
        with self.assertRaisesRegex(ValueError, 'header must be exactly'):
            m.load_irq_csv([bad_header])
        bad_kind = self.write_csv(
            'bad-kind.csv',
            [(1, 2, 10_000_000, 1, 2, 'other', 3, 'fixed', 0)])
        with self.assertRaisesRegex(ValueError, 'unsupported kind'):
            m.load_irq_csv([bad_kind])
        reversed_qpc = self.write_csv(
            'reverse.csv',
            [(2, 1, 10_000_000, 1, 2, 'irq_request', 3, 'fixed', 0)])
        with self.assertRaisesRegex(ValueError, 'qpc_end before qpc_begin'):
            m.load_irq_csv([reversed_qpc])
        bad_result = self.write_csv(
            'bad-result.csv',
            [(1, 2, 10_000_000, 1, 2, 'irq_request', 3, 'fixed', 'not-an-int')])
        with self.assertRaisesRegex(ValueError, 'not an integer'):
            m.load_irq_csv([bad_result])
        bad_json = self.write_jsonl('bad-irq.jsonl', [
            self.irq_record(10_000, destination=None)])
        with self.assertRaisesRegex(ValueError, 'destination'):
            m.load_irq([bad_json])
        legacy = self.write_json('legacy.json', dict(
            schema=1, valid=True, boot_id='guest', samples=[dict(
                host_perf_before_ns=1, host_perf_after_ns=2,
                host_before_ns=3, host_after_ns=4,
                guest=dict(monotonic_ns=0, unix_ns=0))]))
        with self.assertRaisesRegex(ValueError, 'legacy'):
            m.load_clocks([legacy])

    def test_cross_process_frequency_and_missing_identity_rejected(self):
        files = self.base_files()
        bad_pid = self.write_jsonl(
            'pid.jsonl', [self.irq_record(10_000, pid=99)])
        with self.assertRaisesRegex(ValueError, 'multiple target processes'):
            m.build_rows(irq=[files['irq'], bad_pid], host_boot_id='host-A')
        bad_hz = self.write_jsonl(
            'hz.jsonl', [self.irq_record(10_000, qpc_hz=3_000_000)])
        with self.assertRaisesRegex(ValueError, 'inconsistent QPC frequencies'):
            m.build_rows(irq=[files['irq'], bad_hz], host_boot_id='host-A')
        with self.assertRaisesRegex(ValueError, 'missing host_boot_id'):
            m.build_rows(irq=[files['irq']])
        ready = self.write_text(
            'ready-no-pid.jsonl',
            json.dumps(dict(
                tid=100, qpc_begin=1, qpc_end=2,
                qpc_hz=10_000_000)) + '\n')
        with self.assertRaisesRegex(ValueError, 'missing target pid'):
            m.build_rows(
                ready=[ready], qmp=[files['qmp']], host_boot_id='host-A')

    def test_irq_host_boot_and_incomplete_guest_entry_are_rejected(self):
        files = self.base_files(
            request_overrides=dict(host_boot_id='host-B'))
        with self.assertRaisesRegex(ValueError, 'cross-boot host'):
            self.build(files)

        incomplete = self.write_jsonl(
            'guest-incomplete.jsonl', [dict(
                cpu=1, request_id='req-1', guest_boot_id='guest-A')])
        with self.assertRaisesRegex(ValueError, 'incomplete guest IRQ'):
            m.load_guest_irq([incomplete])


if __name__ == '__main__':
    unittest.main()
