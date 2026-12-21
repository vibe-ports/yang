# SPDX-License-Identifier: BSD-3-Clause
"""Positive and refusal cases for G3. All writes stay in temporary directories."""
import copy
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import cost
import transport


def wire(events):
    return b"".join(json.dumps(x).encode() + b"\n" for x in events)


def sample_stream(base):
    package = "github.com/vibe-ports/yang/data"
    parent = "TestNativeRegistrationCost"

    def event(action, name=None, **fields):
        row = dict(Package=package, Action=action, **fields)
        if name:
            row.update(Test=name)
        return row

    raw = json.dumps({k: base[k] for k in ("go", "schema", "manifest", "rows")})
    accounting = parent + "Accounting"
    stream = [event("start"), event("run", accounting), event("pass", accounting),
              event("run", parent)]
    for row in base["rows"]:
        name = parent + "/" + row["ID"]
        stream.extend([event("run", name), event("pass", name)])
    return stream + [event("output", parent, Output="G3 " + raw[:50]),
                     event("output", parent, Output=raw[50:] + "\n"),
                     event("pass", parent), event("pass")]


class CostContract(unittest.TestCase):
    def setUp(self):
        self.base, digest = cost.read_artifact(cost.BASE)
        self.actual = copy.deepcopy(self.base)
        self.actual.pop("driver")
        self.identity = dict(commit="a"*40, tree="b"*40, diff="c"*64)
        self.actual.update(**self.identity, baseline=digest, authority="ordinary legacy public routes")
        self.rows = {r["ID"]: r for r in self.actual["rows"]}
        mock = patch.object(cost, "candidate_identity", return_value=self.identity)
        mock.start()
        self.addCleanup(mock.stop)

    def failures(self):
        return [(c["id"], c["phase"], c["metric"])
                for c in cost.compare(self.base, self.actual) if not c["ok"]]

    def test_exact_batch_boundary(self):
        key = "C-empty/new-empty"
        row = self.rows[key]
        for metric, units in (("TotalAlloc", 32), ("Mallocs", 1)):
            total = row["Samples"][1]["Total"]
            total[metric] = max(s["Total"][metric] for s in row["Samples"]) + 3 * units
            self.assertEqual(self.failures(), [])
            total[metric] += 1
            self.assertEqual(self.failures(), [(key, "Total", metric)])
            total[metric] -= 1

    def test_no_trades(self):
        key = "M-narrow/256"
        row = self.rows[key]
        for sample in self.rows["M-narrow/64"]["Samples"]:
            sample["Total"]["TotalAlloc"] = 0
        for sample in row["Samples"]:
            sample["Total"]["TotalAlloc"] += 1
            sample["Total"]["Mallocs"] = 0
            sample["Total"]["Journal"] += 3
            sample["Total"]["HashUsed"] -= 3
        row["DomainsPerCall"][0]["Journal"] += 1
        next(b for b in row["DomainsPerCall"] if b["HashUsed"] > 0 and not b["Probe"])["HashUsed"] -= 1
        self.assertEqual(self.failures(), [(key, "Total", "TotalAlloc"), (key, "Total", "Journal")])

    def test_no_visit_or_read_allowance(self):
        row = self.rows["J-narrow/commit"]
        dst, probe = row["DomainsPerCall"]
        for label in ("Visits", "LookupUsed", "XPath", "Trim"):
            dst[label] += 1
        dst["HashUsed"] -= 1
        probe["HashUsed"] += 1
        dst["Prepaid"] += 2
        dst["Consumed"] += 1
        dst["ReadCredit"] += 1
        metrics = {"Visits", "ProbeHash", "ReadCredit", "LookupUsed", "Consumed", "XPath", "Trim"}
        for sample in row["Samples"]:
            for label in metrics:
                sample["Total"][label] += 3
        self.assertEqual({metric for _, _, metric in self.failures()}, metrics)

    def test_phases(self):
        key = "J-narrow/commit"
        self.rows[key]["Samples"][-1]["End"]["Mallocs"] += 1
        self.assertEqual(self.failures(), [(key, "End", "Mallocs")])

    def test_counter_refusals(self):
        def set_all(row, phase, **fields):
            for sample in row["Samples"]:
                sample[phase].update(fields)

        for key, change in (
                ("P-prefix/equal-many", lambda r, b: b.pop()),
                ("C-life/move", lambda r, b: b.reverse()),
                ("M-narrow/1", lambda r, b: b.reverse()),
                ("J-whole/commit", lambda r, b: b.extend([b[1]]*11)),
                ("F-edge/failure-miss", lambda r, b: b.pop()),
                ("F-edge/failure-miss", lambda r, b: b[1].update(Targets=0)),
                ("F-edge/failure-miss", lambda r, b: b[1].update(Probe=False)),
                ("X-partial/partial", lambda r, b: b[3].update(Domain=2)),
                ("J-whole/commit", lambda r, b: b[0].update(Targets=2**65)),
                ("J-whole/commit", lambda r, b: b[0].update(ExtraVisits=999999)),
                ("C-table/reuse-empty", lambda r, b: b[0].update(Refund=5000000)),
                ("C-table/reuse-empty", lambda r, b: b[0].update(Prepaid=2**64)),
                ("C-table/reuse-empty", lambda r, b: b[0].update(Refund=0)),
                ("F-edge/null-miss", lambda r, b: (b[0].update(Journal=1),
                                                   set_all(r, "Total", Journal=3))),
                ("F-edge/null-miss", lambda r, b: (b[0].update(ReadCredit=1),
                                                   set_all(r, "Total", ReadCredit=3))),
                ("J-whole/commit", lambda r, b: set_all(r, "Total", Mallocs=0, TotalAlloc=0)),
                ("J-whole/rollback", lambda r, b: set_all(r, "End", Visits=0)),
                ("J-narrow/rollback", lambda r, b: set_all(r, "End", TotalAlloc=1)),
                ("J-narrow/rollback", lambda r, b: set_all(r, "End", Visits=2**63)),
                ("P-build/collision-256", lambda r, b: r["Samples"][0]["Total"].pop("Visits")),
                ("P-sort/cold-duplicates-256", lambda r, b: r["Samples"][0]["Total"].update(Visits=True)),
                ("D-copy/independent-recursive", lambda r, b: r.update(S=2)),
                ("C-life/subtree", lambda r, b: r.update(InputSHA256="0"*64)),
                ("X-discard/dup", lambda r, b: b[0].update(ExtraVisits=0))):
            for side in ("base", "candidate", "both"):
                with self.subTest(key=key, side=side, change=change):
                    a, b = copy.deepcopy((self.base, self.actual))
                    for report in ([a, b] if side == "both" else [a] if side == "base" else [b]):
                        r = next(r for r in report["rows"] if r["ID"] == key)
                        change(r, r["DomainsPerCall"])
                    b["baseline"] = cost.sha(cost.encoded(a))
                    with self.assertRaises(ValueError):
                        cost.compare(a, b)

    def test_provenance(self):
        for change in (
                lambda r: r["rows"].pop(), lambda r: r["rows"][0].update(ID="renamed"),
                lambda r: r.update(tolerances={"bytes": 1}), lambda r: r.update(go=None),
                lambda r: r.update(schema="0"*64), lambda r: r.update(extra=None),
                lambda r: r["mode"].update(race=0), lambda r: r["mode"].update(coverage=1),
                lambda r: r.update(version=True), lambda r: r.update(harness={}),
                lambda r: r.update(go="different"), lambda r: r.update(image="bad"),
                lambda r: r["design"].update(sha256=None), lambda r: r["overlays"].pop(),
                lambda r: r["rows"][0].update(extra=True), lambda r: r.update(schema=None)):
            a, b = copy.deepcopy((self.base, self.actual))
            change(a)
            change(b)
            with self.subTest(change=change), self.assertRaises(ValueError):
                cost.validate(a)
            with self.assertRaises(ValueError):
                cost.compare(self.base, b)
        for report in (self.base, self.actual):
            for key in report:
                bad = report.copy()
                bad.pop(key)
                with self.subTest(key=key), self.assertRaises(ValueError):
                    if report is self.base:
                        cost.validate(bad)
                    else:
                        cost.compare(self.base, bad)
        for key in ("image", "diff", "baseline", "commit", "tree"):
            with self.assertRaises(ValueError):
                cost.compare(self.base, self.actual | {key: self.actual[key].replace(
                    self.actual[key][-1], "f" if self.actual[key][-1] != "f" else "0")})
        with self.assertRaises(ValueError):
            cost.encoded({"bad": float("nan")})

    def test_lifecycle(self):
        valid = sample_stream(self.base)
        self.assertEqual(cost.events(wire(valid))["rows"], self.base["rows"])
        for i in (0, 1, 2, 3, 4, 5, -2, -1):
            with self.subTest(missing=i), self.assertRaises(ValueError):
                a = valid.copy()
                a.pop(i)
                cost.events(wire(a))
            with self.subTest(duplicate=i), self.assertRaises(ValueError):
                a = valid.copy()
                a.insert(i, valid[i])
                cost.events(wire(a))
        for i, patch_fields in [
                (5, dict(Package="other")), (5, dict(Test="wrong")),
                (-4, dict(Test=valid[1]["Test"])), (-3, dict(Package="other")),
                (-3, dict(Test=valid[5]["Test"])), (-2, dict(Output="G3 ")),
                (-1, dict(Action="fail")), (-3, dict(Action="pass"))]:
            a = copy.deepcopy(valid)
            a[i].update(patch_fields)
            with self.subTest(i=i, fields=patch_fields), self.assertRaises(ValueError):
                cost.events(wire(a))
        for action in ("skip", "fail", "build-fail", "pause"):
            a = valid.copy()
            a.insert(5, valid[5] | dict(Action=action))
            with self.assertRaises(ValueError):
                cost.events(wire(a))

    def test_framing(self):
        valid = sample_stream(self.base)
        data = wire(valid)
        for bad in (b"\xef\xbb\xbf"+data, data[:-1], data.replace(b"\n", b"\r\n"),
                    b"\n".join(x.decode().encode("utf-16le") for x in data.split(b"\n")),
                    data.replace(b'"Action"', br'"Act\u0069on":"fail","Action"', 1),
                    data.replace(b'"Action"', b'"Action":"fail","Action"', 1),
                    b" "*transport.MAX_RECORD + data, b"{}\n"*transport.MAX_RECORDS + data):
            with self.assertRaises(ValueError):
                cost.events(bad)
        raw = valid[-4]["Output"] + valid[-3]["Output"]
        for bad in (raw[:-1], "a\0\u2028"+raw, raw+raw, raw.replace("\n", "\r\n"),
                    raw.replace('"TotalAlloc"', r'"TotalAlloc":999999,"Total\u0041lloc"', 1),
                    raw.replace('"TotalAlloc"', '"TotalAlloc":999999,"TotalAlloc"', 1),
                    raw.replace('"go"', '"more":NaN,"go"'), raw.replace('"go"', '"more":0,"go"')):
            with self.assertRaises(ValueError):
                cost.events(wire(valid[:-4] + [valid[-4] | dict(Output=bad)] + valid[-2:]))

    def test_capture(self):
        command = [sys.executable, "-c", "print('x'*2000)"]
        with self.assertRaises(transport.TransportError):
            transport.run(command, stdout_limit=100)
        digest = hashlib.sha256()
        proc = transport.run(command, stdout_digest=digest, check=True)
        self.assertEqual(proc.stdout, b"")
        self.assertEqual(digest.hexdigest(), cost.sha(b"x"*2000 + b"\n"))
        for key in ("MAX_RECORD", "MAX_STDOUT", "MAX_RECORDS"):
            with patch.object(transport, key, 0), self.assertRaises(transport.TransportError):
                transport.run(command)
        with self.assertRaises(subprocess.TimeoutExpired):
            transport.run([sys.executable, "-c", "import time; time.sleep(2)"], timeout=0.1)
        with patch.object(cost, "WORK", None), patch.object(transport, "run", return_value=subprocess.CompletedProcess(
                [], 1, wire(sample_stream(self.base)), b"")), self.assertRaises(ValueError):
            cost.measure(cost.ROOT, self.base["image"])

    def test_publication(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(cost, "WORK", Path(tmp)), \
                patch.object(cost, "BASE", Path(tmp) / "baseline"):
            cost.publish_baseline(self.base, self.base["image"])
            cost.publish(self.base, self.actual)
            current = cost.WORK / "current"
            old = current.resolve(strict=True)
            candidate, digest = cost.read_artifact(old / "candidate.json")
            evidence, _ = cost.read_artifact(old / "cells.json")
            self.assertEqual(evidence, dict(candidate=digest, baseline=candidate["baseline"],
                                            cells=cost.compare(self.base, candidate)))
            with self.assertRaises(ValueError):
                cost.publish(self.base, self.actual | {"go": "wrong"})
            with patch.object(cost.os, "replace", side_effect=OSError("interrupted")):
                with self.assertRaises(OSError):
                    cost.publish_baseline(self.base, self.base["image"])
                with self.assertRaises(OSError):
                    cost.publish(self.base, self.actual)
            writer = cost.stage

            def damaged(path, report):
                if path.name == "cells.json":
                    report["cells"][0]["ok"] = 1
                return writer(path, report)

            with patch.object(cost, "stage", damaged), self.assertRaises(ValueError):
                cost.publish(self.base, self.actual)
            self.assertEqual(cost.read_artifact(cost.BASE)[0], self.base)
            self.assertEqual(current.resolve(strict=True), old)
            self.assertEqual(cost.read_artifact(old / "cells.json")[0], evidence)
            cost.publish(self.base, self.actual)
            self.assertNotEqual(current.resolve(strict=True), old)
            for data in (b'{"k":1,"k":2}\n', b'{"a":NaN}\n', b'{}', b'{}\r\n'):
                p = Path(tmp) / "damaged"
                p.write_bytes(data)
                with self.assertRaises(ValueError):
                    cost.read_artifact(p)


if __name__ == "__main__":
    result = unittest.main(exit=False).result
    if not result.wasSuccessful() or result.skipped or result.testsRun != 10:
        raise SystemExit(1)
    print("G3 evidence controls passed")
