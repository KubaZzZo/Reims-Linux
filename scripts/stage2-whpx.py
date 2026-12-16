#!/usr/bin/env python3
"""Segment WHPX interrupt timing from offline host and guest evidence.

Inputs are deliberately explicit:

* --qmp accepts query-cpus-fast JSON (including QMP JSONL captures) and maps
  guest cpu-index to host thread-id. Conflicting mappings fail.
* --ready accepts JSON/JSONL or CSV intervals with tid, qpc_begin, qpc_end and
  qpc_hz. Timestamps must already be raw QPC ticks; UTC or FILETIME conversion
  without an explicit boot-local mapping is not guessed.
* --irq accepts the optional QEMU instrumentation CSV with the exact header
  qpc_begin,qpc_end,qpc_hz,pid,tid,kind,vector,destination,hresult and only
  kind=irq_request rows. Those CSV rows cannot carry request_id or guest_boot_id,
  so they always remain API-only. Explicit-ID JSON/JSONL irq_request rows may
  additionally carry request_id and guest_boot_id for delivery association.
  Optional target_vcpu/target_tid must agree with the guest and QMP. The
  raw APIC destination is retained without assuming it is a CPU index.
* --guest-irq accepts JSON/JSONL or CSV guest IRQ entries with cpu (or vcpu)
  and monotonic_ns, plus optional request_id, guest_boot_id, vector, irq and
  name.
* --clock accepts schema-2 stage2-clock collections or globs. Correlation uses
  stage2-clock-correlate.py unchanged with an explicit --drift-ppm bound.

Output is exclusive JSONL at --output. Every row carries kind, qpc_begin,
qpc_end, qpc_hz, pid, tid and host_boot_id. An irq_request row always keeps the
API timing. A delivery row is emitted only when one host request and one guest
entry carry the same unique explicit request_id and guest_boot_id and the
causal order holds. The guest entry's own target vCPU is mapped to a host TID
through QMP. The request initiator TID is kept separate and is never treated as
the target vCPU. Input order and interrupt vector are never used to guess a
match. Cross-boot, cross-process, QMP mapping ambiguity and drift failures
reject the run before the output file is created.
"""

from __future__ import annotations

import argparse
from collections import Counter
import csv
from fractions import Fraction
import glob
import importlib.util
import json
import math
import pathlib
import re
import sys


sys.dont_write_bytecode = True

STANDARD_KEYS = ('kind', 'qpc_begin', 'qpc_end', 'qpc_hz', 'pid', 'tid', 'host_boot_id')
IRQ_HEADER = (
    'qpc_begin', 'qpc_end', 'qpc_hz', 'pid', 'tid', 'kind',
    'vector', 'destination', 'hresult',
)
READY_REQUIRED = ('tid', 'qpc_begin', 'qpc_end', 'qpc_hz')
METADATA_KEYS = ('host_boot_id', 'guest_boot_id', 'pid', 'qpc_hz')


def _load_clock_module():
    path = pathlib.Path(__file__).with_name('stage2-clock-correlate.py')
    spec = importlib.util.spec_from_file_location('stage2_clock_correlate', path)
    if spec is None or spec.loader is None:
        raise ImportError(f'cannot load {path}')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


CLOCK = _load_clock_module()


def strict_int(value, name, minimum=None):
    if type(value) is not int:
        raise ValueError(f'{name} must be an integer')
    if minimum is not None and value < minimum:
        raise ValueError(f'{name} must be >= {minimum}')
    return value


def parse_int_text(text, name):
    if not isinstance(text, str):
        raise ValueError(f'{name} must be an integer')
    value = text.strip()
    if not value:
        raise ValueError(f'{name} is missing')
    if re.fullmatch(r'[+-]?\d+', value):
        return int(value, 10)
    try:
        return int(value, 0)
    except ValueError as error:
        raise ValueError(f'{name} is not an integer: {text!r}') from error


def parse_int_value(value, name):
    if isinstance(value, str):
        return parse_int_text(value, name)
    return strict_int(value, name)


def nonempty_text(value, name):
    if not isinstance(value, str) or not value.strip():
        raise ValueError(f'{name} must be a nonempty string')
    return value.strip()


def optional_text(record, key, source, line_number, allow_int=False):
    value = record.get(key)
    if value is None:
        return None
    if allow_int and type(value) is int:
        return value
    if isinstance(value, str) and not value.strip():
        return None
    if allow_int and isinstance(value, str) and value != value.strip():
        raise ValueError(f'{source}[{line_number}].{key} has surrounding whitespace')
    if not isinstance(value, str):
        detail = 'a string or integer' if allow_int else 'a string'
        raise ValueError(f'{source}[{line_number}].{key} must be {detail}')
    return nonempty_text(value, f'{source}[{line_number}].{key}')


def round_fraction(value):
    # Durations are nonnegative. Round half ticks up for point estimates.
    return (2 * value.numerator + value.denominator) // (2 * value.denominator)


def unique_keys(items):
    result = dict(items)
    if len(result) != len(items):
        raise ValueError('duplicate JSON key in evidence')
    return result


def read_json_objects(path):
    text = path.read_text(encoding='utf-8-sig')
    try:
        return [json.loads(text, object_pairs_hook=unique_keys)]
    except json.JSONDecodeError:
        documents = []
        for line_number, line in enumerate(text.splitlines(), 1):
            if not line.strip():
                continue
            try:
                documents.append(json.loads(line, object_pairs_hook=unique_keys))
            except json.JSONDecodeError as error:
                raise ValueError(f'{path}[{line_number}]: invalid JSON') from error
        return documents


def read_csv_records(path, required, *, exact=False):
    with path.open(encoding='utf-8-sig', newline='') as stream:
        reader = csv.reader(stream)
        try:
            header = next(reader)
        except StopIteration as error:
            raise ValueError(f'{path}: empty CSV') from error
        header = [item.strip() for item in header]
        if exact and tuple(header) != required:
            raise ValueError(f'{path}: CSV header must be exactly {",".join(required)}')
        if len(header) != len(set(header)):
            raise ValueError(f'{path}: duplicate CSV header')
        missing = [name for name in required if name not in header]
        if missing:
            raise ValueError(f'{path}: missing CSV columns {",".join(missing)}')
        records = []
        for line_number, row in enumerate(reader, 2):
            if not row or all(not cell.strip() for cell in row):
                continue
            if len(row) != len(header):
                raise ValueError(f'{path}[{line_number}]: column count mismatch')
            records.append((dict(zip(header, (cell.strip() for cell in row))), line_number))
        return header, records


def extract_metadata(record, source):
    result = {}
    candidates = []
    if isinstance(record, dict):
        candidates.append(record)
        nested = record.get('metadata')
        if isinstance(nested, dict):
            candidates.append(nested)
    for item in candidates:
        for key in METADATA_KEYS:
            if key not in item or item[key] is None:
                continue
            value = item[key]
            if key in ('pid', 'qpc_hz'):
                if isinstance(value, str):
                    value = parse_int_text(value, key)
                value = strict_int(value, key, 1)
            else:
                value = nonempty_text(value, key)
            if key in result and result[key] != value:
                raise ValueError(f'{source}: conflicting metadata for {key}')
            result[key] = value
    return result


def load_qmp(paths):
    vcpu_to_tid = {}
    tid_to_vcpu = {}
    metadata = []

    def register(vcpu, tid, source):
        vcpu = strict_int(vcpu, 'cpu-index', 0)
        tid = strict_int(tid, 'thread-id', 1)
        if vcpu in vcpu_to_tid and vcpu_to_tid[vcpu] != tid:
            raise ValueError(f'{source}: ambiguous QMP mapping for vCPU {vcpu}')
        if tid in tid_to_vcpu and tid_to_vcpu[tid] != vcpu:
            raise ValueError(f'{source}: ambiguous QMP mapping for TID {tid}')
        vcpu_to_tid[vcpu] = tid
        tid_to_vcpu[tid] = vcpu

    def consume(document, source):
        if isinstance(document, list):
            for item in document:
                consume(item, source)
            return
        if not isinstance(document, dict):
            raise ValueError(f'{source}: QMP record must be an object or array')
        metadata.append(extract_metadata(document, source))
        if 'return' in document:
            if document['return'] != {}:  # qmp_capabilities acknowledgement
                consume(document['return'], source)
            return
        if 'vcpu_to_tid' in document and isinstance(document['vcpu_to_tid'], dict):
            for vcpu, tid in document['vcpu_to_tid'].items():
                register(parse_int_text(str(vcpu), 'cpu-index'),
                         parse_int_text(str(tid), 'thread-id'), source)
            return
        if 'cpus' in document and isinstance(document['cpus'], list):
            consume(document['cpus'], source)
            return
        has_vcpu = 'cpu-index' in document
        has_tid = 'thread-id' in document
        if has_vcpu or has_tid:
            if not (has_vcpu and has_tid):
                raise ValueError(f'{source}: incomplete QMP CPU entry')
            register(document['cpu-index'], document['thread-id'], source)
            return
        if any(key in document for key in ('execute', 'event', 'QMP', 'timestamp')):
            return
        if any(key in document for key in METADATA_KEYS) or 'metadata' in document:
            return
        raise ValueError(f'{source}: unsupported or incomplete QMP record')

    for path in paths:
        for document in read_json_objects(path):
            consume(document, str(path))
    if not vcpu_to_tid:
        raise ValueError('QMP input contains no vCPU to TID mapping')
    return dict(vcpu_to_tid=vcpu_to_tid, tid_to_vcpu=tid_to_vcpu, metadata=metadata)


def parse_ready_record(record, source, line_number, from_csv):
    parse_int = parse_int_text if from_csv else strict_int
    kind = record.get('kind', 'ready')
    if kind not in (None, '', 'ready'):
        raise ValueError(f'{source}[{line_number}]: unsupported ready kind {kind!r}')
    tid = parse_int(record.get('tid'), f'{source}[{line_number}].tid')
    strict_int(tid, f'{source}[{line_number}].tid', 1)
    qpc_begin = parse_int(record.get('qpc_begin'), f'{source}[{line_number}].qpc_begin')
    qpc_end = parse_int(record.get('qpc_end'), f'{source}[{line_number}].qpc_end')
    qpc_hz = parse_int(record.get('qpc_hz'), f'{source}[{line_number}].qpc_hz')
    strict_int(qpc_begin, 'qpc_begin', 0)
    strict_int(qpc_end, 'qpc_end', 0)
    strict_int(qpc_hz, 'qpc_hz', 1)
    if qpc_end < qpc_begin:
        raise ValueError(f'{source}[{line_number}]: qpc_end before qpc_begin')
    row = dict(tid=tid, qpc_begin=qpc_begin, qpc_end=qpc_end, qpc_hz=qpc_hz,
               source=str(source), source_line=line_number)
    for key in ('pid', 'vcpu'):
        if record.get(key) not in (None, ''):
            value = parse_int(record[key], f'{source}[{line_number}].{key}')
            row[key] = strict_int(value, key, 0 if key == 'vcpu' else 1)
    for key in ('host_boot_id', 'guest_boot_id'):
        if record.get(key) not in (None, ''):
            row[key] = nonempty_text(record[key], f'{source}[{line_number}].{key}')
    return row


def load_events(paths, parser, required, label):
    rows, metadata = [], []
    for path in paths:
        if path.suffix.lower() == '.csv':
            _, records = read_csv_records(path, required, exact=required == IRQ_HEADER)
            rows.extend(parser(row, path, number, True) for row, number in records)
            continue
        number = 0
        for document in read_json_objects(path):
            for item in document if isinstance(document, list) else [document]:
                if not isinstance(item, dict):
                    raise ValueError(f'{path}: {label} record must be an object')
                if set(item) <= {*METADATA_KEYS, 'metadata', 'schema', 'return'}:
                    metadata.append(extract_metadata(item, path))
                    if 'return' not in item:
                        continue
                    entries = item['return']
                    if not isinstance(entries, list):
                        raise ValueError(f'{path}: invalid {label} list')
                else:
                    entries = [item]
                for entry in entries:
                    number += 1
                    if not isinstance(entry, dict) or not all(k in entry for k in required):
                        raise ValueError(f'{path}: incomplete {label} entry')
                    if 'metadata' in entry:
                        metadata.append(extract_metadata(entry, path))
                    rows.append(parser(entry, path, number, False))
    if not rows:
        raise ValueError(f'{label} input contains no entries')
    return dict(rows=rows, metadata=metadata)


def load_ready(paths):
    return load_events(paths, parse_ready_record, READY_REQUIRED, 'ETW ready')


def parse_irq_record(record, source, line_number, from_csv):
    parse_int = parse_int_text if from_csv else parse_int_value
    if record.get('kind') != 'irq_request':
        raise ValueError(
            f'{source}[{line_number}]: unsupported kind {record.get("kind")!r}')
    qpc_begin = parse_int(record.get('qpc_begin'), f'{source}[{line_number}].qpc_begin')
    qpc_end = parse_int(record.get('qpc_end'), f'{source}[{line_number}].qpc_end')
    qpc_hz = parse_int(record.get('qpc_hz'), f'{source}[{line_number}].qpc_hz')
    pid = parse_int(record.get('pid'), f'{source}[{line_number}].pid')
    tid = parse_int(record.get('tid'), f'{source}[{line_number}].tid')
    vector = parse_int(record.get('vector'), f'{source}[{line_number}].vector')
    hresult = parse_int(record.get('hresult'), f'{source}[{line_number}].hresult')
    strict_int(qpc_begin, 'qpc_begin', 0)
    strict_int(qpc_end, 'qpc_end', 0)
    strict_int(qpc_hz, 'qpc_hz', 1)
    strict_int(pid, 'pid', 1)
    strict_int(tid, 'tid', 1)
    strict_int(vector, 'vector', 0)
    strict_int(hresult, 'hresult')
    if qpc_end < qpc_begin:
        raise ValueError(
            f'{source}[{line_number}]: qpc_end before qpc_begin')
    destination = record.get('destination')
    if type(destination) is int:
        destination = strict_int(destination, 'destination', 0)
    else:
        destination = nonempty_text(destination, f'{source}[{line_number}].destination')
    targets = {}
    for key in ('target_vcpu', 'target_tid'):
        if key in record:
            targets[key] = strict_int(record[key], key, 0 if key == 'target_vcpu' else 1)
    return dict(
        qpc_begin=qpc_begin, qpc_end=qpc_end, qpc_hz=qpc_hz,
        pid=pid, tid=tid, vector=vector, destination=destination,
        hresult=hresult, hresult_hex=f'0x{hresult & 0xffffffff:08x}',
        hresult_success=hresult == 0,
        request_id=optional_text(record, 'request_id', source, line_number, allow_int=True),
        guest_boot_id=optional_text(record, 'guest_boot_id', source, line_number),
        host_boot_id=optional_text(record, 'host_boot_id', source, line_number), **targets,
        source=str(source), source_line=line_number,
    )


def load_irq(paths):
    return load_events(paths, parse_irq_record, IRQ_HEADER, 'IRQ')


def load_irq_csv(paths):
    if any(path.suffix.lower() != '.csv' for path in paths):
        raise ValueError('expected IRQ CSV')
    return load_irq(paths)


def parse_guest_record(record, source, line_number, from_csv):
    parse_int = parse_int_text if from_csv else strict_int
    if record.get('kind', 'irq_entry') not in ('irq_entry', 'irq_handler_entry', 'guest_irq_entry'):
        raise ValueError(f'{source}[{line_number}]: expected guest IRQ entry')
    monotonic_ns = parse_int(
        record.get('monotonic_ns'), f'{source}[{line_number}].monotonic_ns')
    strict_int(monotonic_ns, 'monotonic_ns', 0)
    has_cpu = record.get('cpu') not in (None, '')
    has_vcpu = record.get('vcpu') not in (None, '')
    if not has_cpu and not has_vcpu:
        raise ValueError(f'{source}[{line_number}]: missing guest cpu')
    cpu = parse_int(record['cpu'], 'cpu') if has_cpu else None
    vcpu = parse_int(record['vcpu'], 'vcpu') if has_vcpu else None
    if cpu is not None and vcpu is not None and cpu != vcpu:
        raise ValueError(f'{source}[{line_number}]: conflicting cpu and vcpu')
    cpu = cpu if cpu is not None else vcpu
    strict_int(cpu, 'cpu', 0)
    row = dict(vcpu=cpu, monotonic_ns=monotonic_ns,
               source=str(source), source_line=line_number)
    for key in ('pid', 'tid', 'vector', 'irq'):
        if record.get(key) not in (None, ''):
            value = parse_int(record[key], f'{source}[{line_number}].{key}')
            minimum = 1 if key in ('pid', 'tid') else 0
            row[key] = strict_int(value, key, minimum)
    for key in ('request_id', 'guest_boot_id', 'host_boot_id', 'name', 'comm'):
        if record.get(key) not in (None, ''):
            if key == 'request_id':
                row[key] = optional_text(
                    record, key, source, line_number, allow_int=True)
            else:
                row[key] = nonempty_text(record[key], f'{source}[{line_number}].{key}')
    if 'request_id' not in row:
        row['request_id'] = None
    return row


def load_guest_irq(paths):
    return load_events(paths, parse_guest_record, ('monotonic_ns',), 'guest IRQ')


def expand_paths(patterns):
    if not patterns:
        return []
    paths = []
    for item in patterns:
        path = pathlib.Path(item)
        if path.exists():
            matches = [path]
        else:
            matches = [pathlib.Path(match) for match in sorted(glob.glob(str(item)))]
        if not matches:
            raise ValueError(f'no input matches {item}')
        paths.extend(matches)
    unique = []
    seen = set()
    for path in paths:
        resolved = path.resolve()
        if resolved not in seen:
            seen.add(resolved)
            unique.append(path)
    return unique


def load_clocks(patterns):
    paths = expand_paths(patterns)
    if not paths:
        return None
    rows = []
    for path in paths:
        document = json.loads(path.read_text(encoding='utf-8-sig'), object_pairs_hook=unique_keys)
        batch = CLOCK.anchors(document, str(path))
        for a, b in zip(batch, batch[1:]):
            if (a['guest_ns'] >= b['guest_ns'] or
                    a['sample']['host_counter_after_tick'] > b['sample']['host_counter_before_tick']):
                raise ValueError(f'{path}: regressed clock samples')
        rows.extend(batch)
    if any(row['host_epoch'][2] != 'qpc' for row in rows):
        raise ValueError('WHPX delivery requires schema-2 QPC clock collections')
    identities = {(row['host_epoch'], row['guest_boot_id']) for row in rows}
    if len(identities) != 1:
        raise ValueError('cross-boot or mixed clock collections are refused')
    host_epoch, guest_boot_id = next(iter(identities))
    host, host_boot_id, kind, qpc_hz = host_epoch
    required_drift = CLOCK.minimum_drift(rows)
    for value in (host, host_boot_id, guest_boot_id):
        nonempty_text(value, 'clock identity')
    return dict(rows=rows, host=host,
                host_boot_id=host_boot_id, guest_boot_id=guest_boot_id,
                qpc_hz=qpc_hz, minimum_drift=required_drift)


def parse_drift(value):
    if value is None:
        return None
    try:
        drift = Fraction(str(value))
    except (ValueError, ZeroDivisionError) as error:
        raise ValueError(f'invalid drift_ppm {value!r}') from error
    if drift < 0 or drift >= 1_000_000:
        raise ValueError('drift_ppm must be nonnegative and below 1000000')
    return drift


def resolve_single(records, key, error):
    values = {row[key] for row in records if row.get(key) is not None}
    if len(values) > 1:
        raise ValueError(f'{error}: {sorted(values)!r}')
    return next(iter(values), None)


def delivery_status(request, host_counts, guests_by_id, qmp, clock, drift):
    if not request['hresult_success']:
        return 'request_failed'
    key = request['request_id']
    if key is None:
        return 'missing_request_id'
    if request['guest_boot_id'] is None:
        return 'missing_guest_boot_id'
    matches = guests_by_id.get(key, [])
    if host_counts[key] != 1 or len(matches) > 1:
        return 'ambiguous'
    if not matches:
        return 'unmatched'
    guest = matches[0]
    if guest.get('guest_boot_id') is None:
        return 'missing_guest_boot_id'
    # All supplied boot identities have already been checked for equality.
    if qmp is None:
        raise ValueError('--guest-irq requires --qmp for delivery')
    if clock is None:
        raise ValueError('--guest-irq requires --clock for delivery')
    if drift is None:
        raise ValueError('--guest-irq requires an explicit --drift-ppm')
    if guest['target_tid'] is None:
        return 'unmapped'
    if (request.get('target_vcpu', guest['vcpu']) != guest['vcpu'] or
            request.get('target_tid', guest['target_tid']) != guest['target_tid']):
        return 'target_mismatch'
    if guest.get('vector', request['vector']) != request['vector']:
        return 'vector_mismatch'
    result = CLOCK.correlate(clock['rows'], guest['monotonic_ns'], drift)
    bounds = result['host_qpc_tick_bounds']
    guest['qpc_lower_tick'] = bounds['lower_tick']
    guest['qpc_upper_tick'] = bounds['upper_tick']
    if request['qpc_end'] > bounds['lower_tick']:
        return 'noncausal'
    return 'unique'


def build_rows(*, qmp=None, ready=None, irq=None, guest_irq=None, clock=None,
               drift_ppm=None, host_boot_id=None, pid=None):
    ready_paths = expand_paths(ready or [])
    irq_paths = expand_paths(irq or [])
    guest_paths = expand_paths(guest_irq or [])
    qmp_paths = expand_paths(qmp or [])
    if not ready_paths and not irq_paths:
        raise ValueError('at least one of --ready or --irq is required')
    qmp_info = load_qmp(qmp_paths) if qmp_paths else None
    ready_info = load_ready(ready_paths) if ready_paths else dict(rows=[], metadata=[])
    irq_info = load_irq(irq_paths) if irq_paths else dict(rows=[], metadata=[])
    guest_info = load_guest_irq(guest_paths) if guest_paths else dict(rows=[], metadata=[])
    if guest_paths and not irq_paths:
        raise ValueError('--guest-irq requires --irq')
    clock_info = load_clocks(clock)
    drift = parse_drift(drift_ppm)
    requests, guests = irq_info['rows'], guest_info['rows']
    records = [extract_metadata(dict(pid=pid, host_boot_id=host_boot_id), 'arguments')]
    if clock_info:
        records.append(clock_info)
    if qmp_info:
        records.extend(qmp_info['metadata'])
    for info in (ready_info, irq_info, guest_info):
        records.extend(info['metadata'])
        records.extend(info['rows'])
    resolved_host_boot = resolve_single(records, 'host_boot_id', 'cross-boot host identities refused')
    resolved_guest_boot = resolve_single(records, 'guest_boot_id', 'cross-boot guest identities refused')
    resolved_pid = resolve_single(records, 'pid', 'multiple target processes refused')
    resolved_hz = resolve_single(records, 'qpc_hz', 'inconsistent QPC frequencies refused')
    if resolved_host_boot is None:
        raise ValueError('missing host_boot_id; pass --host-boot-id or a schema-2 clock')
    if resolved_pid is None:
        raise ValueError('missing target pid; pass --pid or include pid in the capture')
    if resolved_hz is None:
        raise ValueError('missing QPC frequency')

    if drift is not None and clock_info and drift < clock_info['minimum_drift']:
        raise ValueError('drift bound inconsistent with exchange intervals: '
                         f'{drift} < {clock_info["minimum_drift"]}')

    for ready_row in ready_info['rows']:
        explicit = ready_row.get('vcpu')
        if qmp_info:
            mapped = qmp_info['tid_to_vcpu'].get(ready_row['tid'])
            if explicit is not None and mapped != explicit:
                raise ValueError(f'ambiguous ETW ready vCPU mapping for TID {ready_row["tid"]}')
            ready_row['vcpu'] = mapped
            ready_row['mapping_status'] = 'unique' if mapped is not None else 'unmapped'
        else:
            ready_row['vcpu'] = explicit
            ready_row['mapping_status'] = 'explicit' if explicit is not None else 'no_qmp_mapping'

    host_counts = Counter(row['request_id'] for row in requests)
    guests_by_id = {}
    for guest in guests:
        if qmp_info:
            mapped = qmp_info['vcpu_to_tid'].get(guest['vcpu'])
            if guest.get('tid', mapped) != mapped:
                raise ValueError(f'ambiguous guest IRQ TID mapping for vCPU {guest["vcpu"]}')
            guest['target_tid'] = mapped
        if guest['request_id'] is not None:
            guests_by_id.setdefault(guest['request_id'], []).append(guest)

    rows = []
    delivery_pairs = []
    for request in requests:
        status = (delivery_status(request, host_counts, guests_by_id, qmp_info, clock_info, drift)
                  if guests else 'not_provided')
        if status == 'unique':
            delivery_pairs.append((request, guests_by_id[request['request_id']][0]))
        duration_ticks = request['qpc_end'] - request['qpc_begin']
        duration_ns = round_fraction(Fraction(duration_ticks * 1_000_000_000, resolved_hz))
        rows.append(dict(request, schema=1, kind='irq_request', host_boot_id=resolved_host_boot,
                         api_duration_ticks=duration_ticks, api_duration_ns=duration_ns,
                         requester_tid=request['tid'], delivery_status=status))

    ready_by_tid = {}
    for item in ready_info['rows']:
        ticks = item['qpc_end'] - item['qpc_begin']
        row = dict(item, schema=1, kind='ready', host_boot_id=resolved_host_boot,
                   pid=resolved_pid, duration_ticks=ticks,
                   duration_ns=round_fraction(Fraction(ticks * 1_000_000_000, resolved_hz)))
        rows.append(row)
        if item['mapping_status'] == 'unique':
            ready_by_tid.setdefault(item['tid'], []).append(row)

    for request, guest in delivery_pairs:
        lower_ticks = guest['qpc_lower_tick'] - request['qpc_end']
        upper_ticks = guest['qpc_upper_tick'] - request['qpc_begin']
        if lower_ticks < 0 or upper_ticks < lower_ticks:
            raise ValueError('internal delivery bound ordering failure')
        lower_exact = Fraction(lower_ticks * 1_000_000_000, resolved_hz)
        upper_exact = Fraction(upper_ticks * 1_000_000_000, resolved_hz)
        ready_matches = [
            item for item in ready_by_tid.get(guest['target_tid'], ())
            if item['qpc_end'] >= request['qpc_begin']
            and item['qpc_begin'] <= guest['qpc_upper_tick']
        ]
        row = dict(
            schema=1,
            kind='delivery',
            qpc_begin=guest['qpc_lower_tick'],
            qpc_end=guest['qpc_upper_tick'],
            qpc_hz=resolved_hz,
            pid=resolved_pid,
            tid=guest['target_tid'],
            host_boot_id=resolved_host_boot,
            vcpu=guest['vcpu'],
            target_tid=guest['target_tid'],
            requester_tid=request['tid'],
            request_id=request['request_id'],
            guest_boot_id=guest['guest_boot_id'],
            guest_monotonic_ns=guest['monotonic_ns'],
            request_qpc_begin=request['qpc_begin'],
            request_qpc_end=request['qpc_end'],
            api_duration_ticks=request['qpc_end'] - request['qpc_begin'],
            delivery_lower_ticks=lower_ticks,
            delivery_upper_ticks=upper_ticks,
            delivery_lower_ns=math.floor(lower_exact),
            delivery_upper_ns=math.ceil(upper_exact),
            delivery_lower_exact_ns=dict(
                numerator=lower_exact.numerator, denominator=lower_exact.denominator),
            delivery_upper_exact_ns=dict(
                numerator=upper_exact.numerator, denominator=upper_exact.denominator),
            assumed_drift_ppm=str(drift),
            clock_minimum_required_drift_ppm=float(clock_info['minimum_drift']),
            association='explicit_unique_request_id_and_guest_boot_id',
            vector=request['vector'],
            destination=request['destination'],
            hresult=request['hresult'],
            hresult_hex=request['hresult_hex'],
            guest_irq_number=guest.get('irq'),
            guest_vector=guest.get('vector'),
            guest_name=guest.get('name', guest.get('comm')),
            ready_match_count=len(ready_matches),
            ready_status=(
                'unique' if len(ready_matches) == 1
                else 'ambiguous' if ready_matches else 'missing'),
        )
        if len(ready_matches) == 1:
            row['ready'] = {key: ready_matches[0][key] for key in
                            ('qpc_begin', 'qpc_end', 'duration_ticks', 'duration_ns')}
        rows.append(row)

    kind_order = {'ready': 0, 'irq_request': 1, 'delivery': 2}
    rows.sort(key=lambda row: (
        row['qpc_begin'], row['qpc_end'], kind_order[row['kind']],
        row['pid'], row['tid'], row.get('source_line', 0),
    ))
    summary = dict(
        schema=1,
        ready_intervals=len(ready_info['rows']),
        irq_requests=len(requests),
        delivery_bounds=len(delivery_pairs),
        api_only_irq_requests=len(requests) - len(delivery_pairs),
        ambiguous_irq_requests=sum(
            1 for row in rows if row['kind'] == 'irq_request'
            and row['delivery_status'] == 'ambiguous'),
        source_rows=len(rows),
        host_boot_id=resolved_host_boot,
        guest_boot_id=resolved_guest_boot,
        pid=resolved_pid,
        qpc_hz=resolved_hz,
        assumed_drift_ppm=str(drift) if drift is not None else None,
        limitations=(
            'Guest-to-host correlation is bounded only within sampled guest '
            'instants under the explicit drift assumption. Delivery bounds cover '
            'request start/end through guest IRQ entry when both sides carry the same '
            'unique explicit request_id and guest_boot_id and the causal order '
            'holds. Guest target vCPU to TID comes from QMP and is separate from '
            'the request initiator TID. Fixed-header CSV rows have no request_id '
            'and remain API-only. Vector can veto a conflicting match. Ready overlap '
            'is context only and does not establish causality.'
        ),
    )
    return rows, summary


def validate_output_row(row):
    missing = [key for key in STANDARD_KEYS if key not in row]
    if missing:
        raise ValueError(f'output row missing {",".join(missing)}')
    if not isinstance(row['kind'], str) or not row['kind']:
        raise ValueError('output kind must be a nonempty string')
    if type(row['qpc_begin']) is not int or type(row['qpc_end']) is not int:
        raise ValueError('QPC bounds must be integers')
    if row['qpc_begin'] < 0 or row['qpc_end'] < row['qpc_begin']:
        raise ValueError('invalid QPC bounds')
    if type(row['qpc_hz']) is not int or row['qpc_hz'] <= 0:
        raise ValueError('invalid QPC frequency')
    if type(row['pid']) is not int or row['pid'] <= 0:
        raise ValueError('invalid pid')
    if type(row['tid']) is not int or row['tid'] <= 0:
        raise ValueError('invalid tid')
    if not isinstance(row['host_boot_id'], str) or not row['host_boot_id']:
        raise ValueError('invalid host_boot_id')


def write_rows_exclusive(path, rows):
    for row in rows:
        validate_output_row(row)
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open('x', encoding='utf-8', newline='\n') as stream:
        for row in rows:
            stream.write(json.dumps(row, allow_nan=False) + '\n')


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--qmp', action='append', default=[],
                        help='query-cpus-fast JSON or QMP JSONL capture (repeatable)')
    parser.add_argument('--ready', action='append', default=[],
                        help='ETW ready interval JSON/JSONL or CSV (repeatable)')
    parser.add_argument('--irq', action='append', default=[],
                        help='QEMU irq_request CSV or explicit-ID JSON/JSONL (repeatable)')
    parser.add_argument('--guest-irq', action='append', default=[],
                        help='guest irq entry JSON/JSONL or CSV (repeatable)')
    parser.add_argument('--clock', action='append', default=[],
                        help='schema-2 stage2-clock JSON path or glob (repeatable)')
    parser.add_argument('--drift-ppm',
                        help='explicit maximum relative drift bound for delivery bounds')
    parser.add_argument('--host-boot-id',
                        help='host QPC boot identity when not present in clock/QMP input')
    parser.add_argument('--pid', type=int, help='target QEMU pid when absent from inputs')
    parser.add_argument('--output', type=pathlib.Path, required=True,
                        help='new host/whpx.jsonl path; existing files are refused')
    args = parser.parse_args(argv)
    try:
        rows, summary = build_rows(
            qmp=args.qmp, ready=args.ready, irq=args.irq,
            guest_irq=args.guest_irq, clock=args.clock,
            drift_ppm=args.drift_ppm, host_boot_id=args.host_boot_id,
            pid=args.pid,
        )
        write_rows_exclusive(args.output, rows)
    except (OSError, ValueError, KeyError, TypeError, AttributeError, OverflowError, csv.Error) as error:
        parser.exit(2, f'whpx analysis failed: {error}\n')
    print(json.dumps(summary, allow_nan=False))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
