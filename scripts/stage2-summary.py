"""Summarize saved stage2 browser trials without pooling configurations."""
import argparse
import json
import math
import pathlib


def percentile(values, fraction):
    if not values:
        return None
    ordered = sorted(values)
    return ordered[max(0, math.ceil(len(ordered)*fraction)-1)]


def summarize(path):
    data = json.loads(path.read_text(encoding='utf-8-sig'))
    values = data['frameIntervals']['samples']
    if not values or any(isinstance(v, bool) or not isinstance(v, (int, float)) or not math.isfinite(v) or v < 0 for v in values):
        raise ValueError('Missing or invalid frame intervals: '+str(path))
    frames = data.get('frames', [])
    measured = [f for f in frames if f['measured'] and f['interval'] is not None]
    if frames and [f['interval'] for f in measured] != values:
        raise ValueError('Raw timeline differs from frameIntervals: '+str(path))
    inputs = data.get('inputSamples', [])
    return {'path': str(path.resolve()), 'mode': data['mode'], 'workload': data.get('workload', 'legacy-mixed'),
            'utc': data['utc'], 'viewport': data['viewport'], 'visible': data['validVisibleRun'],
            'pixelPass': data['webgl'].get('pixelPass', False), 'count': len(values),
            'meanIntervalMs': sum(values)/len(values),
            'averageRAFFrequencyHz': len(values)*1000/sum(values) if sum(values) else None,
            'p50': percentile(values, .5), 'p95': percentile(values, .95), 'p99': percentile(values, .99),
            'max': max(values), 'over33_333ms': sum(v > 33.333 for v in values),
            'over100ms': sum(v > 100 for v in values), 'over1000ms': sum(v > 1000 for v in values),
            'drawP95': percentile([f['drawMs'] for f in measured], .95),
            'drawMax': max((f['drawMs'] for f in measured), default=None),
            'inputs': len(inputs), 'inputSources': sorted(set(i.get('source', 'unspecified') for i in inputs)),
            'eventToRAFCallbackMs': [i['eventToRAFMs'] for i in inputs if 'nextRAFCallback' in i],
            'limitations': 'Per-trial browser scheduling only; no pooled distribution, physical input or GPU timing.'}


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=pathlib.Path)
    parser.add_argument('--output', type=pathlib.Path, required=True)
    args = parser.parse_args()
    rows = [summarize(p) for p in sorted(args.root.rglob('browser.json'))]
    with args.output.open('x', encoding='utf-8') as stream:
        json.dump(rows, stream, indent=2)
    print(json.dumps(rows, indent=2))
