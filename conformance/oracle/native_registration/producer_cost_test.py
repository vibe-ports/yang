# SPDX-License-Identifier: BSD-3-Clause
"""Replay G3 cells and challenge exact boundaries without modifying either report."""
import argparse
import copy
import re

import cost


def measured():
    generation = (cost.WORK / 'current').resolve(strict=True)
    base, digest = cost.read_artifact(cost.BASE)
    pins = re.findall(r'^Baseline SHA-256 `([a-f0-9]{64})`$', (cost.HERE / 'README.md').read_text(), re.M)
    cost.require(pins == [digest], 'unrecognized baseline')
    report, actual = cost.read_artifact(generation / 'candidate.json')
    evidence, _ = cost.read_artifact(generation / 'cells.json')
    cells = cost.compare(base, report)
    expected = dict(candidate=actual, baseline=digest, cells=cells)
    cost.require(cost.encoded(evidence) == cost.encoded(expected), 'unverified cost generation')
    failures = [(c['id'], c['phase'], c['metric']) for c in cells if not c['ok']]
    print(f'{len(cells)} measured cells, candidate {actual}')
    print('Authority:', report['authority'])
    print('Measured overages retained:', failures)
    return base, report, cells


def challenge(base, report, measured_cells, over):
    # This is a comparator sensitivity test. Keep all unrelated failures.
    # Require the selected measurements to pass before perturbing a copy.
    changed = copy.deepcopy(report)
    targets = {}
    for name, survivors in [('C-empty/new-empty', 1), ('V-change/v', 0)]:
        row, = (r for r in changed['rows'] if r['ID'] == name)
        ref, = (r for r in base['rows'] if r['ID'] == name)
        cost.require(row['S'] == survivors, 'survivor drift')
        for metric, per_result in [('Mallocs', 1), ('TotalAlloc', 32)]:
            largest = max(s['Total'][metric] for s in ref['Samples'])
            ceiling = largest + row['N'] * survivors * per_result
            extra = int(over and name == 'V-change/v' and metric == 'Mallocs')
            targets[name, 'Total', metric] = (ceiling, extra)
            row['Samples'][0]['Total'][metric] = ceiling + extra
    cells = cost.compare(base, changed)
    for old, new in zip(measured_cells, cells, strict=True):
        key = old['id'], old['phase'], old['metric']
        if key not in targets:
            cost.require(old == new, f'unrelated cell changed {key}')
            continue
        ceiling, extra = targets.pop(key)
        cost.require(old['ok'] and old['ceiling'] == ceiling, f'ineligible control {key}')
        expected = dict(old, actual=ceiling+extra, delta=ceiling+extra-old['baseline'], ok=not extra)
        cost.require(new == expected, f'incorrect boundary {key}')
    cost.require(not targets, 'missing control cell')
    if over:
        raise SystemExit('Rejected V-change/v Total Mallocs at ceiling + 1')
    print('Accepted exact byte and allocation ceilings for a retained tree and a value change')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--over-budget', action='store_true')
    args = parser.parse_args()
    challenge(*measured(), args.over_budget)
