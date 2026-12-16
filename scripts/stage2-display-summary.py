"""Check SDL states against one stage2-repeat.py --anchors trial and stage2-clock.py collections.
Supply --browser PATH/01-mixed/browser.json. Keep its sibling files and parent context.json together.
"""
import runpy
import types
import argparse
import binascii
from fractions import Fraction
import hashlib
import json
import math
import pathlib
import re
import struct
import sys
import zlib

sys.dont_write_bytecode = True

clock = types.SimpleNamespace(**runpy.run_path(str(pathlib.Path(__file__).with_name('stage2-clock-correlate.py'))))
REQUIRED_PHASES = (
    'resize-960x540',
    'resize-1440x810',
    'maximize',
    'restore',
    'cross-monitor-dpi',
    'cross-monitor-restore',
    'restore-final',
)
TARGET_PIXEL = (242, 115, 31, 255)
NANOSECONDS = 1_000_000_000
MAX_IMAGE_BYTES = 64 << 20
MAX_DECODED_BYTES = 128 << 20


class EvidenceError(ValueError):
    pass


def read_json(path):
    try:
        value = json.loads(pathlib.Path(path).read_text(encoding='utf-8-sig'))
    except (OSError, UnicodeError, json.JSONDecodeError) as error:
        raise EvidenceError(f'{path}: unreadable JSON') from error
    if not isinstance(value, dict):
        raise EvidenceError(f'{path}: expected a JSON object')
    if value.get('simulation', False) is not False:
        raise EvidenceError(f'{path}: simulated evidence cannot pass')
    return value


def integer(value, name, minimum=0):
    if type(value) is not int or value < minimum:
        raise EvidenceError(f'{name}: expected integer >= {minimum}')
    return value


def number(value, name, minimum=0.0):
    if type(value) not in (int, float) or not math.isfinite(value) or value < minimum:
        raise EvidenceError(f'{name}: expected finite number >= {minimum}')
    return value


def text(value, name):
    if not isinstance(value, str) or not value.strip():
        raise EvidenceError(f'{name}: expected nonempty text')
    return value


def next_png_chunk(payload, offset):
    if offset + 12 > len(payload):
        raise EvidenceError('PNG: truncated chunk')
    length, kind = struct.unpack('>I4s', payload[offset:offset + 8])
    end = offset + 12 + length
    if length > MAX_IMAGE_BYTES or end > len(payload):
        raise EvidenceError('PNG: invalid chunk length')
    data = payload[offset + 8:offset + 8 + length]
    stored_crc = struct.unpack('>I', payload[offset + 8 + length:end])[0]
    actual_crc = binascii.crc32(kind + data) & 0xffffffff
    if stored_crc != actual_crc:
        raise EvidenceError('PNG: chunk CRC mismatch')
    return kind, data, end


def paeth(left, above, above_left):
    predictor = left + above - above_left
    left_distance = abs(predictor - left)
    above_distance = abs(predictor - above)
    diagonal_distance = abs(predictor - above_left)
    if left_distance <= above_distance and left_distance <= diagonal_distance:
        return left
    if above_distance <= diagonal_distance:
        return above
    return above_left


def decode_png(payload):
    if len(payload) > MAX_IMAGE_BYTES or payload[:8] != b'\x89PNG\r\n\x1a\n':
        raise EvidenceError('PNG: signature or size invalid')
    offset = 8
    ihdr = None
    compressed = []
    saw_end = False
    while offset < len(payload):
        kind, data, offset = next_png_chunk(payload, offset)
        if kind == b'IHDR':
            if ihdr is not None or len(data) != 13:
                raise EvidenceError('PNG: invalid IHDR')
            ihdr = struct.unpack('>IIBBBBB', data)
        elif kind == b'IDAT':
            compressed.append(data)
        elif kind == b'IEND':
            saw_end = True
            break
    if ihdr is None or not compressed or not saw_end or offset != len(payload):
        raise EvidenceError('PNG: missing required chunks')
    width, height, depth, color_type, compression, filter_method, interlace = ihdr
    channels = {0: 1, 2: 3, 4: 2, 6: 4}.get(color_type)
    if (width < 1 or height < 1 or width > 16384 or height > 16384
            or width * height > 33_554_432 or depth != 8 or channels is None
            or compression != 0 or filter_method != 0 or interlace != 0):
        raise EvidenceError('PNG: unsupported or excessive image format')
    row_bytes = width * channels
    expected = height * (row_bytes + 1)
    if expected > MAX_DECODED_BYTES:
        raise EvidenceError('PNG: decoded image is too large')
    try:
        decoder = zlib.decompressobj()
        raw = decoder.decompress(b''.join(compressed), expected + 1)
        if len(raw) != expected or not decoder.eof or decoder.unconsumed_tail or decoder.unused_data:
            raise EvidenceError('PNG: decompressed size mismatch')
    except zlib.error as error:
        raise EvidenceError('PNG: corrupt image stream') from error
    rows = []
    previous = bytearray(row_bytes)
    cursor = 0
    for _ in range(height):
        filter_type = raw[cursor]
        cursor += 1
        scanline = bytearray(raw[cursor:cursor + row_bytes])
        cursor += row_bytes
        if filter_type == 1:
            for index in range(channels, row_bytes):
                scanline[index] = (scanline[index] + scanline[index - channels]) & 0xff
        elif filter_type == 2 and not any(scanline):
            scanline = previous
        elif filter_type == 2:
            for index in range(row_bytes):
                scanline[index] = (scanline[index] + previous[index]) & 0xff
        elif filter_type == 3:
            for index in range(row_bytes):
                left = scanline[index - channels] if index >= channels else 0
                scanline[index] = (scanline[index] + ((left + previous[index]) >> 1)) & 0xff
        elif filter_type == 4:
            for index in range(row_bytes):
                left = scanline[index - channels] if index >= channels else 0
                above = previous[index]
                above_left = previous[index - channels] if index >= channels else 0
                scanline[index] = (scanline[index] + paeth(left, above, above_left)) & 0xff
        elif filter_type != 0:
            raise EvidenceError('PNG: unknown scanline filter')
        rows.append(scanline)
        previous = scanline
    rgb = bytearray(width * height * 3)
    raw_pixels = b''.join(rows)
    if channels in (2,4) and min(raw_pixels[channels-1::channels]) != 255:
        raise EvidenceError('PNG: transparent pixels')
    for c in range(3):
        rgb[c::3] = raw_pixels[(c if channels >= 3 else 0)::channels]
    # Deterministic sample for black/uniform rejection. Compare changes across all pixels.
    samples = range(0,len(rgb),3*max(1,width*height//65536))
    colors = set()
    nonblack = 0
    for i in samples:
        color = tuple(v >> 3 for v in rgb[i:i+3])
        colors.add(color)
        nonblack += max(color) > 1
    return dict(width=width,height=height,rgb=rgb,non_black_fraction=nonblack/len(samples),unique_colors=len(colors))


def changed_enough(left, right):
    if left['width'] != right['width'] or left['height'] != right['height']:
        return None
    first, second = left['rgb'], right['rgb']
    changed = 0
    pixels = left['width'] * left['height']
    for offset in range(0, pixels * 3, 3):
        if (abs(first[offset] - second[offset]) + abs(first[offset + 1] - second[offset + 1])
                + abs(first[offset + 2] - second[offset + 2]) >= 24):
            changed += 1
            if changed * 2000 >= pixels:
                return True
    return False


def inspect_png(path, expected_sha=None, expected_size=None):
    path = pathlib.Path(path)
    try:
        with path.open('rb') as stream:
            payload = stream.read(MAX_IMAGE_BYTES+1)
    except OSError as error:
        raise EvidenceError(f'{path.name}: screenshot unavailable') from error
    sha = hashlib.sha256(payload).hexdigest()
    if expected_sha is not None and sha != str(expected_sha).lower():
        raise EvidenceError(f'{path.name}: screenshot SHA-256 mismatch')
    image = decode_png(payload)
    if expected_size is not None and (image['width'], image['height']) != expected_size:
        raise EvidenceError(f'{path.name}: screenshot dimensions differ from actual client')
    if image['non_black_fraction'] < 0.02 or image['unique_colors'] < 4:
        raise EvidenceError(f'{path.name}: screenshot is blank or uniform')
    return image


def resolve_inside(base, relative):
    relative = text(relative, 'screenshot path')
    candidate = pathlib.Path(relative)
    if candidate.is_absolute():
        raise EvidenceError('screenshot path must be relative to its evidence file')
    root = pathlib.Path(base).resolve()
    resolved = (root / candidate).resolve()
    try:
        resolved.relative_to(root)
    except ValueError as error:
        raise EvidenceError('screenshot path escapes evidence directory') from error
    return resolved


def geometry_match(value):
    return (isinstance(value, dict) and value.get('width') == 1920 and value.get('height') == 1080
            and value.get('dpr') == 1 and value.get('screenWidth') == 1920
            and value.get('screenHeight') == 1080)


def pixel_match(value):
    return (isinstance(value, list) and len(value) == 4
            and all(type(component) is int for component in value)
            and value[3] == 255 and all(abs(x-y) <= 2 for x,y in zip(value,TARGET_PIXEL)))


def validate_browser(document):
    errors = []
    if document.get('schemaVersion') != 2:
        return errors + ['browser: schemaVersion must be 2'], None
    if document.get('validVisibleRun') is not True or document.get('visibility') != 'visible':
        errors.append('browser: run was not continuously visible')
    if not geometry_match(document.get('viewport')):
        errors.append('browser: viewport/screen geometry is not 1920x1080 DPR 1')
    if document.get('canvas') != {'width': 1920, 'height': 1080}:
        errors.append('browser: canvas is not 1920x1080')
    changes = document.get('visibilityChanges')
    if (not isinstance(changes, list) or not changes
            or any(not isinstance(change, dict) or change.get('state') != 'visible'
                   or number(change.get('time'), 'browser visibility time') is None for change in changes)):
        errors.append('browser: invalid visibility timeline')
    resize_events = document.get('resizeEvents')
    if not isinstance(resize_events, list) or resize_events:
        errors.append('browser: resize events occurred; SDL scaling must leave guest viewport unchanged')
    webgl = document.get('webgl')
    if (not isinstance(webgl, dict) or webgl.get('available') is not True
            or webgl.get('pixelPass') is not True or webgl.get('contextLost') is not False
            or webgl.get('finalError') != 0 or not pixel_match(webgl.get('centerPixel'))):
        errors.append('browser: WebGL pixel or context check failed')
    intervals = document.get('frameIntervals')
    samples = intervals.get('samples') if isinstance(intervals, dict) else None
    if (not isinstance(samples, list) or not samples
            or any(type(value) not in (int, float) or not math.isfinite(value) or value <= 0 for value in samples)
            or intervals.get('count') != len(samples)):
        errors.append('browser: frame intervals are incomplete or invalid')
    frames = document.get('frames')
    if not isinstance(frames, list) or len(frames) < 2:
        return errors + ['browser: frame timeline missing'], None
    measured_times = []
    measured_intervals = []
    previous_raf = None
    for index, frame in enumerate(frames):
        if (not isinstance(frame, dict) or frame.get('index') != index
                or type(frame.get('measured')) is not bool
                or not geometry_match(frame) or frame.get('visibility') != 'visible'
                or type(frame.get('raf')) not in (int, float) or not math.isfinite(frame['raf'])):
            errors.append('browser: invalid frame timeline')
            break
        if previous_raf is not None and frame['raf'] <= previous_raf:
            errors.append('browser: rAF time did not advance')
            break
        if frame['measured']:
            measured_times.append(frame['raf'])
            if type(frame.get('interval')) not in (int, float) or not math.isfinite(frame['interval']) or frame['interval'] <= 0:
                errors.append('browser: measured frame interval invalid')
                break
            measured_intervals.append(frame['interval'])
        previous_raf = frame['raf']
    for i,f in enumerate(frames):
        if i:
            require(f['callbackStart'] > frames[i-1]['callbackStart'] and
                    math.isclose(f['interval'], f['raf']-frames[i-1]['raf'], abs_tol=1e-6), 'inconsistent frame times')
        require(f['measured'] is (f['raf'] - frames[0]['raf'] > 2000) and
                number(f['callbackStart'],'callbackStart') + number(f['drawMs'],'drawMs') >= f['raf'],
                'invalid measured frame')
    if measured_intervals != samples:
        errors.append('browser: measured frames differ from interval samples')
    if len(measured_times) < 2 or measured_times[-1] - frames[0]['raf'] < 22000:
        errors.append('browser: measured active window is too short')
    time_origin = document.get('timeOrigin')
    if type(time_origin) not in (int, float) or not math.isfinite(time_origin) or not isinstance(document.get('utc'), str):
        errors.append('browser: browser time identity missing')
    anchors = document.get('browserGuestAnchors')
    if not isinstance(anchors, dict) or anchors.get('valid') is not True:
        errors.append('browser: guest clock anchors are not valid')
        return errors, None
    page_id = text(anchors.get('pageId'), 'browser anchors pageId')
    guest_boot = text(anchors.get('guestBootId'), 'browser anchors guestBootId')
    if anchors['schemaVersion'] != 1 or anchors['timeOrigin'] != time_origin or anchors['errors'] != []:
        errors.append('browser: anchor exchange errors were recorded')
    anchor_samples = anchors.get('samples')
    if not isinstance(anchor_samples, list) or len(anchor_samples) < 9:
        return errors + ['browser: too few clock anchor samples'], None
    lower = None
    upper = None
    previous_browser_after = -math.inf
    previous_guest_send = -1
    phases = {}
    for index, sample in enumerate(anchor_samples):
        try:
            if (not isinstance(sample, dict) or sample.get('sequence') != index
                    or sample.get('pageId') != page_id or sample.get('guestBootId') != guest_boot
                    or not isinstance(sample.get('phase'), str)):
                raise EvidenceError('anchor identity or sequence mismatch')
            before = number(sample.get('browserBeforeMs'), 'anchor browserBeforeMs')
            after = number(sample.get('browserAfterMs'), 'anchor browserAfterMs')
            receive = integer(int(sample.get('guestReceiveMonotonicNs')), 'anchor receive')
            send = integer(int(sample.get('guestSendMonotonicNs')), 'anchor send')
            if after < before or send < receive or before < previous_browser_after or receive < previous_guest_send:
                raise EvidenceError('anchor clocks regressed')
            sample_lower = send - int(round(after * 1_000_000))
            sample_upper = receive - int(round(before * 1_000_000))
            lower = sample_lower if lower is None else max(lower, sample_lower)
            upper = sample_upper if upper is None else min(upper, sample_upper)
            phases[sample['phase']] = phases.get(sample['phase'], 0) + 1
            previous_browser_after = after
            previous_guest_send = send
        except (EvidenceError, TypeError, ValueError):
            errors.append(f'browser: invalid clock anchor {index}')
            break
    if lower is None or upper is None or lower > upper:
        errors.append('browser: no consistent guest-browser offset interval')
    if (phases.get('before-warmup') != 3 or phases.get('after-measurement') != 3
            or phases.get('measuring', 0) < 3):
        errors.append('browser: required anchor phases are incomplete')
    require([s['phase'] for s in anchor_samples] == ['before-warmup']*3 + ['measuring']*(len(anchor_samples)-6) + ['after-measurement']*3, 'anchor order')
    if anchor_samples:
        first_anchor = anchor_samples[0]
        last_anchor = anchor_samples[-1]
        if (not isinstance(first_anchor, dict) or not isinstance(last_anchor, dict)
                or first_anchor.get('browserBeforeMs', math.inf) > frames[0]['raf']
                or last_anchor.get('browserAfterMs', -math.inf) < frames[-1]['raf']):
            errors.append('browser: anchors do not bracket the full frame timeline')
    return errors, {
        'pageId': page_id,
        'guestBootId': guest_boot,
        'offsetLowerNs': lower,
        'offsetUpperNs': upper,
        'measureStartMs': measured_times[0] if measured_times else None,
        'measureEndMs': measured_times[-1] if measured_times else None,
        'viewport': document.get('viewport'),
    }


def require(condition, message):
    if not condition:
        raise EvidenceError(message)


def snapshot(row, target, baseline=None):
    p, w, dpi = row['process'], row['window'], row['dpi']
    require(row['identityVerified'] is True and p['alive'] is True and p['identityMatches'] is True
            and p['pid'] == w['pid'] == target['pid'] and p['creationFileTimeUtc'] == target['creationFileTimeUtc']
            and re.fullmatch(r'qemu-system-x86_64w?\.exe', pathlib.PureWindowsPath(p['imagePath']).name, re.I)
            and w['class'] == 'SDL_app' and w['sameKnownWindow'] is True and w['visible'] is True
            and w['minimized'] is False and w['handle'] == target['window']['handle']
            and w['title'] == target['window']['title'] and not row['errors'], 'SDL identity or snapshot failed')
    require(row['showCmd'] in (1, 3) and dpi['valid'] is True and dpi['awarenessPerMonitor'] is True
            and dpi['window'] == dpi['monitorEffective'] == row['monitor']['effectiveDpi'] > 0
            and re.fullmatch(r'0x[1-9a-fA-F][\da-fA-F]*', row['monitor']['handle']), 'invalid monitor or DPI')
    for key in ('clientRect', 'windowRect'):
        rect = row[key]
        require(all(type(rect[k]) is int for k in ('x','y','width','height')) and
                min(rect['width'], rect['height']) > 0, 'invalid rectangle')
    require(0 < row['qpcBefore'] <= row['qpc'] <= row['qpcAfter'], 'invalid QPC bracket')
    if baseline:
        require(all(row[key] == baseline[key] for key in ('showCmd','clientRect','windowRect','dpi','monitor')),
                'unstable placement or restore mismatch')


def validate_display(doc, root):
    require(doc['schema'] == 1 and doc['kind'] == 'stage2-display' and doc['ok'] is True and doc['failures'] == [],
            'display collector incomplete')
    require(doc['simulation'] is False, 'display: simulated evidence cannot pass')
    target, initial, phases = doc['target'], doc['initial'], doc['scenarios']
    w = target['window']
    require(target['pid'] > 0 and target['creationFileTimeUtc'] > 0 and w['pid'] == target['pid'] and
            w['class'] == 'SDL_app' and text(w['title'], 'SDL title') and re.fullmatch(r'0x[1-9a-fA-F][\da-fA-F]*',w['handle']),
            'missing target')
    require(tuple(row['name'] for row in phases) == REQUIRED_PHASES and doc['restore'] == phases[-1],
            'phase order or final readback missing')
    snapshot(initial, target)
    images = []
    def series(data, state, end):
        previous = state['qpcAfter']
        require(data['valid'] is True and data['continuousChangeObserved'] is True and data['errors'] == [] and
                2 <= len(data['frames']) == doc['settings']['framesPerState'] <= 10, 'incomplete capture')
        size = state['clientRect']['width'], state['clientRect']['height']
        for i, frame in enumerate(data['frames']):
            require(frame['valid'] is True and frame['index'] == i and frame['errors'] == [] and
                    (frame['clientWidth'],frame['clientHeight']) == (frame['width'],frame['height']) == size and
                    previous <= frame['qpcBefore'] <= frame['qpc'] <= frame['stableStartQpc'] <=
                    frame['stableEndQpc'] <= frame['qpcAfter'] <= end, 'capture outside stable state')
            previous = frame['qpcAfter']
            images.append((resolve_inside(root,frame['file']), text(frame['sha256'],'hash'), size, i))
    series(doc['initialCapture'],initial,phases[0]['beforeQpc'])
    previous = initial['qpcAfter']
    for row in phases:
        name, state = row['name'], row['after']
        require(row['verified'] is True and row['action']['ok'] is True and row['errors'] == [] and
                previous <= row['beforeQpc'] <= state['qpcBefore'] and state['qpcAfter'] == row['stableStartQpc']
                < row['stableEndQpc'] == row['end']['qpcBefore'], f'{name}: invalid action or time')
        snapshot(state, target, initial if 'restore' in name else None)
        snapshot(row['end'], target, state)
        previous = row['end']['qpcAfter']
        if name.startswith('resize-'):
            size = tuple(map(int,name[7:].split('x')))
            require(state['showCmd'] == 1 and size == (row['requestedWidth'],row['requestedHeight']) ==
                    (state['clientRect']['width'],state['clientRect']['height']), 'resize mismatch')
        if name == 'maximize':
            require(state['showCmd'] == 3, 'maximize failed')
        if name == 'cross-monitor-dpi':
            plan = row['plan']['target']
            require(initial['monitor']['handle'] != state['monitor']['handle'] == plan['handle'] and
                    initial['dpi']['window'] != state['dpi']['window'] == plan['effectiveDpi'], 'DPI did not change')
        series(row['captures'], state, row['stableEndQpc'])
    return images


def validate_trial(trial, browser):
    context = read_json(trial.parent/'context.json')
    anchors = browser['browserGuestAnchors']
    require(text(context['label'],'label') and context['boot_id'] == anchors['guestBootId'] and context['label'] == browser['mode'] and
            context['environment']['XDG_SESSION_TYPE'] == 'x11' and browser['workload'] in ('mixed','webgl') and
            trial.name.endswith('-'+browser['workload']), 'wrong repeat trial or guest')
    for result in (context['resolution'], read_json(trial/'screen-result.json')):
        output = result['stdout']
        require(result['code'] == 0 and result['command'] == ['xrandr','--current'] and
                re.search(r'current\s+1920\s+x\s+1080\b',output) and
                re.search(r'^Virtual-1 connected (?:primary )?1920x1080\+0\+0.*\n(?:[ \t]+.*\n)*?[ \t]+1920x1080\s+60(?:\.0+)?\*',output,re.M),
                'guest 1080p60 mode unavailable')
    shot = read_json(trial/'screenshot-result.json')
    require(shot['code'] == 0 and shot['command'][:2] == ['gnome-screenshot','-f'] and
            pathlib.PurePosixPath(shot['command'][2]).parts[-2:] == (trial.name,'browser.png'), 'guest screenshot failed')
    log = [json.loads(line) for line in (trial/'browser-anchors.jsonl').read_text(encoding='utf-8-sig').splitlines()]
    keys = ('sequence','pageId','phase','guestBootId','guestReceiveMonotonicNs','guestSendMonotonicNs')
    require(log == [{k: sample[k] for k in keys} for sample in anchors['samples']], 'server/page anchor mismatch')
    record = read_json(trial/'input-injection.json')
    search, activate, sent = record['results']
    require(int(log[3]['guestSendMonotonicNs']) <= int(record['anchor_observed_guest_monotonic_ns']) <=
            int(record['send_before_guest_monotonic_ns']) <= int(record['send_after_guest_monotonic_ns']) <=
            int(log[-3]['guestReceiveMonotonicNs']), 'activation outside page')
    require(record['sent'] is True and record['attempts'] == 1 and record['measuringAnchor'] == log[3] and
            all(record[k] == log[3][k] for k in ('sequence','pageId','guestBootId')) and
            all(cmd['code'] == 0 for cmd in record['results']) and
            search['command'][:-1] == ['xdotool','search','--onlyvisible','--pid'] and int(search['command'][-1]) > 0
            and activate['command'] == ['xdotool','windowactivate','--sync',search['stdout'].splitlines()[-1]]
            and int(activate['command'][-1]) > 0 and sent['command'] == ['xdotool','key','--clearmodifiers',*'abcde']
            and [s['key'] for s in browser['inputSamples']] == list('abcde'), 'active page identity unavailable')


def correlate(args, display, browser, identity):
    counter = display['qpc']
    hz = integer(counter['frequencyHz'],'QPC frequency',1)
    epoch = text(counter['host'],'host'), text(counter['bootId'],'boot'), 'qpc', hz
    require(counter['kind'] == 'qpc', 'QPC required')
    rows = [r for path in args.clock for r in clock.anchors(read_json(path),str(path))]
    require(len(rows) >= 2 and all(r['host_epoch'] == epoch and r['guest_boot_id'] == identity['guestBootId'] for r in rows),
            'clock boot or frequency mismatch')
    require(0 <= args.drift_ppm < 1e6 and args.drift_ppm >= clock.minimum_drift(rows), 'inconsistent clock drift bound')
    rate = Fraction(str(args.drift_ppm))/1_000_000
    def bounds(ms):
        low = math.floor(ms*1e6)+identity['offsetLowerNs']
        high = math.ceil(ms*1e6)+identity['offsetUpperNs']
        require(min_guest <= low <= high <= max_guest, 'clock extrapolation refused')
        return (max(r['lower'] + low-r['guest_ns'] - rate*abs(low-r['guest_ns']) for r in rows)*hz/NANOSECONDS,
                min(r['upper'] + high-r['guest_ns'] + rate*abs(high-r['guest_ns']) for r in rows)*hz/NANOSECONDS)
    min_guest, max_guest = min(r['guest_ns'] for r in rows), max(r['guest_ns'] for r in rows)
    frames = [f for f in browser['frames'] if f['measured']]
    ticks = [(bounds(f['callbackStart'])[0],bounds(f['callbackStart']+f['drawMs'])[1]) for f in frames]
    results = []
    for row in display['scenarios']:
        start, end = row['stableStartQpc'], row['stableEndQpc']
        require(ticks[0][1] <= row['beforeQpc']-1 and end+1 <= ticks[-1][0], 'outside active browser measurement')
        inside = [f['index'] for f,(lo,hi) in zip(frames,ticks) if start+1 <= lo <= hi <= end-1]
        require(len(inside) >= 2, row['name']+': insufficient active draws within QPC bounds')
        results.append(dict(phase=row['name'],stableStartQpc=start,stableEndQpc=end,
                            firstFrame=inside[0],lastFrame=inside[-1],draws=len(inside)))
    return results


def build_report(args):
    display = read_json(args.display)
    images = validate_display(display,args.display.parent)
    trial = args.guest or args.browser.parent
    require((trial/'browser.json').resolve() == args.browser.resolve(), 'browser and trial differ')
    browser = read_json(args.browser)
    errors, identity = validate_browser(browser)
    require(not errors, ', '.join(errors))
    validate_trial(trial, browser)
    associations = correlate(args, display, browser, identity)
    inspect_png(trial/'browser.png',expected_size=(1920,1080))
    for path, digest, size, index in images:
        image = inspect_png(path,digest,size)
        if index:
            require(changed_enough(previous,image), f'{path.name}: consecutive screenshots static')
        previous = image
    return dict(valid=True,associations=associations,target=display['target'],browser=identity,
                guestPixel=browser['webgl']['centerPixel'],driftBoundPpm=args.drift_ppm,
                limitations='Visible draws and geometry per state. Guest screenshot and WebGL readback are trial-end only. '
                            'Assumes a constant browser/guest offset. Foreground and physical scanout are not continuously probed.')


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--display', required=True, type=pathlib.Path)
    parser.add_argument('--browser', required=True, type=pathlib.Path)
    parser.add_argument('--guest', type=pathlib.Path, help='trial directory, defaults to browser.json parent')
    parser.add_argument('--clock', required=True, action='append', type=pathlib.Path)
    parser.add_argument('--drift-ppm', required=True, type=float,
                        help='caller-supplied continuous host/guest clock drift bound')
    parser.add_argument('--output', required=True, type=pathlib.Path)
    args = parser.parse_args(argv)
    report = dict(schema=1,kind='stage2-display-summary',valid=False,errors=[],associations=[])
    try:
        report.update(build_report(args))
    except (OSError, ValueError, TypeError, IndexError, KeyError, AttributeError, ArithmeticError) as error:
        report['errors'].append(str(error))
    try:
        payload = json.dumps(report, indent=2, allow_nan=False) + '\n'
        with args.output.open('x',encoding='utf-8') as stream:
            stream.write(payload)
    except (OSError,ValueError):
        return 2
    return 0 if report['valid'] else 1


if __name__ == '__main__':
    sys.exit(main())
