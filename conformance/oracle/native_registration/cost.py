# SPDX-License-Identifier: BSD-3-Clause
"""Host launcher for the isolated G3 cost test. See README.md."""
import argparse
from collections import Counter
import hashlib
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
WORK = HERE / ".build/g3"
PIN = "ecb6fd1d0fd6367809b70f442a2a4eb5c7063cfc"
TREE = "0ed98647158896d94a8f7d3bcc4b24b9fdfd537d"
DESIGN = Path("docs/design/18-native-registration-table.md")
DRIVER = Path("data/native_registration_cost_test.go")
BASE = ROOT / "data/testdata/native_registration_cost_ecb6fd1.json"
RUN = ["go", "test", "-json", "-count=1", "-tags=costgate", "-overlay=/probe/overlay.json",
       "./data", "-run", "^TestNativeRegistrationCost"]
ENV = dict(TZ="UTC", GOARCH="amd64", GOAMD64="v1", GOOS="linux", CGO_ENABLED="0",
           GOMAXPROCS="1", GOFLAGS="", GOTOOLCHAIN="local")
MOUNT = Path("/workspaces/yang")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def git(root, *args):
    return subprocess.check_output(["git", *args], cwd=root)


def revision(root):
    return git(root, "rev-parse", "HEAD", "HEAD^{tree}").decode().splitlines()


# Point observations only. Match exactly once and keep all replacements in
# go test's compiler overlay, never in the measured checkout.
def overlay(root, temp):
    files = {}

    def add(name, anchor, code, before=False):
        path = Path("data") / (name + ".go")
        src = files.get(path, (root / path).read_text())
        require(src.count(anchor) == 1, f"stale cost hook {path}: {anchor}")
        files[path] = src.replace(anchor, code + "\n" + anchor if before else anchor + "\n" + code)

    files[Path("data/node.go")] = (root / "data/node.go").read_text()
    files[Path("data/node.go")] += """
func (w *workCounter) Add(n int64) int64 {
    costAccount(w).Visits += n
    return w.Int64.Add(n)
}
func init() { costInstrumented = true }
"""
    add("hash_budget", "w.hashUsed += amount", "costAccount(w).HashUsed += amount")
    add("hash_budget", "w.hashUsed -= w.credit", "costRefund(w)")
    add("hash_budget", "w.prepaid, w.credit, w.readCredit = true, amount, read",
        "costPrepay(w, amount, read)")
    add("hash_budget", "w.credit -= amount", "costAccount(w).Consumed += amount")
    add("hash_budget", "func (w *workCounter) beginHashWork() func() {",
        "if costActive != nil { w.visits = true }")
    add("hash_budget", "w.hashDepth--", "costBalance(w)")
    add("lookup_work", "w.lookupUsed += amount", "costAccount(w).LookupUsed += amount")
    add("hash_transaction", "if err := j.tree.work.chargeLimited(objects); err != nil {\n"
        "\t\tif j.err == nil {\n\t\t\tj.err = err\n\t\t}\n\t\treturn err\n\t}",
        "costAccount(&j.tree.work).Journal += objects")
    add("edit", "probes := newTree(t.set) // lookups share an operation quota, never mutate reader-visible work state",
        "costAccount(&probes.work).Probe = true")
    add("edit", "return t.createList(seg, true)", "costAccount(&t.work).Targets++", True)
    add("trim", "left := trimStepBudget - r.Steps", "costAccount(&t.work).XPath += r.Steps")
    add("trim", "left -= n", "costAccount(&t.work).Trim += n")
    for kind in ("Hash", "Narrow"):
        add("hash_transaction", f"func begin{kind}Transaction(t *Tree) *hashTransaction {{",
            'costStart("open"); defer costStop("open")')
    add("hash_transaction", "j.tree.work.journal = nil",
        "costClosing(j); defer costStop(\"end\")", True)
    add("hash_transaction", "func (j *hashTransaction) rollbackTo(l level) {", "costRollback(j)")
    for field in ("whole", "undo", "placed"):
        add("hash_transaction", f"for i := len(j.{field}) - 1; i >= l.{field}; i-- {{",
            "costExtra(&j.tree.work, 1)")
    add("hash_transaction", "j.index.Rollback(l.index)",
        "costExtra(&j.tree.work, j.index.Len()-l.index)", True)
    add("hash_transaction", "j.index.Commit()", "costExtra(&j.tree.work, j.index.Len())", True)
    add("opaque_compare", "for i >= 0 && j >= 0 {", "costExtra(nil, 2)")
    add("opaque_compare", "return o.Prefixes.Resolve(prefix)", "costExtra(nil, 1)", True)
    add("hash_transaction", "j.serial = j.issued", "costLevel(j)")
    # The test package owns the observer. No overlay is linked into library builds.
    replacements = {}
    for path, source in files.items():
        (temp / path.name).write_text(source)
        replacements[str(MOUNT / path)] = "/probe/" + path.name
    (temp / "overlay.json").write_text(json.dumps({"Replace": replacements}))
    return sorted(map(str, files))


def image():
    return subprocess.check_output(["docker", "build", "-q", "--platform", "linux/amd64",
                                    "--target", "dev", "."], cwd=ROOT, text=True).strip()


def measure(root, image_id):
    with tempfile.TemporaryDirectory(dir=WORK) as tmp:
        temp = Path(tmp)
        temp.chmod(0o755)
        files = overlay(root, temp)
        args = ["docker", "run", "--rm", "--platform", "linux/amd64",
                "-v", f"{root}:{MOUNT}:ro", "-v", f"{temp}:/probe:ro",
                "-v", "yang-gomod:/home/dev/go/pkg/mod",
                "-v", "yang-gocache-linux-amd64:/home/dev/.cache"]
        for key, value in ENV.items():
            args.extend(["-e", key + "=" + value])
        proc = subprocess.run([*args, image_id, *RUN], cwd=ROOT, stdout=subprocess.PIPE,
                              stdin=subprocess.DEVNULL, check=False)
        lines = [json.loads(line) for line in proc.stdout.splitlines()]
        output = "".join(line.get("Output", "") for line in lines)
        if proc.returncode:
            print("\n".join(line for line in output.splitlines()
                            if not line.startswith(("=== RUN", "--- PASS", "G3 ")))[-4000:])
            raise SystemExit(proc.returncode)
        passed = {x.get("Test") for x in lines if x["Action"] == "pass"}
        require({"TestNativeRegistrationCost", "TestNativeRegistrationCostAccounting"} <= passed
                and not any(x["Action"] == "skip" for x in lines), "missing or skipped cost test")
        raw, = [line[3:] for line in output.splitlines() if line.startswith("G3 ")]
        result = json.loads(raw)
        expected = {"TestNativeRegistrationCost/" + row["ID"] for row in result["rows"]}
        require(expected <= passed, "missing successful scenario test")
        return dict(image=image_id, env=ENV, command=RUN, overlays=files, **result)


# Explicit inventory independent of the reports. Changing it needs a reviewed
# full replay, even when both measured revisions produce the same subset.
FAMILIES = {
    "C-empty": 1, "C-table": 11, "C-detached": 3, "C-life": 2,
    "P-build": 6, "P-sort": 20, "J-whole": 2, "J-narrow": 2, "J-bound": 6,
    "R-single": 3, "R-bulk": 1, "V-change": 4, "M-narrow": 3,
    "F-ll": 2, "F-list": 4, "F-edge": 2, "D-copy": 10, "P-prefix": 4,
    "X-discard": 4, "X-empty": 1, "X-partial": 1,
}
METRICS = ("TotalAlloc", "Mallocs", "Visits", "HashUsed", "Journal", "Consumed",
           "ReadCredit", "ProbeHash", "LookupUsed", "XPath", "Trim")
ALLOWANCE = {"TotalAlloc": 32, "Mallocs": 1}
MANIFEST = "51fbef111ae0a50eabd98a41d848124defa23e1bf6516b3b61413f5d2645022a"


def validate(report):
    rows = report["rows"]
    manifest = json.dumps([descriptor(row) for row in rows], separators=(",", ":")).encode()
    require(report["manifest"] == MANIFEST == sha(manifest), "unknown scenario manifest")
    require(re.fullmatch("sha256:[0-9a-f]{64}", report["image"]), "missing immutable image")
    require(report["env"] == ENV and report["command"] == RUN, "unexpected invocation")
    require(Counter(row["Row"] for row in rows) == FAMILIES, "missing or unknown family")
    require(len({row["ID"] for row in rows}) == len(rows), "duplicate scenario")
    for row in rows:
        key = row["ID"]
        require(key.startswith(row["Row"] + "/") and row["N"] == 3 and
                row["S"] == int(bool(row["Survivor"])) and len(row["Samples"]) == 3,
                f"invalid batch {key}")
        phases = {"Total", "Open", "End"} if row["Row"] in ("J-narrow", "J-whole") else {"Total"}
        for sample in row["Samples"]:
            require(sample.keys() == phases, f"invalid phases {key}")
            for phase, values in sample.items():
                require(values.keys() == set(METRICS) and
                        all(type(x) is int and x >= 0 for x in values.values()),
                        f"missing or invalid metric {key}/{phase}")
                for label in METRICS[2:]:
                    require(values[label] == row["Samples"][0][phase][label],
                            f"non-repeatable {key}/{phase}/{label}")
        books = row["DomainsPerCall"]
        require(books, f"missing work counters {key}")
        for book in books:
            fields = (set(METRICS[2:]) - {"ProbeHash"}) | {
                "Prepaid", "Refund", "Targets", "ExtraVisits", "Probe"}
            require(book.keys() == fields and type(book["Probe"]) is bool and
                    all(type(book[k]) is int and book[k] >= 0 for k in fields - {"Probe"}),
                    f"invalid domain {key}")
        for label in METRICS[2:]:
            if label == "ProbeHash":
                per_call = sum(b["HashUsed"] for b in books if b["Probe"])
            else:
                per_call = sum(b[label] for b in books)
            require(per_call * row["N"] == row["Samples"][0]["Total"][label],
                    f"inconsistent counters {key}/{label}")


def descriptor(row):
    return {k: v for k, v in row.items() if k not in ("Samples", "DomainsPerCall")}


def compare(base, candidate):
    for report in (base, candidate):
        validate(report)
        require(report["tolerances"] == {}, "no nonzero tolerance has been approved")
    for k in ("version", "design", "harness", "manifest", "schema", "image", "go", "env",
              "command", "overlays", "mode", "dockerfile"):
        require(base[k] == candidate[k], f"{k} changed, replay the full baseline")
    require([base["commit"], base["tree"]] == [PIN, TREE], "wrong baseline")
    cells = []
    for a, b in zip(base["rows"], candidate["rows"], strict=True):
        require(descriptor(a) == descriptor(b), "scenario drift: " + a["ID"])
        for phase in a["Samples"][0]:
            for metric in METRICS:
                old, actual = (max(s[phase][metric] for s in r["Samples"]) for r in (a, b))
                allowance = a["N"] * a["S"] * ALLOWANCE.get(metric, 0)
                ceiling = old + allowance
                cells.append(dict(id=a["ID"], phase=phase, metric=metric, baseline=old,
                                  N=a["N"], S=a["S"], tolerance=0, allowance=allowance,
                                  ceiling=ceiling, actual=actual, delta=actual-old, ok=actual <= ceiling))
    return cells


def provenance():
    return dict(version=1, design=dict(revision=git(ROOT, "log", "-1", "--format=%H",
                "--", DESIGN).decode().strip(), sha256=sha((ROOT / DESIGN).read_bytes())),
                harness={str(p.relative_to(ROOT)): sha(p.read_bytes())
                         for p in (ROOT / DRIVER, Path(__file__).resolve())},
                dockerfile=sha((ROOT / "Dockerfile").read_bytes()),
                mode=dict(race=False, coverage=False, measuredGOMAXPROCS=1, gc="off"),
                tolerances={}, review="pending scenario and survivor review")


def clean(root, expected):
    require(revision(root) == [PIN, TREE], "baseline revision mismatch")
    require(subprocess.run(["git", "symbolic-ref", "-q", "HEAD"], cwd=root,
                           check=False).returncode == 1, "baseline is not detached")
    status = git(root, "status", "--porcelain", "--untracked-files=all", "--ignored")
    require(status == expected, f"unexpected baseline status {status!r}")


def freeze(image_id):
    # The disposable clone has its own git directory. The caller's worktrees,
    # index and branch never change. Shared objects are read-only inputs.
    with tempfile.TemporaryDirectory(dir=WORK) as tmp:
        root = Path(tmp)
        root.chmod(0o755)
        git(ROOT, "clone", "--quiet", "--shared", "--no-checkout", ROOT, root)
        git(root, "checkout", "--quiet", "--detach", PIN)
        clean(root, b"")
        shutil.copyfile(ROOT / DRIVER, root / DRIVER)
        status = f"?? {DRIVER}\n".encode()
        clean(root, status)
        report = dict(commit=PIN, tree=TREE, driver=str(DRIVER), **provenance(),
                      **measure(root, image_id))
        clean(root, status)
        require((root / DRIVER).read_bytes() == (ROOT / DRIVER).read_bytes(), "driver changed")
        require(provenance().items() <= report.items(), "freeze inputs changed")
        validate(report)
        data = encoded(report)
        BASE.write_bytes(data)
        print(f"Baseline SHA-256 `{sha(data)}`")


def encoded(report):
    # Keep one raw counter set per line in the review artifact.
    text = json.dumps(report, indent=2)
    def compact(match):
        return json.dumps(json.loads(match.group()))
    return (re.sub(r'\{\s+"(?:TotalAlloc|Visits)": [^{}]+\}', compact, text) + "\n").encode()


def candidate_diff():
    digest = hashlib.sha256(git(ROOT, "diff", "--no-ext-diff", "--binary", "HEAD"))
    for name in git(ROOT, "ls-files", "-z", "--others", "--exclude-standard").split(b"\0"):
        if name:
            digest.update(name + b"\0" + hashlib.sha256((ROOT / os.fsdecode(name)).read_bytes()).digest())
    return digest.hexdigest()


def candidate(image_id, gate):
    data = BASE.read_bytes()
    pins = re.findall(r"^Baseline SHA-256 `([a-f0-9]{64})`$", (HERE / "README.md").read_text(), re.M)
    require(pins == [sha(data)], "unrecognized baseline digest")
    base = json.loads(data)
    commit, tree = revision(ROOT)
    diff = candidate_diff()
    report = dict(commit=commit, tree=tree, diff=diff, baseline=sha(data),
                  authority="ordinary legacy public routes", **provenance(),
                  **measure(ROOT, image_id))
    require(revision(ROOT) == [commit, tree] and diff == candidate_diff(), "candidate changed")
    (WORK / "candidate.json").write_bytes(encoded(report))
    cells = compare(base, report)
    (WORK / "cells.json").write_bytes(encoded(cells))
    failed = [cell for cell in cells if not cell["ok"]]
    print(f'{len(report["rows"])} scenarios, {len(cells)} cells, {len(failed)} over ceiling')
    for cell in failed:
        print(json.dumps(cell))
    print("Legacy measurement only. B storage, domains, paired journals and paid trie unavailable.")
    if gate:
        if failed:
            raise SystemExit("6p closed: cost ceilings exceeded and no reviewed B proof object")
        raise SystemExit("6p closed: no reviewed B proof object")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("freeze", "measure", "gate"))
    action = parser.parse_args().action
    os.environ["TZ"] = "UTC"
    WORK.mkdir(parents=True, exist_ok=True)
    image_id = image()
    if action == "freeze":
        freeze(image_id)
    else:
        candidate(image_id, action == "gate")


if __name__ == "__main__":
    main()
