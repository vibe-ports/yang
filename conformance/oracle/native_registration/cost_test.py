# SPDX-License-Identifier: BSD-3-Clause
"""Counterexamples for the G3 comparator. Never rewrite a baseline."""
import copy
import json
import unittest

import cost


class CostContract(unittest.TestCase):
    def setUp(self):
        self.base = json.loads(cost.BASE.read_bytes())
        self.actual = copy.deepcopy(self.base)
        self.rows = {r["ID"]: r for r in self.actual["rows"]}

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
        key = "D-copy/independent-recursive"
        row = self.rows[key]
        for label in ("Visits", "ProbeHash", "ReadCredit", "LookupUsed", "Consumed", "XPath", "Trim"):
            for sample in row["Samples"]:
                sample["Total"][label] += 3
            if label == "ProbeHash":
                row["DomainsPerCall"].append(dict.fromkeys(row["DomainsPerCall"][0], 0))
                row["DomainsPerCall"][-1].update(Probe=True, HashUsed=1)
                next(b for b in row["DomainsPerCall"] if b["HashUsed"] > 0 and not b["Probe"])["HashUsed"] -= 1
            else:
                row["DomainsPerCall"][0][label] += 1
        self.assertEqual({metric for _, _, metric in self.failures()},
                         {"Visits", "ProbeHash", "ReadCredit", "LookupUsed", "Consumed", "XPath", "Trim"})

    def test_phases(self):
        key = "J-narrow/rollback"
        self.rows[key]["Samples"][-1]["End"]["Mallocs"] += 1
        self.assertEqual(self.failures(), [(key, "End", "Mallocs")])

    def test_fail_closed(self):
        for change in (
            lambda r: r["rows"].pop(),
            lambda r: r["rows"][0].update(S=2),
            lambda r: r["rows"][0].update(ID="renamed"),
            lambda r: r["rows"][0]["Samples"][0]["Total"].pop("Visits"),
            lambda r: r["rows"][0]["Samples"][1]["Total"].update(HashUsed=1),
            lambda r: r["rows"][0].update(DomainsPerCall=[]),
            lambda r: r.update(tolerances={"bytes": 1}),
            lambda r: r.update(tree="different"),
            lambda r: r.update(go="different"),
            lambda r: r.update(harness={}),
            lambda r: r.update(image="sha256:" + "0"*64),
        ):
            with self.subTest(change=change):
                corrupted = copy.deepcopy(self.base)
                change(corrupted)
                with self.assertRaises(ValueError):
                    cost.compare(corrupted, self.actual)


if __name__ == "__main__":
    unittest.main()
