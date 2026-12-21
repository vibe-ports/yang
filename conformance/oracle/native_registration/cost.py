# SPDX-License-Identifier: BSD-3-Clause
"""Host launcher for the isolated G3 cost test. See README.md."""
import argparse
from collections import Counter
from contextlib import nullcontext
import hashlib
import json
import os
import re
from pathlib import Path
import shutil
import stat
import tempfile

import transport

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
    return transport.run(["git", *args], cwd=root, check=True, timeout=60,
                         stdout_limit=1 << 20).stdout


def revision(root):
    ids = git(root, "rev-parse", "HEAD", "HEAD^{tree}").decode("ascii").splitlines()
    require(len(ids) == 2 and all(re.fullmatch("[0-9a-f]{40}", x) for x in ids), "revision")
    return ids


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
    # Index journaling normally spends the owner's credit. The fallback goes
    # through j.charge above, never both. Count only after a successful draw.
    add("op_index", "if w := b.owner.work; w != nil && w.prepaid {\n\t\t\tw.draw(units)",
        "costAccount(w).Journal += units")
    add("diff", "dt := newTree(t.context())\n\tdefer dt.work.beginHashWork()()\n"
        "\td, err = t.validateAll(ctx, o, Budget{}, dt.valDiffAdd)",
        "costAccount(&dt.work).Role = \"diff\"")
    add("edit", "err := unlink(first)", "costCleanup(first, err)")
    # A reservation is not a visit. Observe actual iterations, including
    # early returns. Do not feed these observations into production Load.
    add("dup", "visit := func(child *Node, indexed bool) error {", "costPreflight(&t.work)")
    add("parse_xml", "func (p *xmlParser) subtree(parent *Node) error {", "costElement(&p.lc.tree.work)")
    for file, counter, anchors in [
        ("dup", "&t.work", ["for _, key := range child.kids.SchemaAll() {",
                            "for _, old := range sib.SchemaAll() {",
                            "for _, orig := range nodes {",
                            "f := stack[len(stack)-1]", "for i := len(children) - 1; i >= 0; i-- {"]),
        ("edit", "&t.work", ["for n := range root.All() {", "for e := range d.All() {",
                             "for _, n := range src.top.nodes() {", "for _, c := range src.kids.nodes() {",
                             "for u, seg := range p {"]),
        ("free_work", "work", ["n := stack[len(stack)-1]"]),
        ("trim", "&t.work", ["dfs = func(n *Node) bool {", "for _, n := range freeNodes { // the cleaner's link edits, refused before any removal (design 13 §2.4 (5))"]),
        ("parse_xml", "&p.lc.tree.work", ["for i := 0; i >= 0; {"]),
        ("validate", "&vc.t.work", ["for _, c := range vc.topList().All() {",
                                    "for _, c := range top.Slice(start, top.Len()).All() {",
                                    "for n := range root.All() {"]),
    ]:
        for anchor in anchors:
            add(file, anchor, f"costExtra({counter}, 1)")
    # Same loop across preflight/apply, rollback and distinct traversal passes.
    def visits(name, anchor, occurrences, counter):
        path = Path("data") / (name + ".go")
        src = files.get(path, (root / path).read_text())
        require(src.count(anchor) == occurrences, f"stale traversal hook {name}: {anchor}")
        files[path] = src.replace(anchor, anchor + f"\ncostExtra({counter}, 1)")

    for condition, payer in (("sib.work == work", "work"), ("sib.work != from", "from"),
                             ("!force && sib.work == work", "work")):
        add("insert", f"sib := childStorage(n)\n\t\tif {condition} {{",
            f"costExtra({payer}, 1)", True)
    visits("insert", "for c := range p.kids.all() {", 2, "p.kids.work")
    visits("insert", "for _, c := range nodes.All() {", 1, "&t.work")
    visits("validate", "for _, n := range sibs.All() {", 2, "&vc.t.work")
    visits("validate_new", "for _, n := range nodes {", 2, "&vc.t.work")
    visits("free_work", "for _, n := range nodes {", 1, "work")
    for anchor in ("for _, n := range original {", "for i, n := range original {",
                   "for _, n := range run {"):
        visits("move", anchor, 3 if "range run" in anchor else 2, "&t.work")
    add("move", "for i, n := range run {", "costExtra(&t.work, 1)")
    for anchor in ("for _, value := range t.orders {", "for key, value := range t.orders {",
                   "for _, w := range j.lent {", "for _, b := range j.bound {",
                   "for _, s := range j.unboundSets {", "for _, n := range s.All() {",
                   "for _, n := range d.nodes {", "for _, c := range s.ht {",
                   "for _, c := range s.leaders {", "for _, r := range s.exactByNode {",
                   "for _, r := range s.leaderByNode {", "if captured(j, j.records, r) {"):
        add("hash_transaction", anchor, "costExtra(&j.tree.work, 1)", anchor.startswith("if "))
    add("edit", "probes := newTree(t.set) // lookups share an operation quota, never mutate reader-visible work state",
        "costProbe(&probes.work)")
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
    result = transport.run(["docker", "build", "-q", "--platform", "linux/amd64",
                            "--target", "dev", "."], cwd=ROOT, timeout=900, check=True,
                           stdout_limit=1024)
    image_id = result.stdout.decode("ascii").strip()
    require(re.fullmatch("sha256:[0-9a-f]{64}", image_id), "invalid image id")
    return image_id


PACKAGE = "github.com/vibe-ports/yang/data"
TEST = "TestNativeRegistrationCost"
ACCOUNTING = TEST + "Accounting"


def events(output):
    """The selected tests are synchronous, unshuffled and never parallel."""
    stack, passed, fragments = [], [], []
    started = finished = False
    size = 0
    for event in transport.decode_rows(output):
        action = event.get("Action")
        name = event.get("Test")
        require(event.get("Package") == PACKAGE and not finished, "wrong or closed package")
        fields = {"Package", "Action"}
        if "Time" in event:
            require(type(event["Time"]) is str, "bad time")
            fields.add("Time")
        if "Test" in event:
            require(type(name) is str and name, "bad test")
            fields.add("Test")
        if action == "output":
            fields.add("Output")
            if "OutputType" in event:
                fields.add("OutputType")
                require(event["OutputType"] == "frame", "bad output type")
        if action == "pass" and "Elapsed" in event:
            fields.add("Elapsed")
            elapsed = event["Elapsed"]
            require(type(elapsed) in (int, float) and 0 <= elapsed <= 900, "bad elapsed")
        require(event.keys() == fields, "invalid test event fields")
        current = stack[-1] if stack else None
        if not started:
            require(action == "start" and not name, "missing package start")
            started = True
        elif action == "run":
            if current is None:
                require(name == (TEST if passed else ACCOUNTING) and TEST not in passed,
                        "unexpected top-level test")
            else:
                require(current == TEST and name and name.startswith(TEST + "/")
                        and not fragments, "unexpected subtest")
            stack.append(name)
        elif action == "pass":
            require(name == current, "unmatched test pass")
            if name:
                passed.append(stack.pop())
            else:
                finished = True
        elif action == "output":
            part = event["Output"]
            require(current == name and type(part) is str and part and
                    not any(c in part for c in "\r\x00\u0085\u2028\u2029\ufeff"),
                    "invalid or misattributed output")
            if "OutputType" in event:
                require(part == "PASS\n" if not name else
                        part == f"=== RUN   {name}\n" or
                        re.fullmatch(r"--- PASS: " + re.escape(name) + r" \([0-9.]+s\)\n", part),
                        "unexpected frame")
            elif name == TEST:
                size += len(part.encode())
                require(size <= transport.MAX_RECORD, "oversize report")
                fragments.append(part)
            else:
                require(not name and re.fullmatch(r"ok  \t" + re.escape(PACKAGE) +
                                                   r"\t[0-9.]+s\n", part), "stray output")
        else:
            raise ValueError(f"unexpected Go action {str(action)[:80]}")
    require(finished and not stack, "missing package completion")
    line = "".join(fragments)
    require(line.startswith("G3 {") and line.endswith("}\n") and line.count("\n") == 1,
            "invalid report frame")
    raw = transport.decode_json(line[3:-1])
    validate_raw(raw)
    require(passed == [ACCOUNTING, *(TEST + "/" + r["ID"] for r in raw["rows"]), TEST],
            "wrong test inventory or order")
    return raw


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
        proc = transport.run([*args, image_id, *RUN], cwd=ROOT, timeout=900)
        if proc.returncode:
            raise ValueError(f"go test exit {proc.returncode}: {proc.stderr[-2000:]!r} "
                             f"{proc.stdout[-4000:]!r}")
        result = events(proc.stdout)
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
MANIFEST = "cba467803e530b664677911e2daa8aa372ec4ee101613ac26d850b28c500da5a"


DESCRIPTOR = ("ID", "Row", "Setup", "Call", "Expected", "Survivor", "Accelerator",
              "InputSHA256", "N", "S", "Limit")
RAW = {"schema", "go", "manifest", "rows"}
SIGNED = {"Visits", "ExtraVisits", "XPath", "Trim", "Domain", "N", "S"}
BOOK = (set(METRICS[2:]) - {"ProbeHash"}) | {
    "Prepaid", "Refund", "Targets", "ExtraVisits", "Domain", "Role", "Probe"}
OVERLAYS = [f"data/{name}.go" for name in (
    "diff", "dup", "edit", "free_work", "hash_budget", "hash_transaction", "insert",
    "lookup_work", "move", "node", "op_index", "opaque_compare", "parse_xml", "trim",
    "validate", "validate_new")]


def descriptor(row):
    return {k: row[k] for k in DESCRIPTOR}


def roles(key):
    family, name = key.split("/", 1)
    if family in ("J-whole", "J-bound", "M-narrow", "C-life") or name in (
            "equal-many", "trie-many", "dup") or family == "D-copy" and name.startswith("existing-"):
        return ["destination", "source"]
    if family in ("J-narrow", "F-ll", "F-list") or name == "failure-miss":
        return ["destination", "probe"]
    if family == "X-empty":
        return ["destination", "diff"]
    if family == "X-partial":
        return ["destination", "created", "diff", "created"]
    if name.startswith(("independent-", "dup-")) or name == "discard-tree":
        return ["source", "created"]
    if (family == "P-build" or name.startswith(("new-", "parse-")) or
            name in ("parse", "singleton", "parent")):
        return ["created"]
    return ["destination"]


def number(field, value):
    return type(value) is int and 0 <= value < 1 << (63 if field in SIGNED else 64)


def validate_books(row):
    books, key = row["DomainsPerCall"], row["ID"]
    expected = roles(key)
    require(type(books) is list and len(books) == len(expected) <= 12, f"counter inventory {key}")
    for domain, (role, book) in enumerate(zip(expected, books, strict=True), 1):
        require(type(book) is dict and book.keys() == BOOK and
                all(number(k, book[k]) for k in BOOK - {"Role", "Probe"}), f"invalid domain {key}")
        target = role == "probe" and row["Row"] != "F-ll"
        require(book["Role"] == role and book["Domain"] == domain and
                book["Probe"] is (role == "probe") and book["Targets"] == int(target),
                f"wrong counter role or target {key}/{domain}")
        net = book["Prepaid"] - book["Refund"]
        require(book["ExtraVisits"] <= book["Visits"] and
                max(book["Consumed"], book["ReadCredit"]) <= net <= book["HashUsed"] and
                net <= book["Consumed"] + book["ReadCredit"] and
                book["Journal"] <= book["HashUsed"], f"impossible debit {key}/{domain}")
        if role == "probe":
            require(book["Journal"] == book["XPath"] == book["Trim"] == 0,
                    f"invalid probe work {key}")
        if row["Limit"] and role in ("destination", "created"):
            require(book["HashUsed"] <= row["Limit"], f"hash limit {key}")
    for label in METRICS[2:]:
        if label == "ProbeHash":
            per_call = sum(b["HashUsed"] for b in books if b["Probe"])
        else:
            per_call = sum(b[label] for b in books)
        require(per_call * row["N"] == row["Samples"][0]["Total"][label],
                f"inconsistent counters {key}/{label}")
    if key in ("X-discard/dup", "X-discard/discard-tree"):
        require(next(b for b in books if b["Role"] != "source")["ExtraVisits"] >= 17,
                f"missing refusal traversal {key}")


def validate_sample(row, sample):
    key = row["ID"]
    phased = row["Row"] in ("J-narrow", "J-whole")
    phases = {"Total", "Open", "End"} if phased else {"Total"}
    require(type(sample) is dict and sample.keys() == phases, f"invalid phases {key}")
    for phase, values in sample.items():
        require(type(values) is dict and values.keys() == set(METRICS) and
                all(number(k, v) for k, v in values.items()), f"invalid metric {key}/{phase}")
        for label in METRICS[2:]:
            require(values[label] == row["Samples"][0][phase][label],
                    f"non-repeatable {key}/{phase}/{label}")
    if phased:
        total, opening, end = sample["Total"], sample["Open"], sample["End"]
        require(all(opening[k] + end[k] <= total[k] for k in METRICS),
                f"phases exceed total {key}")
        require(total["Journal"] > 0 and end["Visits"] >= row["N"] and
                all(p[k] % row["N"] == 0 for p in (opening, end) for k in METRICS[2:]) and
                all(p["Journal"] <= p["HashUsed"] and p["ProbeHash"] <= p["HashUsed"]
                    for p in (opening, end)), f"missing journal work {key}")
        if row["Expected"] == "rollback":
            require(end["TotalAlloc"] == end["Mallocs"] == end["HashUsed"] == 0,
                    f"invalid rollback {key}")


def validate_raw(raw):
    require(type(raw) is dict and raw.keys() == RAW, "invalid Go report")
    model, = re.findall(r"^const costModel = `([^`]+)`$", (ROOT / DRIVER).read_text(), re.M)
    version, = re.findall(r"^ARG GO_IMAGE=golang:([0-9.]+)-", (ROOT / "Dockerfile").read_text(), re.M)
    require(raw["schema"] == sha(model.encode()) and raw["go"] == "go" + version,
            "unexpected schema or Go toolchain")
    rows = raw["rows"]
    require(type(rows) is list and len(rows) == sum(FAMILIES.values()), "scenario count")
    for row in rows:
        require(type(row) is dict and row.keys() == set(DESCRIPTOR) | {"Samples", "DomainsPerCall"}
                and all(type(row[k]) is str for k in DESCRIPTOR[:8])
                and all(number(k, row[k]) for k in DESCRIPTOR[8:]), "invalid descriptor")
    manifest = json.dumps([descriptor(row) for row in rows], separators=(",", ":"), allow_nan=False)
    require(raw["manifest"] == MANIFEST == sha(manifest.encode()), "unknown scenario manifest")
    require(Counter(row["Row"] for row in rows) == FAMILIES, "missing or unknown family")
    require(len({row["ID"] for row in rows}) == len(rows), "duplicate scenario")
    for row in rows:
        key = row["ID"]
        require(key.startswith(row["Row"] + "/") and row["N"] == 3 and
                row["S"] == int(bool(row["Survivor"])) and type(row["Samples"]) is list and
                len(row["Samples"]) == 3, f"invalid batch {key}")
        for sample in row["Samples"]:
            validate_sample(row, sample)
        validate_books(row)


def validate(report, role="baseline", *, baseline=None, image_id=None):
    require(type(report) is dict and role in ("baseline", "candidate"), "invalid report role")
    expected = dict(env=ENV, command=RUN, overlays=OVERLAYS, **provenance())
    if role == "baseline":
        expected.update(commit=PIN, tree=TREE, driver=str(DRIVER))
    else:
        require(type(baseline) is str and re.fullmatch("[0-9a-f]{64}", baseline), "missing baseline")
        expected.update(**candidate_identity(), baseline=baseline, authority="ordinary legacy public routes")
    require(report.keys() == RAW | expected.keys() | {"image"}, "invalid report fields")
    require(type(report["image"]) is str and re.fullmatch("sha256:[0-9a-f]{64}", report["image"])
            and (image_id is None or report["image"] == image_id), "unexpected image")
    for k, v in expected.items():
        # True == 1 in Python. Require the exact JSON types as well as values.
        require(json.dumps(report[k], sort_keys=True, allow_nan=False) ==
                json.dumps(v, sort_keys=True, allow_nan=False), f"invalid {k}")
    validate_raw({k: report[k] for k in RAW})


def compare(base, candidate):
    validate(base)
    validate(candidate, "candidate", baseline=sha(encoded(base)), image_id=base["image"])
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
    design = git(ROOT, "log", "-1", "--format=%H", "--", DESIGN).decode("ascii").strip()
    require(re.fullmatch("[0-9a-f]{40}", design), "missing design revision")
    return dict(version=2, design=dict(revision=design, sha256=sha((ROOT / DESIGN).read_bytes())),
                harness={str(p.relative_to(ROOT)): sha(p.read_bytes())
                         for p in (ROOT / DRIVER, HERE / "cost.py", HERE / "transport.py")},
                dockerfile=sha((ROOT / "Dockerfile").read_bytes()),
                mode=dict(race=False, coverage=False, measuredGOMAXPROCS=1, gc="off"),
                tolerances={}, review="pending scenario and survivor review")


def clean(root, expected):
    require(revision(root) == [PIN, TREE], "baseline revision mismatch")
    require(transport.run(["git", "symbolic-ref", "-q", "HEAD"], cwd=root,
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
        digest = publish_baseline(report, image_id)
        print(f"Baseline SHA-256 `{digest}`")


def encoded(report):
    # Keep one raw counter set per line in the review artifact.
    text = json.dumps(report, indent=2, allow_nan=False)

    def compact(match):
        return json.dumps(transport.decode_json(match.group()), allow_nan=False)

    return (re.sub(r'\{\s+"(?:TotalAlloc|Domain)": [^{}]+\}', compact, text) + "\n").encode()


def read_artifact(path):
    with path.open("rb") as f:
        data = f.read(transport.MAX_RECORD + 1)
    require(len(data) <= transport.MAX_RECORD and data.endswith(b"\n") and b"\r" not in data,
            "invalid artifact framing or size")
    obj = transport.decode_json(data.decode("utf-8"))
    require(encoded(obj) == data, "noncanonical artifact")
    return obj, sha(data)


def stage(path, obj):
    data = encoded(obj)
    with path.open("xb") as f:
        require(f.write(data) == len(data), "short artifact write")
        f.flush()
        os.fsync(f.fileno())
    decoded, digest = read_artifact(path)
    require(digest == sha(data), "artifact readback failed")
    return decoded, digest


def publish_baseline(report, image_id):
    validate(report, image_id=image_id)
    with tempfile.TemporaryDirectory(dir=BASE.parent) as tmp:
        path = Path(tmp) / BASE.name
        _, digest = stage(path, report)
        os.replace(path, BASE)
    return digest


def input_digest(root, snapshot=None):
    """Hash the files supplied to Go, optionally copying the same bytes."""
    entries = {}
    pending = [Path(".")]
    remaining = transport.MAX_STDOUT
    names = 1 << 20
    while pending:
        parent = pending.pop()
        with os.scandir(root / parent) as listing:
            for entry in listing:
                path = parent / entry.name
                # Git metadata and the separate oracle module (including
                # WORK) never enter the read-only compiler mount.
                if path == Path(".git"):
                    continue
                if path == Path("conformance"):
                    require(entry.is_dir(follow_symlinks=False) and
                            (root / path / "go.mod").is_file(), "missing oracle module boundary")
                    continue
                key = os.fsencode(path)
                names -= len(key) + 1
                require(names >= 0 and len(entries) < transport.MAX_RECORDS,
                        "input inventory budget exceeded")
                target = snapshot / path if snapshot is not None else None
                if entry.is_dir(follow_symlinks=False):
                    if target is not None:
                        target.mkdir()
                    entries[key] = b"D"
                    pending.append(path)
                    continue
                require(entry.is_file(follow_symlinks=False), f"non-regular input {path}")
                content = hashlib.sha256()
                fd = os.open(entry.path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
                with os.fdopen(fd, "rb") as source, (
                        target.open("xb") if target is not None else nullcontext()) as out:
                    require(stat.S_ISREG(os.fstat(fd).st_mode), f"non-regular input {path}")
                    while chunk := source.read(65536):
                        remaining -= len(chunk)
                        require(remaining >= 0, "input byte budget exceeded")
                        content.update(chunk)
                        if out is not None:
                            require(out.write(chunk) == len(chunk), "short snapshot write")
                entries[key] = b"F" + content.digest()
    # This measurement has no dependencies outside the root module and
    # the pinned toolchain. Refuse workspaces and external replacements.
    module = b"module github.com/vibe-ports/yang\n\ngo 1.26\n"
    require(entries.get(b"go.mod") == b"F" + hashlib.sha256(module).digest()
            and b"go.work" not in entries, "unexpected cost module or workspace")
    digest = hashlib.sha256()
    for key in sorted(entries):
        digest.update(key + b"\0" + entries[key])
    return digest.hexdigest()


def candidate_identity(snapshot=None):
    commit, tree = revision(ROOT)
    return dict(commit=commit, tree=tree, inputs=input_digest(ROOT, snapshot))


def publish(base, report):
    cells = compare(base, report)
    # Readers resolve 'current' once. Every target is a complete immutable
    # pair. A failed stage or pointer switch leaves the previous pair intact.
    run = Path(tempfile.mkdtemp(prefix="run-", dir=WORK))
    try:
        stored, digest = stage(run / "candidate.json", report)
        evidence = dict(candidate=digest, baseline=report["baseline"], cells=cells)
        actual, _ = stage(run / "cells.json", evidence)
        expected = dict(candidate=digest, baseline=sha(encoded(base)), cells=compare(base, stored))
        require(encoded(actual) == encoded(expected), "mismatched cells or provenance")
        link = run / "publish"
        link.symlink_to(run.name)
        os.replace(link, WORK / "current")
    except Exception:
        # Keep a switched generation even on interruption after rename.
        if (WORK / "current").resolve() != run:
            shutil.rmtree(run)
        raise
    return cells


def candidate(image_id, gate):
    base, digest = read_artifact(BASE)
    pins = re.findall(r"^Baseline SHA-256 `([a-f0-9]{64})`$", (HERE / "README.md").read_text(), re.M)
    require(pins == [digest], "unrecognized baseline digest")
    validate(base, image_id=image_id)
    with tempfile.TemporaryDirectory(dir=WORK) as tmp:
        root = Path(tmp)
        root.chmod(0o755)
        identity = candidate_identity(root)
        require(sha((root / DRIVER).read_bytes()) == base["harness"][str(DRIVER)],
                "candidate driver mismatch")
        report = dict(**identity, baseline=digest, authority="ordinary legacy public routes",
                      **provenance(), **measure(root, image_id))
        require(input_digest(root) == identity["inputs"], "candidate snapshot changed")
    require(read_artifact(BASE)[1] == digest, "baseline changed")
    cells = publish(base, report)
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
