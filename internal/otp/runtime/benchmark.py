"""Measure cached load and uncached inference; fixtures contain synthetic mail only."""
import argparse
import contextlib
import importlib.util
import json
from pathlib import Path
import statistics
import sys
import time

parser = argparse.ArgumentParser()
parser.add_argument('--worker', type=Path, default=Path(__file__).with_name('worker.py'))
parser.add_argument('--repeats', type=int, default=5)
parser.add_argument('--baseline-worker', type=Path)
args = parser.parse_args()
spec = importlib.util.spec_from_file_location('otp_worker', args.worker)
worker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(worker)
baseline = None
if args.baseline_worker:
    spec = importlib.util.spec_from_file_location('baseline_worker', args.baseline_worker)
    baseline = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(baseline)
cases = json.loads((Path(__file__).parent.parent / 'testdata/emails.json').read_text())
cases += [
    {'id': 'long', 'text': 'An ordinary update about the service. ' * 100 + 'Your single-use code is: 004219'},
    {'id': 'long-multiple', 'text': 'Your login code is 004219. ' + 'An ordinary update about the service. ' * 40 + 'Your login code is 883104.'},
]
start = time.perf_counter()
with contextlib.redirect_stdout(sys.stderr):
    model = worker.load_model()
    loaded = time.perf_counter() - start
    worker.extract(model, cases[0]['text'])
    rows = {c['id']: {'id': c['id'], 'codes': None} for c in cases}
    for repeat in range(args.repeats):
        # Alternate traversal to distribute thermal/order effects across cases.
        for case in cases[::1 if repeat % 2 == 0 else -1]:
            row = rows[case['id']]
            implementations = [('optimized', worker)]
            if baseline:
                implementations += [('baseline', baseline)]
                if repeat % 2:
                    implementations.reverse()
            for name, implementation in implementations:
                start = time.perf_counter()
                spans = implementation.extract(model, case['text'])
                elapsed = (time.perf_counter() - start) * 1000
                for span in spans:
                    assert case['text'][span['start']:span['end']] == span['text']
                codes = sorted(set(span['text'] for span in spans))
                assert row['codes'] is None or row['codes'] == codes, 'changed extraction: ' + case['id']
                row['codes'] = codes
                row.setdefault(name + '_ms', []).append(round(elapsed, 2))

for row in rows.values():
    for name in ('optimized', 'baseline'):
        if name + '_ms' in row:
            row[name + '_median_ms'] = round(statistics.median(row[name + '_ms']), 2)
print(json.dumps({'load_seconds': round(loaded, 2), 'repeats': args.repeats, 'cases': list(rows.values())}, indent=2))
