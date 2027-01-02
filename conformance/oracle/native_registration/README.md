<!-- SPDX-License-Identifier: BSD-3-Clause -->

# Native registration observer (G1 / 6a0)

This auxiliary oracle links an isolated, instrumented **static** libyang v5.8.6
(`47351e59e2965e350f9d4098f15ecbe6b3850f6f`). It does not change the installed
oracle, production Go paths, or golden files. `instrument.py` requires exact
source matches and adds observational hooks to the pinned functions. The hidden
comparison callback and its data are obtained from a children table constructed
by real `lyd_new_inner`/`lyd_new_term` calls. No callback implementation is copied.

The build is canonical linux/amd64, Release/NDEBUG, built-in Jenkins hash,
`BUILD_SHARED_LIBS=OFF`, GCC 14.2.0 and CMake 3.31.6. `.build/BUILDINFO` records
the source pin, instrumentation/driver digests, compiler, ABI architecture and
the effective CMake/compiler flags. The library remains dynamically linked to
its ordinary system dependencies; "static" refers to libyang itself.

## Prepare and run

The existing dev image has GCC and Python but CMake lives in its `libyang` build
stage. Preparation copies the already pinned source, untouched Release objects,
and CMake tools from that existing stage without executing a container as root,
installing anything, or changing a policy file. Run these Docker preparation
commands from the checkout on the host (Docker configuration may be supplied
through its normal environment):

```sh
docker build --platform linux/amd64 --target libyang -t yang-native-tools .
docker create --name yang-native-copy yang-native-tools true
mkdir -p conformance/oracle/native_registration/.build/tools/bin
mkdir -p conformance/oracle/native_registration/.build/tools/lib
mkdir -p conformance/oracle/native_registration/.build/tools/share
docker cp yang-native-copy:/src/libyang conformance/oracle/native_registration/.build/source
docker cp yang-native-copy:/src/build conformance/oracle/native_registration/.build/config
docker cp yang-native-copy:/usr/bin/cmake conformance/oracle/native_registration/.build/tools/bin/
docker cp yang-native-copy:/usr/share/cmake-3.31 conformance/oracle/native_registration/.build/tools/share/
for lib in libarchive.so.13 librhash.so.1 libuv.so.1 libjsoncpp.so.26 libacl.so.1; do
  docker cp -L yang-native-copy:/usr/lib/x86_64-linux-gnu/$lib conformance/oracle/native_registration/.build/tools/lib/
done
docker rm yang-native-copy
chmod -R a+rwX conformance/oracle/native_registration/.build
DEV_PLATFORM=linux/amd64 ./dev bash conformance/oracle/native_registration/build.sh </dev/null
DEV_PLATFORM=linux/amd64 ./dev python3 conformance/oracle/native_registration/check.py \
  --driver conformance/oracle/native_registration/.build/driver \
  --comparison-driver conformance/oracle/native_registration/.build/driver-unmodified </dev/null
```

The normal dev user performs compilation and execution. The preparation
container is never started. `.build` is ignored. A full-library check remains
the ordinary unmodified oracle lane; this build does not replace it.

`build.sh` also archives the **untouched Release objects** from the pinned
Dockerfile's oracle stage into a second library and links `driver-unmodified`.
Both replay entry points accept `--driver` and `--comparison-driver`, with
`YANG_NATIVE_REGISTRATION_DRIVER` and `YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER`
as defaults. Only an unset/empty comparison setting falls back to
`driver-unmodified` beside the selected instrumented executable. Explicit
arguments take precedence over the environment. The replay check verifies their
instrumented/unmodified ABI markers, and compares terminating public JSON,
validation statuses/diagnostics, and schema-lookup statuses plus normalized
winner/current-parent identities. Allocation generations are normalized injectively from completed-operation
components, anchored by operation-specific handle bindings. Internal allocations
and successive incarnations of a reused handle have distinct keys; process-local
generations are never compared directly. Every comparison checks the exact completed command
sequence, statuses and diagnostic code/path/app-tag, plus the independently
expected terminal command or stop boundary on both sides. LOGINT source paths
and line numbers differ between builds. Normalization requires a native error
code: diagnostic codes come from the native queue, and logger codes are copied
only when the stored error's message pointer matches the callback argument.
The two pinned hash-table NULL-context sites are identified by typed return
observers: missing removal logs LOGARG before ENOTFOUND, and failed next-record
resolution logs LOGINT before EINT. Both public and callback entry symbols are
observed because same-object native calls do not pass through linker wrapping.
The observers change only the new last log's origin, without allocations or
native argument/return changes. Other unstored/NULL-context logger messages carry
code -1 and remain exact. User
validation messages, including text resembling internal/argument diagnostics,
remain byte-for-byte evidence. An empty result set cannot satisfy a control. Constructor-rejection
controls instead compare their explicit rejection snapshot and nonempty log.
The Go evidence test passes its selected executable
and uses `YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER` when provided, otherwise
`driver-unmodified` beside that selected executable. Safe-prefix boundary
cases are never run to an accidental completed result or used as goldens.

## Replay protocol and evidence

All strings copied from native storage or native API output use one byte
contract: a JSON string containing canonical lowercase hex, two digits per byte.
The empty string is `""`; a nullable native pointer is JSON `null`; optional
fields retain their existing omission rules. Decoding hex recovers the exact C
string bytes up to its terminating NUL, without Unicode replacement. The hex
contract itself can represent any byte, including `00`; the line protocol and
native C-string APIs do not accept embedded NUL. JSONL transport remains strict
UTF-8. Driver-authored labels (`event`, availability, allocation scope,
continuity) remain ordinary JSON text. All consumers enforce a 64 MiB stdout
budget, 1 MiB stderr budget, 8 MiB record budget and 32768-record budget while
capturing pipes, before decoding or retaining complete transcripts. UTF-8 BOMs,
alternate encodings, NUL, CR framing, blank records and unterminated records are
rejected. Parser requests remove the physical LF once, before recording and
native dispatch; trailing spaces and a payload CR remain input bytes. Physical
lines and name/value tokens exceeding the driver's fixed buffers are rejected
before native entry, as are embedded NUL bytes.

The complete byte-carrying output inventory is:

| Location | Fields / elements |
|---|---|
| Every event | `request[]` (exact input bytes, including parser payloads) |
| `public.result` | `json` (`lyd_print_mem` output, not parsed as JSON) |
| Snapshot `diagnostics[]` | `msg`, `path`, `apptag` |
| Snapshot `logs[]` | `msg`, `path`, `schema_path` |
| Snapshot `nodes[]` | `schema`, `module`, term `value`, `metadata[]` names |
| Any `nodes[]` | Nullable `value` for text. Tree payloads use `first` and `tail` generations. |
| Opaque `nodes[]` | `opaque_name`, `opaque_module`, `opaque_prefix`, `opaque_value` |
| Bound XML `nodes[].prefixes[]` | Nullable `prefix` (null selects the default namespace), non-null `uri`. Only bound XML values have this array. An empty set emits `[]`. |
| Separate `--value-prefix` scanner | `input` (the complete lowercase hex argument) |
| Snapshot `schemas[]` | `module`, `name` |
| Snapshot `modules[]` | `name`, `namespace`, `revision` |
| `read.opaque`, `read.selection.opaque` | `name` |
| `read.selection.value` | nullable `value`, canonical `typed.values[]` and `observed.values[]` from the same emitter |

No other native byte pointer is serialized: opaque format/binding indicators,
metadata ownership/RB topology, identities, flags, hashes and return codes are
numeric/boolean observations. Opaque attributes are not serialized by this
part-1 observer. Metadata values other than the existing RB
observation are outside part 1. Python's closed contract validates canonical
hex before history/projection; equality of canonical encodings is exact byte
equality. Python and Go decode diagnostic messages before the existing narrowly
scoped source-location/function normalization and re-encode the result. Neither
consumer relaxes transport UTF-8 checks or parses/replaces native printer bytes.

`cases/read/output-invalid-xml.calls` is the reviewer's live printer replay.
`TestNativeOutputInvalidXML` requires successful printing and the exact `ff`
byte in both builds. `TestNativeOutputByteEmitters` compiles output-statement
probes for all 31 replay byte emitters against both native libraries; only the copied
argument is replaced with a 256-byte pattern containing control bytes, quotes,
backslashes and malformed UTF-8 (`01 0a 0d 09 22 5c ff fe c0 80`). This covers fields whose native
syntax forbids malformed UTF-8, without changing native storage or claiming
public reachability for invalid schema/module names. Use `--source` with a
pre-prefix driver to probe the 24 historical replay byte emitters on both builds.
The scanner has its own six-field wire checks. The generic field sweep also runs three
invalid byte sequences at every name/value request position in both builds and
quiet/verbose modes (including raw JSON/XML/YANG payloads). List-name refusals
and surplus arguments on `read-schema` and `read-instance` must preserve the prefix.
All probes use the existing process/line/traversal limits. New byte fields
retain raw bytes in owned JSON strings and are marked for hex encoding in the
final write pass. Existing eager hex fields retain their former representation
inside the JSON tree. Both use the same hex encoder and identical wire scheme.
The original cJSON render/allocation/free sequence is preserved; the write pass
uses a 256-byte stack buffer and the existing cJSON nesting limit. It copies
all other rendered tokens verbatim, including numbers and key escaping. Native
JSON/XML payloads remain single byte strings; their contents are never parsed.

The encoder work probe compares former raw-string allocation with marked byte
values at lengths 0/1/16/64/256: both allocate exactly two blocks, with identical
byte counts. No temporary hex allocation or string copy is added. The extra
write pass is linear in rendered/output bytes. There are no changes to native
allocation, reuse setup, admission, constructors, journals or production budgets.
`TestNativeOutputJSONReuse` runs quiet/verbose controls in both builds under all
three environment profiles; the existing 192-case matrix and 192 forcing-disabled
controls retain their original obligations.

Input is a bounded line-oriented public-call script. `cases/*.calls` are the
independent live-oracle request cases. IDs are script handles, never addresses.
`root`, `term`, `list`, `opaque`, `dup`, `unlink`, `detach-siblings`, `attach`, `before`, `change`, `parse`,
`schema`, `validate`, `print`, `free`, `free-root`, and `rewind` call their corresponding
libyang APIs. `opaque ID PARENT NAME VALUE` uses the JSON opaque constructor;
`before ANCHOR NODE` moves a node using public `lyd_insert_before`;
`free-root` invokes whole-root `lyd_free_all`. `dup` takes native option bits (66 means NO_META|NO_LYDS).
`new SIZE MODE`, `insert ID HASH CHECK`, `remove ID HASH`, `I ID`, `U ID`,
`find-next-loop` and `check-handle` are explicitly **low-level controls**, not evidence of
public reachability. Modification-callback controls hold distinct, equal-valued
real native nodes alive. `dump` observes state only.
`list ID PARENT NAME KEY` calls `lyd_new_list` with one string key.
The new list/schema-pointer requests select `--event-schema`, which adds a
keyed list and a presence container with a second equal-named leaf-list.
Other requests retain the original schema, including their
allocator address-reuse setup. `frontier PARENT A B C D` is a **synthetic low-level**
four-child frontier with real native allocations and untouched schema pointers;
it provides no evidence of public mixed-schema reachability.
The optional final token `mixed` permutes exactly four current children
of a table-free container or list. At least one child must be opaque and
one compiled. Compiled children keep their relative order. This sets up a
physical barrier without asking `lyd_insert_before` to create one.
Both schema modes
emit stable schema-pointer identities; the event schema also emits module names.
Every snapshot retains an injective compiled-schema registry with context,
module, name, node type and compiled-parent identity, including schema-only
ancestors. Live allocation generations keep their original schema binding.
Cross-build state compares these descriptors and their ancestry independently
of process-local schema numbering, in both schema modes.
`instance START TARGET` calls `lyd_find_sibling_first` with the supplied start
(zero means NULL), and `opaq-find START NAME` calls `lyd_find_sibling_opaq_next`.
Read evidence binds START, TARGET (for instance/schema/NULL probes), queried
parent and opaque NAME to the preceding completed handle bindings and request.
`null-reads PARENT TARGET` requires an empty parent and probes the schema,
instance and value APIs with NULL, retaining snapshots of the parent's table.
Its invalid binary value checks that value preparation is bypassed. These are
finite dispatch controls, not a general G2 comparison model. During `instance`
only, the instrumented build emits read-only `read.compare` operand/option
observations from `lyd_compare_single`; the comparison build remains untouched.
The finite order and duplicate controls pin each comparison's operation,
ordered operands and exact option bits. Duplicate probes require handle pairs
`(11,4), (11,5), (11,5), (11,4)` with `LYD_COMPARE_FULL_RECURSION` (`1`).
The checker and sweep reject swapped operands, wrong flags and wrong operations.

The G1 entry audit inventories all sibling-read consumers: the driver's
instance, opaque, schema, NULL and first-sibling emitters; `identity.validate`;
the checker's invariants, reference/deletion controls and cross-build comparison;
the sweep's quiet/verbose pairs and finite dispatch assertions; and the Go
wrapper's full-evidence validation. `TestNativeEntryAuditRejections` runs the
live request cases with one-sided and equal trace corruption for request
binding and schema collapse, split and drift. An internally consistent change
to a schema-only ancestor must also fail cross-build state comparison.
These changes observe `lyd_find_sibling_first`, `lyd_find_sibling_opaq_next`,
`lyd_find_sibling_val`, `lyd_find_sibling_schema`, `lyd_first_sibling` and
`lyd_compare_single`; they change no native algorithms or data mutation paths.
Foreign-context equivalence, non-NULL typed-value dispatch, nested selection
and instrumented verbose generic retained-lifetime coverage remain excluded.
Allocator reservation, constructor address checks and tcache setup are unchanged.

Stdout is JSONL. `--quiet` emits command snapshots; the default emits primitive
events as well. `--remote-stop` exits immediately after the remote-last
insert-after primitive. `--remote-watchdog` runs the separate bounded rewind
first-sibling control (which terminates for the parented remote-last replay).
Every general replay mode, including `--quiet`, `--events` and `--merge2-ub-stop`, stops at
`boundary.merge2-driver-safe-prefix` before the public attachment that could
dispatch to variant 2 (destination without an RB tree, source with an RB tree).
This conservative representation check also protects the unmodified build,
which has no primitive callbacks. Only the separate fixed `move/defined` control
can continue. A 15-second process alarm and bounded table,
RB and find-next traversals label watchdog boundaries; they never invent a
completed match/miss.
`free-slot-cap.calls` fills a disabled eight-slot table and records its inert
terminal link. A checked insertion of an existing pointer/hash at exhausted capacity executes
and returns native EEXIST without a table change. The driver stops before an
insertion needing a nonexistent free slot; this is an observer resource
boundary, not a native insertion verdict.

Snapshots contain stable table identities, presence/capacity/used/mode, bucket endpoints, slots,
free-list order and its inert terminal `size` link, and ordered chains with
recorded hash, allocation generation and trace-only occurrence serial. Resizes
carry occurrence serials forward; checked duplicate elimination retires the
eliminated occurrence. In the untouched build, children-table reconciliation
tokens have `continuity: unknown` and do not establish occurrence lifetimes.
Nodes carry `(operation, creation ordinal)`, an immutable successful-return label,
a separate attempted-output label, dup source generation, hash/flags/schema, raw link identities,
parent/first/tail, context identity, metadata ownership and bounded RB topology.
`rb_stored_root` records the metadata pointer separately from `rb_root`, obtained
by following the RB parent links before walking the complete component. Merge-2
also records its explicit local `working_rb_root` after each destination RB
insertion. Stable boundary assertions require complete membership, one root,
reciprocal parent/child edges and complete reachability. `logs` captures
the native logging callback separately from context `diagnostics`, including
LOGINT with a null context. Helper and enclosing return codes remain separate.

All native data-node allocation sites were inventoried: `lyd_create_term`,
`lyd_create_inner`, `lyd_create_any`, `lyd_create_opaq`, raw-term construction,
and the four layouts allocated by `lyd_dup_r`. Parse, implicit creation and any
payload creation reach those constructors. Hooks register allocations before
their first link/registration, including failed value storage and cross-context
dup failure. Before actual free the registry tombstones the generation; retired
tables are never dereferenced. Current metadata on tombstones is explicitly
unavailable. A reused address gets a fresh generation. Semantic probes stop if
a retained occurrence names a tombstone. The observer never follows a freed
pointer to recover its identity.
Script handles independently retain their allocation generations. The
`handle-tombstone` controls free a parent containing an explicitly handled
child, reuse that child's address, and stop both a registry-only check and a
public schema probe before dereferencing the stale handle. Live output handles
cannot be overwritten; a new creation may reuse a retired handle number.
`dead-occurrence.calls` keeps two generic occurrences after node release and
checks that a native find-next probe stops without entering its read callback.
The same tombstone gate covers public producers that can internally select
through a children table, as well as explicit read commands.

## Measured prerequisites

`check.py` writes complete labeled JSONL to `.build` and emits compact summaries.
It checks the following outcomes; these are runtime results, not predictions:

Every replay requires its ready event and each completed request's command
snapshot at the expected operation. Completed `print`, `schema` and `rewind`
requests also require their separate public/read result at that operation.
Fixed per-script counts require both boundaries of I/U, insertion/removal,
validation, physical link/unlink and metadata/merge primitives, and allocation,
retirement and free events. Deliberately stopped merge prefixes require only
the boundaries actually reached. Address-reuse controls require at least one
reuse event; their exact count is allocator-dependent.

Every nonzero generation in event fields, physical links (including first/tail),
duplication sources, RB topology and table occurrences must resolve to an
allocation record. Snapshot references resolve in that snapshot; standalone
read/handle events and address-reuse notices resolve in the retained registry
(the reuse notice precedes the new allocation's first snapshot). Snapshot node
arrays retain all previously seen identities, including tombstones, without
duplicate generations. Every identity requires its generation, script ID, creation
operation/ordinal, source and liveness fields. Standalone reuse, read, public-result
and stale-handle events require their own complete field sets; successful public
results require JSON, and reuse requires two nonzero allocation generations.
Five bootstrap allocations are required independently.
Creation identities must first appear in
their creation operation, remain stable per generation, and have unique,
contiguous positive ordinals within each operation (including bootstrap zero).
Duplication sources must be earlier allocations and match the requested source
handle; recursive children must match all corresponding source children,
including the source suffix. `internal-build` independently requires the four
parser children at `(operation, ordinal)` `(1,2)` through `(1,5)`, their schemas
and parent, plus the failed term allocation `(3,1)`, its tombstone, EVALID result
and free event. These expectations do not use raw generation numbers or surviving
references to infer the required allocations.
The recursive duplication boundary requires a distinct table at source capacity,
mode 1, used 0, an entirely free chain, and no children. Each relevant case
requires its fixed count of resize before/after records, paired by operation
and table identity, before occurrence continuity is checked. All present live
tables require their snapshot fields and exactly `used` occurrences; serials
cannot change table/generation/hash identity. Occurrence liveness agrees with
the snapshot registry, and tombstoned generations cannot become live again.
Occurrence, bucket, slot and RB records require all fields emitted by the driver;
bucket/slot counts equal capacity and free-chain length equals capacity minus
used. Diagnostic codes and log level/line fields are required when those records
exist; optional native message/path/app-tag fields remain optional.
After successful generic-table creation, every subsequent command snapshot and
snapshot stop boundary requires its table dump (a failed replacement constructor
has no table). Each such dump has an independent deletion control.
Live nodes require current metadata and links; inner nodes require child/table
snapshots. `lyds_tree` metadata requires its RB roots and complete topology.
Retired tables and tombstoned current metadata are deliberately unavailable.
Unobserved native `table.allocate` events have no table dump by driver design.

Automated in-memory negative controls zero all creation/source fields, substitute
the completed duplication snapshot for its initialization, and remove all resize
records. Additional controls zero each duplicate identity field independently,
substitute a wrong existing duplication source, change each duplication initial
capacity/mode/used/child field independently, drift an identity, remove duplication
initialization, remove either resize boundary, and move an after record before
its before record. `TestNativeObserverEvidence` requires these
controls to execute and reject their mutants; missing evidence cannot pass by
making the assertions vacuous.

On every instrumented replay (including rewind, invalid-constructor and watchdog
controls), additional negative controls delete all parser-child, internal,
failed-constructor, tombstone and bootstrap records wherever those categories
apply. Internal and failed allocations are also deleted individually, including
each operation's final ordinal. Independent `internal-build` controls remove
the expected creation keys directly, so reference validation cannot mask those
assertions. Every nonzero reference-field category receives an unresolved
generation mutant. Other controls delete required snapshot fields, one retained
identity, each required bootstrap container field, RB topology, table occurrences,
either lookup dump, separate public/read
results, each required event class and both boundaries of each reached primitive.
Each identity field and each required standalone-event field is also deleted
independently; reuse-generation zeroing has separate controls.
Record-field controls delete every occurrence, bucket, slot, RB, diagnostic and
log field independently; array controls remove all buckets, slots or free entries.
Fixed per-request counts independently require context diagnostics and callback
logs at completed-command/terminal snapshots, including logged errors with no
context diagnostic. Each nonempty channel has a whole-channel deletion control.
The recursive-dup control omits its entire child suffix. The Go regression
requires the general controls for all case scripts and the applicable allocation
controls for parser, recursive-dup and list-key creation. Unmodified comparison
traces lack constructor-hook provenance and are compared for public outcomes;
allocation-identity controls apply to instrumented traces.

* **remote-last.calls:** the exact public sequence from design §2.3 reaches the
  remote-last insert-after with every earlier public call returning success.
  P retains schema records for moved v3 before local v2. The primitive changes
  P's first child's tail link to new v4, links v4 after v3 in Q, and gives v4 Q's
  parent, while Q's first retains its stale singleton tail. Observation stops
  at that primitive. No synthetic table state establishes this reachability.
  `TestNativePublicRemotePrefix` independently runs the preceding public Go
  calls and confirms there is no earlier D-0121 refusal. It excludes the final
  insertion because G1 adds no production routing.
* **First-sibling termination control:** the separate, alarm-protected
  `lyd_first_sibling(v3)` public call **terminates** for this exact sequence.
  `lyd_first_sibling` immediately returns `parent->child` for these parented
  nodes (`tree_data_common.c:780`); it does not enter its predecessor loop.
  The corrupting write is established; the parentless predecessor-loop branch
  would require separate public reachability evidence. No pointer mutation is
  used to manufacture a cycle. `remote-last-results.calls` separately completes
  insertion and compares P/Q JSON and schema lookup through P (winner v3,
  current parent Q) with the unmodified library. `remote-last-release.calls`
  separately checks whole-root release of P/Q/R, leaving already detached v1
  and o as independent live allocations, then prints both. Both drivers must
  complete all three releases; the Go regression checks each release's exact
  liveness transition. The untouched driver observes actual frees through linker interposition and
  retires disposed tables' occurrences. It also reconciles removed/reused slots,
  rehashed records and generic-table replacement, while preserving
  retained generic/foreign tombstones. These concrete controls do not establish
  arbitrary unlink/free or traversal safety.
* **remote-nonlast.calls:** adding v5 in Q before creating v4 in P selects the
  remote nonlast predecessor and completes with valid links. Public JSON for
  both P and Q matches the untouched native control.
* **collision-build.calls:** the first threshold build stops at the first
  binary collision with helper EINT and keeps size8/used3. It does not register
  the QQ suffix. Later removal and growth/shrink retain that history. Validation's
  missing initial re-find returns EINT while the duplicate helper and enclosing
  validation succeed and clear reachable NEW flags. The LOGINT belongs to the
  logging callback with no context error item; the two channels are recorded
  separately. Later public JSON and validation outcomes match untouched native.
* **repeated-pointer.calls:** low-level repeated I is explicitly separate from
  public collision reachability. Before shrink, repeated registration of the
  same Qg pointer makes validation return EVALID with the duplicate data path.
  Checked shrink eliminates the repeated pointer/hash occurrence, and later
  validation succeeds. The native I helper's schema-record stop remains visible.
* **collision-resize.calls:** Qg leader plus the binary collision and QQ, sixteen
  temporary inserts/removes, then collision-node change to RA is an independent
  public growth/shrink and later-winner control. Schema reads and table snapshots
  retain the same Qg winner throughout. This public script does not by itself
  demonstrate a winner change; claiming one would overstate the evidence.
* **collision-history-retained/shrunk.calls:** after the independent public and
  repeated-I prefixes above, a labeled low-level I repeats the collision pointer.
  The retained control later selects that pointer at schema hash. Sixteen
  temporary inserts/removes trigger checked shrink in the other control; after
  removing Qg and changing the collision node to RA, schema lookup instead
  returns ENOTFOUND. This establishes the later selection difference caused by
  checked deduplication without calling the repeated I a public API sequence.
* **merge2-defined/before/successor/unsorted.calls:** all four stop before
  the attachment that would enter variant 2, in both builds and every replay
  mode. The shared safe prefix excludes all variant-2 internals, including the
  previously successful defined case. Earlier internal callback stops did not
  protect the unmodified driver, and quiet/default modes could continue into
  native undefined behavior. ASan/UBSan checks of both runtime-report seeds and
  these replays now stop at the public boundary. This is a driver API contract,
  not a completed native verdict or a golden. Go's separate mutation regressions
  retain coverage of D-0062's ordering and hash-registration behavior.
* **opaque-threshold.calls:** three schema children plus one opaque remain
  table-absent; the fourth schema child creates the table. **opaque-separated.calls**
  uses public placement of an opaque separator between same-schema children
  before first build and observes both run-start registrations.
  **opaque-eligibility.calls** covers top-level, opaque-node and opaque-parent
  I/U no-ops. Go assertions and live requests cover these independently.
* **resize-disabled.calls:** removing the only occurrence below 25% in size16
  mode0 and still-mode1 retains capacity and mode; Go/native primitive snapshots
  compare these controls exactly.
* **list-events.calls:** public list creation builds the first-instance schema
  registration, unlink promotes the successor, insertion before that successor
  replaces its registration, and a second unlink promotes it again. Four exact
  table snapshots and four lookup winners are checked independently.
* **schema-pointer.calls / schema-pointer-reverse.calls:** synthetic low-level
  frontiers `[p,q,ll(A),ll(B)]` with equal module/name but distinct native schema
  pointers build six occurrences in either pointer order. U of A leaves four
  occurrences without promoting B. Go controls also distinguish all three
  comparison sites: run start, existing I successor replacement and U promotion.
* **invalid-capacity.calls / invalid-mode.calls:** independent native constructor
  requests reject size 9 and mode 3 before a table allocation event. Separately,
  `TestNativeInvalidCapacityAndMode` uses a fresh bounded Go scope for each invalid
  capacity and all modes 3..255: only the scalar journal touch may be charged,
  with no initialized state or paid page allocation. The Go arithmetic domain
  also rejects sizes outside the design's resource limits; native rounds small
  powers of two up to eight. Go initialization accepts internal resize mode 2;
  native's public constructor accepts only modes 0/1. Sticky read-error
  continuation remains a separate `TestNativePageAddressDomain` control.

Arithmetic sensitivity controls independently remove the minimum-capacity,
maximum-capacity, power-of-two and mode guards. Each fails
`TestNativeInvalidCapacityAndMode`; size 9 cannot reuse an earlier refusal.
Removing list eligibility fails `TestNativeListRegistrationAndPromotion` with
four rather than five occurrences. Replacing each schema-pointer comparison
site independently with nil-safe module/name comparison fails
`TestNativeSchemaPointerFrontiers`: run start gives five rather than six,
existing I removes the distinct-schema successor, and U attempts an already
registered successor and returns EINT. Restoring the old `invariants` assertions
makes the automated evidence controls fail because removed resize records pass.

`retained-address-reuse.calls` leaves a generic occurrence alive across node
release and immediate allocator address reuse. Its old generation stays dead
and its occurrence serial remains distinct from the new live allocation.
`driver-lifetime.calls` observes recursive dup's present-empty table before any
child, table retirement, tombstones and actual allocator address reuse.
`internal-build.calls` exercises parser-created IDs through an aborted binary
build and a failed value constructor. `find-next-watchdog.calls` is a separate
low-level control: 128 real native find-next calls repeatedly return the same
pointer, and the driver labels the bounded nonprogress boundary.

The observer does not enable any production adapter. Main has selected a narrow
pre-write safety refusal for remote-last insertion; implementing that decision
belongs to the later producer adapter. Opaque-prefix copy/replacement hooks are installed;
producer-specific prefix controls belong to the later adapter evidence.

## Private Go kernel (6a1 / 6a2)

`data/native_table_kernel_test.go` implements lifecycle A only. Its occurrence
and bucket pages use fixed-depth radix directories, 8/16/32-cell small pages and
at most 64 cells thereafter. A shared owner is established before model forest
construction. Every edit touches scalar state and secures bounded page copies
before writes, using the existing cumulative hash allowance. Go failure or
panic restores old roots without allocation, polling or refunds of executed
work. Native semantic stops keep the successful prefix. The harness rejects
production journals/prepaid suffixes and foreign owners: G3 owns that bridge.

The port includes checked/unchecked FIFO insertion, earliest pair removal,
free-list reuse, checked arithmetic/refusal, strict native thresholds and resize
iteration order, checked deduplication, interleaved aborting first build, and
existing-table I/U. It clears inactive node references. It changes no production
layout, routing, public API, physical links, stored hashes, sorting, validation
or ownership. Read/value callback selection and find-next's Go port belong to G2
and later consumers; the native driver already observes them independently.

Live differential invocation after the auxiliary build:

```sh
DEV_PLATFORM=linux/amd64 ./dev bash -c 'YANG_NATIVE_REGISTRATION_DRIVER="$PWD/conformance/oracle/native_registration/.build/driver" go test -tags oracle ./data -run TestNative -count=1 -v' </dev/null
```

Three fixed seeds (`247`, `0x7be55cae`, `0x257`) and modes 0/1 compare 1,158
primitive snapshots exactly, including all bucket/slot chains and the free list.
Both collision build orders, low-level existing I/U, and all five history
scripts compare exact event states. No golden file is created. The auxiliary
driver tests opt in through the explicit environment variable so a clean normal
CI checkout does not require these separately prepared build-stage tools.

Sensitivity checks remove one rule at a time and restore the source afterward:
continuing a failed build fails `TestNativeBuildAbortsInterleavedCollision`;
unchecked shrink fails `TestNativeResizeIdentityAndBoundaries`; omitting restore
fails `TestNativeRefusalAndTouchRestore` at allowance 578; omitting directory-copy
charges fails `TestNativePageTouchAccounting` (2,871 versus 3,031 units on amd64).
The unmodified regressions pass. Exhaustive budget boundaries of a growing
insertion assert unchanged roots/scalars and live/free topology after refusal.
`TestNativeForeignFrontierRefusedBeforeWrite` covers both neighbors and I/U;
an isolated copy without the guard fails with a table write before refusal.
An independently built observer that assigns fresh serials during reinsertion
fails `TestNativeObserverEvidence` at its occurrence-identity invariant; the
native table algorithm is unchanged in this sensitivity control.
`TestNativeStickyBudgetPrecedesCancellation` fails without the sticky-error
precheck (cancellation wins and polls once); the fixed path preserves ErrBudget
without polling. These cancellation/quota controls are Go policy, while the
successful table transitions have the independent native replay evidence above.

`TestNativeOrdinaryWorkBaseline` runs against the actual `origin/main` during
the audit closure. The original G1 record used `ecb6fd1`, the design baseline. All twelve scenarios
match head exactly in visits, cumulative charges, allocated bytes and
allocations. Each allocation result takes the minimum of five samples. The
64/256 duplicate-heavy descending scenarios are:

| Children / journal | Visits | Hash/journal units | Allocations | Allocated bytes |
|---|---:|---:|---:|---:|
| 64 / no | 4,504 | 8,099 | 1,147 | 116,176 |
| 64 / yes | 4,504 | 8,649 | 1,186 | 345,128 |
| 256 / no | 26,608 | 42,844 | 4,207 | 444,112 |
| 256 / yes | 26,608 | 44,994 | 4,256 | 1,425,512 |

Empty-container and 1/2/3-child cases also match exactly. This proves ordinary
paths remain unaffected by A; it is not the later real-B cost gate.

## Original G1 check record

The original G1 run recorded the following checks; current revision results
are reported separately in the review request. All requested commands exited zero in one serialized run under the shared
heavy-check lock, through the canonical linux/amd64 dev container as its normal
user: `go test ./...`, `go test -race ./data`, `go vet ./...`,
`golangci-lint run ./data/... ./internal/...`, `bash -c scripts/check-registries`,
`make ci`, and `make test-oracle oracle-check`. CI's race, 386, minimum-Go,
security, registry and ordinary-oracle checks passed. Final private guard work
also passed the complete `TestNative` suite with the auxiliary driver enabled
and the requested lint command. No golden or policy file was modified.

There are no new manifest fixture IDs. Compatibility requests are the independent live scripts under `cases/`, plus the fixed-seed primitive replays.

## Replay-completion regression controls

The merge-gate sweep found empty comparisons in `remote-last-release`,
`resize-disabled`, `free-slot-cap`, `schema-pointer`, and
`schema-pointer-reverse`. Each now has an explicit public print probe. The
remote parented-rewind continuation also has an untouched-library comparison.
`invalid-capacity` and `invalid-mode` now use the same completion checker with
their expected rejection boundary and nonempty native log as evidence.
All 30 scripts, including intentionally stopped prefixes and lifetime-only
controls, require independently expected completed commands and terminal events.
The Go driver's shared helper enforces command/read completion for every Go
differential caller too. This closes the opaque-parent loop's empty-replay
acceptance and the list/schema-pointer checks' selected-prefix acceptance;
intentional tombstone stops require their explicit final event and operation.
`TestNativeDriverReplayCompletion` covers these helper rejection paths directly.

`TestNativeControlReplayRejections` runs nine focused comparator tests, including
equal truncations with nonempty results and a fully completed replay with empty
results. Against the pre-fix checker it fails eleven assertions; its valid
nonempty control passes. Every live comparison additionally rejects truncation,
an unexpected early stop, a missing command and empty results on either side
and both sides together. Direct empty-result validation has a separate mutant
so command validation cannot mask the empty-set assertion.
`TestNativeReleaseControlCompletion` fails against the pre-fix untouched driver
at operation 16. `TestNativeReleaseRetirementPaths` separately covers generic
replacement, single-child free, retained generic occurrences, and retained
foreign occurrences; the first two fail against that driver. These live
requests complement the fixed case scripts without introducing goldens.


## Audit closure controls

`TestNativeResourceRefusalsAreSticky` covers free-slot, used-domain and doubling
refusals, continuation and cancellation precedence. Its original-G1 sensitivity
run fails all three because `work.hashErr` remains nil.
`TestNativeFirstBuildChecksEveryFrontier` rejects each child's foreign-owned
predecessor/successor before initialization; its predecessor control fails on
original G1 with a successful table write. `TestNativeBuildAndShrinkRollback`
injects cancellation and panic throughout build (174 polls), shrink (291), and
a multi-page shrink (4,570 polls, sampled every 71). Frontier accounting at
64/256 children remains 4,305/17,200 visits and 21,237/58,864 charges, identical
to original G1. The ordinary-path comparison against actual `origin/main` also
matches all twelve scenarios, with allocations measured as the minimum of five
samples. Final command outcomes belong to the review request.

`TestNativeMerge2GoPolicyPermutation` observes the real Go producer through an
isolated compiler overlay: exact source matches add read-only calls before and
after each attachment and at initial frontier publication. Both table-presence
controls require metadata on D1 before any attachment, the frontiers
[D1,D4] → [D1,S3,D4] → [D1,S2,S3,D4], and arrival order S3,S2. The overlay
exists only in a temporary test directory and leaves tracked production files
unchanged. `TestNativeMerge2PolicyFrontiers` separately applies these frontiers
to lifecycle A, including opaque separators, and asserts first-build versus
existing-table occurrence history and the retained D4 winner.


## Comparison-driver lifetime closure (second merge-gate round)

The untouched static library still executes its original algorithms. Its driver
now links with `--wrap=free` to observe actual frees of known data nodes and
tables, including frees inside constructors and validation. This replaces the
explicit-release simulation. A bounded, visited live-storage walk registers
returned allocations, their descendants and siblings, and allocations added to
previously known live forests before any output-handle or snapshot binding.
The same allocation helper serves instrumented constructor hooks and untouched
boundary discovery: address reuse appends a generation and retains the old
identity, stale handles and occurrence references.

The identity/lifetime sweep covers these differences between builds:

| Instrumented observation | Untouched comparison observation | Evidence |
|---|---|---|
| Constructor hooks before linking | Live-boundary discovery before handle/snapshot binding, including bootstrap and implicit generic dup | `recreate-print`, `recreate-lookup`, `retained-same-hash` |
| Recursive dup, parser and list-key allocation hooks | Discovery of all surviving descendants, including schema keys | `dup-descendant`, `parse-descendant`, `list-key` |
| Implicit creation and node-retirement/free hooks | Discovery after validation and actual-free interposition, including default replacement | `validation-delete`; existing release retirement controls |
| Table allocation/retirement hooks | Known-table free observation and fresh table identity on address reuse | `table-reuse`; existing generic replacement control |
| Occurrence hooks carrying generations through resize | Preserve retained generation references across layout changes; retire the exact earliest removed generic occurrence before shrink; children-table continuity is explicitly unknown | `retained-resize`, `retained-remove` |
| Generation-bound script handles and retained records | Keep earlier handles and tombstones after replacement; never discover allocations through occurrence pointers | `stale-handle`, `retained-same-hash`, existing retained-foreign control |
| Constructor hooks register identities before primitive snapshots | Finish live-boundary discovery before emitting snapshots; table registration itself emits no partial-forest snapshot | All lifetime cases compare quiet and verbose untouched runs |

The eleven allocator-reuse request cases are in `cases/lifetime/` and run
through `TestNativeComparisonLifetimes` and the complete observer checker. Both
processes must emit actual address-reuse evidence with resolved old and new
generations. Descendant cases additionally require reuse between allocations
created internally by dup, parse or list-key construction. Each public comparison requires the full independently expected
command/result sequence and terminal event, equal statuses, diagnostics and
nonempty public results. Every case also compares verbose untouched observation
against the quiet instrumented replay. Negative controls delete reuse evidence,
zero replacement generations and independently
truncate, stop early, omit commands or empty the results on either side and on
both sides together. Intended tombstone boundaries have explicit operation and
boundary assertions; they cannot excuse an earlier stop.

The three requested controls fail against the original `2f3cdb13` drivers:
`recreate-print` stops at operation 6, `recreate-lookup` at operation 39, and
`dup-descendant` at operation 40. The fixed controls complete and require actual
reuse in each process. Independent sensitivity builds omitting descendant
discovery, resize-generation carry or exact removed-occurrence retirement fail
`dup-descendant`, `retained-resize` and `retained-remove`, respectively. In
particular, the resize mutant incorrectly completes a probe of a retained dead
allocation, while the removal mutant incorrectly stops a valid later print.
A further sensitivity build emits a table-allocation snapshot inside unfinished
discovery: quiet replay succeeds, but verbose `dup-descendant` stops at operation
10. The fixed driver completes both modes with equivalent public outcomes.
A control that observes frees only during explicit release requests fails
`validation-delete` with the same schema and requests, establishing the need
to observe internally triggered retirement too.

Constructor-hook provenance, allocations created and freed wholly inside one
public call without escaping, primitive-event schedules, dup source ordinals,
and trace-only occurrence serials remain instrumented evidence, not cross-process
comparison keys. The untouched driver observes surviving data allocations and
actual frees without inferring allocation identities from freed pointers.
Anydata payloads, foreign contexts and representations that the request protocol
does not construct are excluded. No production path, journal, public API, native
algorithm or golden changes. The observer keeps its existing identity/occurrence
limits, traversal cap and process watchdog. The ordinary Go work baseline was
rerun on actual `origin/main` (`18373297`) and head: all twelve
visit/charge/allocation/byte tuples above remain identical.


## Identity/lifetime sweep closure (F1–F8)

Allocation registration never binds a handle. `pending_script` records the
attempt only; all allocations made in the call can name that attempt without
claiming its output handle. After native return and complete discovery,
`bind_handle()` records the actual returned generation, binding revision and
operation. Snapshots retain the complete binding map, including aliases, null
refreshes and tombstoned targets. `id` is the first successful birth-operation
return label and cannot be overwritten by a later alias or refresh.
`output_handle`/`output_generation` independently record the returned pointer.

Reference lookup cannot invent allocations. The untouched observer traverses
parent, previous sibling, child and next sibling, bounded by the existing visited
set, 4096-node traversal cap and watchdog. This discovers copied ancestors,
ancestor keys, opaque children and tables before any live reference is serialized.
It never discovers through a retained occurrence pointer. Reused addresses append
a fresh generation; ordinary references continue resolving old tombstones.

`identity.py` validates every trace consumed by `check.py`, including quiet,
verbose, lifetime and comparison traces. The Go wrapper invokes the same validator
on the full raw JSON before decoding `nativeImage` or indexing slots, and retains
that raw evidence. Independent permanent bootstrap nodes and their required table, inner-node table
presence, registry counts, contiguous
positive generations/table identities, retained tombstones, immutable provenance,
unique allocation labels, complete bindings, returned-pointer agreement, live
completed-operation links, table ownership and occurrence references are required.
Read winners must resolve to live allocations at the read operation. Schema reads
record the native query hash and are checked against its ordered registration run;
first-sibling reads are checked against the recorded component. Normalization
assigns each surviving allocation an immutable `(birth operation, component
ordinal)` key, including internal nodes. Comparisons check every completed live
component and binding map as well as public results and reads. Null alone maps to
zero. Allocation labels, raw serials and process-local generations are not comparison
keys. RB membership uses generations, so equal script labels cannot collapse it.

The unchanged comparison library has two explicit assurance limits:

* Children-table snapshots say `continuity: unknown`. Same pointer/hash/slot and
  final capacity do not establish retention across a native call. Their serialized
  occurrence tokens preserve retained references for reconciliation and must not
  be interpreted as known lifetime serials. Instrumented hooks establish actual
  retirement/recreation; generic explicit operations retain their narrower
  `observed-generic` evidence. The checker rejects a comparison trace claiming
  observed children-table continuity.
* `allocation_scope: survivors-and-observed-frees` covers surviving allocations
  and subsequent actual frees of known allocations. It cannot establish temporary
  objects created and freed inside a call. Only `every-allocation`, emitted by the
  instrumented library, claims that coverage. Failed terms, partial parser trees
  and successful leading metadata each have required allocation/free pairs;
  deleting an entire pair fails that lane. The comparison does not claim it.

The inventory below revisits every row of the sweep. **H** is the instrumented
allocation hook; **D** is complete-component discovery in the untouched build;
**B** is the separate returned-pointer binding; **F** is native retirement/free
hooks (instrumented) or actual-free interposition for registered objects
(untouched); **S** is discovery before serialization; **R** appends identities on
reused node/table addresses; **T** retains tombstones, bindings and generation
references. **Transient** means H/F/T evidence only, excluded from the untouched
allocation assurance. “Existing” means the path moves or reads allocations already
registered; it must not allocate a replacement identity.

| Native path from the sweep | (a) Registration, instrumented / untouched | (b) Binding | (c) Free observation | (d) Survivors before serialization | (e) Address reuse | (f) Tombstones/references and controls |
|---|---|---|---|---|---|---|
| Bootstrap and `root` | H / D, five bootstrap nodes | B only returned root | F | S complete root component | R | T; bootstrap deletion mutants, recreate-print |
| `term`, RPC input/output | H / D; failures transient | B successful output; attempt separate | F; failed value storage H/F | S | R | T; failed-term control, remote-last RPC cases |
| `list` and keys | H / D list and keys | B list only | F; internal failed construction transient | S keys and tables | R | T; matrix shallow list, list-key reuse |
| `opaque`, including children | H / D via lyd_child | B returned opaque only | F; failures transient | S opaque first/tail and descendants | R | T; opaque-eligibility, matrix list non-key child |
| Shallow `dup` | H / D, keys-only shallow lists | B returned node | F | S | R | T; 32-mask container/list matrix, F7 old-assumption controls |
| Recursive `dup` | H / D all descendants and tables | B returned node | F | S | R | T; matrix, dup-descendant, dup.table.initialized |
| `dup WITH_PARENTS` | H / D ancestors, keys, descendants | B returned descendant, ancestors unhandled | F | S complete ancestry component | R required in quiet/verbose builds | T; ancestor-reuse and matrix |
| Duplication modifiers | H / D for masks 0–15, 64–79 | B, independent of allocation order | F | S | R | T; all 224 shape/mask controls, fixed primitive schedules |
| Existing-key duplicate return | Existing, zero allocations | B aliases; immutable birth labels | F through any alias | S existing component | No new generation on alias | T; repeated aliases, rewind and stale alias probe |
| Duplication error cleanup | H / D survivors; failed copies transient | No failed output binding | F incl raw free | S surviving components | R | T; existing error cleanup/lifetime controls; foreign-context branch excluded |
| JSON `parse` | H / D returned forest | B actual returned first data node | F; errors transient | S forest and ancestry | R | T; parse-descendant, internal-build |
| Leading JSON metadata temporary nodes | H only for wholly transient opaque nodes | B returned data; temporary nodes unhandled | H/F pair required | S returned forest | R for subsequently reused observed addresses | T instrumented; successful-metadata pair-deletion mutant |
| Parser errors, missing key/invalid value | H; D only surviving results | Null binding on failed parse | H/F partial forest required | S survivors even after error | R | T instrumented; partial-parser pair-deletion mutant |
| Validation implicit nodes/defaults | H / D even after error | B refreshed root, including null | F | S new defaults/NP containers | R | T; validation-delete and d-to-c root-refresh control |
| Validation autodeletion | Existing registered default identities | Retain other handles; B refreshed root | Actual F, no link-based inference | S survivors | R | T; validation-delete, stale-validation mutant |
| Single insert/unlink/move | Existing generations | Existing B | F only if native frees | S current components | No allocation on relink | T; before/attach continuity control; untouched continuity unknown |
| Sibling move/detach/sorted merge | Existing generations; RB nodes separate | Existing B | F | S surviving components | No replacement identity for moves | T; remote/merge cases; untouched occurrence continuity unknown |
| Value/key `change` | Existing node generation | Existing B | F for any actual release | S | No generation for value replacement | T; change reinsertion control; untouched occurrence continuity unknown |
| Synthetic `frontier` | Four existing allocations | Existing B | No free | S | No new generation | T; schema-pointer controls, synthetic reachability only |
| `free`, `free-root`, sibling/subtree destruction | Existing registered nodes/tables | Bindings retain generation | F; parented-key refusal makes no tombstone | Bounded known-link scan replaces D after free; unsafe native links terminate before traversal | R on later allocations | T; release controls, retained-links safe terminal evidence, stale aliases, retained foreign/generic cases |
| Children-table/generic/recursive-dup table creation | Native table H / explicit generic notice or D | Node handles independent of table IDs | F table and owned occurrences | S table registry | Fresh table identity on R | T table registry; table-reuse, zero/collapse-table mutants |
| `I`/`U`, generic insert/remove, lazy duplicates | Existing nodes; lazy dup H / D | B lazy returned duplicate | F | S | R | T; earliest generic removal, retained-remove; child continuity unknown |
| Table grow/shrink | Same ly_ht identity; storage replacement only | Existing B | Native F for backing arrays, not table retirement | S final layout | No fresh table identity on resize | T instrumented occurrence carry; retained-resize/remove; untouched continuity unknown |
| `schema`, `rewind`, `print` reads | Existing allocations | B refresh for rewind | No data-node free | S already-complete component | No allocation on read | T; winner old-incarnation/internal-node/duplicate-label mutants |
| Unreachable XML/anydata/raw/path/sibling-dup/raw-table-dup | Excluded from protocol | N/A | N/A | N/A | N/A | No claim; anydata traversal would need a payload-aware extension |

Per-finding controls and counterfactual evidence:

| Finding and root cause | Fix | Regression and rejected counterfactual |
|---|---|---|
| F1: first allocator consumed the requested handle | Register allocations and attempts independently; bind actual return | `test_f1_f7_flag_matrix`, leading metadata control; incidental-first-ancestor label mutant rejected |
| F2: discovery omitted ancestry and reused parents resolved to tombstones | Discover complete connected component before serialization; references cannot create identities | `test_f2_ancestor_reuse`, 32 cycles in both builds and modes require actual ancestor reuse; dead-parent mutant rejected |
| F3: aliases overwrote allocation labels; refreshes missing | Separate versioned bindings, immutable birth label, returned-pointer evidence | `test_f3_aliases_refresh_and_release`; stale rewind/validation and alias-label overwrite mutants rejected; release through alias then stale-alias probe |
| F4: equal final slots falsely implied continuity | Untouched children continuity explicitly unknown; instrumented hooks retain lifetime evidence | `test_f4_occurrence_continuity`; before/attach/change end at original capacity; instrumented serials retire/recreate; false observed-continuity mutant rejected |
| F5: handles/internal zero labels collapsed allocations | Injective per-operation component keys, complete binding history, independent read resolution | `test_f5_winners_and_f6_structural_mutants`; old incarnation, other internal child and duplicate label rejected on either side and both sides |
| F6: comparison could omit identities and Go discarded evidence | Common validator before comparison and Go projection; raw evidence retained | Same Python controls and `TestNativeIdentityEvidenceRejections`; complete classes, an internal survivor, zero/collapsed tables, occurrence IDs and tombstone links rejected |
| F7: unconditional recursion/ordinal-one assertions | Flag/branch-specific allocation multisets and child correspondence, including ancestor keys and existing-key aliases | 224 shape/mask requests with fixed before/after primitive schedules; correct shallow/parented copies explicitly fail the pre-fix assumptions |
| F8: boundary discovery cannot observe internal transient lifetimes | Narrow untouched assurance explicitly; every-allocation lane independently requires transient pairs | `test_f8_transient_scope`: failed term (1), partial parser (3), successful metadata (1) dead allocations; dropping each entire lifetime fails |

The Go entry points are `TestNativeIdentitySweep` and
`TestNativeIdentityEvidenceRejections`; `TestNativeControlReplayRejections` retains
all nine comparison-completion controls. `sweep_test.py` contains the independent
live request inputs and writes measured primitive schedules under ignored `.build/`.
No manifest fixture IDs or goldens are added. Fixed primitive seeds remain
247, 0x7be55cae and 0x257, in both resize modes.

Native algorithms, instrumentation sites and the hook interface are unchanged.
Changed observer paths are allocation/reference lookup, boundary component
discovery, bounded post-free retirement checks, safe terminal serialization,
returned bindings and schema-read query observation;
checker paths are common structural validation, normalization and duplication
expectations. XML, anydata/anyxml payloads, raw/path constructors, direct sibling
or raw-table duplication, foreign-context duplication, NO_EXT extension data and
WITH_PRIV private pointers remain outside the reachable protocol. No production
Go mutation path, ownership, cache, journal or resource budget is changed. All
C observer allocations/visits retain the existing caps and watchdog. The unchanged
ordinary-work test was run against actual origin/main 18373297 and head: all twelve
visit/charge/allocation/byte tuples were identical, including 256-node adverse
insertion order and duplicate-heavy input, with and without a journal.

Counterfactual execution rebuilt the reviewed 83f3aee3 driver source against the
same pinned objects in both modes. The parents and metadata F1 controls, the F2
128-cycle list-ancestor reuse control, the F3 existing-key alias control and the
F4 continuity-assurance control all failed on that source and passed on the fixed
driver. The pre-fix checker accepted a stale-incarnation schema winner and a
comparison trace with every node record removed; the new checker rejected each
mutation independently on either side and both sides. F7's old recursive-copy and
ordinal-one assertions are executed as expected failures on the correct matrix
results. F8 removes each entire transient allocation/free lifetime and requires
rejection from the every-allocation evidence lane.

The final F6 table-class deletion control first failed with “accepted malformed
identity evidence” when both the registry and every table snapshot were removed.
The validator now independently requires the permanent bootstrap table and table
presence fields for every live inner node. The same control is registered in
both the Go wrapper and the either-side/both-sides Python mutation lane.

The F7 flag matrix also includes 64 key cases. Of these, 48 return an
existing key or copy its list ancestor. The checker verifies parent
selection, allocation identities and primitive counts. The remaining 16
combine a detached key with WITH_PARENTS. Both builds now refuse these
requests in both modes and preserve the accepted prefix (G05).

The first full driver-enabled run exposed the retained-foreign release edge:
instrumented evidence contained a completed live tail reference to a freed node,
and untouched discovery followed that pointer and crashed. Explicit destruction
now checks known retirement before any discovery. It creates no data nodes or
ly_ht objects, so this bounded check replaces post-free discovery rather than
adding an uncharged traversal. The untouched cap remains 4096 live visits; the
instrumented registry keeps its existing LIMIT and watchdog bounds. A retired
physical link or owned table ends at `boundary.retained-dangling-links`.

At that terminal boundary, bootstrap state remains available, every allocation
and binding remains recorded, script-created live allocations have explicit
`current: unsafe-native-links`, and every still-live table has a safe storage
snapshot in its registry entry. Table records retain references to freed node
generations. The observer does not dereference unsafe data links or claim a
completed usable tree. Ordinary completed-operation links still must be live.
`cases/lifetime/retained-links.calls` supplies a public result before the release; quiet and
verbose runs in both builds must reach the exact boundary and retain the dead
foreign occurrence. Missing table storage and relabeling the boundary as a
completed free are rejected. Existing normal-release, alias, reuse and
free-refused-key semantics retain their ordinary boundaries.


### Final verification outcomes

Changes are left uncommitted. No production source, policy file, dependency,
public API or golden was changed. No manifest fixtures were added; the new live
request is `lifetime/retained-links`, with the generated 224-case flag matrix in
`sweep_test.py`.

| Command/check | Outcome |
|---|---|
| `./dev make ci </dev/null` under the heavy lock | Exit 0; run once |
| `DEV_PLATFORM=linux/amd64 ./dev make test-oracle oracle-check </dev/null` under the lock | Exit 0; run once |
| Driver-enabled `go test -tags oracle ./data -run '^TestNative' -count=1 -v` under the lock | Exit 1, zero skips: retained-foreign release failed in both builds; all other selected tests passed |
| After fixing that release: driver-enabled `go test -tags oracle ./data -run 'TestNative(Release|Identity|ComparisonLifetimes|ControlReplay)' -count=1 -v` | Exit 0; 31.373s; no skips |
| After integrating the terminal case: driver-enabled `go test -tags oracle ./data -run '^TestNativeObserverEvidence$' -count=1 -v` under the lock | Exit 0; 125.291s; no skips |
| `sweep_test.py ... IdentitySweep.test_retained_links_stop_before_discovery` after the fixture move | Exit 0; both builds, quiet and verbose |
| `./dev make fmt-check registries sensitive </dev/null` | Formatting and registries passed; history scan initially lacked a Git blob |
| `make secrets sensitive` in dev with cached objects supplied through `GIT_ALTERNATE_OBJECT_DIRECTORIES` | Exit 0; 646 commits scanned, no leaks or generic-sensitive findings; cached objects supplied without changing Git metadata |
| `golangci-lint run --build-tags oracle --new-from-rev HEAD ./data/...` | Exit 0; zero new findings |
| Optional whole oracle-tag lint | 12 pre-existing findings; no new findings after the focused oracle-tag lint above |
| Ordinary counted-work test on origin/main 18373297 and head | Exit 0 on each; all twelve tuples in the work table above identical |
| `git diff --check` | Exit 0 |

The full driver-enabled suite was not repeated after correction, respecting the
once-only full-run limit. Its failing paths and every affected observer/lifetime
lane were rerun successfully as focused tests. A fresh aggregate full-suite result
on the final worktree remains for the lead if required by the gate. The comparison
assurance limits for transient allocations and occurrence continuity are explicit;
no requested identity/lifetime code fix remains open.

## PR #350 merge-gate corrections (G1)

The null-entry finding came from selecting retained registrations before
checking whether the caller supplied any sibling. `identity.validate` now
checks `parent.first` before schema preparation or table selection, requires
winner/current-parent zero and LY_ENOTFOUND (5), and independently verifies
that the full before/after table image equals the preceding parent snapshot.
Non-null schema reads also require a status consistent with their winner.
`TestNativeRetainedReadEntries` and
`IdentitySweep.test_retained_null_and_opaque_entries` replay the exact gate
sequence and its one-opaque-child variant in both builds; the sweep runs quiet
and verbose. Restoring HEAD's original `identity.py` made the Go null case fail
in both builds with `wrong schema winner`, while both opaque controls passed.
Winner/status substitutions and erasing both retained read images are rejected.
The null control additionally calls all three native read APIs with non-null
output sentinels, requires each to clear its output and return ENOTFOUND, and
supplies invalid binary text to the value API. It checks that no target
allocation occurred and that the complete registration image survived.

The validator inventory found a related same-context error in the default
schema mode: the fallback to a schema name conflated `c/v` and RPC-input `v`.
Both modes now emit and require schema-pointer identities. The new
`entry-schema-lineage` control checks misses in both directions, before and
after table creation, in both modes/builds. `TestNativeSchemaReadLineage` fails
with `wrong schema winner` when matching is mutated back to names alone.
There is one schema selection model, in `identity.py`; `check.py`, the sweep,
and every Go differential caller use it. The private Go kernel's `find` is a
modification-callback primitive, not a sibling read/expectation adapter.

The driver-path finding came from deriving the comparison executable inside
`sweep_test.execute`, discarding the caller's configured path. Both Python
entry points now accept explicit driver arguments, use the two corresponding
environment variables as defaults, and use the sibling comparison path only
when its setting is unset or empty. The Go sweep passes both paths explicitly.
`TestNativeSeparateDriverPaths` copies the executables into separate temporary
directories (symlinks would resolve back to the build directory), places an
exit-86 trap at the unwanted sibling path, and checks explicit arguments over
a poisoned environment, environment-only selection, and a missing configured
comparison. Both entry points pass. Restoring only the old sibling-selection
line makes the sweep's argument and environment subtests fail with exit 86.
All temporary mutants were restored; none is a checked-in alternative driver.

### Section 2.1 control inventory

| Rule | Live control and independent assertion |
|---|---|
| NULL before table selection or value preparation; history retained | `retained-null`: exact p/q/ll/ll + I(p) + four unlinks; schema miss, then schema/instance/value NULL reads; one residual p occurrence unchanged |
| Non-null opaque sibling permits retained-table selection | `retained-opaque`: identical retained p occurrence, one opaque child; detached p wins with current parent zero |
| Instance data-parent guard before rewind, only when both nodes are schema-bound; no such guard on schema reads | `entry-guard`: synthetic mixed c/ll and d/ll frontier; both instance directions miss before any comparison, with and without a table; querying d/ll schema from a c/ll start still succeeds. `entry-opaque` supplies an opaque start and still finds the schema-bound instance |
| Table target-first, linear candidate-first | `entry-order`: both lookup directions in both branches, six exact observed operand pairs `(4,11), (11,4), (11,4), (11,4), (4,11), (14,5)` with options zero; reversing the operand trace fails |
| Same-context schema pointer/lineage, not module/name alone | `entry-schema-lineage`: c/v versus RPC-input v; four misses spanning both directions and table states; both schema modes |
| Linear schema stops at first opaque; linear instance scans across opaque | `entry-opaque`: schema misses while instance reaches the linked leaf-list beyond the separator |
| Opaque supplied start scans forward; schema start uses trailing opaque block or misses on schema tail | `entry-opaque`: six opaque-name probes check start-relative selection, trailing-block selection, and schema-tail miss despite an earlier opaque node |
| Duplicate-instance continuation uses current next, full recursion, and stops at separator | `entry-duplicate`: unequal keyless-list descendants skip the first schema winner and select the second; reverse linear read succeeds; adding an opaque separator causes a miss; observed comparisons use full recursion |

Exact finite-control winners/statuses are asserted independently on each build,
in addition to normalized control equality. They are not a general G2 instance
comparison model. Keyless-list nodes require the same inner-node table evidence;
deleting their table snapshots is rejected on either build. New read-result kinds participate in replay completeness in
both Python consumers and the Go wrapper. The instrumented comparison hook
observes operands only during explicit `instance` commands and never changes a
comparison result. The unmodified build has no such hook. All commands retain
the existing tombstone boundary, process watchdog, identity/table caps and
bounded snapshot traversals.

The native functions exercised are `lyd_find_sibling_schema`,
`lyd_find_sibling_first`, `lyd_find_sibling_val`,
`lyd_find_sibling_opaq_next`, and `lyd_compare_single` (observation only).
The read corrections affect read controls, event emission, and schema identity
metadata; the continuation below also adds explicit test allocator setup.
No registration or production mutation path changed; I/U, physical unlink,
resize, validation, native allocation/free, #257 journaling, and existing work
budgets retain their library implementations. No Go ported function,
public API, dependency, policy file, or golden changed. Cross-context schema
equivalence, non-null typed-value construction, nested comparison selection,
and production G2 read adapters remain excluded from these finite controls;
the driver creates only one schema context. Existing remote-winner and lifetime
controls remain part of the full native suite.

### Main versus head counted work

`TestNativeOrdinaryWorkBaseline` was run unchanged on an archive of
origin/main `18373297ea975722f056b42837562b02e0ffe539` and on the working head.
All twelve tuples `(visits, charges, allocations, bytes)` were identical.
The input uses reverse insertion and duplicate-heavy values, with and without
the journal. No production hot path is changed by this correction.

| Children | Both revisions, no journal | Both revisions, journal |
|---:|---|---|
| 0 | (1, 0, 16, 2248) | (1, 11, 36, 12384) |
| 1 | (8, 17, 37, 4152) | (8, 42, 58, 18256) |
| 2 | (38, 155, 65, 6392) | (38, 187, 86, 20496) |
| 3 | (53, 208, 77, 7504) | (53, 247, 98, 21624) |
| 64 | (4504, 8099, 1147, 116176) | (4504, 8649, 1186, 345128) |
| 256 | (26608, 42844, 4207, 444112) | (26608, 44994, 4256, 1425512) |

### Deterministic stale-handle replay (gate-5 continuation)

The first full native rerun exposed allocator dependence in the old
`handle-tombstone` replays. Adding default-mode schema identities changed the
cJSON allocation pattern: the instrumented verbose replay recycled generation
10, then its replacements, while the stale handle still named generation 11.
Quiet observation and the comparison build recycled generation 11. A native
counterfactual with allocator setup disabled, changing only schema identities
back to their old conditional emission, restores generation-11 reuse in the
verbose build. Duplicate/ancestor discovery is unchanged in that counterfactual.
The identities and tombstone were correct; the replay assumed allocator order.

All three stale-handle requests now force actual reuse: `handle-tombstone`,
`handle-tombstone-probe`, and `lifetime/stale-handle`. The optional second operand
in `free 2 14` arms reservation of handle 14's term chunk. Both drivers interpose
`free`, call the real allocator first, immediately recover that exact chunk with
bounded same-size `malloc` probes, and hold it across subsequent trace output.
Nonmatching probes remain allocated until the forced construction finishes.
No retired object is dereferenced. An unexpected second native free fails.

The optional last operand in `term 104 1 p P 0 14` requests that reservation.
The runners set `GLIBC_TUNABLES=glibc.malloc.tcache_count=7` before startup.
Setup fills and drains the seven-entry bin, then returns the reserved chunk to
the real allocator immediately before the native `lyd_create_term` calloc.
The constructor must return the exact reserved address; failure to reserve,
allocate, or reuse fails the replay. The tested canonical container uses glibc
2.41, whose calloc consumes tcache. This finite allocator control is specific
to that environment; an incompatible allocator fails rather than skipping or
accepting missing evidence. No malloc/calloc implementation is substituted.

The normal identity observer independently emits the real `11 -> 15` address
reuse, the completed constructor binds live handle 104 to generation 15, and
the final probe still rejects handle 14's generation 11. The existing checker
assertion is unchanged. `TestNativeTombstoneAddressReuse` checks every request
in both builds with quiet and verbose observation, validates complete identity
evidence and command sequences, and requires a live replacement at handle 104.
A mutant bypassing reservation and preparation fails precisely the three
instrumented verbose lanes; the other nine lanes pass. It reproduces the
reported failure without weakening schema identity validation.

The changed native call paths are the test driver's release wrapper and its
explicit free/term replay setup, exercising `lyd_free_tree`/`lyd_free_all`,
`lyd_free_subtree`, `lyd_new_term`, and `lyd_create_term`. The pinned library
algorithms and the unmodified comparison objects are unchanged. Auxiliary
storage and recovery probes stay within the existing LIMIT cap and watchdog;
all allocator failures are checked. This adds no Go tree mutation, journal
operation, work-budget change, production hot path, public API, dependency,
policy change, or golden. Only the seven fixed requests listed in this section
use the controlled allocator configuration. No additional random seed is needed.

The first focused observer rerun then exposed the same assumption in
`retained-address-reuse`, which the original failure had prevented the checker
from reaching. The reuse inventory covers every positive assertion in
`check.py`, `sweep_test.py`, and their Go callers. All four generic retained
generation controls now use the same setup: `retained-address-reuse`,
`lifetime/retained-same-hash`, `lifetime/retained-resize`, and
`lifetime/retained-remove`. They reserve with `free 1 1` and force the lazy
term duplicate with the extra operand in `insert 1 <hash> 0 1`.
The actual `lyd_dup_single`/`lyd_dup_r` calloc must return the reserved address.
Preparation and result checking are shared with the explicit term constructor.

`TestNativeRetainedAddressReuse` requires completed quiet and verbose replays
in both builds, two distinct occurrences, the dead original generation and
live replacement generation, and the original occurrence serial unchanged.
The original checker assertions are shared with this focused entry point.
Bypassing the allocator setup makes this Go regression fail as well. All eleven
`TestNativeComparisonLifetimes` controls pass after the family correction.

Explicit exclusions from forced allocation are `driver-lifetime`'s repeated
subtree-release replay; the other seven lifetime controls (`recreate-print`,
`recreate-lookup`, `dup-descendant`, `parse-descendant`, `list-key`, `table-reuse`,
`validation-delete`); and the sweep's 32-cycle ancestor reuse control. These
require observed reuse across repeated cycles instead of a particular released
script handle or retained generic pointer. Their existing positive and negative
reuse assertions remain enabled. The comparison lifetime and identity sweeps
exercise them in both builds; no assertion is removed or relaxed.

Once the native checker could finish, its Go caller exposed a second integration
omission: the seven new entry-rule requests were not included in the checker's
per-request deletion matrix. `TestNativeObserverEvidence` already requires
these controls for every top-level request and failed with the missing labels.
All seven now run through native primitive/lifetime/resize counts, identity and
metadata deletions, unresolved-reference mutants, and two-build comparisons.
The new read event shapes are checked before indexing the request by operation;
the empty-result mutant removes instance, opaque, and null reads as well.
Keyless inner nodes also require their child/table snapshot in this checker.
The Go requirement is unchanged. The focused seven-request run rejects every
applicable mutant and completes both-build comparisons successfully.

### Correction check outcomes

**FULL CHECKS PENDING.** `flock -w 1800 -E 75` exhausted the 30-minute wait
without acquiring the heavy lock (exit 75). No full suite started. The lead must
run the three full checks below under the lock. All dev invocations used the
normal dev user and `</dev/null`; no sudo/root container execution was used.

| Dev-container command/check | Outcome |
|---|---|
| `bash conformance/oracle/native_registration/build.sh` | Exit 0; both canonical static drivers rebuilt |
| Driver-enabled `go test -tags oracle ./data -run 'TestNative(RetainedReadEntries\|SeparateDriverPaths\|SchemaReadLineage\|IdentitySweep\|ControlReplayRejections\|ReplayCompletion)' -count=1 -v` | Exit 0; 29.204s; no skips |
| Final driver-enabled `go test -tags oracle ./data -run '^TestNativeIdentitySweep$' -count=1 -v` | Exit 0; 20.310s; all 11 Python sweep tests passed; no skips |
| `go test -tags oracle ./data -run '^TestNative(ControlReplayRejections\|DriverReplayCompletion)$' -count=1 -v` | Exit 0; 0.198s |
| `go test ./data -run '^TestNativeOrdinaryWorkBaseline$' -count=1 -v` on main and head | Exit 0 on each; all twelve tuples identical |
| `golangci-lint run --build-tags oracle --new-from-rev HEAD ./data/...` | Exit 0; zero issues |
| `git diff --check` | Exit 0 |
| `./dev make ci </dev/null` under the lock | NOT RUN: lock wait expired |
| `DEV_PLATFORM=linux/amd64 ./dev make test-oracle oracle-check </dev/null` under the lock | NOT RUN: lock wait expired |
| Driver-enabled `go test -tags oracle ./data -run '^TestNative' -count=1 -v` under the lock, requiring no skips | NOT RUN: lock wait expired |

Expected failure runs: original HEAD `identity.py` with
`TestNativeRetainedReadEntries` exited 1 (both null cases failed, both opaque
cases passed); sibling-path-selection mutant with `TestNativeSeparateDriverPaths`
exited 1 (argument and environment lanes hit the exit-86 trap); schema-name-only
matching mutant with `TestNativeSchemaReadLineage` exited 1 (`wrong schema
winner`). All were restored before the final passing sweep. Its trace mutants
also reject wrong winners/statuses, erased retained images, reversed operands,
and missing keyless-inner table evidence.

No new random seed is needed; these seven request cases are fixed replays.
Existing primitive seeds remain 247, 0x7be55cae, 0x257. Changes remain
uncommitted. The full checks are the only remaining verification work.

New manifest fixture ids: none. New live cases: `retained-null`,
`retained-opaque`, `entry-guard`, `entry-order`, `entry-opaque`,
`entry-duplicate`, `entry-schema-lineage`.


## G2 part 1: complete native read evidence and normalization

Based on `a10a82a`, this extraction establishes native evidence before later Go
kernels consume it. Run read requests with `--quiet --read-schema` on both drivers.
Require the ready snapshot, every completed command, exactly one separate result
per read/equality request, and the exact terminal command. G1's inventory remains active.

New protocol commands (covered by retained requests or `TestNativeG2ProtocolSmoke`):

- `context [YANG MODULE]`, `context-keyless`: retain independent contexts.
- `child ID PARENT INDEX`: bind a child alias without changing its allocation label.
- `parse-xml ID XML`, `opaque-invalid-xml ID PARENT`: construct XML operands.
- `dup-to-context ID SOURCE PARENT OPTIONS`: duplicate into the current context.
- `read-schema START TARGET PARENT`, `read-instance START TARGET PARENT`, `read-value START TARGET PARENT VALUE`, `read-opaque START TARGET PARENT NAME`: native selection; START zero supplies null; PARENT identifies observed storage.
- `equal A B OPTIONS`: native `lyd_compare_single`, observing both operand generations.
- `record PARENT NODE HASH CHECK`, `record-as PARENT NODE HASH_SOURCE CHECK`: synthetic occurrence insertion, with no public-producer claim.
- `list ID PARENT NAME ~`: supply an empty key.

Generations resolve injectively through completed-operation component keys and
versioned bindings; reused handles retain distinct incarnations and aliases preserve
birth labels. Context collection and command-boundary cleanup cover every retained
context in creation order, within the existing 16-slot cap, including old operands.

Snapshot obligations derive from bootstrap/completed-command identity and the request,
before field discovery. Missing nodes, tables, schemas or bindings fail on either or
both peers. The audit's `root; dump; equal` reproducer also rejects missing dump nodes
with differing statuses. Shared `nativeCompletedCommandEvidence` retains normalized
state, exact statuses and both diagnostic channels for validation-only requests;
`nativeG2Evidence` additionally requires and normalizes selection/equality results.

Live state includes current node hashes separately from immutable occurrence hashes;
they may differ. Equality resolves live operand bindings, context, kind, flags, links
and inner storage. Selection retains winner/current-parent/next identities, layout,
slots, bucket order, recorded hashes and free chains. Only process-local observer
serials and embedded C source locations are normalized away; messages, code/path/app-tag,
diagnostic context and log fields remain evidence.

Live requests: `read-empty-prefix`, `read-equality-incarnations`, `read-retained-diagnostics`;
inline requests cover audit reproducers, populated equality storage, command-only
projection and protocol smoke. Empty-prefix requests here test evidence, not the later
Go prefix implementation. No manifest fixture IDs or golden changes.
`g2_mutants.py` uses compiler overlays and copied observer binaries; build errors or
missing tests cannot count as rejection. Its equality shortcut needs no historical ref.

Ordinary work on archived `a10a82a` and this worktree matches in all twelve unchanged
`TestNativeOrdinaryWorkBaseline` cases. At 64 children: `(4504,8099,1147,116176)` without
a journal, `(4504,8649,1186,345128)` with one; at 256: `(26608,42844,4207,444112)` and
`(26608,44994,4256,1425512)` (visits, charges, allocations, bytes). No production Go
hot path, mutation/journal ownership, routing, layout, public API or dependency changes.

Deferred: prefix snapshots/scanning (part 2); schema/opaque selection, actual cursors
and native input/output/type/revision discrimination (part 3); instance/value selection,
recursive comparison, typed-target/separator/option discrimination (part 4); validation
duplicate reads, exemptions and audit-3 finding 3 (part 5).

Targeted G2/completion/common-projection Go tests passed (11.564s); Python checker
passed 12 tests. Both native drivers rebuilt. Base/head ordinary-work tests, registry
checks, oracle-tag vet and lint for new issues passed. Sensitivity controls rejected
eight defects; two check removals remain independently protected by shared validation.

Locked amd64 results (normal dev user; each prescribed full command invoked once):
- `build.sh`: exit 0; `make ci`: exit 2; `make test-oracle oracle-check`: exit 2.
- Both make commands stop at F2 ancestor-reuse with `TZ=UTC`: base and head each have zero ancestor reuses in 5/5 trials; without TZ both have one reuse in 5/5 trials. This inherited control remains open; neither named #351 flake occurred.
- `go test -tags oracle ./data -run '^TestNative' -count=1 -timeout=30m -v`: exit 0, 57 top-level passes, zero skips; `check.py`: exit 0; `g2_mutants.py`: exit 0.
- Previously unrun conformance oracle tests, `make test-gates vuln secrets sensitive registries`, and `make oracle-check` ran separately under the lock: all exit 0. Goldens match.
- Isolated identity sweep: pass without TZ (29.507s), fail with UTC (26.898s); TZ-only reproduces the base/head failure, while `YANG_ORACLE_REQUIRED=1` alone does not.

## Deterministic reuse continuation

This continuation resolves the inherited F2 blocker recorded above. Under UTC,
startup/trace allocation activity could keep every ancestor address out of the
next 32 duplications. More repetition did not force the required native path.
The address-reuse assertion and all structural/mutant assertions remain active.

The same bounded allocator setup used by the seven G1 exact-address requests
now accepts inner nodes as well as terms. `# reuse-free HANDLE PATH` selects a
live allocation through `self`, `parent`, or `child` (first child).
The real native free runs first; its wrapper immediately reacquires that exact
chunk and holds it across observer output. `# reuse-next PATH` drains the same
seven-entry glibc bin, releases the reservation immediately before the next
supported public constructor/validation call, and requires the node returned
through PATH to have exactly that address. These test-setup directives create
no aliases, identities, snapshots, or command ordinals. Native calloc/free and
all pinned library objects remain unchanged. EOF with unused setup fails.

`lyd_dup_single(... WITH_PARENTS ...)` creates the list ancestor/key before the
top container. F2 therefore reserves the actual unhandled list parent from the
first duplicate and requires the next duplicate's list parent to reuse it.
The other 31 cycles and the original positive ancestor-reuse assertion remain.

The complete positive-address-reuse inventory is:

| Control | Forced allocation and next native path | Status |
|---|---|---|
| `IdentitySweep.test_f2_ancestor_reuse` | Unhandled list parent → `lyd_dup_single` list parent | Added |
| `driver-lifetime` | Handle 100 term → handle 101 `lyd_new_term` | Added |
| `lifetime/recreate-print` | Handle 11 term → next `lyd_new_term` | Added |
| `lifetime/recreate-lookup` | Handle 11 term → next `lyd_new_term` | Added |
| `lifetime/dup-descendant` | First internal child → next `lyd_dup_single` first child | Added |
| `lifetime/parse-descendant` | First internal child → next `lyd_parse_data_mem` first child | Added |
| `lifetime/list-key` | Internal key → next `lyd_new_list` key | Added |
| `lifetime/table-reuse` | Root container → next `lyd_new_inner` root | Added |
| `lifetime/validation-delete` | Internal default removed by explicit term creation → next `lyd_validate_all` default | Added |
| `handle-tombstone` | Handle 14 term → handle 104 term | Already forced in G1 |
| `handle-tombstone-probe` | Handle 14 term → handle 104 term | Already forced in G1 |
| `retained-address-reuse` | Generic handle 1 term → replacement handle 1 term | Already forced in G1 |
| `lifetime/stale-handle` | Handle 14 term → handle 104 term | Already forced in G1 |
| `lifetime/retained-same-hash` | Generic handle 1 term → replacement handle 1 term | Already forced in G1 |
| `lifetime/retained-resize` | Generic handle 1 term → replacement handle 1 term | Already forced in G1 |
| `lifetime/retained-remove` | Generic handle 1 term → replacement handle 1 term | Already forced in G1 |

Go consumers are `TestNativeIdentitySweep`, `TestNativeObserverEvidence`,
`TestNativeTombstoneAddressReuse`, `TestNativeRetainedAddressReuse`, and
`TestNativeComparisonLifetimes`. Their trace-corruption/completion controls use
the same requests. The other `native_table_*_test.go` controls assert modeled
slots/free chains, identity continuity, allocation counts, or synthetic pointer
keys; they do not require Go allocator address reuse. `table-reuse` requires
observed node reuse and sixteen distinct live table generations, not repeated
physical table addresses. Table identity/retirement mutants remain active.
The F5 winner sweep and `TestNativeIdentityEvidenceRejections` recreate a handle
with a new generation; their stale-generation mutants require no physical address
reuse. There are no other positive allocator-dependent requirements in this inventory.

`TestNativeReuseEnvironmentMatrix` runs `reuse_test.py`: all sixteen controls in
both builds and trace modes under UTC/C locale, unset TZ/C.UTF-8 locale, and
UTC/C.UTF-8 with a 65,536-byte padding environment value. All 192 runs must pass.
A separately compiled variant omits only the reservation release, keeping the
exact chunk allocated across the native call. All 192 corresponding runs must
exit 100 with the constructor-address assertion; compile/setup errors do not
count as rejection. This regression reaches the actual free/constructor path.

Changed native harness paths: free interception, bounded bin preparation,
term/inner sizing, test-only path selection, and constructor address checks for
root, term, list, duplicate, JSON parse, and validation. The seven G1 controls
retain their request syntax and assertions. Excluded: production Go, native
library algorithms/instrumentation, public API, journals, budgets, caches,
ownership, dependencies, policy files, and golden files. Existing observer
LIMIT/watchdog bounds still cap recovery/storage/traversal; every new malloc
and constructor result is checked. No production hot path changed.

The existing counted-work regression ran on current upstream main `a10a82a`
(verified with `git ls-remote`) and this worktree: all twelve visit/charge/
allocation/byte tuples match, including duplicate-heavy adverse insertion order
at 64 and 256 children, with/without a journal. No new manifest fixture IDs.

Continuation verification (amd64, normal dev user, UTC exported outside and
inside the container, stdin redirected from `/dev/null`):

| Command/check | Exit | Evidence |
|---|---:|---|
| `build.sh` | 0 | Both binaries rebuilt; driver source matches BUILDINFO |
| Targeted Go reuse/lifetime/sweep regressions | 0 | Includes the new Go matrix regression |
| `reuse_test.py -v` | 0 | 192 positive runs; 192 exact constructor-assertion rejections |
| Go matrix regression with both release-disabled driver paths | 1 (expected) | All 192 positive cases fail at the constructor address check |
| Standalone reuse patch on main `a10a82a` | 0 | Applies cleanly; both binaries build; all 192 positive matrix runs pass |
| Main/head ordinary-work regression | 0 / 0 | All twelve tuples identical |
| Oracle-tag `go vet ./data`; Python checker unit tests | 0 / 0 | 12 checker tests passed |
| `make ci` | 0 | Race, 386, minimum Go, oracle, security and golden checks green |
| `make test-oracle oracle-check` | 0 | Both oracle modules pass; goldens match |
| Driver-enabled `go test -tags oracle ./data -run '^TestNative' -count=1 -timeout=30m -v` | 0 | 58 top-level passes, zero skips |
| `check.py --driver … --comparison-driver …` | 0 | Both drivers; complete positive and rejecting replay controls |
| `g2_mutants.py` | 0 | Eight rejecting mutants, two independently protected removals |

The five full checks above ran in one `flock -w 1800` critical section; each
prescribed make command ran once. The lock was acquired without a timeout.
These full results certify part 1 plus the reuse fix; the standalone main patch
was separately checked with both native builds and the 192-run positive matrix.
Neither named #351 flake occurred. Unfiltered oracle-tag lint still exits 1 for
the same twelve existing findings (two gocritic, ten gosec); none names the new
Go regression. The default CI lint passed. No reuse finding remains open.

Full logs and exact statuses are under ignored `.build/reuse-checks/`;
targeted/sensitivity/standalone logs and all twelve work tuples are under
`.build/reuse-evidence/`. No manifest fixture IDs were added.

## Part 1 evidence field inventory (pre-gate audit)

The inventory was made before changing the acceptance predicate. `snapshot()` is
shared by bootstrap, every completed command, instrumented native events and
snapshot boundaries. Commands without a separate result still emit this full
snapshot. The following table records the former validation/comparison gaps and
the contracts the audit repair must enforce. All names refer to JSON keys.

Command-to-channel dispatch is exhaustive for this extracted driver:

| Request | Output in addition to the common completed snapshot |
|---|---|
| `new`, `root`, `term`, `list`, `frontier`, `opaque`, `opaque-invalid-xml`, `dup`, `dup-to-context`, `unlink`, `attach`, `before`, `detach-siblings`, `change`, `parse`, `parse-xml`, `context`, `context-keyless`, `child`, `record`, `record-as`, `insert`, `remove`, `I`, `U`, `free`, `free-root`, `validate`, `check-handle`, `dump`, `find-next-loop` | No separate successful result record. Instrumented events use the snapshot contract; explicit precondition/watchdog stops may replace completion, checked against the request's expected terminal. |
| `schema` | `read.schema` |
| `instance`, `opaq-find` | `read.instance`, `read.opaque`; instrumented comparison callbacks may accompany instance lookup. |
| `null-reads` | `read.null`, containing all three native statuses/winners |
| `read-schema`, `read-instance`, `read-value`, `read-opaque` | Corresponding `read.selection.*` |
| `equal` | `read.equal` |
| `rewind` | `read.first-sibling` |
| `print` | `public.result` |
| Bootstrap | One `driver.ready.actual-children-callback` snapshot at operation 0 |
| `# reuse-free`, `# reuse-next` | Directives do not consume an operation; successful reuse may emit `allocation.address-reuse`. Existing positive/held-target rejection controls pin this channel. |

The process exit status is checked before accepting a replay (the two rejected
constructor controls explicitly expect exit 5). Stderr contains transport/control
failure explanations and is retained for failure reporting, not semantic equality:
these failures cannot certify successful evidence. Existing watchdog and held-target
rejection controls pin that exclusion. Native semantic diagnostics use the JSON
queue and logger channels below, including successful operations with diagnostics.

| Channel / emitter | Complete emitted fields | Validation and comparison |
|---|---|---|
| Snapshot envelope | event, operation, rc, node_generation, source_generation, optional working_rb_root/table, output_handle, output_generation, node_count, table_count, allocation_scope, bindings, tables, nodes, schemas, diagnostics, optional modules; logs | `identity.validate` checks registries/provenance and request bindings. Previously bootstrap rc/logs and incidental envelope state were dropped. Require shape independently of field presence; compare bootstrap and completed semantic envelopes. |
| Bindings | handle, generation, revision, operation | Request binding history validated; generations mapped injectively; compare all binding history fields. |
| Node lifetime | generation, id, creation_operation, creation_ordinal, source, attempt, alive; dead/unsafe current | Provenance, tombstones, source ordering and birth labels validated. Observer ordering/provenance excluded only as described below; live component keys and bindings compared. |
| Live common node | context, optional context_generation, hash, flags, prev, next, parent, metadata | References validated. Previously metadata contents and the current-context bit were dropped; preserve both, current hash separately from recorded hashes. |
| Schema node | nodetype, key, schema, schema_identity, optional module/value; inner first, tail, table | Schema registry and ancestry validated; normalize schema identity through its descriptor, compare all semantic content. |
| Opaque node | first, tail, prefix_format, prefix_bound | Previously name, module/namespace, prefix and raw value were not emitted. Add required opaque_name/opaque_module/opaque_prefix/opaque_value; preserve null versus empty and all opaque text bytes, including invalid XML. Prefix payload traversal remains part 2. |
| Sorted metadata | rb_stored_root, rb_root, rb entries: owner, node, parent, left, right, color | References validated; previously topology omitted from shared projection. Preserve topology and metadata names. No new sorted-tree algorithm. |
| Compiled schemas | identity, context, parent, nodetype, module, name | Immutable registry/ancestry validated; compare current live descriptors through structural keys. Unreferenced discovery history is excluded, with the temporary-parser control described below. |
| Current context modules | name, optional namespace/revision, implemented, latest | Previously only key presence checked and contents dropped. Validate record types/nonempty registry and compare full ordered contents, including bootstrap. |
| Table registry | identity, alive, optional storage at unsafe boundary | Registry/retirement/ownership validated. Observer history excluded across builds; current storage compared. |
| Table observation | present; if present identity, optional retired, continuity, size, used, mode, free, buckets(first,last), slots(next,node,hash), chains(bucket,slot,ordinal,node,generation,occurrence,hash,alive), free_chain, free_terminal | Validate full shape/layout, owner, occurrence binding and continuity before normalization. Previously `read.selection.*` escaped this registry check. Compare every layout/content field after local identity resolution. |
| Diagnostic queue | code, context_generation, optional msg/path/apptag | Validate field types/context; compare complete records at bootstrap and command completion. |
| Logger (always present, including an empty bootstrap array) | level, line, optional msg/path/schema_path | Validate types and compare full records, including bootstrap. Normalize only the embedded Internal error C source location and the exact observer wrapper annotation described below. |
| equal result | event, operation, rc, left_generation, right_generation, options | Validate by event and request regardless of `nodes`; reject snapshot fields here. Bind both operands to the preceding registry and compare identities/options/status. |
| read-selection result (schema/instance/value/opaque) | event, operation, rc, winner, winner_script, current_parent, parent_script, next_generation, next_script, before, after | Validate request dispatch and all identities/storage against preceding snapshot, then compare semantic result and tables. |
| G1 schema result | event, operation, rc, queried_parent, target, schema_hash, winner, current_parent, before, after | Existing request/winner validation retained; preserve every result field after reference resolution. |
| G1 instance/opaque result | event, operation, rc, supplied, winner, current_parent, target or name, before, after | Existing dispatch validation retained; preserve complete result after reference resolution. |
| Null result | event, operation, queried_parent, target, before, after, schema_rc/schema_winner, instance_rc/instance_winner, value_rc/value_winner | Existing null preconditions retained; preserve all three results and storage. |
| Rewind / public result | event, operation, winner / event, operation, rc, optional json | Validate dispatch, compare complete normalized result; failed printing may omit json. |
| Callback comparison | event, operation, left, right, options | Instrumented-only `read.compare`; validate live operands. Excluded across builds because the untouched library emits no callback observations. |
| Reuse / tombstone boundary | event, old_generation, new_generation / event, operation, handle, generation, current | Validate against retained identities and bindings. Process-local reuse notices excluded across builds; tombstone boundary identity is validated. |
| ABI query | pointer_bytes, long_double_bytes, long_double_mantissa_bits, pointer_record_bytes, rb_node_bytes, ndebug, instrumented | Separate `--abi` channel: checker asserts all seven exact expected constants (instrumented differs deliberately). No replay projection. |

Cross-build exclusions are limited to instrumented intermediate snapshots/callbacks
and reuse notices (no untouched counterpart), allocation_scope (different explicit
coverage claims), lifetime registry counts/retired rows and creation_ordinal/source/
attempt (transient observations and discovery order differ), numeric node/schema/
table/occurrence identities (process-local, validated before structural resolution),
and table continuity (instrumented `observed`, untouched children `unknown` or generic
`observed-generic`). Live state, schema descriptors, binding revisions/operations,
current tables, all result fields, bootstrap/command status and diagnostic contents
are compared. An excluded identifier must still be present, correctly typed, owned,
and consistent with retained history. Exclusions are pinned by positive equivalence
and invalid-identity rejection controls, not by accepting missing fields. Unknown
fields fail closed. Optional fields retain their presence in semantic comparison.


The watchdog's `event`/`classification` line is an unsuccessful transport
(exit 124), rejected before evidence comparison. It cannot certify a replay.
Instrumented non-completed snapshots, including native precondition boundaries,
are an observation lane: their closed JSON shape, identities and history are
validated, while their intermediate state is excluded from cross-build equality
because the untouched library does not emit the same event schedule. Existing G1
boundary/completion controls pin the requested stop and diagnostics separately.
The field sweep checks that this excluded lane still rejects malformed fields;
`pin_exclusions` also proves quiet/verbose equivalence, complete occurrence-token
renumbering, and the documented cross-build coverage/continuity difference.

Audit-5 regression mapping:

| Previous finding | Repair and live regression |
|---|---|
| Selection table identities disappeared | Closed table/occurrence shapes, preceding owner/storage equality, serial ownership and continuity checks before normalization. `TestNativeG2SelectionContract` deletes, adds and mutates table identity, occurrence and continuity on left/right/both peers. |
| `nodes` bypassed equality operands | Result shape selected by event/request; snapshot fields rejected on results. `TestNativeG2EqualityResultContract` covers missing operands, the injected completed snapshot and a wrong operand binding, including identical peers. |
| Opaque values absent | `node_json` emits required byte-exact hex name, nullable module/namespace, prefix and value bytes. `TestNativeG2OpaqueOperandContract` compares A/B with C/D at the same verdict and deletes/adds/mutates each new field. |
| Modules and metadata dropped | Closed nonempty module registry and typed metadata arrays preserved, along with current-context bit and sorted topology. `TestNativeG2ContextMetadataContract` exercises bootstrap and completed equality, deletion/null/empty/addition/content mutation. |
| Bootstrap status/diagnostics dropped | Bootstrap envelope includes rc and complete diagnostics/logs. `snapshot` always emits logs, including empty arrays. `TestNativeG2BootstrapChannelsContract` covers deletion/addition/mutation of all three channels. |

Every named Go regression fails against the original predicate from `0fdf084`;
all five failures are saved in `.build/audit5/predicate-before.log`. The generic
sweep also fails against that predicate (`old-fields.log`, missing bootstrap
operation). Self-contained audit mutants disable each repaired protection and
must fail the corresponding Go regression. The generic bucket-omission mutant
must fail specifically with an uncompared bucket, not an import or setup error.
The generic sweep exposed and fixed omitted chain bucket/ordinal content too.

`TestNativeG2EveryEmittedField` walks actual nested JSON, tries deletion, addition,
same-type mutation and wrong-type mutation for each distinct emitted field shape,
and exercises the documented exclusions. Synthetic queue/logger records cover
optional diagnostic fields absent from the selected native failures; these are
acceptance-predicate tests, not claims about native diagnostic semantics.

Native functions changed: observer-only `node_json`, `snapshot`, and new
`bytes_or_null`; library implementations remain pinned and unchanged. No production
Go mutation, journal, cache, ownership, budget, public API, dependency, policy or
golden path changed. Input lines, observer LIMIT bounds and native watchdog remain
in force; opaque byte emission is linear in the bounded operand value. Parts 2–5
(prefix payloads, read kernels/cursors, comparison kernels and validation adapters)
remain excluded. No new manifest fixture IDs; all new native cases are live inline
requests retained in the regression sources.

Fresh audit-5 targeted evidence: all five named Go contracts, existing identity
rejection controls, completed-command projection and protocol smoke passed (exit
0); oracle-tag vet passed (exit 0); checker unit tests passed 12/12 (exit 0).
The generic Go control passed (exit 0, 352.05s): 6,814 deletion controls, 1,270
addition controls, 6,238 same-type mutations and 6,814 wrong-type mutations,
plus 1,740 typed fields in the excluded intermediate lane. Its single accepted
semantic perturbation is the explicitly excluded callback comparison option.
All five new self-contained audit mutants and the generic bucket omission were
rejected. Unfiltered oracle-tag lint exits 1 for the same twelve inherited
findings (two gocritic, ten gosec); none is in the changed code.

The ordinary-work regression was rerun on an archive of the specified main base
`a10a82a` and this worktree (exit 0 / 0). All twelve visit/charge/memory-count/byte
tuples match exactly, including duplicate-heavy reverse insertion at 64 and 256
children, with and without the journal. At 64: `(4504,8099,1147,116176)` /
`(4504,8649,1186,345128)`; at 256: `(26608,42844,4207,444112)` /
`(26608,44994,4256,1425512)`. Full tuples are saved in
`.build/audit5/work-main.log` and `work-head.log`. Protocol shape validation scans
module evidence once per snapshot and checks each nested record once; no
production work path changed.


The final byte-boundary inventory also found a native-successful opaque name
containing byte `ff`: cJSON emitted that byte directly, and Go's ordinary JSON
decoder could replace it with Unicode replacement text. `bytes_or_null` therefore
hex-encodes all four opaque text fields, not just values. The Go transport rejects
invalid UTF-8 before decoding any channel. `TestNativeG2OpaqueByteNames` uses live
`ff` versus `fe` names with the same verdict and compares both native builds;
`TestNativeG2EvidenceUTF8` rejects malformed transport. Dedicated observer/Go
counterfactuals pin both protections. These remain evidence-only changes.

Final byte-boundary checks: rebuilt targeted drivers, all G2 contracts (including
byte names/transport), completed-command projection, oracle-tag vet and 12 checker
unit tests pass (exit 0). The generic sweep passes again with unchanged counts
(exit 0, 345.91s). Both additional byte-boundary mutants are rejected. Oracle-tag
lint still exits 1 for exactly the twelve inherited findings, with no new issue.

The completed metadata corruption explicitly selects handle 1 from the audit
request; the bootstrap case selects its independent seed. This oracle-only
control was tightened while CI was in its untagged race phase, before oracle
compilation; its focused rerun and oracle-tag vet both exit 0.

Two observation differences are now pinned explicitly. Compiled-schema registry
entries seen only while temporary data exists are coverage history: the untouched
observer cannot discover them after cleanup. Every descriptor remains typed,
unique, ancestry checked and immutable locally; descriptors of all current live
nodes (with complete compiled ancestry) remain compared. The real missing-key
parser case in `TestNativeG2TransientSchemaRegistry` compares verbose traces and
then creates a live list, so a later referenced descriptor is still evidence.

`instrument.py:wrap` adds `_nr_impl` to `__func__`. Only that suffix in the final
function annotation of an `Invalid argument … (FUNCTION()).` message is normalized,
and only for the exact wrapped-function inventory. Argument text, base function,
code, context, path, app-tag, level and separate line remain exact. The real
zero-hash remove in `TestNativeG2ObserverFunctionAnnotation` pins equivalence and
rejects changed argument text. `TestNativeG2ObserverWithoutStatus` reaches the
instrumented comparison callback, whose contract has no rc; status projection is
selected by completed-command identity, without imposing rc on observer notices.

Read storage identity is checked across the preceding and completed snapshots,
including generic storage. All read, alias, print, dump and context commands are
inventoried in `STABLE_STORAGE_COMMANDS`; constructors, index/data mutations,
validation and synthetic schema mutation are excluded from that purity rule.
`TestNativeG2ReadStorageContinuity` retires an old table and supplies a fresh,
internally consistent registry/occurrence set with identical contents. Both owned
and generic variants must fail on left/right/both peers before IDs are removed.
Its disabled-guard counterfactual is rejected by the regression.

Validation-only consumers now skip constructing comparison output, while keeping
all shape, registry, reference, ownership, lifetime and read checks. The generic
field sweep requires every wrong-type perturbation to fail in both lanes. Static
layout contracts are bounded and contain no trace data; table obligations are
checked before walking values. The existing checker-wrapper time budget is kept.
Incomplete schedules and missing event counts are rejected before walking retained
history. Each peer's complete projection is reused only within one comparison;
mutable traces are never cached across comparisons. These changes retain every
positive and negative acceptance obligation.

The once-only locked full run acquired the heavy-check lock within the requested
hour. Commands ran as the normal amd64 dev user, with UTC set outside and inside
the container and both driver variables set inside. Exact command exits:

| Command | Exit | Evidence / qualification |
|---|---:|---|
| `bash conformance/oracle/native_registration/build.sh` | 1, retry 0 | Existing cached build files had incompatible ownership; rebuilding with dev-owned copies succeeded. Fresh BUILDINFO matches driver.c and pinned native commit `47351e5`. |
| `make ci` | 2 | Reached oracle tests after race, 386 and minimum-Go checks; exposed transient-schema and observer-function diagnostic differences now covered by focused regressions. |
| `make test-oracle oracle-check` | 2 | Stopped in test-oracle on those differences and an invalid resize mode in the new storage-continuity test, since corrected to mode 1. Did not reach oracle-check in this invocation. |
| Driver-enabled `go test -tags oracle ./data -run '^TestNative' -count=1 -timeout=30m -v` | 1 | Zero skips; only failure was the checker wrapper's three-minute deadline. |
| `python3 .../check.py --driver ... --comparison-driver ...` | 0 | Both native binaries, all checker controls. |
| `python3 .../g2_mutants.py` | 0 | All then-present sensitivity controls rejected their counterfactuals. Four subsequently added exclusion/status controls also passed in a targeted run. |
| `make test-gates vuln secrets sensitive oracle-check registries` | 0 | Separately locked, previously unreached CI components; no golden edits. |
| `go vet -tags oracle ./data` | 0 | Focused post-fix check. |

Raw full statuses are in `.build/audit5/full-status.txt`; individual logs preserve
the failures. The outer full-run controller accidentally used unavailable `rg`
for aggregation: its exit 0 is **not** a passing aggregate. Individual command
statuses above are authoritative; zero skips was checked separately on the host.
The later focused-run statuses are in `final-status.txt`. No failure is attributed
to the known unrelated flakes. A green full CI/oracle/native gate on the final
patch remains pending: the user limited full suites to one run, so they were not
repeated after fixes. No commit or push was made.

Post-fix targeted verification: the complete G2 contract set (including the field
sweep), completed-command projection, identity rejection controls and native
identity sweep pass together (exit 0, 393.62s). The checker wrapper passes within
its unchanged three-minute budget (exit 0, 125.75s), and checker unit tests pass
12/12 (exit 0). Logs: `current-contracts.log`, `checker-budget-final3.log` and
`current-units.log`. The earlier deadline failures are retained, rather than
reclassified as unrelated flakes.

Final validation-order check: `TestNativeG2EveryEmittedField` passes in 298.64s
(exit 0), with the same 6,814 deletions, 1,270 additions, 6,238 value mutations,
6,814 wrong-type controls and 1,740 typed excluded-lane fields. Oracle-tag vet and
gofmt checks exit 0. Focused reruns of all five contract counterfactuals, generic
bucket omission and four exclusion/status counterfactuals each exit 0 as runners:
every intended broken predicate is rejected by a real failing regression. Logs:
`current-fields.log` and `current-mutants.log`. Final sources are recorded in
`final-sources.sha256`.

## PR #352 round 2: request and outcome contracts

The inventory below covers every command accepted by `main`, every `emit` call,
and every snapshot/result layout. `request` is mandatory on every replay record,
including intermediate snapshots, boundaries and memory-reuse notices. It contains
lowercase hex encodings of the exact command and argument bytes; `parse`,
`parse-xml`, `context` and `context-keyless` retain their parser payload as one
byte-preserving argument, including significant interior and trailing spaces.
Tokenization uses C's ASCII whitespace; Unicode spaces and line separators can
remain opaque name bytes. Bootstrap has
`operation: 0, request: []`. Other records name the executing operation and must
match that request before history is walked. Omitted arguments remain omitted;
they cannot be silently replaced with explicitly supplied defaults. `--abi` and
the emergency process-watchdog output are separate transport channels, unchanged.

Here `h` is an input handle resolved through the preceding completed bindings;
`out` is the requested output handle. All scalar arguments below, including
output handles, flags, hashes, names, values and native parser text, are bound by
`request`. Live input generations, output bindings and selection operands receive
the additional checks shown. Zero input handles denote NULL where the driver
permits it; they never select a different live binding.

| Command and arguments | Additional binding / outcome obligation |
|---|---|
| `new capacity mode` | Successful completion requires present generic `table`; rejected creation ends at `boundary.new-null`, without generic storage. Subsequent completed snapshots require that storage until another `new`. |
| `root out name` | Successful output is a live allocation born in this operation; name is request-bound. |
| `term out parent name value [flags [reuse]]` | Live parent or NULL; successful output is a new live allocation. Optional reuse names a retained dead generation. Flags and value remain exact request arguments, before native canonicalization. |
| `list out parent name keys` | Live parent or NULL; new live output on success. `~` is the driver's explicit empty-key string argument. |
| `opaque out parent name value` | Live parent or NULL; new live output on success; byte-exact opaque fields remain required in live node evidence. |
| `opaque-invalid-xml out parent` | Live parent or NULL; new live output on success; fixed invalid value is a driver control, not a request argument. |
| `parse out json`, `parse-xml out xml` | Exact raw parser payload; successful returned allocation was born in this operation. A failed parse may retain native partial output and failure history. |
| `dup out source parent flags`, `dup-to-context out source parent flags` | Live source and live parent or NULL; returned binding must match the native output pointer. Native flags determine copy depth/context; output need not be a newly born object when native returns an existing key. |
| `child out parent index` | Live parent; returned child aliases a live generation and is the only binding allowed to refresh. Index is request-bound. |
| `frontier parent h1 h2 h3 h4 [mixed]` | All five inputs are live; synthetic schema/link setup, not a public mutation claim. |
| `unlink h`, `detach-siblings h`, `change h value`, `I h`, `U h` | Live input; no output binding. Native mutations/statuses and complete post-state remain comparison evidence. |
| `attach parent child`, `before sibling node` | Both inputs live; no output binding. |
| `record parent node hash checked`, `record-as parent node hash-source checked` | Live parent/node and, for `record-as`, live hash source; no output binding. Synthetic registration controls retain native storage/callbacks. |
| `insert h hash [checked [reuse]]`, `remove h hash` | Existing live input or the driver's lazy construction/binding path; optional construction reuse names a retained dead generation. Only the requested lazy handle may refresh. |
| `free h [reuse-target]`, `free-root h [reuse-target]` | Inputs live before destruction; bindings/history remain retained. Unsafe links require the explicit terminal boundary and unavailable-node representation. |
| `rewind h` | Live input; required `read.first-sibling`; refreshed output binding must equal its winner. |
| `validate h` | Live input; only this output binding may refresh. Failure does not discard native partial state, diagnostics or history. |
| `check-handle h`, `print h`, `find-next-loop h hash cap` | Live input; `print` requires `public.result`; other commands have no separate ordinary result. Find-next's explicit cap boundary can replace completion. |
| `dump` | Complete state/status/diagnostic snapshot, no output binding or separate result. |
| `context [yang]`, `context-keyless [yang]` | Exact optional raw schema payload; old contexts remain retained. Current module evidence and context-tagged diagnostics are required. |
| `schema parent target`, `null-reads parent target` | Live parent/target generations equal `queried_parent`/`target`; mandatory `read.schema` / `read.null`. |
| `instance start target`, `opaq-find start name` | `supplied` equals the actual start generation; instance target generation / opaque name equals the request. NULL start requires ENOTFOUND and zero winner/parent. |
| `read-schema start target [parent]`, `read-instance start target [parent]` | Mandatory actual `start_generation`, `target_generation`, `queried_parent`, bound to preceding live bindings and requested observation owner. No value/name field permitted. |
| `read-value start target [parent [value]]` | Same generations, plus mandatory nullable `value`: NULL only when omitted. |
| `read-opaque start target [parent [name]]` | Same generations, plus mandatory `name`: native default `unknown` only when omitted. The target remains the request's live observation anchor even though the opaque API itself only takes start/name. No value field permitted. |
| `equal left right options` | `read.equal` operands resolve the actual preceding handle generations, including NULL; exact options. |
| `# reuse-free h path`, `# reuse-next path`, `# reuse-table-free h`, `# reuse-table-next h` | Preparation directives, no semantic operation/result. Existing live-target, held-target and actual memory-reuse controls remain required. They are excluded from semantic request-line substitution. |

Every completed command retains the full closed snapshot layout, even on error.
Commands without a returned pointer forbid nonzero `output_handle` or
`output_generation`. Constructors and refreshing commands require the requested
output handle and its exact binding; a failed call may return NULL or native
partial output. No validator invents success or discards failure diagnostics.
Each separate result must occur once before its matching completed command, with
the same status when it carries `rc`. Unknown fields, fields belonging to another
result kind, missing required fields and wrong types are rejected in the shared
validator used by both Python and Go.

| Record kind | Required outcome fields and forbidden states |
|---|---|
| Bootstrap / completed / intermediate / snapshot boundary | Common closed snapshot: status, allocation coverage/counts, complete nodes/tables/schemas/bindings, event pointer fields, diagnostics and logs; read contexts also require modules. Availability and node-kind dependent fields follow the existing closed node/table contracts. Generic storage is required on completed commands/terminal snapshots when a successful `new` established it. Native intermediate events keep their existing observational exclusions. |
| `read.selection.schema/instance/value/opaque` | All operand generations, winner/script labels, current parent and next identities/labels, before/after storage always required. Success requires nonzero live winner and exact current links. Error requires zero winner, parent and next (including script labels). NULL start requires `(rc,winner) == (5,0)` even when a nonzero observation parent retains a table. `value` and `name` are required only on their respective kinds and forbidden on the others. |
| `read.schema`, `read.instance`, `read.opaque` | Status, requested generation/name fields, winner/parent, before/after always required; success iff winner, otherwise ENOTFOUND and zero parent. Query storage is unchanged and bound to its preceding owner; schema hash remains native observed data. |
| `read.null` | Parent/target, before/after, all three statuses/winners required. Each native NULL read requires ENOTFOUND and zero winner. No generic `rc`, JSON, or selection-only fields. |
| `read.first-sibling` | Winner required, independently derived from the preceding sibling component; no `rc` or JSON. |
| `read.equal` | `rc`, both operand generations, options required for either outcome. No snapshot payload, selection links or JSON. |
| `public.result` | `rc == 0`: string `json` required. `rc != 0`: `json` remains optional because a failed print may retain partial output. All selection/snapshot/operand fields forbidden. |
| `read.compare` | Operation/request and live left/right generations/options required. Instrumented callback observation, not a result required on the untouched peer. |
| `allocation.address-reuse` | Operation/request plus old/new generations required; old generation dead and new generation later in retained history. No snapshot or `rc`. |
| `boundary.tombstoned-handle` | Operation/request, requested handle, its retained dead generation, and `current: unavailable` required; no snapshot or success fields. |
| `--abi` | Unchanged separate seven-field ABI assertion in the checker; no semantic request payload. |

The two named regressions are `TestNativeG2SubstitutedNullStart` and
`TestNativeG2RequiredSuccessPayload`, backed by live requests
`read/read-request-binding.calls` and `read/read-success-payload.calls`.
Both fail against the validator and rebuilt drivers from `703b425`: the former
accepts the wrong successful request, and the latter accepts missing JSON on both
peers. `TestNativeG2SelectionArguments` covers every selection kind with omitted
and explicit parent/value/name arguments; `TestNativeG2RawRequestArguments`
separately binds whitespace in JSON, XML and YANG parser payloads. Outcome unit
controls preserve failed-print optionality and reject unrelated result fields.

The generic control now applies every perturbation to identical peers and checks
the validation-only lane before comparison. Its independent `contract_defect`
inventory requires rejection for required-field deletion, unknown additions,
request/operand/option/status/link substitutions and every wrong type. It does
not infer optionality from the validator under test. Each executed argument of
each request line, including command tokens, is also substituted against both
real native peers; validation must reject without using projection inequality.
`check.py` runs this request control on every paired replay in its command
inventory, including the two named cases. Unexecuted suffixes after explicit
native stop boundaries and preparation comments are recorded exclusions.

There is an essential limit to a structural validator: changing well-formed
native observed data (for example a terminal value, diagnostic text or printed
JSON) is distinguishable by the independent native outcome, not by comparing two
identical alterations. Deleting an explicitly optional diagnostic or failed-print
payload is also valid. The field control reports these as `native_outcome_fields`
and retains their independent projection checks; it never counts equal altered
peers as rejection evidence. This boundary is separate from required-by-outcome
fields and request bindings, which must fail validation on each peer alone.

Self-contained sensitivity controls remove the entire request-binding family or
relax successful JSON back to optional. The named Go regressions and the generic
request/outcome controls must fail for the corresponding defect; a compile/import
failure cannot count as sensitivity evidence.

Changed native functions are driver-only `emit`, `bytes_value` / `bytes_or_null`,
and command argument/result observation in `main`. Selection value/name fields
and G1 opaque-name arguments use the same byte-exact hex representation. The Go
validator transport carries `script_hex`; Python uses surrogate escape only to
split the original bytes without replacing invalid UTF-8. `TestNativeG2OpaqueByteNames`
remains a positive control, and `TestNativeG2OpaqueByteArguments` independently
rejects substitutions of distinct invalid UTF-8 request bytes. The actual library functions remain pinned:
`lyd_find_sibling_val`, `lyd_find_sibling_first`,
`lyd_find_sibling_opaq_next`, `lyd_compare_single`, `lyd_print_mem`.
No native mutation algorithm, production Go path, #257 journal operation, cache,
ownership rule, budget, public API, dependency, policy file or golden is changed.
Request emission uses the existing 1024-byte input cap and existing process
watchdog; one request array is replaced per operation, and record copies are
bounded by that line. Validation scans request bytes once per record before its
existing shape/history passes. Parts 2–5 remain excluded.

Ordinary work is checked against the specified main base `a10a82a` with the
unchanged duplicate-heavy, reverse-insertion `TestNativeOrdinaryWorkBaseline`,
with and without the journal. The twelve `(visits, charges, allocations, bytes)`
tuples are the same as the table above; no production work path changed.
Current run commands/statuses are reported with the review request, separately
from the historical runs above. No new manifest fixture IDs; all new cases are
live native requests, with no golden generation or edits.

The command inventory is pinned independently against the driver's command
branches by the checker unit test. Shared completion and the closed snapshot-kind
inventory also reject renamed/extra intermediate records and incomplete traces
that still contain their result rows. `TestNativeG2FailedResultLinks` covers
schema, instance, opaque and general selection failures; the non-NULL G1 misses
ensure its disabled-parent-guard counterfactual reaches that guard.
The evidence-work control counts executed validator lines on duplicate-heavy,
reverse-order setup followed by 4/16 prints, requires a fixed per-field allowance
and at most 5% growth per emitted field, and is run unchanged with main's validator.
Observer-only temporary retirement records with no counterpart on the untouched
build remain in the documented lifetime-history exclusion; their local closed
shapes and types are still required.

`TestNativeG2TombstoneRequestBinding` supplies two independently retired handles
and coherently replaces both handle and generation in the terminal boundary.
Each native peer must reject that boundary unless the retired handle is actually
an input to the executing request. Live-input checks and this terminal check use
one shared input inventory, including lazy insertion and optional free targets.
Its disabled-binding sensitivity control must fail after valid native replays.
The terminal control also supplies two retired inputs to `instance`: it rejects
the second input being reported instead of the first failing handle check.

Request typing is independent of the trace's echoed bytes. Minimum argument
counts cover every command; unsigned fields, handle ranges, historical reuse
handles and the native token widths must be representable without a partial
scan or truncation. These are private replay-protocol preconditions, not changes
to a libyang API. Nullability is explicit: constructor parents and duplicate
parents may be NULL, `instance` / `opaq-find` starts may be NULL, both equality
operands may be NULL, and general selections allow NULL start and observation
parent. General selection targets, including the opaque observation anchor,
remain mandatory. All other input handles are mandatory. Constructing and
aliasing commands require a vacant output slot; `rewind` and `validate` refresh
an existing live handle. Every new or refreshed binding, including intermediate
snapshots, must belong to the executing request's output or lazy insert/remove
handle. A terminal boundary cannot retain a separate result from its unfinished
command.

`TestNativeG2MandatoryInputs` coherently edits both the request echo and selection
target generation to NULL, or edits print/unlink request inputs to NULL, on both
peers. Both actual native drivers reject these malformed programs with exit 4.
The generic control includes zero substitutions and independently forges the
matching request echoes for mandatory inputs; equal forged echoes are not proof
of valid arguments. `TestNativeG2OutputSlotBindings` coherently changes output
bindings, labels and retained history to replace a still-occupied slot;
`TestNativeG2UnrequestedBindings` adds a fully formed alias on a read-only command.
Their disabled-precondition counterfactuals must fail the named regressions.

Input-handle nullability is separate from schema-argument validity.
`lyd_find_sibling_val` checks its schema before NULL-start handling.
`TestNativeG2NullSchemaPreconditions` uses live opaque targets with NULL and
non-NULL starts in schema/value reads: native EINVAL (3), rather than ENOTFOUND
(5), is required and preserved. No typed value is prepared on this path.


## Driver input-kind audit (G2 part 1)

Every input handle is checked for a live allocation before a kind-specific
layout is read. Wrong kinds exit with status 4 before native calls, output
bindings or reuse preparation. `TestNativeDriverNodeKinds` replays each
`cases/input/*.calls` prefix and full request in both builds and both observer
modes, requiring identical prefix evidence and exit 4 for the final line.

| Command / argument | Required kind |
| --- | --- |
| `term`, `list`: parent | NULL or compiled inner |
| `opaque`, `opaque-invalid-xml`: parent | NULL, compiled inner or opaque |
| `dup`, `dup-to-context`: destination parent | NULL, compiled inner or opaque |
| `attach`: parent; `child`: source parent | Compiled inner or opaque |
| `record`, `record-as`, `schema`, `null-reads`: owner | Compiled inner |
| Every `read-*`: explicit queried parent | NULL or compiled inner |
| `frontier`: owner / children | Compiled container / schema-backed nodes |
| `schema`, `null-reads`: target | Schema-backed node |
| `change`: target | Compiled terminal |
| `before`: inserted node | Opaque or compiled list/leaf-list; native checks user ordering and schema compatibility |
| `free`, `free-root`: optional reuse target; `# reuse-free`: selected self/parent/child | Compiled inner or terminal |
| `term`, synthetic `insert`: explicit reuse target | Retained terminal allocation; kind saved before free |

Inferred parents on sibling reads are checked before reading an inner table;
opaque parents have no such table. Constructor output handles, duplication
sources, sibling starts/targets, comparison operands, record payload/hash-source
nodes and the remaining unlink/hash/free/validation/printing commands accept
all native node kinds. Their native semantics, constructor-name checks and
schema/context compatibility errors remain native responsibilities. NULL schema
read targets still reach the native precondition diagnostics. Native callbacks,
algorithms, allocation ownership, retirement history, production journals and
budgets are unchanged. Kind checks use fixed handle lookup and schema bits;
they allocate no memory and add no traversals.

Comparison selection is shared by all Go tests (`nativeComparisonDriver`) and
Python entry points (`drivers.comparison_driver`). A nonempty explicit
comparison setting wins; otherwise the resolver selects `driver-unmodified`
beside the instrumented executable. With neither setting it returns no path so
the caller can skip. A configured missing executable fails normally. CLI
arguments precede environment settings. The Go fallback command regression runs
`go test -tags oracle ./data -run '^TestNativeComparisonDriverFallbackCommand$' -count=1 -v`
with only `YANG_NATIVE_REGISTRATION_DRIVER`, for unset and empty comparison
settings, and requires both peers' live read evidence through the Python field inventory's replay entry.

## Custom schema argument and evidence contracts

Custom inline `context` schemas remain supported. The bounded `list ID PARENT
NAME VALUE` protocol represents zero or one key. For a keyless list, VALUE is a
legacy ignored placeholder and the native call receives no variadic arguments.
For a one-key list, VALUE is the key (`~` means the empty string). Larger key
counts, missing/non-list schema nodes, extra tokens, and truncated name/value
tokens exit 4 before output preparation or native construction. The compiled
schema lookup follows `_lyd_new_list_node` input dispatch; checking the first
key and its immediate successor suffices to reject every larger key count.

The schema-dependent native-call inventory is:

| Calls / commands | Argument representation and dispatch |
| --- | --- |
| `lyd_new_list` / `list` | The only variadic call; compiled key flags select exactly zero or one string arguments, otherwise exit 4. |
| `lyd_new_inner` / `root`, bootstrap | Fixed arguments; native lookup checks container/RPC/action/notification kind. Bootstrap uses the fixed initial module. |
| `lyd_new_term`, `lyd_change_term` / `term`, `change`, bootstrap | Fixed textual string and native JSON/canonical options; native type plugins parse the string. Parent/terminal layouts are checked before access. No binary/LYB or any-value union is passed. |
| `lyd_new_opaq`, `lyd_new_opaq2` / opaque commands | Fixed string arguments, JSON module or XML namespace; parent layout checked. The invalid-XML request intentionally supplies invalid UTF-8 as text. |
| `lyd_find_sibling_val` / schema, NULL, read-schema/value | Fixed textual value/predicate or NULL; native schema kind selects schema-only, leaf-list value, or list-predicate parsing. No key varargs. NULL-schema diagnostics remain native results. |
| `lyd_find_sibling_schema`, `lyd_find_sibling_first`, `lyd_find_sibling_opaq_next`, `lyd_compare_single` | Fixed schema/node pointers or opaque name; request-bound handles and native kind dispatch. Comparisons preserve operand order and options. |
| `lyd_dup_single`, `lyd_dup_single_to_ctx` / dup, lazy insert/remove | Fixed node/parent/options; native recursion owns key copying and context/representation checks. |
| `lyd_parse_data_mem`, `lys_parse_mem`, `lyd_validate_all`, `lyd_print_mem` | Fixed format and textual JSON/XML/YANG input; native parsers own variable schema/value shape. |
| Child, link/unlink, free, first-sibling, hash/table controls and observers | Fixed pointers/counts, checked handle liveness and layout; generic hash records always contain one node pointer. No schema-sized argument vector. |

Python layout validation (`protocol.node_fields`, `identity.validate`, and the
checker's `require_inner_fields`) uses recorded node-type masks. Duplication
ancestor matching and key aliases use compiled schema identity, including the
full path/context, rather than names. Bootstrap selection uses creation operation,
inner kind and parentlessness. The Go evidence consumers invoke this same closed
contract and preserve the complete schema descriptors; they have no separate
name-based kind dispatch. Ancestor-reuse controls likewise select inner kinds.
Names remain semantic descriptor data and explicit expected results of fixed
request cases (parser child order, default `def`, expected winner substitutions),
never a layout or schema-equivalence shortcut. Metadata `lyds_tree` is a native
metadata identifier, not a schema name.

`cases/custom/reused-names.calls` reuses all 21 built-in names as different
node kinds. `same-name-ancestors.calls` distinguishes equal-named compiled paths
in WITH_PARENTS duplication. `custom_schema_test.py` deterministically sweeps
21 names, nine kinds (including lists with 0/1/2/3 keys), three rotating nesting
depths, both modes and both builds. Every completed trace validates and compares;
unrepresentable list requests must exit 4 with exactly the setup trace. Go
regressions independently exercise top-level and nested key counts and full
evidence validation. `g2_mutants.py` restores both reported defects and requires
those Go regressions to fail, without treating compilation failure as evidence.

These changes affect only request admission and test evidence. They add no Go
production mutation, journal operation, budget charge, native algorithm, or
exported API. The admission check adds one existing native schema lookup and a
constant two-key inspection, bounded by the existing input/context caps. The
ordinary duplicate-heavy/reverse-order counted-work regression is also run on
the pinned main baseline and the worktree. Non-NULL typed selection, embedded
any payload lifetime, generic foreign-context equivalence and broader G2
comparison modeling remain outside part 1; the sweep uses empty any payloads
and schema-only selection.

## Request admission audit (G2 part 1, PR #352)

This inventory supersedes the earlier input-kind audit where it delegated caller
preconditions to native diagnostics. It covers every libyang function called
by `driver.c`, including observer accessors and synthetic table controls. The
reference is the pinned v5.8.6 tree, specifically the Doxygen contracts beside
these declarations and their implementations (inspected with `scripts/lyfn`).
`TD` means `src/tree_data.h` / `src/tree_data.c`; `NEW` is
`src/tree_data_new.c`; `COMMON` is `src/tree_data_common.c`; `HASH` is
`src/tree_data_hash.c`; `HT` means `src/hash_table.h` / `src/hash_table.c`;
`SC` means `src/tree_schema.h` / `src/tree_schema.c`. These are paths in
`.cache/libyang`, at commit `47351e59e2965e350f9d4098f15ecbe6b3850f6f`.

Every script handle is resolved to a live generation before dereference. Every
output slot must be empty or dead before construction. New guards run before
output preparation, allocator reuse, native calls, or synthetic link writes;
refused requests exit 4 with exactly their completed prefix evidence. Invalid
YANG/JSON/XML text, unknown constructor names, malformed typed values and list
predicate text remain native parsing/validation results: the caller supplies a
valid textual representation, not a promise that the content satisfies a type.
The documented `lyd_find_sibling_val` NULL-schema precondition is now checked
before both its NULL-start and non-NULL-start paths.

The comparison header explicitly supports different contexts. The source's
`lyd_compare_schema_parents_equal` nevertheless dereferences both schemas when
both foreign nodes are opaque. This driver conservatively admits foreign
comparisons only for schema-backed trees. Same-context opaque/schema operands,
NULL comparisons and supported foreign schema operands remain admitted. This is
input validation in a test driver, not a change to the native comparison API.
Nonempty any payload comparison remains outside part 1 and is refused before
entry, in both operand orders, including indirect instance lookup. Empty any
nodes remain supported. The source's asymmetric any-value pointer test is not
used as an input validator.

| Function | Caller requirement (docs and source) | Driver check / fixed argument; source |
| --- | --- | --- |
| `ly_ctx_new` | Non-NULL output; search directory/flags valid | Address of context slot, `ly_yang_module_dir()`, fixed `LY_CTX_NO_YANGLIBRARY`; `src/context.c` |
| `ly_yang_module_dir` | No arguments | Fixed installed module directory; `src/parser_common.c` |
| `lys_parse_mem` | Live context, NUL-terminated schema text, supported format, module output | Retained context; bounded text or fixed module; `LYS_IN_YANG`, output address; `src/tree_schema.c` |
| `ly_log_options` | Supported log option bits | Fixed `LY_LOSTORE | LY_LOLOG`; `src/log.c` |
| `ly_set_log_clb` | Callback has native signature and lives while installed | Static `logger`; `src/log.c` |
| `ly_err_first` | Live context for the calling thread; cannot re-enter while the context-data write lock is held | Retained contexts only; unrelated table-allocation hooks during context setup return before snapshot accessors; `src/log.c`, `src/ly_common.c` |
| `ly_err_clean` | Live mutable context; error item belongs to it or NULL | Same registry, fixed NULL (all errors); `src/log.c` |
| `ly_ctx_get_module_iter` | Live context, initialized non-NULL index | Current retained context; local `uint32_t index=0`; `src/context.c` |
| `lyd_new_inner` | Parent or module, name; output when parent is NULL | Bootstrap checks parse success; `root` refuses a NULL current module after failed schema loading, before output/reuse; bounded name and output address; TD/NEW |
| `lyd_new_inner` | Inner schema dispatch (container/RPC/action/notification) | Native fixed-argument lookup reports unknown/wrong-kind names; no schema-sized input; NEW |
| `lyd_new_term` | Parent/module contexts equal; parent has inner layout | `require_kind` before reading parent's module; module always taken from parent or current module; NEW `_lyd_new_term` |
| `lyd_new_term` | Value is textual JSON or canonical; STORE_ONLY and CANON cannot combine | Bounded string, native textual format dispatch; reject both bits before output/reuse; NEW `lyd_new_val_get_format`, `_lyd_new_term` |
| `lyd_new_term` | Parent or module, name, output for top-level construction | Non-NULL current module for a top-level request (checked after failed schema loading), or retained parent module; fixed/bounded name and output address; native terminal lookup/type parsing; NEW |
| `lyd_new_list` | Parent/module contexts equal and inner parent | `require_kind`, module from parent; NEW |
| `lyd_new_list` | Exactly one value argument per schema key; textual value format | Existing compiled lookup admits 0/1 keys, passes exactly that count, options 0; NEW `_lyd_new_list_node` / key va_arg loop |
| `lyd_new_list` | List schema exists; parent or module, name and output | Non-NULL current module or retained parent module before schema lookup; existing list lookup/kind check before output; NEW |
| `lyd_new_opaq` | Parent inner or opaque, or context; output if no parent | `require_parent`; context from parent or retained current context; output address; NEW |
| `lyd_new_opaq` | Parent/context equal; JSON name/module/value strings; prefix absent or equals module | Context derived from parent, bounded text, fixed module `m`, NULL prefix; NEW |
| `lyd_new_opaq2` | Parent inner or opaque, or context; output if no parent | `require_parent`; context derived from parent/current context, output address; NEW |
| `lyd_new_opaq2` | Parent/context equal; XML namespace/value text | Fixed namespace, NULL prefix, deliberately malformed UTF-8 text (native result), no binary/raw union; NEW |
| `lyd_change_term` | Non-NULL schema-backed leaf or leaf-list | `require_kind(..., LYD_NODE_TERM)`; TD/NEW |
| `lyd_change_term` | NUL-terminated JSON textual value or NULL | Bounded value token; native type validation; NEW |
| `lyd_parse_data_mem` | Live context, NUL-terminated input, supported format/options, output | Retained context, bounded JSON/XML remainder, fixed parse flags, output slot checked; `src/parser_data.c` |
| `lyd_dup_single` | Live source; parent inner/opaque or NULL; same top context | Live handles, `require_parent`, `duplicate_inputs` checks parent/source contexts; TD |
| `lyd_dup_single` | Without WITH_PARENTS, supplied parent matches source schema's data parent | `duplicate_inputs` compares compiled data-parent identity (opaque insertion supported); TD `lyd_dup` / `lyd_dup_r` |
| `lyd_dup_single` | WITH_PARENTS supplied parent matches an ancestor, unless source is top-level; copied parents link through compatible data ancestry | Bounded ancestor walk, complete compiled matching, and each copied-to-copied or copied-to-supplied parent link, matching native top-level parent short circuit; TD `lyd_dup_get_local_parent` |
| `lyd_dup_single_to_ctx` | Source/destination live; destination parent belongs to destination context | Retained current context; live source/parent; `duplicate_inputs`; TD |
| `lyd_dup_single_to_ctx` | Every mapped schema exists and has the source node kind and list key names/order/count | `duplicate_schema` follows `lyd_find_schema_ctx` relative to the actual supplied compiled parent; otherwise it resolves the full data ancestry. `duplicate_tree` carries each mapped parent through recursive children and shallow list keys; TD |
| `lyd_dup_single_to_ctx` | Destination-relative child schema or WITH_PARENTS ancestor is compatible | Direct lookup uses the supplied parent, even when the original source path is absent or incompatible. WITH_PARENTS follows native complete compiled-ancestor matching, then checks every copied ancestor and the mapped local parent. Missing/wrong-kind mappings exit 4 before entry; TD |
| `lyd_dup_single`, `lyd_dup_single_to_ctx` | Each copied list supplies its compiled keys in the initial data positions | `duplicate_tree` checks only the required key prefix before shallow/recursive copies and ancestor creation, sharing the 4096-visit cap; TD `lyd_dup_r`, HASH `lyd_hash` |
| `lyd_dup_single`, `lyd_dup_single_to_ctx` | A source key with a local parent returns an existing key instead of entering recursive duplication | `duplicate_key` requires a list parent, a mapped key of the same kind and complete compiled ancestry, and the key in the existing destination prefix or the original prefix copied into a new list ancestor; TD `lyd_dup`, `lyd_find_sibling_schema` |
| `lyd_dup_single_to_ctx` | Foreign opaque ancestor matching cannot call schema-parent comparator with NULL schemas | Reject both-opaque foreign ancestor pair before call; TD `lyd_dup_get_local_parent` |
| `lyd_unlink_tree` | Cannot unlink an attached list key | `unlink_inputs`, before native mutation; TD `lyd_unlink_check` |
| `lyd_unlink_siblings` | Cannot unlink any attached list key in the suffix | Bounded complete suffix check before first mutation; TD `lyd_unlink_check` |
| `lyd_insert_child` | Non-NULL inner/opaque parent, live node | `require_parent` / `require_handle`; TD |
| `lyd_insert_child` | Matching contexts, schema parent, and legal unlink | `attachment_inputs` checks every node native bulk insertion would move; compiled parent identity and attached-key refusal; TD `lyd_insert_check_schema`, `lyd_move_nodes` |
| `lyd_insert_child` | Insertion preserves an acyclic tree | Bounded destination ancestry walk for each moved sibling; TD link insertion assumes a tree |
| `lyd_insert_before` | Distinct non-NULL nodes, same context | `before_inputs`, including alias equality; TD |
| `lyd_insert_before` | Inserted schema node is user-ordered list/leaf-list, same schema as schema-backed sibling | `before_inputs` kind/flag/identity checks; opaque nodes remain allowed by source; TD |
| `lyd_insert_before` | Destination cannot be below inserted node; actual compiled parent has the inserted node's data schema ancestry | `acyclic_destination` and `before_inputs` before unlink/relink, including an opaque anchor under a compiled parent; TD |
| `lyd_find_sibling_first` | Non-NULL target; siblings may be NULL | Mandatory live target; NULL start admitted; TD |
| `lyd_find_sibling_first` | Every comparison reached has supported context/schema/any representation | `instance_inputs` checks actual first-sibling frontier and retained live occurrences in its native table, plus target; `instance`, `read-instance`; TD |
| `lyd_find_sibling_first` | NULL start returns before comparisons | Guard returns immediately for NULL start; also fixed NULL start in `null-reads`; TD |
| `lyd_find_sibling_val` | Non-NULL data schema (not choice/case) | `schema_read_inputs` on read-schema/value, schema-backed targets on schema/null-reads; all data handles have data schema types; TD |
| `lyd_find_sibling_val` | Textual leaf-list value or list predicates, or NULL for schema-only lookup | Bounded string or NULL, length 0 requests strlen, native JSON type/predicate parsing; TD |
| `lyd_find_sibling_val` | Native linear schema search assumes inner parent layout | `schema_read_inputs` refuses a non-NULL start under an opaque parent; schema command derives start from checked inner owner; TD/COMMON |
| `lyd_find_sibling_schema` | Non-NULL schema; NULL siblings allowed | `null-reads` supplies checked target schema and NULL start; internal duplication guards preserve schema layout; COMMON |
| `lyd_find_sibling_opaq_next` | Non-NULL name; valid opaque-at-end sibling list | Fixed/bounded NUL-terminated name; `opaque_read_inputs` follows native start dispatch and checks every node visited before a match is opaque, including synthetic mixed runs; TD |
| `lyd_compare_single` | NULL operands short circuit | Explicit nullable handles; `comparison_inputs` preserves this short circuit; TD |
| `lyd_compare_single` | Foreign comparison path requires schemas where it dereferences parent schemas | `comparison_inputs` rejects foreign opaque trees, including descendants; TD `lyd_compare_single_schema`, `lyd_compare_schema_parents_equal` |
| `lyd_compare_single` | Any payload representation compatible before string/child access | Part-1 admission requires empty any nodes in compared trees, both directions; TD `lyd_compare_single_data` |
| `lyd_insert_hash` | Live node with valid parent links/layout; opaque/root/any parent may short circuit | Live handle; constructors/link guards and frontier admission preserve layouts; HASH |
| `lyd_unlink_hash` | Live node with valid parent links; table records remain pointer-sized | Same invariant, and no handles into embedded any payloads; HASH |
| `lyd_free_tree` | No attached list key | `unlink_inputs` also on free without reuse; `src/tree_data_free.c` |
| `lyd_free_tree` | Optional allocator target is actually in freed subtree and supported layout | `free_reuse_input` bounded target-ancestry check and inner/terminal kind; `src/tree_data_free.c` |
| `lyd_free_all` | Live tree with acyclic parents and sibling component | Live handles and link admission; native walks to root; `src/tree_data_free.c` |
| `lyd_free_all` | Optional allocator target belongs to freed root/sibling component | `free_reuse_input(..., all)` compares first root siblings before arming reuse; `src/tree_data_free.c` |
| `lyd_validate_all` | Non-NULL tree pointer; data and supplied context equal | Live handle, address of slot; current-context equality before validation/reuse; `src/parser_data.h`, `src/validation.c` |
| `lyd_validate_all` | Standard data tree, fixed supported validation flags | Native parser/constructors establish data layout; fixed PRESENT; native validates content; `src/validation.c` |
| `lyd_print_mem` | Valid output address, live tree and supported data format/flags | Local NULL output buffer/address, live handle, fixed JSON/SHRINK; `src/printer_data.c` |
| `lyd_child` | Live node or NULL; kind controls child layout | Native accessor after handle check; arbitrary layout accesses use `node_kind`/`require_parent`; TD inline accessor |
| `lyd_parent` | Live node or NULL | Checked handles or bounded walks of live native storage; TD inline accessor |
| `lyd_first_sibling` | Live node/NULL with consistent prev/next links | Live handles, link admission, existing retirement boundaries before dangling traversal; TD |
| `lyd_get_value` | Live terminal/opaque node; native value storage initialized | Observer calls only after terminal kind and native initialization hooks; TD inline accessor |
| `lysc_is_key` | Schema may be NULL, otherwise live compiled schema | Retained contexts and schema-backed native allocations; SC inline accessor |
| `lysc_data_parent` | Schema may be NULL, otherwise live compiled schema | Retained schemas in duplication and attachment admission; SC inline accessor |
| `lysc_node_child` | Live compiled schema of a supported kind | Looked-up list/mapped list in key guards; `src/tree_schema_common.c` |
| `lys_find_child` | Context/parent/module, name, exactly one of module or module-name | Retained context/schema; list uses module only, duplication module-name only; bounded strings; SC |
| `lyht_new` | Power-of-two capacity (source also accepts 0), nonzero record size, callback, resize 0/1 | Capacity/mode rejected before freeing old table; fixed pointer record size and captured native callback; HT |
| `lyht_free` | Live table; optional free callback compatible with records | Existing generic table, fixed NULL callback; HT |
| `lyht_insert` | Live table, pointer to correctly sized record | Generic/children tables carry exactly one node pointer; live payload and non-NULL schema checks on insert/record/record-as; HT/HASH callback |
| `lyht_insert_no_check` | Same record representation even when duplicate checking is disabled | Same admission as checked insertion; synthetic retained schema/context mismatches remain intentional; HT |
| `lyht_remove` | Live table, pointer-sized record and matching hash token | Mandatory generic table; live schema payload (or fixed native duplicate); bounded unsigned hash; HT |
| `lyht_find_next` | Live table, previous pointer record and hash, compatible callback operands | Mandatory generic table/live schema handle; `next_inputs` requires a previous pointer/hash occurrence and checks retained comparison operands before call; finite 1024-step control; HT/HASH |
| `lyht_get_rec` | Record storage, actual record size, in-range slot | Existing bounded snapshot/chain walks check slot bounds; HT internal accessor |
| `lyht_hash_multi` | Valid byte span/length, final NULL terminator call | Native schema name/module strlen spans, initial 0 and final NULL/0; HT |

`record` and `record-as` deliberately allow schema-backed nodes from a different
context or parent: modification callbacks compare pointers only. Their later
lookup comparisons are checked at read admission. Opaque record payloads are
refused even for no-check insertion, because the captured callback dereferences
its search operand schema. Hash-source handles in `record-as` may be opaque;
only their numeric hash is used. Generic `insert`/`remove` and `find-next-loop`
receive the same schema protection. `frontier` additionally checks four distinct resolved
schema nodes (different handles may alias one allocation), common context, no cycles or detached sibling suffixes, and that
no existing child is abandoned. Its deliberately synthetic schema placement
remains outside public data-tree compatibility claims.

The new walks allocate nothing, have the existing 4096-node traversal limit,
and scan at most the existing LIMIT occurrence history. Production Go paths,
journals, budgets, native algorithms and exported API are unchanged. Ordinary
counted work is checked against main with the unchanged
`TestNativeOrdinaryWorkBaseline` (reverse insertion and duplicate-heavy input).

`TestNativeDriverPreconditions` has a named live request for every added
requirement in `cases/preconditions/`, including the exact foreign-opaque
example, reversed operands, indirect reads, record payloads, destination
layouts, link cycles, list-key restrictions, format options and allocator
ownership. Each compares prefix and rejected evidence in both modes/builds.
`TestNativeDriverForeignSchemaReads` covers the supported foreign-schema linear
and table paths in both directions. The evidence validator now follows native
cross-context schema matching on those paths, retaining full same-context
schema identity checks. `custom_schema_test.py` adds three contexts and an
independent expected-admission matrix for all multi-handle commands, plus
optional free/reuse operands and positive controls. Every accepted trace is
fully validated and compared; every refusal must equal its setup trace.

Non-NULL typed comparison modeling, embedded any payload ownership, and general
G2 normalization beyond these request admission paths remain excluded. No
manifest fixtures or goldens are added: these are named live-oracle requests.

The three-context verbose sweep also exposed an observer precondition: native
`ly_ctx_data_add` can allocate a private hash table while holding
`ly_ctx_data_rwlock` for writing. Taking a snapshot there calls `ly_err_first`,
which tries to acquire that lock again. `nr_event` defers unrelated allocation snapshots while `context` /
`context-keyless` construct and parse a new context; these callbacks still clear
reused retirement addresses. Allocation snapshots during data operations remain
visible, including unrelated native tables. All data-table events, diagnostics
and completed command evidence remain checked. `TestNativeDriverContextSnapshots` runs the valid
three-context script in both builds/modes; the named `unobserved-context-table`
mutant restores the re-entry and must fail this test. Native library code is
unchanged.

The deterministic admission matrix covers 3 contexts and 20 commands with 792
accepted and 3,338 refused cases (8,520 native process runs including setup
prefixes). The Go sweep regression pins those counts and zero skips. All 62
named refusal regressions fail on `1b41fab618c3fb6418acdc5f2df2c6f8683e4424`
in both builds and modes with the same entry probe (248 rejecting subtests), with successful setup
prefixes. For the two opaque-suffix probes, `g2_mutants.py` reads the
original setup from `c6e8f97` when testing the historical driver. It checks
that each final request is unchanged. The current driver uses the mixed
frontier because G07 now refuses the original setup.

Main `a10a82a567a1fc79cb8c01e3479522be4afef932` (verified from the remote) and
this worktree both passed `TestNativeOrdinaryWorkBaseline`. Each entry is
`(visits, charges, allocations, bytes)`; all twelve tuples are identical:

| Children | Without journal, main = head | With journal, main = head |
| --- | --- | --- |
| 0 | (1, 0, 16, 2248) | (1, 11, 36, 12384) |
| 1 | (8, 17, 37, 4152) | (8, 42, 58, 18256) |
| 2 | (38, 155, 65, 6392) | (38, 187, 86, 20496) |
| 3 | (53, 208, 77, 7504) | (53, 247, 98, 21624) |
| 64 | (4504, 8099, 1147, 116176) | (4504, 8649, 1186, 345128) |
| 256 | (26608, 42844, 4207, 444112) | (26608, 44994, 4256, 1425512) |

Failed inline schema parsing clears `mod` (`lys_parse` initializes its output to
NULL). `root`, top-level `term`, and top-level `list` now refuse a missing current
module before any native call or output preparation. Named `*-missing-module`
requests pin this error path; `TestNativeDriverFailedContextParent` proves that
valid construction through a retained parent module still works and preserves
the failed schema load's diagnostics.

`entry_contracts.c` provides a driver-call entry probe for `lys_find_child` in both
builds. It stops with invariant-failure status 101 if invalid arguments reach
that API; normal request admission returns 4 first. This independently proves
that the missing-module `list` request never enters native code: the former
lookup itself returned NULL, so its subsequent exit 4 otherwise hid the bad
call. The base-source sensitivity builds link the same probe and require all
62 named regressions to fail; compilation failure is not accepted as evidence.
The probe stores no state, allocates nothing, and forwards valid inputs and
results unchanged. BUILDINFO includes its digest.

`TestNativeDriverUnrelatedAllocationEvidence` pins all three native allocation
callbacks in `collision-build` (the unmodified library has no internal hooks).
The `dropped-unrelated-allocation` mutant restores the overly broad omission and
must fail this regression. Context setup is the only enabled path that creates
contexts; bootstrap construction runs before observation is enabled. The
instrumentation and pinned library algorithms are unchanged.

The Go suite runs the full custom-schema/admission sweep once, through
`TestNativeCustomSchemaSweep`. `TestNativeObserverEvidence` selects
`check.py --suite core` for the independent core fixtures and their evidence
mutants, avoiding a duplicate 8,520-process admission sweep in the same test
invocation. No Go test is skipped. Standalone `check.py` defaults to `--suite all`
and still executes both the matrix and every core fixture afresh.


## PR #352: destination and alias input validation

This follow-up changes only input validation in the test driver. All guards run
before output preparation, reuse, native entry or synthetic link writes. A
rejection exits 4 and preserves exactly the completed prefix evidence.

| Command family | Resolved-node and destination requirements |
| --- | --- |
| `frontier parent a b c d` | The four children resolve to pairwise distinct allocations and differ from the owner. Context, cycle, complete prior-child coverage and detached-suffix guards still apply. Handle-number distinctness is insufficient. Its synthetic schema placement is intentional. |
| `attach parent node` | Resolved nodes differ; every moved sibling has matching context and the actual compiled data parent, and cannot contain the destination. Existing checks already use node pointers. |
| `before anchor node` | Resolved nodes differ. In addition to user ordering/context/schema checks, the actual destination parent must match the inserted schema ancestry even when the anchor is opaque. |
| `dup`, `dup-to-context` | Output slots are empty/dead. Source and parent may alias only where native duplication and schema ancestry permit it; there is no blanket distinctness requirement. Every schema native will copy must exist with the same kind/key layout in the destination. Direct copies resolve relative to the supplied parent; recursive copies and shallow keys resolve relative to their mapped parent. WITH_PARENTS resolves copied ancestors, validates each new parent link, and matches the supplied ancestor using complete compiled ancestry, including choice/case. A top-level source key follows native existing-key dispatch: the mapped node must be a key in the matching list ancestry, and the existing or copied parent must supply its key prefix. |
| `record`, `record-as`, generic `insert`/`remove`, allocator controls | Pointer-only records may repeat a node, including a hash-source alias. Generic insertion duplicates the fixed bootstrap terminal into no parent and does not map a request-supplied destination. Optional reuse operands identify historical storage and may alias the allocation being released. |
| Reads and `equal` | Aliases are valid subject to the existing layout, context and representation guards. Output-producing constructors and `child` require empty/dead output slots rather than different input handle numbers. |

`TestNativeDriverAdmission` runs twenty-one named live requests in `cases/admission/`
in both builds and both output modes. Each fails on the preserved fa9d6c2
binaries and requires exit 4 with unchanged prefix evidence on this patch.
The cases include both review examples, reversed source/destination kinds,
missing direct/root/ancestor schemas, recursive child and shallow list-key
mapping, relocation beside an opaque anchor, and existing-key duplication.
The key cases distinguish wrong node kind, a non-key leaf, incompatible compiled
ancestry, an opaque ancestor, and absent key prefixes in existing or copied
parents. Whole-list shallow/recursive copies and non-key copies with list
ancestors receive the same required-key-prefix validation. Copied ancestors
and the final matched parent must also have compatible compiled data ancestry;
the synthetic frontier controls exercise both links before native insertion. `custom/existing-key.calls` covers same-context and foreign-context
existing-key returns, matched and copied ancestors, both comparison orders,
and table and linear lookup paths. Go assertions pin the returned aliases,
new copied-ancestor key, both equality orders, and actual table/index presence. `custom/ignored-descendants.calls` pins
nonrecursive container/opaque copies with real ignored key children and a
destination missing those children's original schema paths. Each copy must
allocate exactly one empty data node; its four public prints must succeed.

The deterministic custom-schema sweep also covers every multi-input command
with aliased live handles. Its destination matrix crosses nine source kinds
with nine destination kinds plus a missing child, using absent original paths,
misleading original paths and deeper actual destination parents, plus matching
WITH_PARENTS destinations. Output-slot and historical reuse aliases are also
covered. Same-context
attach, before and both duplication modes check incompatible destination
ancestry. Admitted requests pass the full evidence validator and cross-build
comparison; rejected requests preserve the prefix; unexpected exit codes fail.

Native functions whose admission changes are `lyd_dup_single`,
`lyd_dup_single_to_ctx` (through `lyd_dup`, `lyd_dup_get_local_parent`,
`lyd_find_schema_ctx`, `lyd_dup_r`) and `lyd_insert_before`, plus synthetic
`frontier` link assignment. Native algorithms, production Go mutations,
journals, caches, work accounting and exported API remain unchanged. Admission
walks allocate nothing and share the existing 4096-visit cap. Key admission
walks only the key prefix, never the list payload or retained occurrence history. Embedded any
payload lifetimes, typed non-NULL comparison modeling and general G2 extensions
remain outside part 1. Live requests replace manifest fixtures here; no golden
files are created or edited.

## Input validation and output evidence controls

The shared replay helpers verify the fixed amd64 ABI and the instrumented versus
unmodified executable roles before semantic comparisons. Synthetic transport
controls use an explicitly separate entry point. An empty comparison CLI setting
uses the same sibling fallback as an empty environment setting. Completion is
checked against the caller's expected terminal operation; terminal boundaries
cannot be followed by later evidence. The remote observational boundary is the
explicit continuation exception. Sensitivity runners consume Go JSON test
events, require the selected regression to run, reject skips/setup failures and
attribute failures to the intended rejection diagnostic.

Table identity persists independently of content purity across every mutation.
The table reuse replay uses `# reuse-table-free HANDLE` and
`# reuse-table-next HANDLE` to reserve and release the actual `ly_ht` allocation
independently of node reuse. `table.address-reuse` records distinct retired/live
table identities only after their actual native pointers compare equal; no
addresses are emitted. A table-only forcing-disabled control preserves node
forcing and must fail. Reuse notices cannot borrow future births or retirements;
sibling/ancestry normalization uses iterative, visited, allowance-limited walks.

The live Go regressions for these contracts are `TestNativeValidationMessageOrigins`,
`TestNativeDiagnosticNormalizationBytes`, `TestNativeOutputAllocationFailures`,
`TestNativeParserRequestFraming`, `TestNativeInputPhysicalFraming`,
`TestNativeMerge2SafePrefix`, `TestNativeTransportProcesses`,
`TestNativeEvidenceEntryContracts` and `TestNativeLifetimeIdentityContracts`.
They exercise native request cases and corrupted-evidence controls; no corpus
goldens are created or edited.

## Terminal evidence comparison contract

The inventory below covers every early exit in `driver.c`. A successful
comparison requires the independently expected completed prefix and final record;
matching truncations or failure exits cannot satisfy it. Python `compare_control`
and Go `nativeReplayCommandEvidence` compare normalized final snapshot status,
complete diagnostics/logs (with the existing native-code-specific normalization),
handle bindings and live state, including schema ancestry, values, links, metadata,
RB state and generic/owned table storage. Cross-build generations remain local.
Only intermediate events emitted solely by instrumentation are omitted from
cross-build state equality. A last snapshot is never omitted for being a boundary.

| Exit / record | Availability and comparison |
|---|---|
| `boundary.merge2-driver-safe-prefix` | Both builds, in quiet/events/`--merge2-ub-stop` modes: full terminal snapshot before attachment. All four merge2 scripts exercise it. |
| `boundary.watchdog.find-next-cycle` | Both builds: full terminal snapshot at the bounded find-next limit; no invented native match/miss. |
| `boundary.primitive-free-slot-cap` | Both builds: full terminal snapshot before an insertion needing a free slot. |
| `boundary.tombstoned-semantic-probe` | Both builds: full terminal snapshot before a read/mutation could dereference a retained tombstone. |
| `boundary.retained-dangling-links` | Both builds: status, diagnostics/logs, bindings, live availability and retained table storage. Non-bootstrap live links/values are explicitly unavailable; comparison never reconstructs them from freed pointers. Bootstrap live state is still compared. |
| `boundary.new-null` | Both builds on native allocation failure: full terminal snapshot, process exit 5. The success-control comparator rejects exit 5; no deterministic allocation failure is claimed as a live native result. Projection still covers this snapshot. |
| `boundary.tombstoned-handle` | Both builds: identity-only refusal, without a new snapshot. Validate request, first refused handle, retired generation and availability against the preceding completed snapshot. Added status/diagnostics/nodes are malformed and rejected. |
| `boundary.remote-last-corrupting-primitive` | Instrumented callback only: `--remote-stop` terminates; `--remote-watchdog` continues to a completed rewind. The untouched build emits no such callback record. A terminal remote-stop cannot satisfy a cross-build control; the intermediate callback is excluded only when both replays complete. |
| `boundary.merge2-before-uninitialized-continuation`, `boundary.merge2-exhausted-forward-iterator`, `boundary.merge2-successor-schema-precondition` | Instrumented callbacks only, historically selected by `--merge2-ub-stop`. The shared driver safe-prefix guard stops these inputs before native attachment, so these are not shared terminal controls. Unexpected occurrences fail expected-stop comparison. |
| `boundary.watchdog` / alarm (124) | Both builds: async-signal-safe failure marker only, without a snapshot/request/operation. Always rejected as incomplete evidence, including when both peers match. No unsafe snapshot collection in the signal handler. |
| Table traversal exits 94/95, discovery/RB/parent traversal exit 97 | Both builds: nonzero failure without a terminal snapshot; never accepted as a successful replay or a native verdict. |
| Setup 2/3, request admission 4, input I/O 6, observer allocation/identity/occurrence/size/retirement/context/schema limits 90–93/96/98, signal setup 99, reuse setup/cleanup 100 | Failure exits, generally without a terminal snapshot; compare process status and reject incomplete schedules. Constructor-rejection controls at exit 4 compare their explicit bootstrap snapshot and nonempty log. |
| Normal EOF | Must complete the entire requested schedule, including all required read/public results. Pending reuse state fails with 100. |

`terminal_evidence_test.py` and `TestNativeTerminalSnapshotEvidence` replay both
native builds, retain accepted controls, and change only the terminal rc,
one diagnostic or one available live value, on each peer independently. The
retained-links value probe changes an available bootstrap value. The same
projection covers allocation-failure snapshots without broadening the accepted
exit-status contract. No native function, mutation, journal or production work
budget changes in this comparison fix.

Round 10 extends table lifetime and storage checks to boundary snapshots in both
consumers. It adds no native mutation or production code. The comparison driver
resolver already supports an explicit path in another directory. CLI and Go
fallback probes now copy both configured executables into temporary sibling
paths before clearing the explicit comparison setting.

The completed-command check inventory is:

| Check | Terminal boundary decision |
|---|---|
| Request/result ordering, matching result status, advancing completed operation | Keep completion-only: a refused request has no completed result. Boundary admission independently checks the request and expected stop. |
| Required snapshot nodes | Keep the existing closed protocol dispatch: every snapshot boundary requires nodes. Tombstoned-handle and asynchronous watchdog records cannot contain a table snapshot. |
| Input liveness, historical reuse input, returned output binding, returned allocation incarnation, rewind result | Keep completion-only: a terminal refusal may be caused by a dead input and returns no output. Common binding retention, revision and permitted-output checks still apply to snapshots. |
| Live link and RB reference liveness | Keep completion-only: stopped native mutations can expose retained foreign links or partially changed native state. All available references still require registered generations; unsafe links remain explicitly unavailable. |
| Retired table referenced as live storage | Keep the existing distinction: intermediate and boundary evidence can expose retired storage. A completed command cannot claim it as current storage. Registry retirement remains irreversible. |
| Generic table ownership | Bind the top-level generic table at boundaries too. Retained registry storage is not itself a generic owner. |
| Owned and generic table lifetime | Enforce at every snapshot boundary. A surviving accessible owner keeps its table identity. `new-null` may destroy the old generic table. Unsafe destruction retains registry evidence without dereferencing unavailable owners. |
| Stable read storage | Enforce at read boundaries too, and at shared stops before mutation. Keep layout, occurrence IDs and table IDs equal to the completed snapshot. |
| Registry allocation continuity | Refuse new table identities at shared stops before mutation, bounded read stops, destruction and constructor failure. Compare the dense registry count with the completed checkpoint, so intermediate events cannot launder a replacement. Destruction may retire existing entries. Callback boundaries inside native mutations retain lifetime checks while allowing legitimate allocation and storage changes. |
| Completed checkpoint update | Keep completion-only: a boundary does not complete its request. Its available snapshot remains in the comparison projection. |

`TestNativeTerminalTableContinuity` and the Python terminal controls retire a
table, preserve its storage, and substitute fresh table and occurrence IDs on
one peer. Live controls cover every shared snapshot stop, in both native roles.
Synthetic controls cover constructor failure and the three historical merge2
callback boundaries, which the shared guard now makes unreachable. The remote
callback uses actual instrumented evidence; it does not claim an untouched
callback counterpart. Identity-only tombstoned-handle and asynchronous watchdog
records retain their existing closed-layout rejection tests.

`TestNativeComparisonDriverSeparateDirectories` copies the configured binaries
into different directories and runs the CLI and Go fallback regressions. Both
probes must complete with real native roles. No original sibling is available.
The terminal work test compares counted validator lines with `origin/main`
`a10a82a`, decoding only the previous text wire representation for the baseline.
It uses duplicate-heavy native input in reverse insertion order at 16, 32 and 64
nodes. The existing ordinary-work baseline still checks production visits,
charges and allocations. No production hot path or journal mutation changes.

## PR #352: transitive candidate input validation and empty parser evidence

Admission checks the nodes that native dispatch can resolve, including retained
or aliased table entries that are absent from physical children. A live alias
is an allocation pointer, independent of its handle number. The existing
retirement boundary checks liveness before these guards dereference candidates.
All new guards precede output preparation, allocator setup, native entry and
link writes. Rejection exits 4 with exactly the completed prefix evidence.

| Candidate class and command family | Validation and native dispatch |
| --- | --- |
| Equality operands, their physical descendants, and every recursively reachable `children_ht` candidate | `candidate_tree` and `candidate_table` follow both child and table edges. All compared anydata/anyxml nodes must be empty. Any foreign context in the closure requires schema-backed nodes throughout that closure. `equal` preserves native NULL short circuit and operand order; `lyd_compare_single_data` → `lyd_compare_siblings_` → `lyd_find_sibling_first` can select a retained instance before recursively comparing its payload. |
| Instance lookup frontier and target | `instance` and `read-instance` validate the target, actual first-sibling frontier, parent table and transitive candidate closures under one budget. Value lookup on lists/leaf-lists receives the same guard before native temporary-target construction. NULL start still returns before candidate traversal. |
| Generic next-record candidates | `find-next-loop` checks its operand and every live native bucket record, including transitive child tables, under one shared budget. Its operand must still occur at the requested hash. Admission does not scan the retained occurrence journal or restart the budget per candidate. |
| Destination anchors, sorting leaders and existing-key results | `attach`, parented `term`/`list`, `dup` and `dup-to-context` validate the destination closure. Every table candidate must have that table owner's actual parent and context. Each sorting leader must also be the first physical instance. The same checks cover sorted removal and reordering as detailed in the command table below. |
| Validation candidates | `validate` applies the same destination guard before native validation can resolve table entries for duplicate checks or expressions. Its existing current-context check remains required. |
| Schema-only lookup results | `schema`, `read-schema`, and `read-value` without a list/leaf-list value use schema comparison only. Record admission already requires a schema-backed candidate. Native schema comparison supports retained foreign-context schemas; it does not dereference candidate payloads or insert beside the returned node. These paths do not acquire the comparison representation restriction. |
| Physical opaque lookup, explicit before-anchor and pointer-only table mutation | `opaq-find`/`read-opaque` traverse the checked opaque run. `before` uses the resolved explicit anchor with the existing ancestry/context/alias checks. `record`/`record-as`, generic insertion/removal and hash unlink use pointer equality for mutation. They do not select a semantic candidate through recursive equality. |
| Printing and duplication sources | `print` uses fixed JSON/SHRINK options and physical children. Its schema-table probe requires `LYD_PRINT_EMPTY_LEAF_LIST`, which this protocol does not enable. Printing nonempty anyxml remains supported. Duplication copies the selected physical source and keys; it does not copy retained child-table entries. Existing mapped-schema/key-prefix checks still apply to copied sources and ancestors. |

`candidate_inputs_test.py` and `TestNativeDriverCandidateInputs` run the original
seventeen refusals in `cases/candidates/` on both drivers in quiet and verbose
modes. `equal-retained-any` implements the review sequence directly. Controls
cover both equality orders, nested instance/value lookups, foreign opaque
candidates in both orders, a cyclic candidate closure, generic next lookup,
move/constructor/duplication destinations and validation. Each refusal must
exit 4 without a native result, mutation event or completed command. Positive
controls retain schema-only reads, NULL comparison, printing, and supported
nonempty anyxml output.

Every node visit, table bucket and chain edge consumes the existing 4096-visit
allowance. This includes empty buckets, repeated aliases and cycle edges.
The tree walk allocates nothing and does not change production work accounting or
journaling. The two comparison operands share one allowance; instance and
next-record candidates also share one allowance per guard. Destination candidate
walks share that allowance with duplication mapping/key checks and attachment
ancestry checks. Frontier children share one ancestry/coverage allowance. The retained
history length cannot increase this traversal's work.

`TestNativeCandidateWork` compares admission against main
`a10a82a567a1fc79cb8c01e3479522be4afef932` using the untouched native library.
Main has no candidate-admission walk. Both revisions allocate zero times
during the tree walks. Counts below use the unmodified library. Values
separated by a slash show forward and reverse insertion when they differ.
4097 means the guard refused the next visit.

| Sorted leaves | Extra instance records | Main visits | Comparison visits | Destination visits | Validation visits |
| --- | --- | --- | --- | --- | --- |
| 16 | 0 | 0 | 83 | 102 | 136 / 137 |
| 64 | 0 | 0 | 323 | 390 | 535 / 536 |
| 256 | 0 | 0 | 1283 | 1542 | 2123 / 2122 |
| 16 | 32 | 0 | 243 | 262 | 294 |
| 64 | 128 | 0 | 963 | 1030 | 1162 / 1163 |
| 256 | 510 | 0 | 2815 | 3074 | 3619 / 3618 |
| 256 | 512 | 0 | 3843 | 4097 | 4097 |
| 252 | 516 | 0 | 3839 | 4094 | 4097 |
| 253 | 515 | 0 | 3840 | 4096 | 4097 |
| 254 | 514 | 0 | 3841 | 4097 | 4097 |
| 1024 | 0 | 0 | 4097 | 4097 | 4097 |

For these leaf-list samples the comparison count is
`1 + physical children + buckets + 2 * table records`. The destination
adds two probes for the first schema record, one metadata visit and one
visit per sorting-tree member. Validation also probes each new instance.
The collision control reverses two local schema records and checks the
winner at the exact visit limit. The removal projection costs four visits
for the first leaf in these samples. The 17-child key check costs 17 visits.
Checking the last detached member costs 192, 768 and 3072 visits for 64,
256 and 1024 leaves respectively. All these counts are zero on main.

The separate text probes measure nine allocations for JSON member order,
one for canonical text and fourteen for the two typed targets together.
The typed probes consume eight input bytes. Main has no such preflight.
The physical line and value limits are 1023 and 255 bytes. The JSON
schema walk and typed lookup also use the 4096-visit allowance.

The caller contracts remain those of the pinned native API:

- [Data manipulation](https://github.com/CESNET/libyang/blob/v5.8.6/src/tree_data.h#L199-L250)
  requires creation/insertion objects to share a context and expects validation
  after tree changes. Synthetic retained records do not establish these conditions.
- [Ordered parsing](https://github.com/CESNET/libyang/blob/v5.8.6/src/parser_data.h#L152-L157)
  requires the caller to supply schema-ordered data. The driver checks
  member order before selecting that option. It omits ORDERED for malformed
  JSON, unresolved members or unmodeled anydata/anyxml content.
- [Comparison implementation](https://github.com/CESNET/libyang/blob/v5.8.6/src/tree_data.c#L1664-L1865)
  assumes compatible schemas and any payload representation at internal calls.
  The empty-any restriction is this part-1 driver's admission contract, rather
  than a claim that the public API forbids all nonempty anydata/anyxml.
- [Parser output](https://github.com/CESNET/libyang/blob/v5.8.6/src/parser_data.h#L247-L261)
  explicitly permits a NULL tree after successful parsing.

Successful `parse` and `parse-xml` therefore bind generation zero when no data
nodes remain. Liveness and creation-operation checks apply only to nonzero
parser outputs. `read/read-empty-parser.calls` covers comment-only XML, empty
JSON, ignored unknown JSON data and rebinding an empty parser slot, followed by
a real root construction. Both consumers replay it on both drivers and in both
observation modes. Generation-zero bindings cannot satisfy any mandatory live
input. Nine non-parser output controls coherently zero the output pointer and
binding and must reach `invalid returned binding`; eleven input controls must
exit 4 with unchanged evidence.

The other nullable success output is `validate`, which may delete the complete
tree and already allowed zero. Constructors, supported duplication, `child`
and `rewind` require nonzero successful outputs; `child` rejects a missing child
before completion. Duplication's native `NO_EXT` empty-success branch requires
extension-instance data, which the part-1 protocol does not construct. It is
outside this evidence contract. Nonzero validation outputs must also be live.

Native algorithms, production APIs/budgets, #257 mutation paths, native
journaling, schema compilation, instrumentation, embedded-any lifetime modeling,
additional printer flags, extensions and goldens remain outside this change.

### Retained-link request acceptance and evidence expectations

Candidate admission also changes the existing retained-link schedules. This
section supersedes their earlier completion and boundary claims above. Both
executables compile the same `driver.c`; instrumentation does not decide which
requests are accepted. None of these refusals is a native error code.

The five schedules use `dup 16 31 1 2` and `attach 2 16`. A synthetic
`record 1 16 3096147493 0` supplies the foreign record at the schema hash
of `m:v`. The earlier NO_LYDS copy would bypass a sorting tree and is
itself refused (G12). The schedules retain the original request numbers
and refusal points. They test how the driver handles the supplied record.
They do not establish that public calls can create it.

| Request case | Last accepted request | First refused request | Decision |
| --- | --- | --- | --- |
| `lifetime/retained-links` | 13: `unlink 13` | 14: `term 17 1 v 4` | Expect process exit 4; the scheduled print and release are unreachable. |
| `remote-last` | 13: `unlink 13` | 14: `term 17 1 v 4` | Expect exit 4 in quiet/events/remote-stop/remote-watchdog modes; no corrupting primitive or rewind result is emitted. |
| `remote-last-results` | 13: `unlink 13` | 14: `term 17 1 v 4` | Expect exit 4; no later public result or schema lookup is claimed. |
| `remote-last-release` | 13: `unlink 13` | 14: `term 17 1 v 4` | Expect exit 4; no later releases, retirement events or prints are claimed. |
| `remote-nonlast` | 14: `term 18 2 v 5` | 15: `term 17 1 v 4` | Keep the constructor into parent 2 accepted. Expect exit 4 for the subsequent constructor into parent 1. |

`check.py` checks these independently specified stop positions and exit codes.
It replays each accepted prefix separately, requires exit 0 for that prefix,
and requires identical full JSONL for the complete refused schedule. Both
builds run all four observation modes. Full evidence projection compares the
prefix across builds. Equal truncation, changed request arguments, missing
commands, and an empty prefix remain failures. The validator receives the
explicit accepted-prefix script; its general completion rule is unchanged.
Fixed primitive and lifetime counts now describe only that accepted prefix.
Request substitutions also use that accepted-prefix script, so an incomplete
full schedule cannot make these negative controls pass before argument checking.
The shared helper first requires a complete positive schedule. Its checker and
field-sweep callers pass expected terminal boundaries explicitly; constructor
admission controls use their empty accepted prefix. The sensitivity runner uses
a complete live-read schedule. `TestNativeRetainedSubstitutionEvidence` checks
all five retained schedules in both native roles and rejects using their full,
incomplete schedules as positive argument-substitution controls. Disabling the
positive-schedule precondition makes that Go regression fail at
`accepted incomplete request-substitution control`.

The affected Go/Python expectations are:

| Test or consumer | Evidence decision |
| --- | --- |
| `TestNativeRetainedRequestAcceptance` | Replay each original full script on both drivers in quiet/events modes; require exit 4 and identical accepted-prefix evidence. |
| `TestNativeLifetimeIdentityContracts` / `LifetimeIdentity.test_retained_native_links_are_preserved` | Compare live retained node 16 and its table record at the completed prefix. Do not require the former operation-14 endpoint discrepancy. |
| `TestNativeG2EveryEmittedField` / `evidence_test.py` | Sweep the admitted `lifetime/retained-reads` schedule. Do not require fields from its refused constructor or later requests. |
| `TestNativeReleaseControlCompletion` | Require all thirteen accepted requests. Check the original full script's refusal without claiming its unreachable three releases or two prints. |
| `TestNativeReleaseRetirementPaths/retained-foreign` | Require the same refusal before the appended release. Other admitted release-path controls remain completion controls. |
| `TestNativeIdentitySweep` / `IdentitySweep.test_retained_links_stop_before_discovery` | Require unchanged prefix storage, a live foreign-parent candidate, and no output binding for handle 17. Reject missing table storage or a forged completed release. |
| `TestNativeObserverEvidence` / `check.py` | Require the original request-family refusals and prefix primitive counts. Do not require read fields from unreachable later operations. |
| `TestNativeTerminalSnapshotEvidence`, `TestNativeTerminalTableContinuity` | Compare the last accepted `unlink` snapshot and its table identity for retained-links. Keep the existing live terminal-boundary controls for other cases. |
| `TestNativeTerminalPythonEvidence` / `terminal_evidence_test.py` | Compare refused-script prefixes. Use explicitly synthetic snapshots for the now-unreachable retained-dangling and remote-callback layouts, including table replacement rejection. These are layout tests, not live native boundary results. |

`cases/lifetime/retained-reads.calls` omits the refused constructor and retains
successful physical printing, schema lookup returning node 16 under parent 2,
and rewind. It proves these paths remain accepted despite the retained record.
The original seventeen candidate rejection cases remain unchanged and retain
their fail-before requirement against `74541d4`. The new retained-family Go
regression also fails against that driver because it accepts the constructor.
No native algorithms, production Go paths, #257 mutation paths, traversal
allowances, provenance headers, public API, policy files or goldens change in
this integration correction. No new manifest fixture IDs are required; these
are live-oracle request cases with deterministic inputs and no random seeds.

### Request validation by driver command

The table covers all 51 driver commands and their libyang v5.8.6 lookup paths.
The driver has no explicit metadata commands. Native operations can still
update the internal `lyds_tree` metadata.

| Command family | Driver command(s) | Native entry and candidate selection path | Guard status |
| --- | --- | --- | --- |
| G6 payload and prefix controls | `any-text`, `any-copy`, `prefix-replace` | `lyd_any_copy_value`, matched opaque branch of `lyd_merge_tree` | Check live kinds and ownership before release or replacement. See the completeness table below. |
| G5 parsing | `parse-op` | `lyd_parse_op` parses JSON or XML into an existing parent. The envelope routes use the same insertion and reverse cleanup. | Check the parent, context, mode, output slot and destination before creating the input. See the completeness table below. |
| G4 producer controls | `new-path`, `repeat-key` | `lyd_new_path` → `ly_path_eval_partial` → creation or cleanup. `lyd_new_term` → key completion. | Check the relative path shape and destination. Restrict repeated keys to a final, isolated insertion. See the completeness table below. |
| G4 two-key evidence | `key-step` | `lyd_create_inner`, `lyd_unlink_tree`, `lyd_insert_after_node`, then `lyd_create_term` or `lyd_new_opaq` and `lyd_insert_node` | Require a custom context and a freshly parsed container. Check the two-key layout and the destination before unlinking. Permit at most three child appends. |
| Insertion (parented) | `term`, `list` | `lyd_new_term`, `lyd_new_list` → `lyd_insert_node` → `lyd_find_sibling_schema` / `lyd_insert_get_next_anchor` when `parent != NULL` | Guarded (`destination_inputs(nodes[b])`) |
| Unparented and opaque constructors | `root`, `opaque`, `opaque-invalid-xml` | `lyd_new_inner(NULL, …)` creates a root. Opaque insertion appends at the physical tail. | No candidate lookup |
| Parsing | `parse`, `parse-xml` | Both call `lyd_parse_data_mem` on a fresh tree. JSON uses `LYD_PARSE_ORDERED` after the member-order check. XML uses `LYD_PARSE_OPAQ` and can select a sorting leader among previously parsed instances. | The new tree has no pre-existing scripted records. |
| Duplication | `dup`, `dup-to-context` | `lyd_dup_single`, `lyd_dup_single_to_ctx` → `lyd_insert_node` and existing-key `lyd_find_sibling_schema` when `parent != NULL` | Guarded by `duplicate_inputs`, including `candidate_tree` for the supplied parent. |
| Value and key change | `change` | `lyd_change_node_value` targets the leaf-list instance or the list that owns a key. Only `!LYD_NODE_IS_ALONE(target) && lyds_is_supported(target)` triggers unlink and reinsertion. A singleton or user-ordered target updates its hash without selecting a leader. Ordinary leaves only change value. | `change_inputs` checks the parent destination or detached sibling prefix for sorted unlink and reinsertion. |
| Move / attach | `attach` | `lyd_insert_child` uses `lyd_insert_node` or `lyd_move_nodes_by_schema` at the destination. Moving a non-first sorted instance also selects a source leader during unlink. | `attachment_inputs` checks the destination and any distinct source parent under one allowance. |
| Move with explicit anchor | `before` | `lyd_insert_before` uses the supplied sibling. The moved node is user-ordered or opaque. | Ancestry, context and ordering checks apply. |
| Unlink / detach / free | `unlink`, `detach-siblings`, `free` | `lyd_unlink_tree`, `lyd_unlink_siblings` and `lyd_free_tree` can call `lyd_find_sibling_val` for a non-first sorted instance. The result supplies the leader for `lyds_unlink` or `lyds_split`. | `unlink_inputs` shares its allowance with `sorted_unlink_source` for the table or linear lookup. |
| Free root | `free-root` | `lyd_free_all` walks to top-level (`parent == NULL`) and frees subtrees without calling `lyd_unlink` or `lyd_find_sibling_*` | No candidate lookup (N/A) |
| Validation | `validate` | `lyd_validate_all` checks duplicates across the validation tree. Implicit default leaf-list insertion can select a sorting leader and update its metadata. | `validation_inputs` checks the subtree of every top-level sibling under one allowance. |
| Sorting metadata | `term`, `list`, `dup`, `dup-to-context`, `change`, `attach`, `unlink`, `detach-siblings`, `free`, `parse-xml`, `validate` | Native sorted insertion, movement and removal can change internal `lyds_tree` metadata. XML parsing builds its own tree. Validation can add sorted defaults to an existing tree. | The corresponding request rows describe each destination. |
| Comparison and instance/value/next lookup | `equal`, `instance`, `read-instance`, `read-value` (value on list/leaf-list), `find-next-loop` | Recursive equality / instance lookup across sibling frontiers, `children_ht`, or `generic` buckets | Guarded (`comparison_inputs`, `instance_inputs`, `next_inputs`) |
| Cursor selection and movement | `read-run`, `read-cursor` | Select a schema run with `lyd_find_sibling_val` and advance through physical links | Check the live selection and cursor before movement |
| Schema-only and opaque/null reads | `schema`, `read-schema`, `read-value` (no list/leaf-list value), `opaq-find`, `read-opaque`, `null-reads` | Schema-only lookup (`lyd_find_sibling_schema`, intentionally admitted for retained foreign records), physical opaque tail scan (`opaque_read_inputs`), or `NULL` start short-circuit | Guarded / intentionally admitted (unchanged) |
| Low-level table / link / utility commands | `record`, `record-as`, `insert`, `remove`, `I`, `U`, `frontier`, `new`, `context`, `context-keyless`, `child`, `rewind`, `print`, `check-handle`, `dump` | Pointer-equality (`mod=1`) table operations, `children_ht == NULL` synthetic frontier setup, context setup, physical traversal, JSON/SHRINK print, or snapshot only | No semantic candidate lookup (N/A) |

`destination_tree` checks the first instance of each physical schema run
under a parent with a children table. It follows the schema-hash bucket in native lookup
order and requires the first matching record to point to the first physical
instance. The bucket and each inspected record consume the same 4096-visit
allowance as the destination traversal. Without a table, native schema lookup
stops at the first opaque sibling. The destination walk checks for this stop
as it visits the children. For detached nodes, `sorting_inputs` charges each
predecessor to the caller's allowance. Read-only schema requests can still
observe the table winner or a linear miss.

The candidate inventory contains 27 refusals and two admitted singleton updates.
Both test consumers use the instrumented and unmodified drivers in quiet and
events modes. Each refusal must preserve its complete accepted prefix.

- `change-remote-last.calls` changes the sole physical `v` from 2 to 4. Its
  generation and sibling links stay stable while its hash changes.
- `change-key-singleton.calls` changes the sole list's key from C to D between
  unrelated siblings. The list keeps its links and gets a new hash.
- `change-two-instances.calls` keeps both physical `v` instances. A schema
  read verifies the first instance. The change requires the parent destination
  check, which refuses its retained foreign record.
- `change-key-leader.calls` first changes C to A, moving that list ahead of B.
  The first schema lookup selects A. `U 4` leaves A linked but promotes B
  under the same schema hash. The next lookup selects B while A still owns
  the sorting tree. The driver refuses the requested change from B to D.
- `unlink-linear-leader.calls` and `change-detached-leader.calls` place an
  opaque sibling before a sorted pair. The read shows a linear miss before
  the driver refuses the unlink or change.
- The unlink, detach, free and attachment cases use the same local second
  winner without any foreign record. Validation cases start at a child or
  a sibling of the tree that holds retained records.

## Request validation coverage in the native registration test driver (PR #352)

This table covers the libyang calls in `driver.c` at `c6e8f97`, including
accessor macros, the captured callback and the four linker wrappers. Source
locations refer to `src/` in libyang v5.8.6 at
`47351e59e2965e350f9d4098f15ecbe6b3850f6f`. The table distinguishes public
argument contracts from assumptions made by the selected native path.
Unchanged line references describe that revision. Updated rows name
the validation functions in this worktree. IDs G01 through G18 refer to
subtests of `TestNativeRequestValidation`. G19 through G22 refer to
`TestNativeMappedTermValidation`, `TestNativeArgumentTokens`,
`TestNativeMappedMetadataValidation` and `TestNativeReuseDirectiveLiveness`
in the same file, `data/native_request_validation_test.go`.
The two copy functions are `lyd_dup_single` and `lyd_dup_single_to_ctx`.

Case IDs are paths under `cases/` without `.calls`. A refusal means exit 4
with the accepted prefix preserved. Generated requests use their test name
or source location. Stops and successful controls are labelled separately.
“Library guarantees” refers to the cited native handling of the arguments
shown in the driver column. Fixed arguments have no request to refuse.

A **key prefix** consists of the list's own key leaves, one per compiled key
in the order specified by the schema's `key` statement. It starts at the
first physical child. No opaque or other child may precede or interrupt it
(`schema_compile_node.c:3317-3358`,
`parser_common.c:271-279`, `tree_data_hash.c:54-67`). A **leader** is the
first physical instance of a system-ordered keyed list or leaf-list. It owns
the sorting metadata when present. Its identity can differ from the root of
the red-black tree (`tree_data_sorted.h:24-32,58-65,86-99`,
`tree_data_sorted.c:1026-1038`).

| libyang call | Caller expectation and source | Driver check or fixed argument | Refusal case or disposition |
| --- | --- | --- | --- |
| G8 and G9 setup, `ly_ctx_new`, `lys_parse_mem`, `lyd_parse_data_mem`, `lyd_child`, `lyd_parent`, `lyd_child_no_keys`, `lysc_is_key`, `LYD_CTX`, `lyd_get_value`, `lyd_get_meta_value`, `lyd_print_mem` | Use distinct live roots in one context. Preserve schema order, complete string keys and compatible any payloads. Require a successful parse and a new output slot. | Exclusive `--edits` accepts a fixed preparation, its specific action and a probe in order. Built-in JSON, options and callbacks only. Reject any other line before dispatch. Compare status, diagnostics, links, metadata and printed bytes. | `cases/edits` and each altered line, including an extra line after the probe. |
| G8 `lyd_find_sibling_dup_inst_set`, `lyd_first_sibling`, `lysc_data_parent`, `lysc_is_dup_inst_list`, `lyd_find_sibling_first`, `lyht_find`, `lyht_find_next`, `lyht_find_next_with_collision_cb`, `lyd_hash_table_val_equal`, `lyd_compare_single`, `ly_set_new`, `ly_set_add`, `ly_set_free` | Check parent and context before rewind. Use the distinguished first instance, then the current iterator hash. Filter candidate,target in a table and target,candidate without one. Recurse for duplicate-instance schemas only (tree_data.c 3311–3385). | Check exact pointer order with different keyed descendants and repeated state. Bound repeated-pointer iteration separately. | Linear and indexed sets, state, G1 find-next watchdog. |
| `lyd_dup_inst_get`, `lyht_dup_inst_ht_equal_cb`, `lyd_dup_inst_next`, `lysc_is_userordered`, `lyd_dup_inst_free`, `lyht_dup_inst_ht_free_cb`, `lyht_new`, `lyht_insert`, `lyht_free` | Index by first pointer and current hash. Collect once in current siblings. Exhaust user and duplicate instances only (tree_data_common.c 55–161). | Preserve saved order and used position after relocation and change. Release the cache at each recursion boundary. | Set and merge controls, private rollback. |
| `lyd_merge_tree`, `lyd_merge`, `lyd_merge_sibling_r`, `lyd_find_sibling_opaq_next`, `lyd_find_sibling_schema`, `lyd_find_sibling_val`, `lyd_change_term_val`, `lyd_any_copy_value`, `ly_dup_prefix_data`, `lyd_dup_single`, `lyd_dup_r`, `lyd_insert_node`, `lyds_pool_clean` | Match before recursive copy. Consume the first newly inserted instance. Skip keys on descent. Update matched terms, opaque prefixes and payloads (tree_data.c 2639–2847). | Non-destructive merge only. Retain the G6 opaque control. Compare each insertion with prior arrivals visible. | Merge, pending, payload and `copy/prefix`. |
| `lyd_diff_apply_module`, `lyd_diff_apply_r`, `lyd_diff_find_match`, `lyd_diff_get_op`, `lyd_diff_str2op`, `lyd_find_meta`, `lyd_diff_apply_metadata`, `lyd_diff_apply_metadata_parse`, `lyd_diff_metadata_find`, `lyd_diff_meta_store`, `lyd_diff_metadata_replace_orig_align`, `lyd_new_meta`, `lyd_change_meta`, `lyd_free_meta_single`, `lyd_change_term`, `lyd_free_tree`, `lyd_free_subtree` | Use generated operations. Duplicate shallowly with NO_META. Apply annotations before the callback and process non-key children afterwards. Delete returns immediately (diff.c 1690–1968). | Compare each callback prefix including leading keys, recursive payloads, parent and child errors. Refuse unsupported any replacement privately before writing. | Apply, stop, keys, payload, delete and replacement controls. |
| `lyd_diff_insert`, `LYD_LIST_FOR_INST`, `lyd_insert_before`, `lyd_insert_after`, `lyd_insert_child`, `lyd_insert_sibling`, `lyd_unlink_tree`, `lyd_unlink_ignore_lyds`, `lyd_unlink_hash`, `lyd_insert_hash`, `lyd_insert_hash_add` and G7 link and resize primitives | Resolve first, typed or positive positional anchors against the selected run. Check actual ownership before unlink. Insert after the resolved anchor or before the first instance (diff.c 1450–1543). | Fixed distinct compatible nodes only. Compare current neighbours, registrations and move history. Keep move-self and D-0121 refusals private. | Anchor, position, partial and moved controls. |
| G9 `lyd_diff_siblings`, `lyd_diff`, `lyd_diff_siblings_r`, `lyd_diff_attrs`, `lyd_diff_userord_get`, `lyd_diff_userord_attrs`, `lyd_diff_find_match`, `lyd_diff_node_metadata_check`, `lyd_diff_node_metadata_r`, `lyd_diff_node_metadata`, `lyd_diff_node_metadata_add` | Related roots, independent consumed sets in each direction. Rewind the supplied first and select its schema independently of the array key. Match each copied child in both trees (diff.c 538–568,990–1438). | Compare run identities, changes and metadata operands. Propagate failed selection. | Generation, key metadata and array controls. |
| `lyd_diff_add`, `lyd_diff_dup`, `lyd_diff_insert_sibling`, `lyd_compare_schema_equal`, `lyd_diff_add_create_nested_userord`, `lyd_diff_find_meta`, `lyd_diff_del_meta`, `lyd_diff_op2str`, `lyd_diff_change_op` | Reuse existing ancestors. Copy missing parents and leading keys. Set explicit or inherited operations and nested anchors (diff.c 118–168,331–528). | One independent result, including threshold storage. Check the same addition path used by validation without invoking validation reads. | Ancestor, generation and later lookup controls. |
| `lyd_diff_merge_all`, `lyd_diff_merge_module`, `lyd_diff_merge_r`, `lyd_diff_merge_delete`, `lyd_diff_merge_none`, `lyd_diff_merge_create`, `lyd_diff_merge_replace`, `lyd_diff_merge_metadata_r`, `lyd_diff_merge_metadata`, `lyd_diff_propagate_meta`, `lyd_diff_is_redundant`, `lyd_diff_is_redundant_meta`, `lyd_diff_is_redundant_userord_move` | Compose successive generated changes. Preserve an inherited child operation only on a hit in the deleting subtree. Skip keys, explicit operations and duplicate-instance descendants (diff.c 2502–2597,2848–3037). | Check presence calls before recursion and redundant subtree removal. | Composition and delete controls. |
| `lyd_diff_reverse_all`, `lyd_dup_siblings`, `ly_ctx_get_module_implemented`, `lyd_diff_reverse_siblings_r`, `lyd_diff_reverse_value`, `lyd_diff_reverse_default`, `lyd_diff_reverse_metadata_diff`, `lyd_diff_reverse_meta`, `lyd_diff_rename_meta`, `lyd_diff_reverse_userord`, `lyd_free_siblings` | Copy recursively. Reverse values, defaults and annotations. Unlink the entire prefix before reinserting in reverse order (diff.c 3046–3504). | Compare inherited capacity, shrink, collision history and the last-only frontier. Discard failed private results. | Reverse and failure controls. |
| G7 `lyd_insert_child`, `lyd_insert_check_schema`, `LYD_CTX`, `lyd_parent`, `lyd_child`, `lysc_data_parent`, `lysc_is_key`, `lyd_unlink_check`, `lyd_unlink_tree`, `lyd_unlink`, `lyds_unlink`, `LYD_NODE_IS_ALONE`, `lyds_insert`, `rb_remove_node`, `rb_remove`, `rb_free_node`, `lyd_insert_node` | Move a single attached node, a nonfirst sibling or a singleton. Check every member for a parentless first sibling with a suffix (tree_data.c 864–878,1064–1111,1242–1263). | Keep `attachment_inputs`, including context, parent, ancestry, prefix, source leader and promotion checks. Preserve descendant tables and allocation identities. | `move/relocate`, `move/alone`, `move/descendant`, `move/refuse`, G10–G14 |
| `lyd_insert_before`, `lyd_unlink_siblings`, `lyds_split`, `lyd_find_sibling_val`, `lyd_first_sibling`, `lyd_unlink_ignore_lyds`, `lyd_unlink_hash`, `lyd_np_cont_dflt_set` | Use a compatible user anchor. Detach from the first instance in whole-move setups. Remove each registration while linked. A parentless removal has no table effect (tree_data.c 1139–1158,1187–1290). | Retain anchor, alias and source checks. Keep sibling detach as native setup. Compare forward relocation separately from Go rollback. | `move/relocate`, `move/empty`, `move/refuse`. No new split API. |
| `lyd_move_nodes`, `lyd_move_nodes_at_once`, `lyd_move_nodes_by_schema`, `lyd_move_nodes_ordby_schema`, `lyd_insert_node_find_anchor`, `lyd_insert_get_next_anchor`, `lyd_find_sibling_schema`, `lyds_is_supported` | Select the empty route once. Otherwise find the leader or anchor for each run against the current destination (tree_data.c 502–591,890–1044). | Require local winners, intact runs and matching compiled schema. Check the first and last links of both sets at each step. | `move/empty`, `move/schema`, `move/mixed`, `candidates/attach-leader` |
| `lyd_insert_only_child`, `lyd_insert_before_node`, `lyd_insert_after_node`, `lyd_np_cont_dflt_del`, `lyd_insert_hash`, `lyd_insert_hash_add`, `lyht_insert_no_check`, `lyht_insert`, `lyht_find`, `lyht_remove`, `lyht_remove_with_resize_cb`, `lyht_resize` | Link before registration. Respect cyclic tails, current neighbours, threshold builds, helper stops and checked shrink (tree_data.c 595–674, tree_data_hash.c 127–246). | Compare each resulting table with the private occurrence model. Check both diagnostic channels and the public result. | `move/empty`, `move/relocate`, `move/cold`, `move/postorder` |
| `lyds_merge`, `lyds_get_rb_tree`, `lyds_create_metadata`, `lyds_additionally_create_rb_tree`, `lyds_additionally_create_rb_nodes`, `lyds_create_node`, `lyds_merge_nodes1`, `rb_insert`, `rb_insert_node`, `lyds_link_data_node`, `lyds_move_meta` | Select the first sorting annotation. Cold creation moves nonmaxima. Visit the source in physical order and retain the passed metadata (tree_data_sorted.c 163–183,1020–1104,1443–1469,1692–1728). | Require physical run membership and a complete key prefix. Compare stable equal identities, topology, leader changes and attachment order. | `move/cold`, `move/retained`, G12 |
| `lyds_merge_nodes2`, `lyds_merge_nodes2_front`, `lyds_merge_nodes2_among`, `lyds_merge_nodes2_back`, `rb_prev`, `rb_next`, `lyds_move_meta` | The destination must be increasing with no following schema. A source successor must remain for back to set the continuation (tree_data_sorted.c 1487–1642). | Preserve all four public script stops. A separate fixed control accepts only the exact successful construction with destination 2,4 and source 1,3,5. Check native front, transfer, among and back. Check D-0062 permutation and filtered registrations separately. | `merge2-defined`, `merge2-successor`, `merge2-before`, `merge2-unsorted`, `move/defined`, `TestNativeMoveFixedRefusals` |
| `lyds_merge_nodes3`, `lyd_free_meta_single`, `RBT_SET`, `rb_iter_begin`, `rb_iter_next`, `rb_iter_traversal`, `RBN_RESET`, `rb_insert_node`, `lyds_merge_nodes1` | Clear the source root and free its metadata before postorder traversal. Insert each member before its unlink. Process a remaining nonmember tail in data order (tree_data_sorted.c 294–320,1660–1690). | Observe release, postorder ties and retained destination topology. Keep the existing driver refusal of incomplete RB membership. Use private tail controls. | `move/postorder`, `move/mixed`, `TestNativeMoveTail`, G12 |
| `lyd_new_inner`, `lyd_new_term`, `lyd_dup_single`, `lyd_dup_r`, `lyd_print_mem` | Use the built-in context, NO_META and NO_LYDS for cold runs and JSON SHRINK output. Each setup call must succeed. | Keep constructor, copy and printer checks. Check the exact fixed request before dispatch. Compare the later schema selection and JSON in both builds. | `move/defined`, `move/cold`, `move/retained` |
| G6 `lyd_dup_single`, `lyd_dup_single_to_ctx`, `lyd_dup_get_top_ctx`, `lyd_dup`, `lyd_dup_get_local_parent`, `lyd_find_schema_ctx`, `lyd_find_ext_ctx_nested`, `lyd_compare_schema_equal`, `lyd_compare_schema_parents_equal` | Map the outer schema in the destination context. Copy ancestors from the nearest outwards. Restrict their options to flags and metadata. Reuse an existing key by schema lookup (tree_data.c:1980–2061,2351–2544). | Keep all copy guards below. Require the exact returned generation, parent chain and key alias. | `copy/keys`, `copy/parents`, `copy/late`, G03–05, G19, G21 |
| `lyd_dup_r`, `lyht_new`, `lyd_hash_table_val_equal`, `lyd_insert_node`, `lyd_insert_has_keys`, `lyd_hash`, `lyd_np_cont_dflt_set`, `lyd_find_sibling_schema`, `lyd_insert_hash`, `lyd_insert_hash_add` | Initialize recursive inner copies at source capacity in mode 1. Append children with LAST. Shallow lists copy only leading keys. Hash each inner after its children, before outer insertion (tree_data.c:2168–2338). | Check pre-child storage, final hash, key-triggered hash and later selection separately. Keep NO_LYDS destination checks. | `copy/capacity`, `copy/partial`, `copy/keys`, `copy/order`, G12 |
| `lyd_any_copy_value`, `lyd_create_any_datatree`, `lyd_parse_xml`, `lyd_parse_json`, `ly_temp_log_options`, `lydict_insert`, `lydict_remove` | Supply one live any target and at most one source representation. Clear first. Empty input preserves hints. Text can become an adopted tree or remain text (tree_data_new.c:188–235,319–369). | `any-text TARGET TOKEN` uses bounded text and zero hints. `any-copy TARGET SOURCE` uses another any node or zero to clear. Reject allocation aliases before clear. | `copy/adopt`, `copy/payload`, `TestNativeCopyRefusals` |
| `lyd_dup_siblings`, `lyd_dup_r`, `lyd_child`, `lyd_parent`, `LYD_CTX`, `lysc_is_key` | An any value owns a separate sibling forest. Copy recursively in its source context, including on shallow outer copies. The any parent has no children table (tree_data.h:893–921,1060–1077). | Follow the payload edge in discovery, copy admission and retirement only. Share 4096 visits with outer mapping. Keep ordinary child handles and nonempty any comparison excluded. | `copy/payload`, `copy/nested`, `TestNativeCopyRefusals`, existing any comparison refusals |
| `lyd_free_siblings`, `lyd_free_`, `lyd_first_sibling`, `lyds_free_metadata`, `lyd_unlink_ignore_lyds`, `lyd_unlink_hash`, `lyd_free_tree`, `lyd_free_subtree`, `lyht_free` | Release the prior sibling set and retire each inner table before descendants. Stop observing current fields at retirement (tree_data_free.c:213–321). | Keep generations, incoming references and retired table identities. Separate D-0065 cleanup of new copies from the native accepted prefix. | `copy/adopt`, `copy/late`, `TestNativeCopyLifetime` |
| `ly_store_prefix_data`, `ly_dup_prefix_data`, `ly_free_prefix_data`, `lyxml_value_compare`, `lyd_compare_single_value` | Preserve ordered namespaces, including a non-null empty XML set. Rebind the resolver to the actual copy context (tree_data_common.c:1252–1425). | Check copied values and prefix transitions before and after source release. Use the existing XML and JSON byte contracts. | `copy/payload`, `copy/prefix`, `read/read-prefix-binding` |
| `lyd_merge_tree`, `lyd_merge`, `lyd_merge_sibling_r`, `lyd_find_sibling_opaq_next`, `lyd_dup_inst_next`, `lyd_compare_single`, `lyd_child_no_keys`, `lyd_dup_inst_free`, `lyds_pool_clean` | Update a differing opaque match in source,target order (tree_data.c:2639–2691,2777–2847). XML replacement requires a source capture. | `prefix-replace TARGET SOURCE` admits distinct same-context opaque singleton roots with the same name and no children. Options zero. Observe only the matched value, hints, format and binding. | `copy/prefix`, `TestNativeCopyRefusals` |
| G5 `ly_in_new_memory`, `ly_in_free`, `LYD_CTX`, `lyd_parse_op`, `lyd_parser_find_operation` | Supply terminated memory, a live parent in the current context, a matching operation type and a writable tree slot. The input borrows the line (`in.c:155-168,261-297`, `tree_data.c:351-500`). | `parse-op OUT PARENT MODE TEXT` keeps the exact payload. Check the vacant output, mode and parent before reuse or native entry. Use STRICT, NULL operation output and destroy flag zero. Bind the actual returned tree, including NULL or an envelope on error. | `parsing/refuse`, `parsing/json`, `parsing/xml` |
| `lyd_parse_json`, `lyd_parse_xml`, `lyd_parse_json_restconf`, `lyd_parse_xml_netconf`, `lydjson_envelope`, `lydxml_envelope`, `lydxml_env_netconf_reply` | An RPC input selects the input branch. A reply selects output. RESTCONF requires the module envelope and NETCONF replies require XML (`parser_json.c:1976-2048,2116-2239`, `parser_xml.c:1219-1310,1450-1611`). | Modes 1 and 2 select YANG RPC JSON and XML. Modes 3 and 4 select RESTCONF input JSON and XML. Mode 5 selects NETCONF reply XML. Use an existing RPC root. Mode 6 isolates key cleanup under an attached user-ordered list. | `parsing/rest-json`, `parsing/rest-xml`, `parsing/netconf`, `parsing/key` |
| `lyd_parse_data_mem`, `lydjson_subtree_r`, `lydxml_subtree_r`, `lyd_parser_node_insert`, `lyd_insert_after`, `lyd_insert_node`, `lyd_insert_node_last`, `lyd_insert_node_ordby_schema`, `lyd_insert_has_keys`, `lyd_hash` | Skip already linked or incomplete lists. Append ordered input. Insert XML opaque repetitions after their anchor. Only a completing key refreshes the saved list (`parser_common.c:391-431`, `tree_data.c:800-856`). | Keep the fresh JSON order check and XML OPAQ settings. Use default placement under an existing operation. Check the G4 physical prefix and key guard. | `parsing/ordered`, `parsing/opaque`, `parsing/key` |
| `lyd_child`, `lyd_parent`, `lysc_is_key`, `lyd_find_sibling_schema`, `lyd_insert_get_next_anchor`, `lyds_is_supported`, `lyds_insert`, `lyds_link_data_node`, `lyds_move_meta`, `lyd_insert_hash`, `lyd_insert_hash_add` | Check the physical leader and the entire destination under one allowance. Register with sorted neighbours at threshold and with a table. Transfer sorting metadata to the new minimum (`tree_data_sorted.c:1020-1104,1212-1253`). | Reuse the destination walk. Check each logical insertion before publishing the pending run. Publication changes no registrations. | `parsing/json`, `parsing/xml`, `parsing/refuse` |
| `lydjson_parse_attribute`, `lydjson_ctx_next_parse_opaq`, `lydjson_metadata_finish`, `lydjson_meta_attr`, `lyd_parser_create_meta`, `lyd_parser_set_data_flags` | Resolve by physical order. Keep an unresolved annotation as an opaque placeholder until its matching instance appears (`parser_json.c:582-730,1146-1219`). | Check temporary generations, target metadata, printed annotation values and registration history. Keep physical selection independent of the schema winner. | `parsing/forward`, `parsing/backward`, `parsing/partial` |
| `lyd_parser_node_free`, `lyd_free_tree`, `lyd_unlink_check`, `lyd_unlink`, `lyds_unlink`, `lyd_unlink_ignore_lyds`, `lyd_unlink_hash`, `lyd_free_subtree`, `lyht_free` | Release the current node if the failing helper owns it. Free the parsed set in reverse order. Refuse attached keys. Keep the parser status and both diagnostic channels (`tree_data.c:482-499,864-878,1188-1263`). | Distinguish the last JSON array instance from each completed XML element. Check each linked removal and retirement. Preserve successful registrations and surviving envelopes. | `parsing/fail-json`, `parsing/fail-xml`, `parsing/key`, `TestNativeParsingXMLComments` |
| G4 `lyd_new_path`, `lyd_new_path_`, `lyd_new_path_check_find_lypath`, `ly_path_eval_partial`, `lyd_new_path_create` | Supply a parent in its own context and a relative data path. Options zero. Return the first created node only on success (`tree_data_new.c:1567-1872`). | `new-path OUT PARENT PATH VALUE` accepts a single non-key leaf or a container and non-key leaf. Walk direct children from `lysc_node_child`. Exclude absolute paths, predicates, prefixes, default updates and other node kinds. | `producer/path`, `TestNativeProducerRefusals` |
| `LYD_CTX`, `lysc_node_child`, `lysc_is_key`, `lyd_child`, `lyd_parent`, `lyd_new_list`, `lyd_new_term`, `_lyd_new_term`, `lyd_create_inner`, `lyd_create_term`, `lyd_new_opaq` | Supply live layouts and a free output handle. An attached list normally has a complete key prefix. Repeating a key changes that prefix for later consumers. | Keep ordinary `term` key refusal. `repeat-key OUT LIST NAME VALUE` accepts only the sole string key of an attached user-ordered list under a container. Check the enclosing destination and the list. End the trace after this operation. | `producer/keys`, `producer/repeat`, `TestNativeProducerRefusals` |
| `lyd_insert_node`, `lyd_insert_has_keys`, `lys_getnext`, `lyd_hash`, `lyht_hash_multi`, `lyd_insert_hash`, `lyd_insert_hash_add` | After child insertion, only a key with a complete leading schema prefix triggers parent hash and insertion. Hash all consecutive physical keys. No parent unlink (`tree_data.c:835-842`, `tree_data_hash.c:31-84,127-204`). | Observe the saved parent and inserted key. Distinguish a stopped helper from the enclosing constructor status. Check parent records across ordinary, opaque and threshold insertions. | `producer/keys`, `producer/repeat`, `collision-build` |
| `lyd_insert_node_ordby_schema`, `lyd_insert_node_find_anchor`, `lyd_insert_get_next_anchor`, `lyd_find_sibling_schema`, `lyd_find_sibling_val`, `lyd_insert_only_child`, `lyd_insert_node_last`, `lyd_insert_before_node`, `lyd_insert_after_node` | Preserve the supplied parent and cyclic tail. The nearest following schema can supply an anchor (`tree_data.c:502-680,704-842`). | Reuse the destination walk, including retained occurrences, run leaders and opaque barriers. Use one 4096-visit allowance for the request. | `producer/path`, `producer/keys`, `remote-last`, `remote-nonlast` |
| `lyds_is_supported`, `lyds_insert`, `lyds_additionally_create_rb_tree`, `lyds_additionally_create_rb_nodes`, `rb_insert_node`, `rb_insert`, `lyds_link_data_node`, `lyds_move_meta` | Cold build relocates each nonmaximum in original order. A retained root skips this walk. Equal values follow existing equals (`tree_data_sorted.c:1020-1104,1212-1253`). | Keep existing sorted leader and RB membership checks. Compare physical identities, metadata owner and relocation order. | `producer/sort`, `candidates/term-leader` |
| `lyd_unlink_tree`, `lyd_unlink`, `lyds_unlink`, `rb_remove_node`, `lyd_unlink_ignore_lyds`, `lyd_unlink_hash`, `lyd_free_tree`, `lyd_free_subtree`, `lyht_free` | Select metadata before removal. Unregister while linked. Recompute the next frontier after each removal. A late path error frees only the first created subtree (`tree_data.c:1187-1263`, `tree_data_new.c:1785-1803`). | Keep existing unlink checks. Compare live generations until retirement. Never resolve a free through retained records. | `producer/remove`, `producer/path`, `candidates/unlink-sorted-leader` |
| `lyht_find`, `lyht_find_rec`, `lyht_insert_no_check`, `lyht_insert`, `lyht_remove`, `lyht_remove_with_resize_cb`, `lyht_resize` | Remove the earliest pointer and hash pair. Checked shrink may discard repeated registrations (`hash_table.c:211-266,385-536`). | Use live generic records for the D-0117 removal sequence. Only Go applies the cleanup policy. | `producer/cleanup`, `producer/remove` |
| `lyd_change_term`, `_lyd_change_term`, `lyd_change_term_val`, `lyd_change_node_value`, `LYD_NODE_IS_ALONE`, `lyd_first_sibling` | A changed leaf-list targets itself. A changed attached key targets its list. Only a sortable nonsingleton relocates. Preserve equality and default-only statuses (`tree_data_new.c:1129-1263`). | Reuse `change_inputs`. Observe value replacement separately from hash refresh. Keep the original value visible through unlink. | `producer/value`, `producer/key-change`, `candidates/change-key-leader` |
| G2d `lyd_compare_single`, `lyd_compare_single_schema`, `lyd_compare_schema_equal`, `lyd_compare_schema_parents_equal`, `LYD_CTX`, `lyd_node_schema` | Check NULL first. Compare pointers in one context. Foreign schemas require kind, module, name and parent presence. Check the full compiled ancestry at entry (`tree_data.c:1508-1574,1664-1693,1867-1883`). | Keep the option mask, live operand order and foreign opaque exclusion. Retain ordered generation pairs separately for each option mask. Refuse OPAQ comparisons that need omitted native schema resolution. | `incremental/foreign`, `incremental/options`, G06, existing foreign opaque refusals |
| `lyd_compare_single_data`, `lyd_compare_single_value`, `lyd_get_value`, `lyxml_value_compare`, `lyd_child`, `lysc_node_child`, `lysc_is_key` | Check stored hash unless OPAQ. Compare terminal default bits only with DEFAULTS. Compare canonical values and the first operand's leading key positions. Empty any payloads compare equal (`tree_data.c:1585-1650,1706-1816`). | Keep `candidate_tree`, `key_prefix` and the G2b prefix controls. Never reuse evidence for a temporary target, an unresolved representation or a failed operation. | `incremental/changed`, `incremental/options`, `incremental/foreign`, existing any and key-prefix refusals |
| `lyd_compare_siblings_`, `lyd_find_sibling_first`, `lysc_is_dup_inst_list`, `lysc_data_parent`, `lysc_data_node`, `lyd_first_sibling`, `lyd_parent` | Compare physical schemas before nested system-order lookup. Descend through the winner. Advance both physical positions. Compare supplied data parents before rewind. Duplicate search follows the actual winner's run (`tree_data.c:1829-1865,3181-3264`). | Keep comparison and instance candidate admission. Invalidate ancestors on changes to links, values, flags, hashes or table history. Recheck nonlocal dependencies. | `incremental/nested`, `incremental/remote`, `cursor/remote`, `candidates/equal-candidate-cycle` |
| `lyht_find`, `lyht_find_rec`, `lyd_hash_table_val_equal`, `lyd_find_sibling_schema`, `lyht_find_with_val_cb`, `lyd_hash_table_schema_val_equal`, `lyht_hash_multi` | Filter full hashes in FIFO order. Compare target first for indexed instances and candidate first for linear instances. Other indexed kinds compare only schema lineage (`tree_data_hash.c:91-117`, `hash_table.c:281-333`). | Use the actual parent's entry table. Retain the G2c schema path for duplicates. A handled miss ends the search. | `incremental/nested`, `incremental/foreign`, `read/read-detached-candidate` |
| `lyd_find_sibling_val`, `lyd_create_term`, `lyd_create_list2`, `lyd_hash`, `ly_temp_log_options`, `lyd_free_tree` | A NULL start precedes construction. A present list predicate or leaf-list value uses a temporary JSON target. Other calls select by schema (`tree_data.c:3266-3309`, `tree_data_hash.c:31-84`). | Use the pinned constructors for canonical scratch evidence. Bound text and key visits. Restore observers and logging before the public call. Preserve native constructor errors and diagnostics. | `incremental/typed`, `preconditions/read-value-foreign-opaque-subtree`, `candidates/read-value-transitive` |
| `lyd_change_term`, `lyd_unlink_tree`, `lyd_insert_child`, `lyd_free_tree`, `lyht_insert_no_check`, `lyd_insert_hash`, `lyd_unlink_hash`, `lyd_validate_all` | A completed command can change descendants or registration order without changing a root hash. | Keep the existing admission rows. Compare completed snapshots only. Retain no pointer or handle as a cache key. | `incremental/changed`, `incremental/nested`, `incremental/remote`, `incremental/options` |
| G2c selection and `LYD_LIST_FOR_INST_SAFE` (`tree_data.h:495-511`) | The macro takes a nullable start and a compiled schema. It tests even the first match by pointer and captures next before the body. | `read-run START TARGET [PARENT]` uses the same live handles, inner parent layout and `schema_read_inputs` as `read-schema`. Break on the first body. Keep the saved generation separately. | `cursor/foreign`, `cursor/move`, `cursor/safe`, `TestNativeCursorRefusals` (opaque target, opaque start parent, invalid handles) |
| `lyd_find_sibling_val`, `lyd_find_sibling_schema`, `lyht_hash_multi`, `lyht_find_with_val_cb`, `lyht_find_rec`, `lyd_hash_table_schema_val_equal`, `lyd_compare_schema_equal` | NULL value selects by schema. NULL start misses before dispatch. The actual start parent supplies storage. Filter by full hash before comparing compiled lineage. Without a table, rewind and stop at opaque data (`tree_data.c:1508-1543,3266-3309`, `tree_data_common.c:1074-1155`, `hash_table.c:281-333`). | Use the existing schema guard and live occurrence gate. The optional observation parent never redirects selection. Consumers use the entry snapshot, including retained contexts and recorded hashes. | `cursor/foreign`, `cursor/history`, `cursor/remote`, `cursor/opaque`, `TestNativeCursorRefusals` |
| `lyd_find_sibling_opaq_next`, `LYD_NAME`, `LYD_CTX` | A compiled start uses the trailing opaque block. An opaque start searches forward from itself. Every reached name must have opaque layout (`tree_data.c:3387-3421`). | Keep `opaque_read_inputs` and the existing byte transport. Cursor movement follows physical links across separators. | `cursor/opaque`, `TestNativeCursorRefusals` (mixed suffix) |
| `lyd_find_sibling_first`, typed `lyd_find_sibling_val`, `lyd_compare_single` | Keep the instance and value preconditions below. A duplicate-instance search continues at the actual winner (`tree_data.c:3213-3227`). | Bind the returned allocation only. Check remote continuation with a changed first candidate and a matching successor. | `cursor/remote`, `cursor/move` |
| `lyd_first_sibling`, `lyd_parent`, native `prev` and `next` (`tree_data_common.c:770-791`, `tree_data.h:843-856`) | Rewind through the current inner parent or the detached predecessor chain. A first node stores the tail in prev. Its logical predecessor is absent. | `read-cursor` accepts one action. Check the consulted generation before pointer access. Bound detached rewind to 4096 visits. Reject opaque parent rewind. Keep a NULL position after end. | `cursor/move`, `cursor/safe`, `TestNativeCursorRefusals` (unseeded, stale, reused, opaque parent, invalid action) |
| `LYD_LIST_FOR_INST`, `LYD_LIST_FOR_INST_SAFE`, successor test of `lys_getnext_data` (`tree_data_common.c:177-185`) | A schema selection can return a foreign first match. A continuation tests the next schema pointer. SAFE uses the saved successor even after removal. | `read-cursor run` requires a schema or run seed. Check the saved pointer separately on a SAFE step. Retained contexts own schema pointers. | `cursor/foreign`, `cursor/safe`, `TestNativeCursorRefusals` (other seed, retired successor) |
| `lyd_insert_child`, `lyd_insert_before`, `lyd_unlink_tree`, `lyd_unlink_siblings`, `lyd_change_term`, `lyd_free_tree`, `lyd_free_all`, `lyht_insert_no_check` | The existing admission and lifetime rows below still apply across a cursor step. | Keep mutations in the existing commands. Never refresh a cursor from a handle or a table slot. | `cursor/move`, `cursor/remote`, `cursor/safe`, `TestNativeCursorRefusals` |
| All commands before dispatch | Each supplied unsigned argument needs a complete decimal token, optional leading `+`, and a value from 0 through 4294967295. Only absent trailing arguments take defaults. | `command_formats`, `parse_arguments` and `uint_token` check counts, widths and numbers before reuse, handle lookup or observation. The recorded and dispatched arguments come from the same line buffer. | `G20-reads`, `G20-null`, `G20-construct`, `G20-mutate`, `G20-index`, `G20-generic`, `G20-utility`, `G20-retired`. Successful omissions and numeric limits in `TestNativeArgumentDefaults`. |
| `lyd_parse_data_mem`, `lys_parse_mem` | JSON and XML require an output handle and payload. The YANG payload is optional. Only the parser consumes the complete remaining text. | `parse_arguments` checks the handle separately and preserves interior and trailing payload bytes. | `G20-parse`, `TestNativeG2RawRequestArguments` (successful controls) |
| Synthetic `frontier` and four reuse directives | Five handles followed by optional literal `mixed`. Reuse requires the exact handle and path positions in the command table. | `parse_arguments` checks the literal, selector and count before `frontier` or `reuse_directive` resolves a handle. | `G20-frontier`, `G20-reuse`, `G20-retired` |
| `# reuse-free`, `# reuse-table-free`, `# reuse-table-next` | Directives run before request initialization. A retired handle cannot identify a live allocation or emit a boundary for the previous operation. | `reuse_directive` calls `live_handle` before selecting a node, inspecting a parent or arming reuse. Only dispatched operations use `require_handle` for tombstone boundaries. `# reuse-next` takes only a selector. | G22 covers `self`, `parent`, `child`, both table directives, a retired descendant and a reused address. |
| All calls with node handles | Live allocation and matching layout. The first sibling's `prev` points to the tail. Opaque nodes have a NULL schema and a compatible child field (`tree_data.h:812-825,832-858,993-1022`). | `driver.c:795-830,1254-1285,1453,1726-1738` checks generations, guards semantic reads of retired records and stops after free on retired links. | `candidate_inputs_test.py:124-132` (empty parser handle). Stops at `handle-tombstone-probe` and `dead-occurrence`. |
| Constructors, parsers and copies | Supply writable output storage. A result can be NULL or an existing node (`parser_data.h:251-256`, `tree_data.c:2448-2457,2493-2496`). | `driver.c:1288-1294,1465-1499,1526-1530,1537,1591-1606,1736-1739` reserves an empty or dead slot and binds the returned generation. | `custom_schema_test.py:266-271` (live output aliases) |
| `ly_log_options`, `ly_set_log_clb` | No node arguments. Supply logging flags and a callback valid for the observation period (`log.c:259-266,292-296`). | `driver.c:224-241,1384-1385` sets `LY_LOSTORE` and `LY_LOLOG` with the static logger. | library guarantees storage of the supplied settings (`log.c:262-265,295`) |
| `ly_yang_module_dir`, `ly_ctx_new`, `lys_parse_mem` | No data node. Use an output context slot, then a mutable context, schema text, known format and module slot (`parser_common.c:3702-3706`, `context.c:266-279,338-345`, `tree_schema.c:2848-2860,2897-2911`). | `driver.c:675-678,1304-1313,1386-1392,1581-1589` uses the module directory, `LY_CTX_NO_YANGLIBRARY`, `LYS_IN_YANG` and retained contexts. | library guarantees schema parsing initializes the module output (`tree_schema.c:2854-2857,2891-2894`). See missing-module refusals below. |
| `ly_ctx_get_module_iter`, `ly_err_first`, `ly_err_last`, `ly_err_clean` | Retain the context, start iteration at zero and clean only its own errors or all with NULL. Error access takes the context lock (`context.c:834-844`, `log.c:180-202,219-248`, `ly_common.c:259-266,464-466`). | `driver.c:128-133,232-235,591-599,619-627,1451,1583-1589` retains contexts, defers setup snapshots and passes NULL to clean. | library guarantees per-context iteration and error access (`context.c:837-843`, `log.c:187-201,234-238`) G2b checks the namespace, revision presence and bytes, implementation flag and latest bits for the selected modules in `read/read-prefix` and `read/read-prefix-binding`. |
| `lys_find_child` | Context, parent or module, exactly one module selector, a name and optional lengths. Parent or module supplies the effective context (`tree_schema.h:2109-2124`, `tree_schema.c:599-618`). | `driver.c:1056-1064,1484-1491` uses the destination and module name for mapping, the actual parent module for lists, zero lengths and input options. | `preconditions/list-missing-module`, `admission/dup-destination-missing` |
| `lysc_node_child`, `lysc_is_key`, `lysc_data_parent` | Compiled schema or NULL. Keys are flagged leaves. Data ancestry skips choice and case (`tree_schema.h:1775-1776,1826`, `tree_schema_common.c:1771-1790,2515-2527`). | `driver.c:1040-1041,1059-1069,1080-1097,1119-1126,1491-1494` uses compiled pointers and reads key flags after list lookup. | library guarantees NULL handling and data-parent traversal (`tree_schema.h:1775-1776,1826`, `tree_schema_common.c:1776-1778,2520-2526`) |
| `lyd_new_inner` | Top-level creation needs a module, name and output. Only a container, RPC, action or notification can match (`tree_data.h:1250-1263`, `tree_data_new.c:453-470`). | `driver.c:1391-1400,1465` uses NULL parent, checked module, output flag 0 and a result slot for bootstrap and `root`. | `preconditions/root-missing-module`. For wrong kind or name, library guarantees a lookup error (`tree_data_new.c:462-468`). |
| `lyd_new_term` | Inner parent with its module, or a top-level module and output. Resolve a leaf or leaf-list in that context (`tree_data.h:1355-1366`, `tree_data_new.c:701-723`). | `driver.c:1397-1400,1467-1476` uses the seed or a checked parent and derives its module. Optional reuse checks historical terminal storage at `driver.c:712-717`. | `input/term-parent`, `input/term-parent-opaque`, `preconditions/term-missing-module`, `input/term-reuse-target`. Library guarantees kind dispatch (`tree_data_new.c:715-720`). |
| `lyd_new_term` | JSON text by default. OUTPUT selects RPC/action output. STORE_ONLY and CANON exclude each other (`tree_data.h:1287-1292`, `tree_data_new.c:431-443,702-709,737-742`). | `driver.c:1304-1327,1398,1467-1476` bounds the string and rejects the conflicting pair. Bootstrap uses 0. | `preconditions/term-format-options` |
| `lyd_new_term` | CANON promises canonical text, or JSON if the type lacks a canonical form (`tree_data.h:1290-1292`). | `term_inputs` resolves the selected input or output schema and calls `canonical_input` on supplied CANON text, including union alternatives. | `G01-canon`, `G19-term` |
| `lyd_new_list` | Inner parent with a same-context module or a top-level module and output. Resolve a list in the same input branch as the constructor (`tree_data_new.c:503-514,533-547`). | `driver.c:1480-1495` checks parent, module, name and list kind with options 0. | `input/list-parent`, `input/list-parent-opaque`, `preconditions/list-missing-module`, `custom_schema_test.py:355-366` |
| `lyd_new_list` | Supply all key strings in schema order, JSON module names for prefixed values and no arguments for keyless lists (`tree_data.h:1311-1318`, `tree_data_new.c:549-559`). | `driver.c:1480-1499` checks exact token count and widths, inspects the first two compiled children, and passes zero or one string. `~` denotes the empty key. | `TestNativeDriverListArity/keys2`, `TestNativeDriverListArity/keys3` and extra-token cases (`data/native_custom_schema_test.go:30-51,82-90`) |
| `lyd_new_opaq`, `lyd_new_opaq2` | NULL, inner or opaque parent, matching context, name, optional text, JSON module or XML namespace and output. A JSON prefix must match its module (`tree_data.h:1441-1468`, `tree_data_new.c:972-988,1002-1016`). | `driver.c:827-830,1526,1591-1594` derives the context, passes NULL prefixes and fixed module or namespace. The XML control supplies a non-UTF-8 byte. | `input/opaque-parent`, `input/opaque-invalid-xml-parent`. Library guarantees tail insertion (`tree_data_new.c:986-988,1014-1016`). G2b checks the JSON format and the absent XML capture on the invalid-byte control in `read/read-prefix`. |
| `lyd_parse_data_mem` | Live context, terminated input, format, separate parse and validation flags, writable tree slot. No prior parent (`parser_data.h:137-145,246-260`, `tree_data.c:194-221`). | `driver.c:1304-1313,1435-1445,1537,1596-1600` uses ONLY with JSON ORDERED or XML OPAQ, validation 0. | library guarantees a fresh parse and permits empty output (`tree_data.c:216-220`, `parser_data.h:256`). Success control `read/read-empty-parser`. G2b records the ordered XML capture from `ly_store_prefix_data` (`tree_data_common.c:1380-1425`) on its live node. See `read/read-prefix` for repeated, unknown and unused declarations. |
| `lyd_parse_data_mem` | A parsed schema-backed list needs its required key prefix even with ONLY. XML uses normal insertion among newly parsed siblings (`parser_common.c:271-279,419-421`). | `driver.c:1537,1596-1600` supplies a fresh tree slot. The request supplies no pre-existing table or leader. | library guarantees the required key positions are checked (`parser_json.c:1421-1429`, `parser_xml.c:878-886`) |
| `lyd_parse_data_mem` | ORDERED requires data already in schema order (`parser_data.h:152-157`, `tree_data_internal.h:441-452`). | `json_inputs` and `json_order` check a forward compiled-schema cursor per object and list item before setting ORDERED. | `G02-order`, `G02-item` |
| `lyd_dup_single`, `lyd_dup_single_to_ctx` | Live source, optional inner or opaque parent, same top context for an ordinary copy. A mapped copy uses the target top context for its parent (`tree_data.h:1926-1953`, `tree_data.c:2044-2061,2509-2532`). | `driver.c:1147-1155,1527-1530` checks the immediate context against source or current context. Native entry checks the top context. No general source/parent inequality rule. | `input/dup-parent`, `input/dup-to-context-parent`, `preconditions/dup-parent-context`, `preconditions/dup-to-parent-context` G2b checks `ly_dup_prefix_data` (`tree_data_common.c:1252-1318`) after source release and in a new context in `read/read-prefix-binding`. |
| `lyd_dup_single` for `insert` and `remove` | The copy for an unbound handle needs a live source. No destination mapping or ancestor chain (`tree_data.c:2440-2446,2509-2519`). | `driver.c:1395-1403,1663-1677` uses the last bootstrap terminal, NULL parent and only NO_META. Optional historical reuse must identify terminal storage (`driver.c:712-717`). | `input/insert-reuse-target`. Library guarantees a terminal on successful bootstrap (`tree_data_new.c:715-733`). |
| Both copy functions | A direct copy must fit its destination. A foreign nested source maps relative to a supplied compiled parent. Other foreign mappings resolve the full data path. Preserve the allocation kind (`tree_data.c:1980-2035,2194-2243,2443-2446`). | `driver.c:1050-1064,1076-1080,1151-1157,1181` checks each mapped parent, including shallow keys and recursive children. | `preconditions/dup-parent-schema`, `admission/dup-missing-root-mapping`, `admission/dup-destination-kind-reverse`, `admission/dup-destination-recursive-kind` |
| `lyd_dup_single_to_ctx` | A mapped list must preserve keyedness, key count, names and order for the source key copy and target hash (`tree_data.c:2296-2317`, `tree_data_hash.c:47-67`). | `driver.c:1065-1072,1092-1098` walks both compiled prefixes in parallel and checks mapped child kinds. | `preconditions/dup-context-key-keyedness`, `preconditions/dup-context-key-count`, `preconditions/dup-context-key-shape`, `admission/dup-destination-key-layout` |
| `lyd_dup_single_to_ctx` via `lyd_dup_r` | A foreign terminal supplies canonical text to the mapped type with STORE_ONLY. Same-context copies use the type's duplicate callback (`tree_data.c:2276-2296`). | `duplicate_tree` obtains the source text with `lyd_get_value` and passes the actual destination-relative schema to `canonical_input` before output preparation. | `G19-binary`, `G19-relative`, `G19-length`, `G19-leafref` |
| `lyd_dup_meta_single_to_ctx`, `ly_ctx_get_module`, `lyd_get_meta_annotation`, `lyplg_ext_get_storage` | Each copied annotation needs its defining module at the exact revision and a compiled type accepting the source canonical text (`tree_data.c:1352-1371,2244-2256,2440-2442,2559-2614`, `context.c:887-922`, `plugins_exts.c:540-557`). | `duplicate_metadata` checks each lookup before reading storage. `canonical_typed_input` uses the destination annotation type and mapped node as context. The built-in `yang:lyds_tree` accepts empty canonical text (`plugins_types/lyds_tree.c:37-74,117-129`). | `G21-missing`, `G21-revision`, `G21-second`, `G21-canonical`, `G21-binary`, `G21-length`, `G21-union`, `G21-ancestor`, `G21-descendant`, `G21-terminal`, `G21-shallow-key`, `G21-ancestor-key` |
| `lyd_dup_get_local_parent`, `lyd_dup_r`, `lyd_dup` | Validate each copied key, even for shallow lists and newly created ancestors, and every recursively copied terminal. A key lookup with a local parent copies no source text (`tree_data.c:2297-2317,2380-2393,2448-2458`). | `duplicate_inputs` and `duplicate_tree` share one visit count across the parent chain, keys and children. Only the outer key lookup goes directly to `duplicate_key` after mapping. | `G19-key`, `G19-detached-key`, `G19-parent-key`, `G19-return-key`, `G19-recursive` |
| `lyd_value_store`, `lyd_value_get_canonical`, `lysc_get_type_plugin`, plugin `free`, `ly_temp_log_options` | Validate with JSON storage and compare the canonical bytes. Tree-dependent references can await resolution (`tree_data_common.c:481-536,971-978`, `plugins.c:145-159`, `log.c:268-276`). | `canonical_store` uses the destination context and type and frees every successful scratch value. `canonical_input` restores logging and observation before native dispatch or refusal. | `G19-length`, `G19-leafref`, `G19-relative` |
| `union_find_type`, `lyplg_type_store_binary` | CANON tries earlier union members before the JSON winner. Binary skips its encoding check in this format (`plugins_types/union.c:322-355,488-506`, `plugins_types/binary.c:295-334`). | `union_input` follows compiled members and leafref targets up to the selected type. For an earlier binary member, `canonical_store` checks JSON encoding separately, allowing a length mismatch to select a later member. | `G19-union`, `G19-fallback`, `G19-term` |
| Both copy functions | WITH_PARENTS uses an actual matching ancestor, including choice/case ancestry across contexts. Copied links must fit their parents. A parentless source skips the chain (`tree_data.c:1554-1573,2365-2419,2440-2442`). | `driver.c:1104-1110,1159-1180` checks every copied link, the final match and the foreign opaque pair before comparing schemas. | `preconditions/dup-ancestor-schema`, `preconditions/dup-opaque-ancestors`, `admission/dup-missing-ancestor-mapping`, `admission/dup-copied-parent-ancestry`, `admission/dup-matched-parent-ancestry` |
| Both copy functions | RECURSIVE copies children. Shallow keyed lists and copied list ancestors still require each key at its physical position (`tree_data.h:1908-1913`, `tree_data.c:2300-2317,2386-2392`). | `driver.c:1081-1098,1174-1181` checks required key schemas and parents from the first child, including opaque interruptions. | `admission/dup-list-key-prefix`, `admission/dup-list-recursive-key-prefix`, `admission/dup-key-copied-ancestor-order`, `admission/dup-nonkey-parent-key-prefix` |
| Both copy functions | Key copying and hashing consume the entire leading key sequence (`tree_data.c:2311-2317`, `tree_data_hash.c:56-66`). | `duplicate_tree` calls `key_prefix` on shallow, recursive and copied ancestor lists. The scan rejects extra or late keys. | `G03-extra-key`, `G03-recursive` |
| Both copy functions | A source key with a local parent reuses that list's key. Its schema and ancestry must match (`tree_data.c:2448-2454`, `tree_data_common.c:1126-1141`). | `driver.c:1116-1129,1181-1183` checks the mapped key and list, compiled ancestry and presence in the existing prefix or copied ancestor. | `admission/dup-key-destination-kind`, `admission/dup-key-destination-nonkey`, `admission/dup-key-destination-ancestry`, `admission/dup-key-destination-order`, `admission/dup-key-opaque-ancestor` |
| Both copy functions | The actual schema lookup must return the intended existing key (`tree_data.c:2450-2453`, `tree_data_common.c:1101-1141`). | `duplicate_inputs` checks the whole destination. `duplicate_key` checks the physical key and the first matching record with `sorted_leader_matches`. | `G04-key-winner`, `G04-mapped-winner` |
| Both copy functions | A key with no local parent can be copied alone only without WITH_PARENTS (`tree_data.c:2365-2368,2448-2458`). | `duplicate_inputs` rejects a detached key with WITH_PARENTS before resolving the optional parent. | `G05-detached`, `G05-mapped` |
| `lyd_new_term`, `lyd_dup_single`, `lyd_dup_single_to_ctx`, `lyd_compare_single` | Term options use OUTPUT, STORE_ONLY and CANON. Copy options are RECURSIVE, NO_META, WITH_PARENTS, WITH_FLAGS, NO_EXT, WITH_PRIV and NO_LYDS. Comparison uses FULL_RECURSION, DEFAULTS and OPAQ (`tree_data.h:1287-1304,1846-1855,1908-1922`). | `uint_token` bounds the unsigned conversion. `term_inputs`, `duplicate_inputs` and the `equal` branch enforce their own documented masks. | `G06-term`, `G06-dup`, `G06-mapped`, `G06-equal`, `G06-overflow` |
| `lyd_insert_child` | Live inner or opaque parent and live child. Only a detached first sibling moves its whole suffix. Each moved node needs a matching context and compatible compiled parent, and must be unlinkable (`tree_data.h:249-250,1663-1674`, `tree_data.c:1064-1089,1097-1108`). | `driver.c:827-830,1032-1043,1533` checks the selected nodes, attached keys and data parents when both schemas exist. | `input/attach-parent`, `preconditions/attach-context`, `preconditions/attach-list-key`, `preconditions/attach-schema-parent` |
| `lyd_insert_child`, `lyd_insert_before` | No moved allocation can be its own parent or an ancestor of its destination. The explicit anchor and moved node must differ, even through aliases (`tree_data.c:629-645,661-668,1094-1108,1142-1145`). | `driver.c:973-979,1038-1042,1195-1200,1533-1534` walks actual parents and compares pointers. | `preconditions/attach-self`, `preconditions/attach-ancestor`, `preconditions/attach-sibling-ancestor`, `preconditions/before-self`, `preconditions/before-ancestor`, `custom_schema_test.py:253-265` |
| `lyd_insert_before` | Move one node. Contexts match. A compiled node must be a user-ordered list or leaf-list with matching schema for a compiled anchor and compatible destination ancestry (`tree_data.h:1690-1701`, `tree_data.c:1139-1158`). | `driver.c:1198-1204,1534` checks both handles, ordering, schema and the anchor's actual compiled parent, including for an opaque anchor. | `input/before-node`, `preconditions/before-context`, `preconditions/before-order`, `preconditions/before-schema`, `admission/before-opaque-anchor-ancestry` |
| `lyd_insert_before` | Physical keys come first, sorted instances stay together and opaque siblings belong at the end (`tree_data.h:210-217`, `tree_data.c:557-563,629-645`, `tree_data_sorted.c:1060-1068`). | `before_inputs` checks the moved kind, the opaque suffix and the compiled predecessor after excluding the moved node. A compiled insertion must keep schema order. | `G07-key`, `G07-run`, `G07-tail` |
| `lyd_new_term`, `lyd_insert_child`, `lyd_dup_single_to_ctx` | Inserting a key changes the owning list's hash once the required prefix exists (`tree_data.c:683-702,837-843`, `tree_data_hash.c:54-67`). | `term_inputs`, `attachment_inputs` and `duplicate_tree` exclude new keys in complete lists and nonkey-to-key mappings. Existing key reuse goes through `duplicate_key`. | `G08-term`, `G08-attach`, `G08-map` |
| `lyd_unlink_tree`, `lyd_unlink_siblings`, `lyd_free_tree` | No attached list key may be removed independently. Sibling removal includes the entire following suffix (`tree_data.c:864-878,1265-1299`, `tree_data_free.c:264-278`). | `driver.c:1186-1193,1532,1535,1705-1713` checks the single node or every suffix node before entry, also for free without reuse. | `preconditions/unlink-list-key`, `preconditions/detach-list-key`, `preconditions/free-list-key` |
| `lyd_free_all`, `lyd_free_tree` | Any member identifies the whole root sibling set for free-all. Tree free covers only the selected subtree (`tree_data.h:1734-1753`, `tree_data_free.c:276-300,310-321`). | `driver.c:1131-1145,1705-1714` checks optional inner or terminal reuse by common first root sibling or ancestry. Self is valid. | `preconditions/free-root-unrelated-reuse`, `preconditions/free-unrelated-reuse`, `input/free-reuse-owner`, `input/free-root-reuse-owner`. Library guarantees inner tables are freed before children (`tree_data_free.c:234-241`). |
| `lyd_change_term` | A compiled leaf or leaf-list and JSON text. A changed leaf-list value targets itself. A changed attached key targets its owner. An ordinary leaf or detached key has no reorder step (`tree_data_new.c:1139-1156,1212-1225,1285-1300`). | `driver.c:1005-1014,1319-1326,1536` checks terminal kind, bounds the token and selects the reorder target. | `input/change-target`, `input/change-target-opaque`. Library guarantees value parsing and the equal-value branch (`tree_data_new.c:1212-1225,1287-1292`). |
| `lyd_change_term` | Both reordering and hash-only key changes need the correct list owner and its intact key prefix (`tree_data_new.c:1141-1142,1156-1193`, `tree_data_hash.c:47-67`). | `change_inputs` calls `key_prefix` with the exact key pointer before selecting the hash-only or sorted branch. | `G09-rehash`, `G09-owner` |
| `lyds_is_supported`, `LYD_NODE_IS_ALONE` | The sorting predicate identifies system-ordered leaf-lists and keyed lists. The singleton test inspects the linked node's predecessor and optional successor (`tree_data_sorted.h:48-65`, `tree_data.h:520-529`). | `driver.c:907-914,995-1000,1007-1014,1350-1360` checks the change target's predecessor and calls the sorting predicate on mixed siblings. | library guarantees `lyds_is_supported` returns false for other kinds and opaque nodes (`tree_data_sorted.c:984-996`). Successful hash-only controls `candidates/change-remote-last`, `candidates/change-key-singleton`. |
| `lyd_new_term`, `lyd_new_list`, `lyd_dup_single`, `lyd_dup_single_to_ctx`, `lyd_insert_child` | Insertion anchors must belong to the destination and context. A sorted lookup needs the first physical instance. Table lookup takes the first matching record. Linear lookup stops at opaque data (`tree_data.c:522-535,820-831,990-1003`, `tree_data_common.c:1101-1141`, `hash_table.c:293-297`). | `driver.c:845-915,935-951,1036,1151,1471,1495` checks all records for owner and context, probes the schema hash for each sorted run and checks the linear opaque barrier. | `candidates/term-leader`, `candidates/list-leader`, `candidates/dup-leader`, `candidates/dup-context-leader`, `candidates/attach-leader`, `remote-last` |
| `lyd_unlink_tree`, `lyd_unlink_siblings`, `lyd_free_tree`, `lyd_insert_child` | The first sorted instance supplies itself. A later one needs its source leader for removal or splitting (`tree_data.c:1103-1107,1250-1278`, `tree_data_sorted.h:117-127,144-156`). | `driver.c:981-1001,1036-1037,1186-1192` checks the source parent or detached prefix. A same-parent move shares its destination check. | `candidates/unlink-sorted-leader`, `candidates/detach-siblings-sorted-leader`, `candidates/free-sorted-leader`, `candidates/attach-source-leader`, `candidates/unlink-linear-leader` |
| `lyd_change_term` | A non-singleton sortable target needs a source and reinsertion destination, including when changing the first instance (`tree_data_new.c:1156-1177`). | `driver.c:981-991,1005-1015` checks the parent destination or walks back over the detached prefix before entry. | `candidates/change-two-instances`, `candidates/change-key-leader`, `candidates/change-detached-leader` |
| `lyd_insert_child` | Bulk merge takes the first source and destination instances and dispatches on their respective sorting trees (`tree_data_sorted.h:159-174`, `tree_data_sorted.c:1702-1725`). | `driver.c:1330-1363,1533` stops before merging a source tree into a matching destination without one. | Stop `merge2-before` at `boundary.merge2-driver-safe-prefix` |
| `lyd_new_list`, both copy functions, `lyd_insert_child`, `lyd_change_term`, `lyd_unlink_tree`, `lyd_unlink_siblings`, `lyd_free_tree` | When sorting compares lists, both operands need their own full key prefixes. The comparator reads the first physical children as terms, then further keys in lockstep (`tree_data_sorted.c:234-269,796-804,953-973`). | `candidate_tree`, `physical_runs` and `duplicate_tree` check each participating list with `key_prefix`, including existing peers, source runs and detached sets. | `G10-peer`, `G10-source`, `G10-opaque-peer` |
| `lyd_new_term`, `lyd_new_list`, both copy functions, `lyd_insert_child`, `lyd_change_term`, `lyd_unlink_tree`, `lyd_unlink_siblings`, `lyd_free_tree`, `lyd_validate_all` | All instances of one schema form a run with one first instance. A linear lookup must reach that same leader (`tree_data_sorted.h:24-32,58-65`, `tree_data_sorted.c:1059-1068`, `tree_data_common.c:1117-1141`). | `run_input` tracks schema identities per sibling set. `physical_runs` checks detached bulk sources and the whole run on first-instance removal. | `G11-runs`, `G11-bulk` |
| Both copy functions and later sorted operations | NO_LYDS selects last-by-schema insertion. An existing sorting tree must still represent its run when later used (`tree_data.h:1919-1922`, `tree_data.c:816-823,2461-2463`, `tree_data_sorted.c:1230-1247,1341-1355`). | `duplicate_inputs` identifies the NO_LYDS destination. `run_input` prevents bypass and checks leader ownership. `run_members` matches the in-order tree to the physical run. | `G12-no-lyds`, `G12-mapped`, `G12-members` |
| `lyd_change_term`, same-parent `lyd_insert_child` | On reinsertion the winner must be the first remaining instance. Removing the old first instance changes its schema record (`tree_data_new.c:1161-1176`, `tree_data.c:1103-1105`, `tree_data_hash.c:225-244`). | `change_inputs` and `attachment_inputs` call `promoted_leader` to check the first surviving schema match after full and simple hash removal, including checked shrink. | `G13-promote`, `G13-move`, `G13-survivor` |
| `lyd_new_term`, `lyd_new_list`, both copy functions, `lyd_insert_child`, `lyd_change_term`, `lyd_validate_all` | Schema-order insertion looks for the first instance of the nearest following schema, including user-ordered instances (`tree_data.c:522-535,720-730,784-795`). | `run_input` checks the first physical instance of each indexed schema with `sorted_leader_matches` and checks linear reachability across opaque barriers. | `G14-anchor`, `G14-missing` |
| `ly_value_prefix_next` | Pass a readable start, an explicit end at the byte limit and writable length, flag and next slots. The decoder can read ahead on a truncated character (`ly_common.c:1259-1402`). | `value_prefix_scan` accepts exactly one lowercase hex argument of 0 through 511 bytes after decoding. It supplies four trailing zero bytes and checks forward progress. This option is separate from the 46 replay commands. | `prefix_scanner` refuses missing, extra, odd, nonhex, uppercase and oversized inputs with exit 4 before output. `TestValuePrefixNativeScanner` compares every offset and status, including a leading zero and an interior zero. |
| `lyd_compare_single` | Operands can alias or be NULL. Different contexts are supported. Foreign parent comparison needs compiled schemas. Nonempty anydata/anyxml comparisons depend on both payload representations (`tree_data.h:1858-1869`, `tree_data.c:1561-1567,1668-1688,1786-1808,1872-1882`). | `driver.c:877-897,919-937,953-958,1615-1619` preserves NULL dispatch and operand order, rejects foreign opaque combinations and requires empty any payloads throughout physical and table candidates. | `preconditions/equal-any-representation`, `preconditions/equal-any-representation-reverse`, `preconditions/equal-foreign-opaque`, `preconditions/equal-foreign-opaque-reverse`, `candidates/equal-retained-any`, `candidates/equal-retained-any-reverse`, `candidates/equal-retained-foreign-opaque`, `candidates/equal-retained-foreign-opaque-reverse`, `candidates/equal-candidate-cycle` G2b checks both operand orders in `read/read-empty-prefix`, `read/read-retained-diagnostics`, `read/read-prefix` and `read/read-prefix-binding`. See `lyd_compare_single_value` (`tree_data.c:1585-1650`) and `lyxml_value_compare` (`xml.c:1350-1445`). |
| `lyd_find_sibling_first` | Live target, nullable start, no distinctness constraint. A compiled parent-schema mismatch is a miss. Indexed search needs a nonzero target hash. Indexed duplicate-instance lookup compares target first with full recursion. Linear lookup compares candidate first (`tree_data.c:3187-3249`). | `driver.c:960-971,1540-1552,1564-1576,1623-1632` checks the target, actual sibling set and parent table. The optional inner owner on `read-*` is for observation only. NULL start bypasses candidate checks. | `input/read-instance-parent-opaque`, `preconditions/instance-foreign-opaque`, `preconditions/instance-foreign-opaque-reverse`, `candidates/instance-transitive`, `candidates/instance-reverse-transitive`, `candidates/read-instance-transitive`, `candidates/read-instance-reverse-transitive`. Library guarantees NULL-start and parent-mismatch misses (`tree_data.c:3189-3204`). |
| `lyd_find_sibling_schema`, `lyd_find_sibling_val` | A data schema is required even for NULL siblings. Choice and case are invalid. Schema-only lookup can observe foreign records without using their values (`tree_data_internal.h:119-130`, `tree_data_common.c:1074-1109,1126-1141`, `tree_data.c:3273-3280,3302-3305`). | `driver.c:1208-1212,1564-1579,1623-1633,1649-1653` checks the schema, requires an empty inner owner for NULL probes and requires an inner parent if the start has a parent. The direct schema call always has NULL siblings. | `input/null-reads-owner`, `input/null-reads-target`, `input/read-schema-parent`, `input/read-value-parent`, `input/schema-owner`, `input/schema-target`, `preconditions/read-schema-null-start-opaque-target`, `preconditions/read-value-opaque-target`, `preconditions/read-schema-opaque-parent`, `preconditions/read-value-opaque-parent` |
| `lyd_find_sibling_val` | NULL requests schema lookup. Text selects a leaf-list value or all keys of a keyed list, in any predicate order. Keyless lists have no key predicates. Length 0 uses the terminator. Other schema kinds ignore the text (`tree_data.h:2340-2358`, `tree_data.c:3284-3305`). | `driver.c:1569-1579,1625-1633,1653` guards typed comparison candidates before native parsing. The NULL probe bypasses the deliberately invalid text. | `preconditions/read-value-foreign-opaque-subtree`, `candidates/read-value-transitive`. Library guarantees predicate parsing and key count checks (`tree_data_new.c:162-171`, `path.c:636-657,703-714`). |
| `lyd_compare_single`, `lyd_find_sibling_first`, typed `lyd_find_sibling_val`, `lyht_find_next` | Nonrecursive keyed comparison uses physical positions for the left schema's keys. Recursive matching can reach another indexed lookup (`tree_data.c:1758-1783,1841-1858,3210-3233`, `tree_data_hash.c:107-114`). | `candidate_tree` checks both operand prefixes. `comparison_inputs` checks recursive left targets against right indexes. `instance_inputs` checks the actual indexed target, using `typed_hash` for text. | `G15-left`, `G15-right`, `G15-instance`, `G15-typed`, `G15-next`, `G15-zero`, `G15-typed-zero`, `G15-list-zero`, `G15-recursive` |
| `lyd_find_sibling_opaq_next` | Non-NULL name and nullable start. A compiled start selects the opaque tail. An opaque start scans forward through opaque nodes until a match or end (`tree_data.c:3390-3420`). | `driver.c:1234-1251,1542-1552,1627-1634` follows that dispatch and checks every visited node up to the first match. | `input/read-opaque-parent`, `preconditions/opaq-find-schema-suffix`, `preconditions/read-opaque-schema-suffix` |
| `lyd_validate_all` | Writable tree slot, same context, standard data, PRESENT for modules with data. Validation may remove nodes or replace the root (`parser_data.h:86-91,208,442-455`, `validation.c:2286-2298`). | `driver.c:1017-1029,1717,1736-1739` checks the current context, walks from the first top-level sibling, passes the requested slot with NULL diff and refreshes it. | `preconditions/validate-context`. Library guarantees final checks for unexpected operation nodes (`validation.c:1824-1843`). |
| `lyd_validate_all` | Duplicate checks and implicit insertions can select candidates anywhere in the tree. Sorted defaults require a local leader (`validation.c:651-674,2070-2084,2155-2171`, `tree_data_new.c:1997-2010`). | `driver.c:877-915,1017-1030,1717` applies the destination walk to every top-level sibling, including for a child start. | `candidates/validate-retained`, `candidates/validate-parent-retained`, `candidates/validate-sibling-retained` |
| `lyd_validate_all` | Validation expects complete list keys. New-node checks stop at opaque data and compare keyed instances (`parser_data.h:120-128,189-194`, `validation.c:651-674,1021-1051`). | `validation_inputs` applies `candidate_siblings` to the full root set. `key_prefix` and `run_input` require complete keys and an opaque tail at each level. | `G16-keys`, `G16-tail` |
| `lyd_validate_all` | Indexed duplicate checking assumes an inner parent and an equivalent record for the new node at its hash (`validation.c:623-628,645-659`, `hash_table.c:343-347`). | `candidate_siblings` checks the parent layout. `validation_record` probes the instance bucket and uses native semantic equality for distinct records. | `G17-membership`, `G17-equivalent`, `G17-parent`, `G17-collision` |
| `lyd_print_mem` | Output address, subtree root, supported format and printer options (`printer_data.h:154-163`, `printer_data.c:88-102`). | `driver.c:1719` passes a local output address, live node, JSON and SHRINK. | `candidate_inputs_test.py:124-132` (empty handle). Library guarantees single-root printing without SIBLINGS (`printer_json.c:1155-1168`). |
| `lyd_child`, `lyd_parent`, `lyd_first_sibling` | Accept NULL or a live linked node. The child accessor exposes inner and opaque children. Rewind uses the parent's first child or the detached predecessor chain (`tree_data.h:1012,1047,1060-1077`, `tree_data_common.c:770-791`). | `driver.c:370-389,722-728,960-978,1134-1142,1237-1244,1267-1284,1602-1606,1716` follows live links. The `child` command requires an inner or opaque parent and a present ordinal. | `input/child-parent`, `input/reuse-child`. Library guarantees NULL handling and the shared child layout (`tree_data.h:1012,1047,1063-1076`, `tree_data_common.c:775-783`). |
| `LYD_CTX`, `LYD_NAME`, `lyd_get_value` | Context and name require a non-NULL node. Terminal text uses initialized typed storage. Opaque storage has its own fields (`tree_data.h:518,929,1191-1207`). | `driver.c:522-540,803-830,923-927,1247-1250` checks live storage, accesses terminal values only for compiled terms and uses the name macro on the opaque scan. | library guarantees kind-specific access and terminal storage on successful creation (`tree_data.h:518,929,1198-1206`, `tree_data_new.c:62-77`) |
| `LYD_VALUE_GET` | The output pointer type must match the value's representation. Native sorting uses the `yang` module's `lyds_tree` annotation (`tree_data.h:582-593,734-736`, `tree_data_sorted.c:1166-1178`). | The `context` branch excludes conflicting declarations. `sorting_tree` checks the built-in annotation and actual compiled type before snapshots, membership checks and merge dispatch. | `G18-annotation` |
| `lyd_child`, `LYD_CTX` in synthetic `frontier` | Preserve live, acyclic, same-context links and distinct allocations with a consistent first child and tail (`tree_data.h:249-250,843-856`). | `driver.c:1501-1524` requires a table-free container and four distinct compiled children, checks ancestry, original ownership, detached links and coverage. Synthetic placement deliberately permits other schema parents. | `input/frontier-owner`, `input/frontier-child`, `preconditions/frontier-context`, `preconditions/frontier-cycle`, `preconditions/frontier-linked`, `preconditions/frontier-abandoned-child`, `admission/frontier-aliased-child` |
| `lyd_insert_hash`, `lyd_unlink_hash` | Pass the live node while parent and sibling links still identify its position. The first list or leaf-list instance also uses the schema hash (`tree_data_internal.h:698-713`, `tree_data_hash.c:132-159,173-201,212-244`). | `driver.c:803-813,1505-1524,1704` requires a live handle. Synthetic `I` and `U` intentionally exercise registration independently of physical linking. | library guarantees early returns for no parent, no schema or opaque parent and handles missing removal as a native diagnostic (`tree_data_hash.c:173-176,212-222`) |
| `lyht_hash_multi` | Start at zero, chain byte spans, finish with NULL (`hash_table.h:34-47`). | `driver.c:845-849,859,1657` hashes module then schema name with their actual lengths and NULL/0. | library guarantees the same schema hash construction (`tree_data_common.c:1103-1106`) |
| `lyht_new`, `lyht_free` | Power-of-two size, nonzero value size, equality callback and resize mode 0 or 1. Free only a live table with an optional value destructor (`hash_table.h:76-86`, `hash_table.c:118-135,181-199`). | `driver.c:1394-1400,1454-1460` checks size up to 32768 and mode before replacement, uses pointer-sized records, the native callback and no destructor. | `preconditions/new-capacity`, `preconditions/new-mode`. Library guarantees minimum-size normalization including zero (`hash_table.c:118-123`). |
| `lyht_insert`, `lyht_insert_no_check` | Live table, address of a node pointer and a hash. Only checked insertion tests for an existing value before needing a free slot (`hash_table.h:177-202`, `hash_table.c:394-419,459-469`). | `driver.c:1608-1613,1662-1686,1703` checks inner owner/table or generic table and compiled payload. A separate hash source can alias the payload. | `input/record-owner-opaque`, `input/record-as-owner`, `preconditions/record-opaque`, `preconditions/record-as-opaque`, `preconditions/insert-opaque`. Capacity stop `free-slot-cap`. |
| `lyd_hash_table_val_equal` via `child_callback` | Two pointer records. Modification mode compares addresses, including equal pointers. Semantic lookup needs a compiled first operand and compatible comparison candidates (`tree_data_hash.c:91-116,192-196`). | `driver.c:1397-1400,1610-1613,1664-1667,1677-1685` captures the children callback and passes mode 1 for the direct full-table probe. | library guarantees pointer-only comparison in mode 1 (`tree_data_hash.c:96-105`). Semantic refusals appear under `lyht_find_next`. |
| `lyht_remove`, `lyht_remove_with_resize_cb` | Table, address of the stored value type, hash and optional resize callback. A miss is a native result (`hash_table.h:222-232`, `hash_table.c:471-484,510-535`). | `driver.c:258-265,274-281,1663-1677,1686-1702` uses the live generic table and compiled pointer. Both wrappers forward the original arguments. | `preconditions/remove-opaque`. Library guarantees ENOTFOUND for a miss (`hash_table.c:481-484`). |
| `lyht_find_next`, `lyht_find_next_with_collision_cb` | Start from a previously found value and hash. Resolve it in modification mode before comparing subsequent records in semantic mode (`hash_table.h:149-159`, `hash_table.c:343-381`). | `driver.c:266-273,282-289,1214-1232,1661` forwards wrapper arguments, verifies the initial pointer/hash and candidate trees, then uses each returned value for at most 1024 steps. | `preconditions/find-next-missing-record`, `preconditions/find-next-opaque`, `candidates/find-next-transitive` |
| `lyht_get_rec` | Use the table's record buffer, stride and a valid slot (`hash_table_internal.h:97-101`). | `driver.c:473-490,503-508,640-645,859-866,881-887,1220-1225,1679-1683,1691-1695` bounds request and snapshot scans. The before-resize hook follows native chains. | library guarantees the old bucket links are still available at resize entry (`hash_table.c:220-223,244-254,408-418,494-509`) |

### Live request controls for G01 through G22

Each refusal compares the complete decoded prefix against a separate
successful run on the same build and in the same mode. Both native builds
run in quiet and events modes. The neighbouring controls include a normal
end of iteration, an unequal comparison with reversed operands, valid
canonical input and a distinct equivalent validation record.

The fixtures use deterministic data. XML ONLY supplies an extra physical key
without an earlier invalid insertion. The mixed frontier isolates the
opaque-first peer and validation tail after G07 blocks their old public
setup. The strings `eaQcEO` and `aQ9fut` give zero instance hashes for
`m:ll` and `m:i`. The typed check uses the constructors selected by
`lyd_find_sibling_val` (`tree_data.c:3266-3309`). It frees each temporary
and restores observation and logging before the actual read. Invalid
value text still reaches the public API for its diagnostics.

`G17-collision` stops before validation of an unregistered instance.
The successful `collision-build` schedule restores it with `I 14` before
validation and observes the later schema miss after the value change.
The checks apply to this test driver only. They leave native algorithms,
production mutations, public APIs and the golden corpus unchanged.

G19 pairs incompatible mappings with compatible copies. It checks both
orders of binary and string in a union and distinguishes a copied ancestor
key from a key already present at the destination. G20 includes the live
`read-instance 2 2 bad` request, malformed required and optional tokens,
surplus arguments and malformed requests involving a retired handle.
`check_test.py` compares the complete command inventory, numeric positions
and accepted argument counts with the independent Python evidence contract.

G21 follows the copy walk through new ancestors, shallow list keys and
recursive children. NO_META also applies to the ancestor chain. Same-context
copies, opaque attributes, matched parents and keys found in an existing
parent need no cross-context annotation check. Successful controls check
the returned node's metadata, including a compatible change of type and
the built-in sorting annotation. G22 compares each refusal with a separate
run ending at the last completed request, including after address reuse.

The request parser uses the existing 1023-byte line limit and six argument
slots. In `candidate_work_test.py`, main (`a10a82a`) and this driver process
3,576 numeric fields for 256 children plus 638 repeated table records,
with zero parser allocations in either insertion order. Main has no mapped
copy guard. With NO_META the mapped root and 256 eight-byte values cost 2,562 visits
and 256 temporary allocations in both orders, with or without the repeated
records. The shared 4,096-visit limit charges each checked value byte and
each visited union alternative. The 1,024-child request stops at 4,094 visits
before storing value 410. The probe also tests exact fit and one visit short.

With one `b` annotation per child, the same copy costs 3,609 visits and
512 allocations in either order, with or without the repeated records.
The same limit covers each annotation, preceding extension entries, name
bytes and canonical value bytes. The sorting annotation costs 23 visits.
At 1,024 children the driver stops at 4,091 visits and 581 allocations
before storing terminal 291. Both revisions check 894 live handles with
zero allocations. The new driver also refuses 894 retired directives at
the same address with zero allocations. Main has no reuse directives.

## G2 part 2 value-prefix evidence

The test driver exposes the pinned scanner directly. For example, run
`.build/driver --value-prefix 613a00` from this directory in the dev container.
The first call returns prefix `a` and offset 2. At offset 2 the zero byte
terminates the scan successfully. The scanner returns EINVAL for `6100`.
The oracle test checks 157 inputs and 324 calls per build, including QName
boundaries, noncanonical four-byte encodings and truncated characters.

The observer reads the ordered `lyxml_ns` entries only on a live XML node
with value-prefix data. A null prefix denotes the default namespace.
An empty array denotes a captured empty set. An unbound node has no array.
Each entry uses the existing hex byte transport. The normalized allocation
identity carries the capture, including after an alias or handle reuse.

The `# prefix-case` header selects explicit operation and context expectations
for each of the four request files. The validator checks parser bytes separately.
Generic XML validation follows the compiled node layout and checks every live
opaque capture through later observations, including safe terminal snapshots.
The allocation registry marks unfinished recursive opaque parents as
`constructing` only during instrumented duplication. The validator binds
each copy to its requested source and destination and checks the ordered
capture before and after the copy. Existing list keys can alias the local key.
The unmodified build has no allocation hook or comparison entry callback.

The Python checker pins the ordered verdicts. The instrumented `read.compare`
record identifies the arguments entering `lyd_compare_single` for each equality.
The Go test resolves both operands from the preceding completed snapshot.
It retains each module inventory from bootstrap or a completed context switch.
The four files contain 35 comparisons with 34 XML kernel calls and one NULL
control per build and mode. Compiled schema comparisons and
`LYD_COMPARE_OPAQ` schema resolution have separate controls. The model uses the existing hash allowance for scanner
bytes, namespace and module visits, and byte comparisons. It scans XML
tokens on both sides and uses only the first colon for mixed pairs.
A zero-length mixed prefix produces LY_ENOT with LY_EINVAL in the retained
context and the same message in the log. Resource failures return separately.

The test-only Go symbols map to the following libyang v5.8.6 sources.

| Source | Test symbol |
| --- | --- |
| `ly_value_prefix_next`, `ly_getutf8` (`ly_common.c:1259-1402`), `is_xmlqnamestartchar`, `is_xmlqnamechar` (`xml.h:33-51`) | `nativePrefixPay.scan`, `nativePrefixPay.character`, `nativePrefixName` |
| `lyxml_ns_get` (`xml.c:255-281`), `ly_xml_resolve_prefix`, `ly_resolve_prefix` (`tree_schema.c:171-227`), `ly_ctx_get_module_implemented_by`, `ly_ctx_get_module_latest_by` (`context.c:931-981`) | `nativePrefixPay.resolve`, `nativePrefixPay.values` |
| `lyxml_value_compare` (`xml.c:1350-1445`), `lyd_compare_single_value` (`tree_data.c:1585-1650`) | `nativePrefixPay.xmlEqual`, `nativePrefixPay.compare`, `nativePrefixPay.values` |

These controls leave production code, existing foreign opaque request
refusals, recursive selection, table mutations and golden files unchanged.

## G2c cursor evidence in the test driver

Each `read-schema`, `read-run`, `read-opaque`, `read-instance` or `read-value`
replaces one cursor, even on a miss. Other commands leave it in place.
The cursor holds allocation generations and the selecting operation.
Its current position belongs to the winner's current siblings. A detached
singleton has itself as raw prev. The explicit PARENT on a selection
chooses the table to observe. The native call always receives START.

Use `read-cursor ACTION` to take one step. Each step reports the consulted
generation, result, actual parent, raw prev, next and visit count. A step
captures the next generation for a later `saved` step. A NULL position
returns ENOTFOUND. Retirement of the consulted generation refuses the request
before output, even after address or handle reuse.

| ACTION | Effect |
| --- | --- |
| `stay` | Observe the same allocation after intervening changes. |
| `next`, `prev` | Move one physical link. Stop at the ends. |
| `first` | Rewind the current siblings. |
| `run` | Advance only if next has the requested schema pointer. Use after `read-schema` or `read-run`. |
| `saved` | Resume at the captured successor. A `read-run` seed also requires the same schema pointer. |

G2c covers selection by schema and opaque name, the first macro body,
and movement from all five results. It isolates the same-schema continuation
rule of getnext-data. Schema enumeration, macro callers in validation and
diff, physical writes and ownership remain with their design-18 stages.
G2d owns typed target construction, instance dispatch and incremental
recursive comparison. Its two sibling cursors advance independently of a
nested selection. G2c takes the native instance/value verdict as input.
The cursor commands never write the data tree, a table or a handle.

Each completed snapshot refreshes the generation numbers of the links
already emitted by `node_json`. The driver checks the destination pointer
against that generation on each move. The reported visits count positions
examined during admission, including each detached predecessor before
`lyd_first_sibling`. A NULL step visits zero positions. The Go replay borrows
the preceding snapshot by generation. It pays the existing hash allowance
for each lookup, byte comparison and hash chunk. A failed step returns the
original position. No cursor retains a tree or an earlier snapshot.

The six requests in `cases/cursor` cover movement, saved successors, foreign
schemas, mixed opaque siblings, remote lookup and table history. The remote
and history cases use synthetic registrations. They make no public reachability
claim. Each paragraph of `refuse.calls` is an independent refusal with the last
line removed for the prefix control. Paragraphs 6 and 7 force address reuse.
Both consumers check both builds in quiet and event modes. The checker
also pins the complete sequence of expected winners by current binding.
The custom-schema sweep includes `read-run` in the three-context input
matrix and the alias controls. It follows the first macro body with
`read-cursor stay` for each generated schema.

`cursor_work_test.py` measures selection and result emission outside the
common snapshot pass. The duplicate-heavy inputs use forward and reverse
order. The columns count pointer comparisons in `identity` and calls to
`malloc` in the linked code. Main is `d15e26e4`.

| Siblings | Main, both builds | Instrumented | Unmodified |
| --- | --- | --- | --- |
| 16 | 115 / 1467 | 67 / 1467 | 81 / 1467 |
| 64 | 451 / 5499 | 259 / 5499 | 321 / 5499 |

Every forward step used zero identity scans and 29 allocation calls including
JSON output. `TestNativeCursorWork` measured 191, 767 and 3071 Go visits for
64, 256 and 1024 descending positions with zero allocations. The corresponding
opaque misses took 129, 513 and 2049 visits. `TestNativeCursorBucketWork`
measured 78, 272 and 1042 visits through duplicate records in one bucket.

### Cursor admission and comparison checks

The driver checks the action, seed and consulted generation before reuse
preparation. It can move a live cursor past an unrelated retained occurrence.
For selections it checks the ranges, then the handles in START, TARGET,
PARENT order. A retired handle stops at its own boundary. Only an admitted
selection can reach the retained-occurrence guard. The driver caches the node
kind with the snapshot links for these checks.

| Contract | Checked sites | Positive control or exclusion | Regression |
| --- | --- | --- | --- |
| Cursor and selection admission | `cursor_inputs`, `selection_inputs`, `schema_read_inputs`, `boundary_policy`, Go completion | A saved successor can outlive current. A valid selection can still stop before table access. | `TestNativeCursorRefusals`, `TestNativeCursorRetained`, `test_terminal_order` |
| Observation owner | All five selections in the driver, Python registry and Go `observer` | Zero derives the parent from START. An explicit inner parent can have no table. | `TestNativeCursorObserver`, `test_selection_owner` |
| Read-only evidence | Python `validate` and Go `nativeCompletedReplay` in both builds and modes | Typed value construction can emit temporary-node callbacks. Physical cursor movement cannot. | `test_transient`, `test_xml_callback`, `TestNativeCursorIntermediate` |
| Refusal bytes | Cursor, custom schema, candidate, retained and key-parent replays, Go refusal helpers | Split only at LF. Keep CR, spaces and non-UTF-8 bytes. Scanner-only requests have no replay prefix. | `test_refusal_framing`, `test_refusal_prefix` |
| Cross-build comparison | Compare each validated prefix by mode. Compare raw bytes within each build. | Generation numbers are local. Module inventories and optional fields remain evidence. | `TestNativeCursorRefusalComparison`, `test_storage_presence` |
| Work evidence | `measurements` and `nativeObserverReports` | Main has only the selection. Head also advances through every remaining sibling. | `test_work_evidence`, `TestNativeCursorReports`, `test_validation_work`, `TestNativeCursorObserverWork` |

The refusal inventory has 29 paragraphs and one generated invalid UTF-8 action.
The last paragraph ends in a nonbreaking space. Keep that byte sequence intact.
The 15 added requests all reached a successful boundary on `1770dcc7`.
The two roles and two modes give 60 such runs and 120 total refusal runs.
The Go observer searches the sorted handle bindings. At 64, 256 and 1024
aliased bindings the first handle costs 9, 11 and 13 charges with no allocations.


## G2d incremental comparison evidence in the test driver

G2d checks `equal`, `read-instance` and `read-value` from the last completed
snapshot. The instrumented and untouched libraries still execute every public
call. Both consumers reuse evidence within a replay. The driver keeps the G2a
admission checks and the G2c cursor commands. A cache hit must still account
for the native comparison entries in the instrumented build.

G2e can connect the private comparison model to the later tree adapters.
Production `Node.Equal`, mutation comparators, validation, consumed sets,
ownership and journal integration remain at their design-18 stages.
The unmetered entry here exercises Equal semantics in a test driver.
It does not establish a production cutover. The comparison uses the G2b XML resolver at each opaque value.
The existing foreign opaque and nonempty any exclusions still apply.

The schema registry carries the CONFIG_W, ORDBY_SYSTEM and KEYLESS bits
for compiled lists and leaf-lists in read mode. Both consumers distinguish
the data-parent entry check from the full compiled ancestor comparison.
A typed read exposes constructor status, stored hash and canonical values
in physical key order. The scratch record has no persistent generation.
A failed constructor supplies only its status. The public call retains
its own diagnostic and log channels. A plugin flag can qualify an admitted
error. The driver stops on memory and internal errors.

The instrumented build records the public target immediately before
`lyd_find_sibling_first`, even in quiet mode. The `observed` record must
match `typed`. The selection uses `temporary` to identify a live allocation
that must retire by command completion. A failed constructor has no target.
The `comparisons` array records ordered left, right and options triples.
The temporary operand uses `-1` in either position. A successful construction
can still produce a lookup miss. A generation index searches the newest
allocation first and limits probes per selection. The index borrows no
additional pointers. Only the instrumented build can supply this observation.
Both builds check the scratch record, completed state and public outcome.

The snapshot validator detects changes during its existing node pass.
It marks both ancestor paths of a move, including a parent whose table
changed without a physical edit. The Go replay consumes these generation
numbers separately from normalized peer evidence. Each consumer keys
completed comparisons by ordered generations, options and subtree versions.
Only completed commands advance versions. Go reprobes a lookup that
reached a nonlocal candidate, even when that candidate lost. Python
can reuse the enclosing trace until any existing node changes. Both
can still reuse a selected subtree's own evidence. The Python checker
replays the exact callback range on a hit. Go uses separate paid and
unmetered page roots. A failed debit or poll discards the private roots.
No Go memo entry retains a snapshot, node, caller handle or callback.

The six files under `cases/incremental` cover changed and unchanged
branches, repeated keys, foreign contexts, remote winners, comparison
options and typed construction. The nested and remote cases use synthetic
registrations. Both modes use both builds. `TestNativeIncrementalCorruption`
changes matching results in both traces or removes a nested native entry.
Two additional inline requests exercise the existing representation guard.
They require the exact accepted prefix in each mode and build before refusing
an opaque schema lookup at the root or inside a recursive comparison.

`TestNativeIncrementalWork` uses descending generations and duplicate
values. Main (`cd815228`) built a registry on each equality. It had no
independent compiled comparison. The following counts exclude the common
snapshot and wire checks. Main counts registry entries. Head counts paid
visits, including the final poll and changed-path invalidation.

| Duplicate values per side | Main entries / allocations | Head cold | Head repeated / allocations | Head one changed leaf |
| --- | --- | --- | --- | --- |
| 64 | 134 / 11 | 1679 | 15 / 1 | 96 |
| 256 | 518 / 15 | 6325 | 15 / 1 | 96 |
| 1024 | 2054 / 29 | 24757 | 15 / 1 | 96 |

`incremental_work_test.py` builds the main and current driver probes against
both libraries. At 64 siblings, both insertion orders used 390 identity
probes and 48 malloc calls for instrumented equality. The untouched build
used 195 and 25. The following counts include public operand observation.

| 64 siblings, both orders | Main probes / mallocs | Head probes / mallocs |
| --- | --- | --- |
| Instrumented instance | 259 / 5499 | 261 / 5505 |
| Instrumented typed | 267 / 5505 | 270 / 5533 |
| Untouched instance | 321 / 5499 | 321 / 5499 |
| Untouched typed | 321 / 5505 | 321 / 5515 |

The typed byte emitter uses two allocations per canonical value at lengths
0, 1, 16, 64 and 256. The other added allocations represent the constructor
and callback records. The Python work probe requires all eight combinations
of sibling count, insertion direction and build. At 64 siblings the head
comparison counted 705 visits with instrumentation and 703 without it.
The probe limits validator line counts to twice the corresponding main run.

`TestNativeIncrementalXMLWork` uses repeated names and reverses the order
of namespace searches. At 256 entries the main and current value paths
each made 1030 allocations. Charging for decoding and storing namespaces
increased measured work from 1552 to 21020 for the long search and
from 22 to 19490 for the short search. A limit one unit below each
observed cost must stop the comparison.

The Go projection decoder independently checks operation coverage and
dirty ancestor sets against the bounded input. The check walks each changed
path once per forest. `TestNativeIncrementalProjectionWork` measures this
cost separately from the comparison itself. For 64 duplicate-heavy siblings,
main allocated 64725 times. Head allocated 91333 times in forward order
and 91327 times in reverse order. Both counts include JSON decoding.

### G2d evidence self-check

The last column describes failures observed with the previous driver or
consumer at `df1d25eb`. The live requests run against libyang v5.8.6.
The case names in this table refer to `TestNativeIncrementalOperands`
unless a different test is named.

| Contract | Sites checked and changed | Exclusions and reason | Regression before the fix |
| --- | --- | --- | --- |
| Shallow keys | Python comparison and scratch key walks stop at the first non-key. The C and Go key walks already stop there. | Full recursion still visits non-key children. | `keys` raised a missing-key error after an opaque child in either operand order. |
| XML values | Both consumers resolve each XML pair inside equality, nested system lookup and instance selection. They check callbacks, diagnostics and the following candidate. | Missing schema resolution under OPAQ requires refusal. NULL and known mixed-name mismatches need no resolution. | `invalid`, `unresolved`, `nested` and `descendant` accepted false hits, changed verdicts or missing callbacks. `TestNativeIncrementalRefusals` saw success for both unsupported requests. |
| Public construction | The driver records the public target and calls. Python checks the live key sequence, hash and retirement. Go checks the canonical target and ordered comparisons. | The untouched library has no hooks. Local generations remain private to one run. | `typed` accepted a miss as a failure, a different key or a changed live temporary. |
| Status | The driver, Python record layout and Go constructor enforce the admitted LY_ERR domain. | The plugin bit alone cannot describe an error. | `typed` accepted 1, 6 and 13 through 15. `TestNativeIncrementalStatus` checks every byte plus both outside limits. |
| Dispatch | Python checks every snapshot against read mode and schema kind. Go checks each selected list or leaf-list. | The two historical work probes load their pinned schema layouts. | `dispatch` accepted an omitted flag and a keyless leaf-list in a schema-only read. |
| Projections | Go checks the envelope, command and terminal coverage, live reference sets, and dirty ancestors in both forests. | Intermediate snapshots stay local. The Python validator checks them before projection. | `TestNativeIncrementalProjection` accepted null, missing or substituted records. |
| Typed bytes | The shared scratch and public array emitter uses marked strings. The probe counts scalar and array calls and checks both allocation failures. | The historical probe still checks its 24 emitters. The scanner has a separate protocol. | `TestNativeOutputByteEmitters` found only 26 emitters. The eager array conversion required a third allocation. |
| Measurement input | Both Python probes check LF framing, unsigned counts, driver scope, command order, operands and winners. | Each baseline uses the matching historical validator. | `TestNativeIncrementalMeasurements` accepted noncanonical frames in both builds. |
| Measurement reports | Go requires the six-case summary and eight distinct bounded work reports alongside the cursor matrix. | Unrelated checker summaries have separate consumers. | `TestNativeIncrementalReports` accepted absent and null work evidence. |
| Prefix history | Live copy replays use the requested mode. Python binds the destination context and first complete capture. | Offline evidence without launch metadata can only infer event mode. | `TestNativeIncrementalCaptures` accepted a temporary context change, a changed URI and removal of all copy transitions. |

## G3 cost measurement for the Go test harness

Run these commands from the repository root with Docker and Python 3.10 or later.
The launcher builds the current amd64 dev target once and runs its immutable
image ID with a private source snapshot mounted read-only. The baseline uses that same
toolchain, even though its historical Dockerfile selected an earlier Go version.

```sh
TZ=UTC python3 conformance/oracle/native_registration/cost.py measure
TZ=UTC python3 conformance/oracle/native_registration/cost_test.py
TZ=UTC python3 conformance/oracle/native_registration/cost_docker_test.py
TZ=UTC python3 conformance/oracle/native_registration/cost.py gate
```

`measure` reports ordinary public Go calls and publishes a generation
under `.build/g3/current` beside this README. Resolve this link once before
reading `candidate.json` and `cells.json`. Check the candidate and baseline
SHA-256 digests in `cells.json` against the corresponding report bytes.
Older generations remain readable. Its exit status covers
measurement and evidence validation. Inspect the cells for overages.
`gate` runs the same comparison and **always exits nonzero at this stage**.
The public calls still use legacy indexes. The private lifecycle A model has
no public adapters. No B storage, independent domains, paired frames, completion
tickets or paid trie exist yet. A green measurement cannot authorize G4.
The cost test uses the dedicated `costgate` build tag and requires the launcher
overlays. This change adds no ordinary CI target.

### Freeze and review

Run the following command only for a complete baseline replay. It replaces
`data/testdata/native_registration_cost_ecb6fd1.json` after validation.

```sh
TZ=UTC python3 conformance/oracle/native_registration/cost.py freeze
```

The launcher creates a disposable local clone with a detached worktree.
It checks the commit and tree, requires a clean checkout, then copies only
`data/native_registration_cost_test.go`. It checks tracked, untracked and
ignored paths before and after the run. The temporary compiler overlay
observes successful debits, draws, refunds, visits and journal phases.
The overlay file list, command, image ID, environment, toolchain, design
revision and SHA-256 digests are in the generated report. No oracle golden is generated.

The candidate records HEAD, tree and an `inputs` SHA-256 digest. The launcher
walks the filesystem independently of Git ignore rules and index flags.
It omits only the root `.git` and the separate `conformance` module.
It copies regular files, including embedded assets, as it hashes them.
In sorted path order, each entry contributes its relative path bytes, NUL
and either D for a directory or F followed by the file's raw SHA-256.
The launcher rejects links, special files, workspaces and changes to the
dependency-free root module declaration. Both the overlay and Go use the
snapshot. The launcher checks the snapshot after measurement and recomputes
the worktree identity before publication.

Review the full manifest and raw measurements after any change to the driver,
observer, scenarios, design or environment. Update the manifest pin in
`cost.py` for a reviewed scenario change. Replay the entire baseline before
comparing the candidate. Replace the digest line below with the launcher's
output after checking the new report. Never edit individual measurements.

Baseline SHA-256 `58cd52dce5c414a6daeb0c4de66c6ab276765e875845d24fb076c3e25895aa3c`

This digest identifies the replay submitted for review. Approval of the
scenario boundaries and survivor counts remains pending.

### Measurement boundaries

The 92 scenarios in `costMatrix` cover the 21 G3 families in design 18 §7.
The manifest records setup, input digest, public sequence, expected result,
nondefault hash limit, accelerator and survivor reason. Unspecified options
use their zero values. Compile the schema once. Warm shared schema caches
with one independent operation per case. Prepare fresh inputs and readers
before each batch. Run three batches of three operations each on one Go
processor. Finish pending GC work before disabling automatic GC. Keep
results alive through both memory samples. Check semantics after measurement.

* C covers empty, present-empty, small and top-level trees, detached nodes,
  pending adoption and moves. Weak pointers check source collection while
  the moved subtree stays reachable. Detached results use construction
  followed by public Unlink. The API has no standalone detached constructor.
* P-build and P-sort include 64 and 256 elements, descending duplicate groups,
  alternating binary values with stored hash `0x9741a396`, cold NoSort/NoMeta
  copies, retained RB roots, growth and removal. Threshold cases use the
  native one-run occurrence counts. The legacy map exposes no native capacity.
* J records whole Merge and narrow NewPath, with separate open and end
  subintervals inside each public call. Hash limits force populated rollback.
  Whole-forest Insert enrolls a second counter and opens a savepoint with
  7, 8 or 9 captured nodes across the first eight-entry boundary.
* V and R cover changes with and without relocation, removal, retained
  unlink, the D-0117 record and bulk TrimXPath. D-copy covers recursive,
  nonrecursive, leading-key and present-empty copies, both new and existing
  destinations. XML cases include nil, non-nil empty and ten bindings.
  P-prefix compares cold snapshots through Equal. The trie-request row
  records the same unaccelerated baseline and explicitly marks the missing
  adapter. B must exercise and pay for a real projection in that row.
* F uses Find for hits and misses, null start and a failing stored
  instance-identifier key. M-narrow uses only same-context, user-ordered
  top-level misses at 1, 64 and 256. The two observed work counters stay
  constant. Only B can prove zero domain allocations for additions.
* X covers failed XML Parse, late NewPath cleanup, rejected recursive Dup
  into existing and discarded trees, empty ValidateDiff and a retained
  partial diff with a missing mandatory leaf. Future producers need their
  own rows before acceptance.

Each raw batch records TotalAlloc, Mallocs and executed visits. Visits
include workCounter.Add, the extra structural walks listed below, journal
recovery and purge, XML token pairs and resolver probes. ExtraVisits identifies those
additional observations. HashUsed sums the post-refund balances across
public calls and counters, including temporary probes. Each work counter
has one ledger per operation, stored once after equality checks across
all repetitions. Input counters appear in destination/source order when
present, followed by counters in first-use order. Journal, Consumed
(prepaid draws), ReadCredit (nonrefundable read bounds), ProbeHash,
LookupUsed, XPath and Trim are independent ceilings. Several are subsets
of HashUsed. Never add those rows to HashUsed. Prepaid and Refund retain
the gross reservation and unused write credit for audit.

Compare the largest raw total on each side independently. Visits and
charges must repeat exactly. A batch receives at most `N * S * 32` bytes
and `N * S` allocations for ownership. All other allowances are zero.
One excess unit fails that cell. Savings cannot pay for other cells.
The comparison rejects unknown digests, missing or skipped cases, missing
counters, changed inputs and unknown tolerances.

### Evidence controls

The launcher uses the native transport limits for Go JSONL and a 900-second
timeout. It admits only a completed data package, the accounting test and
the measurement test with all manifest subtests in order. Only the measurement
test supplies the single LF-terminated report. Git queries have a 60-second
timeout and a 1 MiB output limit. The source walk admits 32,768 entries,
1 MiB of terminated path names and 64 MiB of file contents per pass.
The Docker build has a 900-second timeout and a 1 KiB image ID output limit.
The stderr limit is 1 MiB. A diagnostic cannot supply evidence.

Each measurement has a unique container name. On capture failure the
transport kills the local process group and force-removes the named container
with a separate 10-second Docker command timeout. The host Docker controls
list running containers by a unique test label before, during and after a
timeout and a stdout overflow. The Go controls check both removal commands
without requiring Docker access inside the dev container.

The launcher verifies the cost model against the driver source and the Go
version against the Dockerfile. It checks the closed report schema before
freezing or comparing. The manifest binds the ordered input trees, values,
flags, hashes, table and RB state together with the scenario arguments.
Local identity checks use the pre-call trees. Pointer addresses never enter
the manifest. The checks run outside the memory intervals.

The following controls cover the evidence paths. The refusal column names
examples admitted by the original harness.

| Sites | Check | Refusal or missed observation | Exclusion |
|---|---|---|---|
| Go report write, JSONL, report and artifact decoding | Check write length and error, strict UTF-8, LF, unique decoded keys and finite numbers | Duplicate allocation or action, lost LF, UTF-16, embedded separator | Source files use raw bytes |
| Go event lifecycle and capture | Check package, active test, producer, terminal status, byte and record limits, deadline | Pass names without execution, split producer, oversized record | stderr supplies diagnostics only |
| Freeze, compare, measurement and publication | Validate schemas, invocation, provenance and readback. Replace one pointer to the completed pair | Missing schema or tree, stale cells after version drift | Frozen baseline uses a separate atomic rename |
| Ledger creation, reconciliation and comparison | Require one-based domain order and scenario roles, including empty inputs. Check targets, widths, credits and phase totals | Missing source or probe, reversed domains, excess refund, zero rollback visits | Read credit overlaps draws. Never count them twice |
| Transaction charge and index entry payment | Observe successful direct charges and prepaid draws on the paying counter. Test image, cell, refusal, commit and rollback | Five consumed units with no journal charge | The fallback uses the direct charge hook |
| Copy, merge, move, binding, release, journal, XML, lookup, trim and validation walks | Count structural iterations at the overlay sites. Check refusal and recovery counts independently | Recursive refusal omitted all 17 nodes | Existing index visits use Add. Extra observations never change Load or reserve credit |
| Constructors, mutations, sorting, lookup, copying, equality and journal outcomes | Retain returned nodes. Check values, order, owner, records, stored indexes and source or rollback snapshots | Wrong created value, lost descendant, substituted collision value, nine bindings | Release source references before the weak pointer check |
| Typed lookup, XML failure, path cleanup, rejected copy and partial validation | Check the exact error, diagnostic fields, cleanup or restoration and retained diff operation | Unrelated validation error, missing default status | Ordinary validation retains changes. Budget refusal restores state |

The live operand controls compare both drivers. XML copy equality runs in
both directions. The binary parse control preserves the input sequence.
The sorted insertion scenarios check the two distinct binary values and
their multiplicities after sorting. Native calls do not expose Go allocation
or quota counters. The accounting test and corrupted reports cover those
measurements.

### Five parameters awaiting maintainer review

1. Use zero tolerance for every cell. No scaling or race adjustment transfers.
2. Gate every named charge separately, including overlapping ledgers.
3. Count one independent detached result and zero pending or adopted additions.
   Require explicit review for any call with multiple independent survivors.
4. Use the supported-path inventory above. Expand it with each prototype route.
5. Require a full same-harness baseline replay for every image or toolchain change.

## G4 producer evidence and cost accounting

These controls cover design 18 rows 6b1i, 6b1u, 6b1s and 6b1v in the test
driver. The request-validation table above lists the native entry points.
The Go tests use G1 private forests. They compare live public operations with
controlled registration events. They do not route production writes.

| Live request in `cases/producer` | Required evidence |
| --- | --- |
| `anchor`, `path` | Compare linear and indexed placement before opaque nodes. Observe the first created container, cleanup on an invalid uint8, successful retry, an existing leaf and a new leaf under an existing container. |
| `keys`, `repeat`, `repeat-before` | Separate key construction from ordinary term, path and opaque insertion. Check the outer table when the inner table appears. Check the repeated key at the tail and before an existing leaf. Preserve the changed parent hash, old registrations and the helper's LY_EINT despite constructor success. |
| `two-key-missing`, `two-key-opaque`, `two-key-nonkey`, `two-key-complete` | Compare the list hash and outer registrations after each physical append. Only the uninterrupted pair registers the list. |
| `reuse`, `reuse-child`, `reuse-parent` | Select a live generation with `# reuse-free`. Check consumption by `term`, `insert` and `# reuse-next`. Reject unarmed reuse and a different selection on the same trace. |
| `remove`, `cleanup` | Compare each removal with its current neighbours and free chain. Observe RB selection, metadata movement and shrink. Compare D-0117 cleanup with ordinary checked removal of a live pair. Only Go applies that policy. |
| `sort` | Start with 4, 4, 2, 1. Move 2 and 1 before inserting 3. Insert 0 through the retained root. Keep both equal identities in order. |
| `value`, `key-change`, `flags` | Separate ordinary replacement, equality, default clearing, hash-only insertion, sorted relocation and detached-key replacement. Check value and hash on each side of the write. |
| `refuse` | Require exit 4 and byte-identical accepted prefixes for all 17 suffixes, both modes and both builds. |
| `admission`, `identifiers` | Check nine more refusals, copied default winners, ancestor schemas, reuse generations, stop priority, uppercase identifiers, dots and trailing comments. |

`producer_test.py` requires each setup command to succeed before comparing
the accepted prefix. Two prefixes deliberately hold an allocation at EOF.
Those processes exit 100 after the last successful command. The corresponding
refusals exit 4 before the allocator prepares the reservation.

`producer_contract.py` binds each operation to previous handles, new generations
and the exact native calls. `producer_mutations.py` challenges 48 substitutions
and removes each of the 1078 scheduled observations in turn. Both Go and Python
compare all four complete projections. `TestNativeProducerLive` compares physical links,
hashes, bucket order, record slots, resize mode and free chains.
`TestNativeProducerTwoKeys` compares the private insertion path with 36 live
appends across both builds and both modes. `TestNativeProducerIncompleteKeys`
also checks the private refusal of a later key change.
`TestNativeProducerRollback` interrupts each poll before commit, first by
cancellation and then by panic. `TestNativeProducerSortBudget` checks the
last debit on both cold and retained insertion. The cold tree is private
until commit. The retained tree receives the incoming node after the last
fallible step.

After a change to `driver.c`, rebuild both drivers with `build.sh` before
running `TestNativeProducerTwoKeys`. A driver that predates `key-step`
exits with status 4 immediately after a successful `parse`.

The two-key fixtures use the schema sweep's `context` and JSON `parse` path.
Three sibling leaves and the parsed list establish a real children table.
`key-step OUT ROOT 0` detaches the complete list and links an unhashed
replacement at the tail. The detached list supplies the string values and
compiled schemas. The checker compares the completed hash and both records
with the original parse. It checks the three sibling registrations at every step.
The driver uses `lyd_insert_after_node` for this setup because
`lyd_insert_node` requires a hashed incoming schema node.

`key-step OUT LIST STEP` appends the first key (1), second key (2), nonkey
leaf (3) or opaque node (4) with `LYD_INSERT_NODE_LAST`. This follows
`lyd_new_list` (`tree_data_new.c:527-574`) for key insertion. Schema ordering
could move a key ahead of a gap. Physical appends preserve the gap for
`lyd_insert_has_keys` (`tree_data.c:683-702,777-856`).
Only another permitted step can follow setup. Step 2 ends the sequence.
`TestNativeProducerKeyStepGuards` checks refusal before mutation, including
an ordinary command on an incomplete list. The public `list` command still
accepts at most one declared key.

For `repeat-key`, the driver admits one declared key at the start of the list.
`lyd_insert_node_ordby_schema` skips the existing instance and places the new
key before the next child. The checker verifies the original key, both
generations and the order of every existing sibling. A control moves the
new key behind `x` while keeping the links consistent.

The checker resolves `self`, `parent` and the first `child` from the last
completed snapshot at the directive. In `reuse-child`, inserting `p` changes
the first child before `free-root` releases the selected generation.
Two-argument `free` and `free-root` use the same node reservation. The
checker requires the selected generation's address reuse notice for the
constructor result. Table reservations remain independent.

### Boundary with G5 and G6

G4 consumes existing frontiers. G5 owns immediate and deferred parse,
existing-parent parse, physical JSON metadata and failed-parse completion.
G6 owns duplicate capacity, recursive key and parent copying, any payload
lifetime and prefix snapshot copy or replacement. The sort case uses existing
NoSort copies to prepare a run. The detached-key case uses an existing copy
as input. Neither case implements a copy adapter. Validation supplies an
existing default or checks the resulting tree. Canonical validation updates,
moves between domains, merge, diff and consumer routing remain separate.

The private Go controls use direct schemas in a single context, up to two
declared keys, and local primitive values. Cold and retained order use uint32
leaf-lists. Value relocation accepts a fixture-supplied placement after
rehashing. The observer retains the existing admission restrictions on
remote, inconsistent and unsupported RB frontiers. No new public remote
write policy or full paired transaction is established here.

### Counted work

`TestNativeCandidateWork` compiles the admission probe from `c7e1c2f3` and
the worktree against the untouched library. The earlier G2 comparison remains
in the same test. Both insertion orders have the following counts. The new
request spends three schema visits from the destination allowance. The main
column measures the existing destination guard. Main has no path command.
All these admission walks allocate zero times. A count of 4097 means refusal.

| Leaves | Repeated records | Main destination | G4 path |
| ---: | ---: | ---: | ---: |
| 64 | 0 | 390 | 393 |
| 256 | 0 | 1542 | 1545 |
| 64 | 128 | 1030 | 1033 |
| 256 | 510 | 3074 | 3077 |
| 253 | 515 | 4096 | 4097 |
| 256 | 512 | 4097 | 4097 |

`TestNativeProducerWork` runs the unchanged G1 primitive with caller-supplied
links and then the private G4 batch with undo. The batch charges for the
parent, child, neighbours, table root, ancestry, default propagation and commit.
Visits increase by `10*N + 1` for these removals. Each pair below gives G1 and G4 values.
The public cost matrix has separate ceilings.

| Descending inputs | Visits | Hash charges | Allocations |
| --- | ---: | ---: | ---: |
| 64 distinct | 8187 / 8828 | 510471 / 707720 | 836 / 1220 |
| 64 modulo 7 | 8808 / 9449 | 514734 / 711983 | 842 / 1226 |
| 256 distinct | 34380 / 36941 | 2401358 / 3190351 | 3726 / 5262 |
| 256 modulo 7 | 42099 / 44660 | 2419111 / 3208104 | 3740 / 5276 |

The additional flag undo entry costs one allocation per batch compared with
`da4f8123`. Cold and retained sort charges change from 47610 and 9655 to
47624 and 9657. The private test model stays outside the frozen public cells.
The baselines and ceilings are unchanged.

`EntryEvidence.test_producer_invocation` counts executed Python lines in
`identity.py` and `producer_contract.py` on the same quiet trace. It reuses
descending handles with values modulo three. The common prefix ends before
`repeat-key`, which main (`c7e1c2f3`) does not implement. Both validators
produce the same prefix projection. The final request stays below the existing
64-line allowance per emitted field. These counts measure test driver
validation outside the frozen public Go cost cells.

| Reused handles | Main prefix | G4 prefix | Additional lines for repeat-key | Final fields | Native visits |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 34994 | 35907 | 3263 | 798 | 46 |
| 16 | 191708 | 196053 | 6287 | 1454 | 110 |

The two-key cases share a prefix through `parse`. The two validators give
the same projection in 5252 and 5420 lines, respectively. Each suffix
includes the replacement list and all child appends.

| Case | Additional lines | Suffix fields | Native visits per step |
| --- | ---: | ---: | --- |
| Missing | 6812 | 1411 | 57, 1 |
| Opaque | 14183 | 2934 | 58, 1, 1, 1 |
| Nonkey | 14178 | 2930 | 57, 1, 1, 1 |
| Complete | 10466 | 2173 | 57, 1, 1 |

The PR #361 follow-up used the frozen 92-scenario harness twice with
identical compiler inputs. Both runs matched every visit and charge count.
Candidate `d32b161a2ef1` exceeded two of 1100 cells in `R-bulk/shrink`.
The three-call batch used 1117416 bytes and 3425 allocations. The ceilings
were 1117368 bytes and 3424 allocations. The repeat checked whether the
overage persisted. Candidate `4ede4172b54a` met both ceilings exactly and
passed all 1100 cells. Neither run changed the baseline.

The separate primary-only Go suite exceeded the byte ceiling in
`TestNativeOrdinaryWorkBaseline/256/true` on both attempts. It measured
1425528 bytes against 1425512. The two-variable suite and isolated runs
on main and the worktree measured 1425512 bytes. All measured 26608 visits,
44994 charges and 4256 allocations. The cause of the 16-byte difference
remains open.

### Check the live invocation

1. Save the selected Go test output with `-json` for each driver configuration.
2. Run `python3 -B sensitivity.py < run.jsonl` in this directory for each file.

The checker requires one passing package, no skips and 212 passing replay leaves.
These comprise 44 live, 16 two-key, 32 key-step guard, 68 refusal, 36 admission,
eight identifier and comment controls, and eight reservation controls.

### Replay the cost controls

1. Run the G3 commands above under the shared lock.
2. Run `TZ=UTC python3 conformance/oracle/native_registration/producer_cost_test.py`.
3. Run the same command with `--over-budget`. Expect exit 1 for one excess allocation in `V-change/v`.

The control verifies both digests and every measured cell before testing
the exact byte and allocation ceilings in memory. It never writes either
report. The retained empty tree has one eligible survivor. The value change
has none. The frozen launcher labels its candidate `ordinary legacy public routes`.
The approved ownership allowance cannot qualify private model work as B.
Design 18 requires the G3 replacement storage, domain, paired frame,
prepare/completion and paid prefix implementation before the 6p gate can
accept B evidence.

The boundary test requires the four measured control cells to pass. It
compares every other cell with the original evidence, including failures.
Its exit status covers only comparator sensitivity. Use `cost.py gate` for
the overall verdict.

### Candidate measurements on the G4 test worktree

The pinned driver, overlays, toolchain, image and baseline were unchanged.
Each invocation produced 92 scenarios and 1100 cells for ordinary public
routes. The four reports have the same compiler input digest. All visit and
charge totals matched the frozen baseline. Allocation maxima varied.
Each entry below exceeded its byte ceiling by the listed amount and its
allocation ceiling by one allocation per batch. All affected batches have
three calls and zero eligible survivors.

| Invocation | Candidate SHA-256 prefix | Overages | Exit |
| --- | --- | --- | ---: |
| `measure` | `0f31c586533d` | `X-discard/newpath` +48 B | 0 |
| `gate` | `03028da60878` | `J-bound/rollback-8` +48 B, `J-narrow/rollback` +64 B | 1 |
| `measure` repeat | `021b6a72ae5e` | `J-bound/rollback-7` +64 B, `J-bound/rollback-8` +64 B | 0 |
| `gate` repeat | `52450c00aaa3` | `R-bulk/shrink` +48 B, `J-bound/rollback-7` +64 B | 1 |

The repeat checked whether the same overages persisted. The final candidate
digest is `52450c00aaa3fb68b71fe80eae41df08c676ebf94ef5cc666fa10709ee749d10`.
The original boundary controls stopped on unrelated measured failures.
The revised controls require every unrelated cell to remain identical.
They accepted 1824 bytes and 6 allocations for `C-empty/new-empty` and
12896 bytes and 162 allocations for `V-change/v`. Increasing the latter
to 163 allocations failed. Both full gate invocations remained closed.
No sample was removed or tolerance changed.

## G6 duplication and payload evidence in the test driver

G6 covers design 18 rows 6b2d, 6b2a and 6b2p on private G1 and G4
forests. G5 owns parser placement, deferred sorting, metadata publication
and failed-parse cleanup. G6 takes completed parsed forests and namespace
captures as inputs. It observes transfer, copying and disposal from there.
The opaque replacement request isolates one matched value update. G8 owns
general merge selection and child traversal. Public Go routing stays unchanged.

### What the copy requests establish

| Evidence | Required result |
| --- | --- |
| `copy/capacity`, `copy/partial` | Recursive copies start empty in mode 1 at source capacity, including after shrink and removal of the last child. A shallow container has no table. The collision value `KpfzBg==` stops the first build after three records. The outer duplicate succeeds with diagnostic 6 and registers the later child. Instance selections miss, hit, then miss. |
| `copy/keys`, `copy/parents`, `copy/order` | A shallow four-key list builds fresh storage at the fourth key. Key completion and the final inner hash occur separately. An existing key returns the same generation. Mapped parents keep their destination context. NO_LYDS preserves the requested 4,1 order. |
| `copy/late`, `TestNativeCopyLate` | Map the first leaf before the existing sibling. Refuse the missing second schema at native admission. Exercise late failure in the private sibling copy. D-0065 keeps the existing sibling. The refusal supplies no native verdict for the unsafe cleanup. |
| `copy/payload`, `copy/nested` | Duplicate payload siblings recursively even for a shallow or NO_META outer copy. Keep the payload context, independent descendant tables and XML captures after source release. |
| `copy/adopt`, `copy/suffix` | Clear the old value before conversion. Preserve hints on an empty input. Set hints last on a nonempty input. Transfer the parsed roots with their exact tables. The suffix control supplies the reverse-order unlink history at the old parent. |
| `copy/prefix` | Replace one opaque value in source,target comparison order. Compare mixed formats in both directions. Keep a bound empty XML set distinct from absent data. Rebind eleven entries in capture order across contexts. |
| `copy/refuse` | Require exit 4 and the exact separately replayed prefix for 17 requests. Include a second handle for the same allocation, a repeated key inside a payload, a missing schema, and unmatched or unbound operands. |

`TestNativeCopyLive` compares physical child positions, node hashes, flags,
contexts, values, active chains, free chains and later selections. Each
invocation runs both driver builds with `--quiet` and `--events`.
`copy_test.py` checks the intermediate sequence in the instrumented build.
The other three runs supply independent public-boundary evidence.
`TestNativeCursorReports` requires all eleven cases, 1443 callback deletion
controls and 17 refusals. The custom-schema sweep includes both new multi-input commands in
the context and alias matrices. The latter covers 18 commands, 110 valid
pairs and 768 rejected pairs in 3512 runs. An empty accepted prefix contains
only the bootstrap snapshot and supplies no request fields.

The previous driver accepted the extra physical
key on all four shallow-copy replays.

The private model uses prelinked direct schema mappings, primitive values,
at most four list keys and at most 64 namespace entries per capture.
The G4 journal holds each old binding until completion. A failed native
sibling copy keeps the completed clear. A work or journal failure restores
the old links and bindings. `TestNativeCopyRelease` checks collection after
the last reference disappears. The model takes completed parsed values
from a callback. It excludes parser construction, metadata copying,
general extension mapping, general merge traversal and public dispatch.
The driver still calls the pinned library for these native operations.

### Counted work

The admission probe uses the source at `a557da4c638db665044419ea917102e8502475c9`
and the worktree. The same-context shallow copy of an anydata node used
two visits on main because it missed the entire payload. The worktree uses
`4 + 2*N` visits for a container with N leaf-list children. For 16, 64
and 256 children the counts are 36, 132 and 516 in both orders. The
wrapped malloc count stays zero. The probe verifies the exact 4096 limit
and refusal with one fewer visit. The separate `any-copy` command pays one
additional target visit. `TestNativeCopyAdmission` checks 13, 21 and 37
visits on 4, 8 and 16 children in all four replays.

`TestNativeCopyWork` compares the G4 insertions available on main with
a full private recursive copy. Both start with the same initial capacity.
The input descends. Repeated inputs use seven values. Each triple gives
visits, charged work and allocations on linux/amd64.

| Children | Repeated | G4 insertions | G6 recursive copy |
| ---: | --- | ---: | ---: |
| 64 | No | 3371 / 660313 / 1108 | 3831 / 815205 / 1430 |
| 64 | Yes | 3588 / 661744 / 1110 | 4048 / 816636 / 1432 |
| 256 | No | 13435 / 2692867 / 4474 | 15239 / 3303759 / 5756 |
| 256 | Yes | 14406 / 2664496 / 4440 | 16210 / 3275388 / 5722 |

The G4 unlink control on main and the worktree matched all visit and
charge counts. In order of the four rows above it used 8828, 9449,
36941 and 44660 visits. Allocations were 1221, 1226, 5262 and 5276 on
main and 1220, 1226, 5262 and 5276 on the worktree in the single-thread run.

The first targeted run on each revision exceeded the existing
`TestNativeOrdinaryWorkBaseline/256/true` byte ceiling by 16 bytes.
Both used 1425528 bytes, 4256 allocations, 26608 visits and 44994 charges.
One repeat with `GOMAXPROCS=1` on each revision used 1425512 bytes.
All twelve ordinary tuples matched. Neither run changed any ceiling.
The selected native suites also use `GOMAXPROCS=1`.

The first live model run assigned the new-node flag to parsed opaque
fixtures. Both builds showed zero flags before duplication. The corrected
fixture passed on replay. A temporary compiler overlay disabled inherited
capacity, recursive payload copying, hint retention, cleanup of new
siblings and module rebinding. The live capacity, payload and nested
cases failed. The private late, adoption and prefix tests also failed.

### G6 frozen cost measurement

The first `cost.py measure` exited 1 before publication. The launcher
retained only the tail of the failed Go run. It did not identify the
failed subtest. One repeat captured the entire subprocess result for
diagnosis and exited 0 with 92 scenarios and 1100 cells.

Candidate SHA-256 `e87cfd2af021220d667f2629a1979929d297a65dc85e6f398b52cd70c521cbad`

Compiler inputs SHA-256 `e9e2516c087c429e8ebed8c7f9445e2d6739bf0f2a519226664bd7df13024e19`

Both report digests matched their files. The baseline digest stayed
`58cd52dce5c414a6daeb0c4de66c6ab276765e875845d24fb076c3e25895aa3c`.
These are all changed cells. Each batch contains three calls and has
zero eligible survivors.

| Scenario | Phase | Metric | Baseline and ceiling | Measured | Delta | Result |
| --- | --- | --- | ---: | ---: | ---: | --- |
| `J-bound/rollback-7` | Total | TotalAlloc | 81144 | 81192 | +48 | Over |
| `J-bound/rollback-7` | Total | Mallocs | 224 | 225 | +1 | Over |
| `J-bound/rollback-9` | Total | TotalAlloc | 132400 | 132352 | −48 | Within |
| `J-bound/rollback-9` | Total | Mallocs | 252 | 251 | −1 | Within |

All visits and charges matched. The ordinary public routes still use
the original storage. The private Go tests supply no B proof. The 6p
gate remains closed. The cause of the allocation variation is open.

### Replay coverage and retries

Save each selected Go run as JSON with both driver variables set, then
with only `YANG_NATIVE_REGISTRATION_DRIVER` set. Run `sensitivity.py`
as described in G4. Check for 44 live copy leaves, 68 refusal leaves
and 12 counted admission leaves. Both runs passed 208 top-level tests
without skips. Each also passed the 212 G4 replay leaves.

The first `make ci` and `make test-oracle oracle-check` runs exited 2
during oracle tests. They used the same pre-correction snapshot. An empty
accepted prefix exposed an uninitialized request variable. The two new
two-input commands also required entries in both custom-schema matrices.
The startup checks and all 404 additional refusal pairs passed after
correction. Each make command received one repeat.

Both make repeats exited 0. The independent oracle check reported
3236 matching cases. The build, standalone checker with both drivers,
and G2 mutation checks exited 0. All heavy commands used the shared
lock, UTC and linux/amd64. The container used a writable copy of the
checkout for make because the oracle build writes a generated binary.
The staging check required identical Git status, including all new files.
The remaining checks used the worktree directly.

### G6 input validation and evidence comparison after de20d9de

The tables above describe the original G6 run. The checks below use
libyang v5.8.6 and the two builds of this test driver. E identifies the
encoding findings and V identifies the evidence findings. The tests use
live requests. No corpus manifest or golden changes are required.

| Findings | Contract and sites checked | Failure on de20d9de and regression | Scope |
| --- | --- | --- | --- |
| E1, V1 | Pass the parse callback through `duplicate`, `copyParents`, every `copyOne` recursion and `copyPayload`. Charge the input before calling it. | `TestNativeCopyTextFallback` returned `errInProgress` on direct and nested plain text. `TestNativeCopyLive/adopt` now reaches operation 21. | A nil forest means ordinary parse failure. The G5 callback supplies parsed roots. Its errors still propagate. |
| E6, E8 | Use nullable fixture text and compare presence, bytes and hints in `checkCopyImage`. Keep the 255-byte check at command admission. Charge canonical bytes in the mapped string branch. | The old fixture lost present empty text. Native copies kept empty text with hints 17 and NULL with hints 64. `TestNativeCopyMappedLength` failed at 256. `TestNativeCopyParsedStrings` tests both parsed lengths and both command lengths. | The mapped branch still requires a string schema. |
| E2, V6 | Observe `lyd_compare_single` inside `lyd_merge_sibling_r`. Check source, target, options, verdict and diagnostics against `Comparison.opaque` and the preceding bindings. | The old events check rejected replacement of identical unresolved XML values. All four accepted the suppressed replacement of unequal operands. `prefix` tests both orders. `TestNativeCopyEvidence` changes the verdict. | The merge control selects a single matched opaque node. |
| E3, V12, V13 | Check the return, buffer and error log of `lyd_print_mem`. Bind every print to its handle and exact bytes. Check the partial insertion failure and logger at the native failure phase. | A failed final formatting allocation returned success. The previous validator accepted truncated output, a different handle and an altered diagnostic. `printer_probes` fails formatting and growth in both modes and builds. `late` and `partial` test the public results. | Internal error locations retain the two build-specific line numbers. Context startup permits informational logs. |
| E4, V5, V11, V14 | Record the direct handle generation, child, nullable bytes and hints supplied to `lyd_any_copy_value`. Check clear, parse, adoption, fallback, attempts and final hints in `identity` and `copy_contract`. Bind byte controls to the driver role and expected success. | The old validator accepted stale text, early hints, redirected clears, a substituted parse input, a NULL source and attempt 12. It credited 12 failed byte requests. `adopt`, `nested`, `payload` and `TestNativeOutputByteArguments` cover these paths. | Recursive copies resolve their source through duplication provenance. The byte suite has 27 positions, three byte strings and four replays. |
| E5, V10, V16 | Use ordinary children for `child` and inspect both non-NULL comparison trees, including retained table candidates. Count and pair mandatory payload copies in `compare_custom` and `copy_contract`. | Old validation accepted eight impossible `nested` reads. Both custom comparison modes rejected valid `nested` and `payload` pairs. `public_reads` checks refusal prefixes and changes the complete read evidence. All eleven cases pass through the custom comparator. | NULL operands retain the native short circuit. Parsed allocations have no duplication source. |
| V2, V3 | Derive the link, unlink, registration, hash, initialization and table helper sequence in `schedule`. Check operands, storage, completing key, return and order in `phases`. | Missing successful inserts and unlinks, the wrong failed insert, missing storage, an early key, a nonzero initial hash and a repeated final hash passed. The deletion check removes each of 1443 callbacks individually. | The schedule covers the finite scripts. Only the instrumented events run supplies intermediate callbacks. |
| E7, V4, V7 | Bind every terminal to its source. Check schema ancestry, physical links, flags, hashes, retirement order, live registry and surviving nodes in `copies`, `effects`, `release` and `checkCopyImage`. | Changed canonical bytes, a detached sibling, a wrong tail, changed flags, missing disposal and a live orphan table passed. `TestNativeCopyEvidence` and `copy_mutations` change intermediate and completed records. | The existing journal retains old bindings through rollback. `TestNativeCopyRollback` and `TestNativeCopyRelease` cover restoration and collection. |
| E9, V8 | Remove one final LF in both refusal readers. Check the named request, successful setup, output, shape, aliases, context and captures before crediting the exact prefix. | The old readers removed a nonbreaking space. An empty successful parse passed four ways. All 17 original refusals already returned 4 with identical prefixes in all 68 executions. `TestNativeCopyFraming` and `TestNativeCopyRefusals` cover both checks. | The demonstrated failure concerns the setup validator. The original C refusal verdicts were correct. |
| V9, V15 | Bind live, refusal and admission runs to the launch profile before comparing projections. Check driver identity, selected forest, setup, exact stop and counted work in `copy_test.work`. | The old shared replay accepted a missing any history and a changed copy result. All 36 trials accepted empty output with plausible counters. `TestNativeCopyLive`, `TestNativeCopyEvidence` and `TestNativeCopyAdmission` enforce the full contract. | Main omits the payload in its snapshot. The C probe checks the selected input before the measured interval on both revisions. |

The mutation run on the original evidence accepted 91 changes in 33
groups. A separate input substitution run changed the command and every
echo together. The original checks accepted all 16 substitutions. The
new checks rejected all 16. The four live combinations also preserved
the two-byte value `c2a0`. Removing that value produced exit 4.

The projection check now binds XML format, bound state and ordered
namespace bytes, including a bound empty set. Producer readers use
`read_script` for LF framing and byte preservation. Driver selections
use absolute paths from the launch directory and preserve symlink names.
The custom report checks require explicit zero skip counts for single
cases and all sweep sections. The replay inventory includes 212 producer
leaves and 124 copy leaves. These checks cover E-F1, E-F2, V17, V18 and
the additional inventory observation.

### G6 work and frozen measurement after the input checks

The admission counts above held in both insertion orders, including
the duplicate-heavy inputs and the two 4096-visit boundary trials.
The mapped string check used 2632 charges at 255 bytes and 2633 at 256.
The private copy operation has no direct implementation on main.
`TestNativeCopyWork` uses the G4 insertion path as its comparison.
Each triple gives visits, charges and allocations.

| Children | Repeated | G4 insertions | G6 recursive copy |
| ---: | --- | ---: | ---: |
| 64 | No | 3371 / 660313 / 1107 | 3831 / 815205 / 1430 |
| 64 | Yes | 3588 / 661744 / 1109 | 4048 / 816636 / 1432 |
| 256 | No | 13435 / 2692867 / 4473 | 15239 / 3303759 / 5756 |
| 256 | Yes | 14406 / 2664496 / 4439 | 16210 / 3275388 / 5722 |

The first measurement refused a changed harness. Moving the LF helper
to `copy_test.py` restored the frozen transport file. The one repeat
measured 92 scenarios and 1100 cells. The baseline digest stayed
`58cd52dce5c414a6daeb0c4de66c6ab276765e875845d24fb076c3e25895aa3c`.

Candidate SHA-256 `8dbb68a40e85684715febc7e3a02470004f883f6f4008d63a512c0e30ccd51df`

Measured input SHA-256 `6d82aa72fb72cd22c6abca27db5e09a359d09b85ea403f83cc9a51d28173928b`

| Scenario | Total metric | Frozen baseline and ceiling | Original G6 | Measured | Delta from baseline |
| --- | --- | ---: | ---: | ---: | ---: |
| `J-bound/rollback-7` | TotalAlloc | 81144 | 81192 | 81320 | +176 |
| `J-bound/rollback-7` | Mallocs | 224 | 225 | 226 | +2 |
| `J-bound/rollback-9` | TotalAlloc | 132400 | 132352 | 132352 | −48 |
| `J-bound/rollback-9` | Mallocs | 252 | 251 | 251 | −1 |

Only the two rollback-7 cells changed from the original G6 run. Both
exceed the ceiling. The cause remains open. The cost gate stays closed.
After measurement, the length test changed its two loop constants to
`uint16` inputs for lint. The first oracle suite reached its 30-minute
timeout during the custom sweep. Four independent copy tests now use
the Go test scheduler alongside the other read-only native tests.
The four comparisons for each request still run in sequence.
The final compiler input digest is
`453b89169a3c43a7b696c8049f8ea988cee672bfeff771de2438403afb44c185`.
The measurement covers the earlier input digest. No baseline, limit,
production implementation or public API changed.

### Verification of the G6 input checks

All heavy runs used UTC, linux/amd64 and the shared lock. The make
commands used a writable container copy with matching Git status.
Each row records the first exit and the only repeat, where applicable.

| Check | First | Repeat | Evidence |
| --- | ---: | ---: | --- |
| `build.sh` | 0 | 0 | The repeat kept the existing observer entry point for historical probes. |
| Focused Go cases | 1 | 0 | Corrected the repeated-key hash phase, opaque insertion, prefix projection and adoption markers. |
| `copy_test.verify` | 0 | 0 | The repeat included additional evidence mutations and the entry contract. |
| `cost.py measure` | 1 | 0 | Restored the frozen harness. Two cells remain over the ceiling. |
| `make ci` | 2 | 0 | Fixed the signed test-length conversion. The data oracle suite finished in 1762.308 seconds. |
| `make test-oracle oracle-check` | 2 | 2 | The first run timed out during the custom sweep. The repeat finished the data suite in 1757.587 seconds with one allocation failure. |
| `make oracle-check` | 0 | | Neither combined attempt reached this target. The separate comparison matched all 3236 cases. |
| `^TestNative\|^TestValuePrefix` with both driver variables | 0 | | 215 top-level tests, 336 required replay leaves, zero skips. |
| The same selection with the primary variable alone | 0 | | 215 top-level tests, 336 required replay leaves, zero skips. |
| `sensitivity.py` on each Go stream | 0 | | Both streams contained the full inventory. |
| `check.py` with both drivers | 0 | | All four reported skip counts were zero. |
| `g2_mutants.py` | 1 | 0 | Added the missing copy contract to the isolated field test. All 54 controls completed. |

The standalone repeat measured 1425528 bytes in
`TestNativeOrdinaryWorkBaseline/256/true`. The ceiling is 1425512.
The saved main run showed the same 16-byte excess. Both selected runs
with `GOMAXPROCS=1` used 1425512 bytes. All three measurements used
26608 visits, 44994 charges and 4256 allocations. This check is separate
from the frozen rollback measurements. Its allocation variation remains
open. The last change after CI added one Python dependency to the G2
test directory. The isolated field control and the complete G2 repeat
exercised that change.

## G5 parsing and metadata evidence

G5 covers design 18 rows 6b1pi, 6b1pd, 6b1pm and 6b1pc. The test driver
passes the original bytes to libyang v5.8.6. The private Go model consumes
typed events, opaque anchors and member boundaries from the controls.
It uses one G4 sibling set, direct schema children and a local uint32 run.
It neither decodes arbitrary documents nor changes the public parser.
The live envelope tests cover dispatch and the returned envelope in C.
Go checks the resulting child insertions and cleanup through the same ticket.

G6 owns duplication, inherited capacity, recursive keys, copied parents,
any payload lifetime and prefix snapshots. The operation tests use existing
parents. They do not copy trees or payloads. Cross-domain moves, validation,
general removal policy and public storage integration remain separate.

### Request and results

Use `parse-op OUT PARENT MODE TEXT` with a vacant output slot. The driver
passes the rest of the line as one borrowed buffer. It binds the actual tree
result, including a NULL result or an envelope returned with a parse error.
The mode table above specifies all six combinations. Mode 6 accepts only
the literal key in `parsing/key.calls` and ends the trace. The driver
records the resolved generation, context, format, operation type and options
in `parse_parent`, `parse_context`, `parse_format`, `parse_type` and
`parse_options`. The validator compares these observations with the request
and the preceding bindings before checking the affected subtree.

`TestNativeParsingLive` and `parsing_test.py` require four matching projections
per case. The instrumented events also check insertion order, sorting metadata,
retirements and the linked state at removal. Each Go insertion checks the
physical chain, stored hashes, flags, active slots, bucket chains, free chain
and retained tree against the corresponding native observation when present.
All cases below are deterministic live requests in `cases/parsing/`.

| Cases | Observation |
| --- | --- |
| `ordered`, `opaque` | Ordered JSON preserves 4, 3, 2, 1. XML puts the repeated u after its anchor, ahead of w. Schema children precede the opaque block. |
| `json`, `rest-json`, `rest-xml` | The fourth child builds the table with a new minimum, middle or maximum respectively. The two values of 6 in plain JSON keep distinct identities. |
| `xml`, `netconf` | The existing table and retained tree survive insertion. The reply uses the output branch and returns the rpc-reply envelope. |
| `netconf-opaque` | The unknown extra element becomes an opaque RPC child. The returned envelope stays empty. The RPC table retains five records. |
| `netconf-ok`, `netconf-error` | The RPC and its table stay unchanged. The returned envelope contains an empty ok or an rpc-error with nested error-info. |
| `forward`, `backward` | Both documents tag physical instances 2 and 4. Only the forward document creates and retires two opaque containers and their annotation children. |
| `partial` | The build stops with LY_EINT after three registrations. JSON still attaches the tag to the unregistered z and returns success. |
| `fail-json`, `fail-rest`, `fail-xml` | All report LY_EVALID at `/m:r`. JSON removes 1 and Q, leaving 2, 4, 6 and 8. XML removes 1, 6, 2, 8, 4 and Q. RESTCONF retains the input envelope. |
| `key` | Hashing the saved parent succeeds. Registration of that parent returns LY_EINT. Parsing returns LY_EVALID. Cleanup logs LY_EINVAL and retains both attached keys. |
| `key-pattern` | The pattern accepts A and rejects B. Parsing returns LY_EVALID at `/m:c/l[k='A']/k` before insertion. A remains the only key. The list hash and all five table records stay unchanged. |
| `refuse` | Each of 17 rejected suffixes exits 4 after a successful prefix. Both modes of both builds reproduce the exact prefix bytes. |
| `guards` | Four more suffixes cover a second sorting leader, operation ancestry, key syntax after a free and a remote duplicate continuation. |

In mode 6, `lydxml_subtree_term` calls `lyd_parser_create_term` before
`lyd_parser_node_insert` (`parser_xml.c:757-810`). The two key cases
return the same status. The checker distinguishes them by the physical
children, diagnostics and retained state. For a rejected B, the instrumented
build records one dead allocation in both modes. Only its events run
reports `node.free`. The unmodified build sees no new allocation.

The ticket enrolls the existing parent before a Reader can run. Sorted
neighbours determine registration immediately. The append-order slots have
separate funding for publication. Moving the metadata owner and flushing
twice leave the table and edit epoch unchanged. `TestNativeParsingPhysical`
uses private missing, non-first and remote winners to check physical selection.
These are seeded model controls. The partial-build case uses native input.

`TestNativeParsingCompletion` seals the original failure and tests cancellation
after a dirty insertion. Completion spends the remaining hash allowance
without another Reader call or cancellation poll. Guard failure, exhaustion
or panic restores links, metadata, RB topology and table roots. An ordinary
D-0121 refusal keeps the completed prefix. `TestNativeParsingBudget` replays
the measured debit sequence through cleanup with one unit missing at each
checkpoint.

In an XML operation, a failed subtree helper releases its node through
`lyd_parser_node_free` unless the node is a key. After the helper succeeds,
`lydxml_subtree_r` advances past the closing tag before adding the element
to the parsed set (`parser_xml.c:1107-1139`). If `lyxml_ctx_next` fails
there, the element stays linked. A failure at the envelope close occurs
after enrollment, so `lyd_parse_op` removes the element.

`parseTicket.xmlClose` models this boundary. `TestNativeParsingXMLComments`
checks the RPC children and table in both modes of both builds. It covers
plain XML, RESTCONF input and opaque NETCONF output. A nested failure
releases the opaque parent even when its child reached a closing tag.
The `late-table` case inserts A, Q, 4, 8 and 2. Cleanup removes 8, 4,
Q and A. The retained tree and table still reference 2.

For mode 5, `lydxml_env_netconf_reply` keeps a single ok or a sequence
of rpc-error elements under rpc-reply (`parser_xml.c:1370-1448`).
The same function clears STRICT and enables OPAQ for output data.
`TestNativeParsingNeighbors/constrained-output` checks that
`lydxml_data_check_opaq` falls back to opaque XML for an output leaf
whose value fails its pattern (`parser_xml.c:411-470`).
The validator checks the output branch for schema-backed RPC children.
It checks XML bindings for opaque children. The mixed-output control
checks a typed sibling and schema data below a prefixed opaque child.
`lydxml_subtree_opaq` links each opaque node before binding its
value and prefixes (`parser_xml.c:651-744`). The instrumented checks
follow this order. The completed checks follow physical links because
the builds can discover siblings in different orders. The multiple-errors
control also checks schema data under error-info.

The main drivers exit 4 on the original nine operation requests. A driver control
that accepts mode 7 fails the first refusal in both builds and both modes.
Separate compiler overlays omit opaque placement, use appended neighbours,
select annotations by table winner or omit reverse cleanup. Each makes its
corresponding Go regression fail. The event checker removes each
of the 1099 observations in turn and requires rejection. Only an
instrumented events run can supply those callbacks.

Feed the complete Go JSON stream to `python3 sensitivity.py --parsing`
from this directory. The inventory requires 212 producer leaves,
124 copy leaves and 192 parsing leaves. The parsing tests cover 72 live
runs, 36 XML comment runs, 68 refusal runs and 16 guard runs. The checker rejects skips and
incomplete packages.
Use the same inventory with both driver variables and with only the
primary variable. The Go core observer also requires the parsing summary.

### G5 review checks

A identifies admission findings, B identifies encoding findings and E
identifies evidence findings. The last six follow-ups are marked separately.
The original revision is `524151a4`. An overlay restores the old predicate
with the new test still present. A source comparison identifies a coverage
gap where the original revision had no corresponding check. The test names
starting with `Parsing` below have the Go prefix `TestNative`.

| Findings | Sites checked and change | Regression and original result | Scope limit |
| --- | --- | --- | --- |
| A1 | `run_input`, `candidate_table` and `parse_inputs` now cover the winner after promotion as well as the initial sorting leader. | `ParsingGuards/0` originally exited 0 with the values 2, 4, 1, 8. `ParsingNeighbors` retains two valid minima and a repeated full hash. | A full instance record does not compete for a schema lookup. Other producers keep their own checks. |
| A2, A4 | `parse_syntax` precedes lifetime handling. `parse_inputs` and `parse_effect` follow actual parents, membership, compiled parents and context for `lyd_parser_find_operation`. | `ParsingGuards/1` formerly dispatched under an RPC. Case 2 stopped at a lifetime boundary before checking the literal. Both exited 0. `ParsingLive/key` still reaches key cleanup. | Valid dead handles retain the existing terminal boundary. Mode 6 accepts only the fixed key. |
| A3, E12 | `parseTicket.nodeInsert` and `parse` track the active JSON member separately. The live adapter enrolls each XML element after advancing past its closing tag. | `ParsingMemberCleanup` originally retained 8 after conversion and lexer errors. `ParsingUnfinishedLive` retains only 4. Restoring the old grouping fails `ParsingLive/xml`, `rest-xml` and `opaque`. `ParsingXMLCleanup` appends a late error after five good elements. | The Go ticket receives typed events. Native parsers supply the text conversion and lexer results. |
| A5 | `newParseTicket`, `enroll` and `nodeInsert` bind the destination, enclosing table and child tables to distinct owners before use. | All five `ParsingEnrollment` controls reached the Reader on the original. Removing the child-table check fails `ParsingSubtreeAlias`. The live key case uses two distinct tables. | These are private model layouts. The C driver owns actual native tables. |
| A6 | `physical`, `annotate` and cleanup distinguish consecutive backward instances from deferred lookup. Resolved placeholders leave the cleanup ledger. | `ParsingSeparator` formerly crossed an opaque sibling. `ParsingMemberCleanup/retired` attempted a second removal. `ParsingSeparatorLive` confirms missing instance 2. | Deferred lookup can cross the separator. Table winners do not select annotations. |
| A7, E10 | The directive reader and `validate` track node and table reservations through parser entry, terminal keys and EOF. Go and Python pass the expected producer prefix status. | Original validation accepted injected node and table directives before JSON and an outstanding directive after the key. `parsing_test.controls` rejects each. | Two producer and two node-kind prefixes explicitly expect exit 100 and require a held reservation. A terminal boundary stops input consumption. |
| E1, A8, E8 | `parse_operation`, `protocol.shape`, `parse_effect` and `ParsingLive` bind actual `lyd_parse_op` operands, insertion subtree and returned JSON/XML envelope. | All four original runs accepted the two-RPC substitution. Original validation accepted changed modes and a changed late RESTCONF module. `ParsingNeighbors` covers the other parent, a qualified XML name, choice and case, and the active context. | Choice and case are schema-only. Input and output remain distinct. A late failure can return an envelope. |
| E2, E3, E4 | `check.py` core, Go command replay, `schedule` and `call_history` now enforce one parsing profile. Hashing succeeds on the parent with the new key as source. Registration then fails. | The old checker accepted missing hash calls, a different source, a missing retirement and a false successful add. `ParsingEvidenceMutations` and `TestNativeCursorReports` challenge the profile and summary. | Quiet and unmodified runs provide no instrumented callback history. Their completed states must agree. |
| E5 | `storage_history`, `registered`, `phases` and `checkParseImage` validate event storage, owners, occurrences, physical links and retained tree edges and colors. | Original checks accepted an empty bucket head, a missing event table and a self-linked root. Controls also replace a retained key occurrence, a serial across a resize and a predecessor at unlink. | Occurrence numbers are local to one allocation history. Peer comparison uses semantic identities. |
| B1, E6 | `channels`, `check` and `checkParsingOutcome` check command and print status, bytes, diagnostics and logs at the expected phase. | Original predicates accepted a failed print with retained bytes, changed app-tag, changed log path and a failed setup root. The Go generic replay overlay misses the print and diagnostic changes. | Only the existing native source-location normalization applies. The key trace has no print command. |
| B2 | `nativeReplayCommandEvidence` includes operation parses in the prefix inventory used by paid comparisons. | `ParsingEnvelopeReads` previously failed all eight RESTCONF and NETCONF XML replays at the comparison. Both `equal` and `read-instance` now complete. | The read path uses observed prefix bindings. No public codec changes. |
| B3, E9 | `validate`, `opaque_bytes`, `phases` and `checkParsingOpaque` cover birth attempts, flags, XML text binding, temporary annotation children, retirement and tag cardinality. | The original accepted a NULL-to-empty prefix change, different temporary value, zero attempt, cleared default and duplicate tag. Controls check tag publication at unlink and retirement of the placeholder table. | Temporary nodes occur only in observed allocation histories. Completed output checks use physical order. |
| A9, B4, E7 | `nativeRefusalProfile`, `nativeRefusalEvidence` and `setup` require effective context, constructor, removal, record, free and parse commands in every prefix. | The original accepted a copied root without any parsed children in all four runs. `ParsingFailedSetup` fails with the generic profile restored. | This stricter success condition is for admission prefixes. A live negative parse still reports its actual error. |
| B5 | `parsingScripts`, `parsingOptions`, `requests` and `split_refusal` preserve the final operand and select the schema from the accepted commands. | Restoring `TrimSpace` fails `ParsingRefusalBytes` for CR, space and nonbreaking space. Controls also cover malformed UTF-8 and all five ASCII separators. | Only the final LF frames a line. Comments and the rejected suffix cannot select the schema. |
| B6, E11 | `request_substitutions`, `byte_arguments`, `ParsingRequestEvidence`, Go raw-argument and framing tests exercise both peers and check exact parse failure, messages and unchanged state. | The old byte sweep accepted substituted successful parses in all 12 executions. A source comparison found no G5 substitution call. The checks include interior spaces, CR, EOF, LF and 1023/1024-byte lines. | Requests after a terminal stop do not execute. The byte probes use ff, fe and c0 80. |
| B7, E14 | `candidateMatrix` derives physical, bucket, record, destination, path and parse work from the coordinates. It checks refusal independently. | The old reader accepted 0/3/16 and 4097/4097/4097 in place of 102/105/118. `TestNativeCandidateWork` first accepts the re-encoded unchanged report. | 4097 is the first excess visit. The older revisions lack some admission paths. |
| E13 | `ParsingLive` counts all four executions. `sensitivity.py --parsing` requires the full named inventory and successful package completion. | Selecting only the instrumented quiet JSON leaf originally passed. It now fails in the JSON parent with one execution. Dropping all parsing tests or one leaf, a skip, a build failure and a failed leaf all fail the inventory. | The default producer-only inventory remains available for G4. Standalone partial invocations cannot qualify G5. |
| A10 follow-up | `candidate_table` validates physical continuations selected by `lyd_find_sibling_first` in the shared comparison walk on both operands and recursive calls. | `ParsingGuards/3` originally stopped abnormally on each build and mode. `ParsingComparisonOrder` also rejects both recursive operand orders that previously exited 0. The probe checks the first and last duplicate. | The walk stops at a different schema. It shares the existing visit limit. |
| A11 follow-up | `request_contract` matches C constructor sizes, equality modes and incompatible terminal flags. | The original accepted size 3, equality mode 3 and terminal flags 6 and 8. The request controls now reject all four. | Native dispatch already enforced the limits. |
| Encoding F1 follow-up | Producer schedule and two-key readers now use `read_script` like the main runner. | The original schedule lost a trailing context CR and rejected a comment containing ff. Both inputs now pass on both builds in both modes. | Pure source-code reads retain text mode. |
| Encoding F2 follow-up | `json_inputs` checks allocation failure through the cJSON allocator and restores the default hooks. | The old first allocation failure reached the dispatch marker. `round8_encoding_test.py` requires exit 91 at each injected position in both builds. | Ordinary syntax errors still go to the native parser for diagnostics. |
| Evidence follow-ups | `nativeCommandOutput` anchors configured child paths before a directory change. Reuse and schema sweep launchers select the sibling beside the supplied primary. | `TestNativeComparisonDriverRelativeChild` fails with the original child environment. It checks sibling fallback and an explicit comparison path. | ABI and distinct-role checks still resolve actual executables. Explicit missing paths still fail. |

All four new guard suffixes exit 4 with the exact successful prefix on
each build in each mode. The comparison with the original prefix omits
only the five new call fields. The 17 earlier refusal cases remain intact.
The original predicates accepted 22 altered transcripts in a separate
replay. The revised predicates rejected all 22. A control that compared
only the first four request fields failed the JSON payload substitution.

### G5 counted work

`TestNativeCandidateWork` compiles the admission probe from `a557da4c`
and the worktree. Main measures the existing destination walk on the same
RPC. The new guard checks each physical child once before that walk.
Both share the 4096-visit limit.
The probe requires the same admission result and visit count for modes 1 and 5.
The leader check uses a fixed bit set on those same bucket visits.
The key case pays one additional visit for its enclosing container
(45 instead of 44). The comparison walk charges each newly reachable
continuation through the same candidate traversal. The count 4097 means refusal. Both
directions of insertion give the same counts with zero admission allocations.

| Children | Extra records | Main visits | G5 visits |
| ---: | ---: | ---: | ---: |
| 16 | 0 | 102 | 118 |
| 64 | 128 | 1030 | 1094 |
| 256 | 0 | 1542 | 1798 |
| 256 | 510 | 3074 | 3330 |
| 253 | 515 | 4096 | 4097 |
| 1024 | 0 | 4097 | 4097 |

The comparison probe adds a remote schema record to the RPC table.
Main pays for the buckets and twice the record count. The new walk also
follows the local duplicate run and any remote continuation. Each extra
node costs one visit. None of these walks allocate. The probe checks the
exact allowance and one visit less for each admitted walk.
It then repeats the schema record once per child. Only the first winner
starts a continuation. With 16 children and 16 added schema records,
main uses 132 visits. G5 uses 162 for the first target and 147 for the last.

| Children | Extra full records | Main visits | G5 remote first | G5 remote last |
| ---: | ---: | ---: | ---: | ---: |
| 16 | 0 | 68 | 98 | 83 |
| 64 | 0 | 260 | 386 | 323 |
| 256 | 0 | 1028 | 1538 | 1283 |
| 256 | 512 | 3588 | 4097 | 3843 |

`TestNativeParsingWork` compares the G4 sorted producer and a single G5
parse of the same descending typed values. The control against the original
G4 file uses a compiler overlay of `a557da4c`. Both G4 measurements match
after removing an indirect transaction callback. That callback had added
three allocations per sorted insertion. The regression checks the original
allocation counts separately from the ticket overhead.

Each pair below shows main / G5 on amd64. G5 funds the reverse ledger,
undo for retained placements and the physical permutation. The work counter
includes the final publication. Node construction is outside the sample.
The additional enrollment check costs one visit and one charge per root
ticket compared with `524151a4`. Allocation counts are unchanged.

| Input | Visits | Hash charges | Allocations |
| --- | ---: | ---: | ---: |
| 64 distinct | 11186 / 12324 | 701020 / 982494 | 1258 / 1635 |
| 64 modulo 7 | 8930 / 10038 | 685822 / 967266 | 1235 / 1612 |
| 256 distinct | 48854 / 53598 | 3414430 / 5344838 | 5688 / 7217 |
| 256 modulo 7 | 38795 / 43359 | 2877303 / 4807531 | 4974 / 6503 |

### Frozen public measurements

The G3 harness measures ordinary public calls. It excludes the private
parsing model. The fixed baseline and all ceilings remain unchanged.
The first `measure` run produced candidate `578b5276264b`. The second
measurement checks the final compiler inputs after the G4 allocation fix.
Only changed cells appear below. Each pair of totals covers three calls.

| Candidate | Scenario | Baseline bytes / allocations | Measured bytes / allocations |
| --- | --- | ---: | ---: |
| `578b5276264b` | `J-bound/rollback-9` | 132400 / 252 | 132352 / 251 |
| `578b5276264b` | `J-narrow/rollback` | 27976 / 215 | 28024 / 216 |
| `578b5276264b` | `X-discard/dup` | 5320 / 62 | 5368 / 63 |
| `c98fe4eaef3e` | `J-bound/rollback-9` | 132400 / 252 | 132416 / 252 |

Both measurements exited 0 with 92 scenarios and 1100 cells each.
All visits and charges matched. Four cells exceeded their ceilings on the
first run. On the repeat, only the 16-byte excess shown above remained
over ceiling. Its cause is unresolved. The repeat candidate SHA-256 is
`c98fe4eaef3e5bfa658a1f13b39aacc6621b42a6c32dd728a78b84f0db7c771c`.
Measurement success does not open the public replacement gate.

Before the interruption, the G5 review pass ran the same frozen
`cost.py measure`. It exited
0 with 92 scenarios and 1100 cells. Candidate SHA-256 was
`9463dd96d05796cf0c185b26f5c22edeefa60c9dc1b932513acd2a06098b1b20`.
Four cells changed against the frozen baseline. The two higher cells
exceeded their ceilings. All visit and charge cells matched.

| Scenario | Baseline bytes / allocations | Review bytes / allocations | Change over three calls |
| --- | ---: | ---: | ---: |
| `J-bound/rollback-9` | 132400 / 252 | 132352 / 251 | −48 / −1 |
| `J-whole/rollback` | 699928 / 896 | 699976 / 897 | +48 / +1 |

After resumption the first measurement exited 1 in
`TestNativeRegistrationCost`. The retained output tail did not identify
the failing subtest. No report was published. The single rerun used the
same harness with extra failure logging. It exited 0 with 92 scenarios
and 1100 cells. Candidate SHA-256 was
`63370d701c3579936374253c8ac3f89657cdebec934b5b9aacfb7b95b4106681`.
All visit and charge totals matched the frozen baseline. Six allocation
cells changed. Four exceeded their ceilings.

| Scenario | Baseline bytes / allocations | Final bytes / allocations | Change over three calls |
| --- | ---: | ---: | ---: |
| `J-bound/rollback-7` | 81144 / 224 | 81272 / 226 | +128 / +2 |
| `J-bound/rollback-9` | 132400 / 252 | 132352 / 251 | −48 / −1 |
| `F-edge/failure-miss` | 15624 / 271 | 15704 / 272 | +80 / +1 |

The source of the allocation variation remains unresolved. The measurement
does not establish a cost improvement or compliance with all ceilings.

## G7 move and merge evidence in the test driver

Design 18 rows 6b3m and 6b3s1–3 use two continuously tracked private
sibling sets. Both sets share one G1 owner and one work counter. The
Go model constructs its own nodes, links and sorting trees before each
move. The observations supply comparisons only. The original public
routes, the frozen cost harness and the D-0062 policy stay unchanged.
This evidence covers direct children and sorted uint32 leaf-lists.
General merge, ApplyDiff, ValidateOp, production ownership, remote
writes and public routing remain outside G7.

### Requests and expected results

The request-validation table above lists the called functions. Run
`cases/move/*.calls` through `check.py` with both driver paths. Each
successful request has four replays. Only the instrumented events replay
supplies private callbacks. Compare completed semantic evidence across
both modes and builds. Check helper order and return codes, both
diagnostic channels, later schema selection and printed JSON. Check
the linked removal and insertion images, including registration chains,
threshold builds, resize, free slots and descendant tables, against the
Go model. Compare final RB membership, edges, colour, stored root and
owner. The unmodified build provides no occurrence-lifetime evidence.

| Request under `cases/move` | Decisive observation |
| --- | --- |
| `empty-slot`, `two-slots` | Copy an empty sorting annotation with flags 64. Transfer it to the successor, after any earlier annotation. |
| `cold-origin` | Insert 1 before two cold copies of 3. Move 1 and then the first 3 to the other parent. Check both annotation origins on the remaining 3. |
| `empty` | Choose the empty route once. Keep the existing source order and sorting tree through the fourth-child build. |
| `schema`, `mixed` | Choose the current anchor or leader for each run. In `mixed`, p and q build the table before the sorted run. End with z. |
| `relocate` | Remove while linked. Move across parents, shrink the source, then move back before the saved sibling. Both positive moves create history. |
| `single`, `alone` | Distinguish direct leader from later instance, promote the successor and preserve a singleton tree through reattachment. Drop that tree upon joining another sorted run. |
| `descendant` | Move an inner node with a four-child table. Retain the same table and all four identities. |
| `cold`, `retained` | Observe `move.nodes1`. Relocate the cold nonmaximum before the first source removal. For a populated tree, keep the passed root. Process the source in physical order. |
| `defined` | Observe front, metadata transfer, among and back. The native source arrivals are 21, 22, 23. |
| `postorder`, `mixed` | Observe `move.nodes3` and `move.released` before the first member removal. The five-member RB postorder is 21, 23, 24, 25, 22. Check all three equal values by identity. |

The checker rejects omission of each of the 1922 private callbacks,
including setup, sibling detachment, removal, insertion and resize. It also
checks 21 refusals, including the three scripts separated by blank lines
in `move/refuse.calls`, one changed line at each position of the fixed
control and an extra command. Each refusal must exit 4 with the exact
accepted stdout prefix. `TestNativeMoveFixedRefusals` also substitutes
values, flags, sibling positions, a schema successor, a different print
target and an extra request. Feed each complete Go JSON selection to
`python3 sensitivity.py --moves`. The inventory includes 124 move leaves
in addition to producer, copy and parsing coverage. It also requires
the private move tests and their permutation, rollback, tail and work cases.

### Native merge 2 and the D-0062 alternative

Keep the four original scripts on `boundary.merge2-driver-safe-prefix`.
The original destination values come from separate public duplications
with flags 66. Check both RB preconditions at the stop. Only the private
Go replay continues from those snapshots.

| Original script | Stop operation | Reason for the stop | Go source arrival handles | Go final handles |
| --- | ---: | --- | --- | --- |
| `merge2-defined` | 12 | General driver boundary, defined shape | 21, 22, 23 | 21, 11, 22, 12, 23 |
| `merge2-successor` | 13 | Among can step into another schema | 21, 22, 23 | 21, 11, 22, 12, 23, 19 |
| `merge2-before` | 11 | Back can leave the continuation unset | 22, 21 | 21, 22, 11, 12 |
| `merge2-unsorted` | 12 | Among can exhaust its forward iterator | 22, 21 | 12, 21, 22, 11 |

For the unsorted pair, `lyds_merge_nodes2_front` would insert handle
11 into the source tree. Its predecessor walk would link 22 before
11 and then 21 before 22. The resulting destination prefixes would be
[22,11,12] and [21,22,11,12]. These are source deductions only.
The driver stops before entry. D-0062 starts separately from the stop.

Only `--quiet --fixed-move` and `--events --fixed-move` admit the
separate `move/defined` control. Check its exact lines before dispatch.
Permit EOF after any accepted line for prefix comparison. Require each
setup call to succeed and check both physical runs again before attach.
The destination has p and q followed by 2, 4 and no schema successor.
The source has 1, 3, 5. The value 5 remains for back to set the
continuation. The native metadata moves after front. G7 checks native
timing separately from the earlier Go publication. The two replays
agree on the registration images and final order for this input.

For D-0062, insert the destination members in physical order into the
retained source topology. Preserve equal source values ahead of equal
destination values. Republish the destination range with opaque slots
in place and retain all its registrations. Move the passed annotation
to the final minimum before replaying arrivals. A reverse pass through
the arrivals removes future members from a doubly linked list and saves
one visible successor per arrival. Each forward insertion then sees its
own frontier without a fresh search through all later arrivals.

`TestNativeMovePermutation` checks [D1,D4], [D1,S3,D4] and
[D1,S2,S3,D4] after starting from [D4,D1]. A fourth-child build selects
D1. With an existing table the historical winner can still be D4.
Repeat both with an opaque separator. `TestNativeMoveTail` checks both
RB branches with nonmembers followed in physical order, including a tie.
The general driver still refuses incomplete RB runs. The tail controls remain private.
The empty-slot tests also have live comparisons in both builds.

### Rollback, lifetime and work

The G4 journal keeps both link sets and table roots. The G5 topology
journal also keeps rotations, deletion history and ordered annotation
slots until the outer operation completes. `TestNativeMoveRollback`
checks cancellation and panic at 445 permutation, 427 postorder, 572
cold, 141 single-relocation and 1003 indexed relocation boundaries. `TestNativeMoveBudget`
exhausts each of 270 debits with an opaque separator. The savepoint
test rejects a completed inner move. `TestNativeMoveIndexedSavepoint`
also writes after the inner commit and checks all 1002 budget limits
across a shrinking source and a growing destination. Each failure restores the original
roots without a compensating registration. Additional controls cover a
foreign owner, a retained synthetic schema occurrence with a new
physical continuation, and collection of retired metadata.

`TestNativeMoveWork` uses fresh inputs prepared outside the measured
interval. The source values descend, with the repeated variant reduced
modulo seven. The main comparison uses individual G4 sorted insertions.
Main has no whole-move kernel. An overlay of the G4 producer from
`8eb548974bee1e20bfc12146fb98f3240190f156` retained its original
`link` and supplied the separate placement helper for G7 compilation.
An additional overlay of `4a20f8e` with the missing parser helpers gave the same G4 counts as main.
Visits and charges matched on main and head. The 64-member distinct
G4 control measured 1276 allocations on main and 1275 here. The other
three allocation counts matched. Each triple gives counted
visits, charged work and allocations. Branch 3 starts with two
destination members. The others start with one.

| Members | Repeated | G4 main and head | G7 nodes1 | G7 nodes2 policy | G7 nodes3 |
| ---: | --- | ---: | ---: | ---: | ---: |
| 64 | No | 11255 / 711653 / 1276→1275 | 11213 / 1235920 / 2242 | 9770 / 804842 / 1470 | 8449 / 1132764 / 1786 |
| 64 | Yes | 8989 / 701050 / 1261 | 8600 / 1127630 / 1794 | 10139 / 807636 / 1474 | 9058 / 1134001 / 1786 |
| 256 | No | 48934 / 3430446 / 5713 | 48550 / 6285155 / 9560 | 40823 / 3765499 / 6480 | 36073 / 5417501 / 7148 |
| 256 | Yes | 38903 / 2906413 / 5027 | 37188 / 5365721 / 7117 | 42328 / 3717778 / 6420 | 38964 / 5328163 / 7040 |

The new paths pay for journal entries, RB comparisons, rotations,
slot allocation, source visits and registration work. The permutation
uses linear auxiliary storage and linear visits outside the ordered
insertions and the existing table primitives.

### G7 comparison checks

A refers to the encoding findings. B refers to the evidence findings.
The control runs used `f6bf6f19` and the same request files. The Go
controls changed one value at a time through compiler overlays.
`TestNativeMoveEvidence` runs `move_mutations.py` against both drivers
and both modes. The old checks admitted all 170 altered traces.
The current checks reject all 170 and eight additional origin changes. Each control first checks the
unaltered replay. Only the instrumented events run supplies private steps.

| Findings | Sites checked and change | Regression and earlier result | Limit |
| --- | --- | --- | --- |
| A1–2, B8 | `boundary_policy`, `nativeCompletedReplay`, `checkMove` and `Move.command` check setup, successful stop, values, dispatch trees, detached links and unchanged final image. | All four `merge2-*` controls previously admitted suffix, value, owner, status and pre-entry callback changes. `TestNativeMovePairs` also compares each Go setup image. | No native continuation from the stops. |
| A3, B1 | `instrument.py` saves the annotation parent across `lyd_free_meta_single`. `Move.whole` and Go `watch` check operands at release. | The old `mixed` events used 21 in place of 24. `TestNativeMoveLive/mixed` failed with the earlier observer. | Quiet and comparison builds have no private operands. |
| A4–5, B7, B9 | `Move.sorted_insert/whole/relocate`, `Tree`, `check_slots` and Go `slots` distinguish absence, empty, singleton and populated trees. Check stored and working roots separately. | `single`, `alone`, `cold`, `postorder` and `defined` admitted early publication, delayed insertion, lost or surviving metadata, invalid owner and colour. | The Go policy publishes earlier than native front. Compare native timing before projection. |
| A6, B2–3, B11 | `Move.registration`, `Table.change`, `compare` and `watch` check both endpoints, helper fields, statuses, build, remove, insert and bucket-order reinsertion. | `relocate` and `empty` admitted wrong owner, missing tables, no mutation and resize reorder. An injected internal insert status passed `single` with the old Go checks. | Void wrappers use nested results and diagnostics. |
| A7, B4 | `check_table` computes serials before normalization. It checks every owned table, the allocation registry and observed continuity. | `relocate` admitted retired serial reuse, changed survivors, assurance downgrade and an extra live table. | The unmodified build reports unknown continuity. Restoration is a separate private operation. |
| A8, B12 | `moveHistory` checks each primitive image and frontier, retained roots, detached remainder, RB edges, schema and both lookup directions. | Swapping arriving instance pointers with intact hashes and slots passed the old `TestNativeMovePermutation`. It now fails. Repeat with existing storage and opaque separators. | Observe G1 writes only during the private controls. No repeated scans in the move kernel. |
| A9, B12 | `unchanged`, `captureStorage` and `TestNativeMoveIndexedSavepoint` check maps, directories, cells, links, node state, statuses and nested writes. | Exchanged RB mappings, a changed cell, a changed node hash and a changed status each passed the old rollback verifier. All four fail now. | Roots alone cannot establish contents. The native driver has no Go journal. |
| A10, B5 | `identity.validate`, `move_test.verify` and the Go refusal bridge check launch mode, callback counts and order through each accepted prefix. | The old checks admitted missing detach callbacks, private events before print, a prefix missing 62 attach callbacks and changed prefix JSON. `TestNativeMoveFixedRefusals` retains the exact accepted bytes. | The 21 refusals already returned 4. Their command language stays fixed. |
| A11, B6, B10 | `compare`, `image`, `moveDescendant` and `checkParseImage` check detached tails, both parents, inner table, reads, result operands, logs and errors. | `postorder`, `descendant` and `alone` admitted a broken cyclic tail, changed flags, changed printed state or added diagnostics. | Context setup retains its bootstrap logs. |
| A12 and multiple-slot follow-up | `copySlots`, `relocate`, `node_json`, protocol and both projections preserve ordered annotations. Select the first slot independently of tree membership. | `TestNativeMoveEmptyTransfer` previously returned an operation error. `two-slots` produced duplicate JSON members in all four replays. | Keep the single-slot wire shape. Use `rb_slots` with origin and current owner for multiple slots. |

The origin is the owner at the first completed command that exposes
the annotation. The ready snapshot establishes the bootstrap origins.
Each item keeps its origin through transfers until the native free.
Private callbacks use the current owner for an unpublished item without
recording it. This rule also covers items that start in a single slot.

In `cold-origin`, handle 12 has an empty annotation. Command 8 creates
a tree on 11 and transfers it to 13. Commands 9 and 10 move the tree
back to 11 and then to 12. On `5e61a229`, only instrumented events
reported 11 as the second origin. Projections differed at commands
10 through 12. All four replays must report origins 12 and 13, in that
order, with owner 12 for both slots.

Run `python3 -B origin_work_test.py` after the static build. It counts
allocation calls, serialized sorting items and origin lookups in
`node_json` for main (`8eb54897`), `5e61a229` and the working tree.
All 16 comparisons preserve allocation and item counts. For 24
descending terms, instrumented events use 1,118,273 allocation calls.
For 24 terms cycling through three values, they use 798,448. Main
has no origin table. The fix reduces lookups from 869 and 617 to 49
in both cases. The other three replays retain 49 lookups each.
The count excludes the separate retirement check in `__wrap_free`.

The schedule cache accepts only the listed requests and fixed prefixes.
It holds at most 40 models with at most 24 commands each. The native
observer bounds metadata and tree visits per node. The Go copy charges
for the slot slice and each empty tree before publication. Journal
restoration retains the original slot order and root identities.

### G7 frozen cost measurement

`cost.py measure` exited 0 with 92 scenarios and 1100 cells. Four
allocation cells changed across three calls per scenario. Every visit
and charge matched the frozen baseline. The two newpath cells
exceeded their ceilings. The earlier G7 measurement exceeded the two
rollback-7 ceilings by 64 bytes and one allocation. Those cells now
match baseline. The source of this variation remains open.
The measurement covers legacy public routes. The G3 cost gate stays
closed.

| Scenario | Total metric | Baseline and ceiling | Measured | Change |
| --- | --- | ---: | ---: | ---: |
| `X-discard/newpath` | TotalAlloc | 47448 | 47496 | +48 |
| `X-discard/newpath` | Mallocs | 287 | 288 | +1 |
| `J-bound/rollback-9` | TotalAlloc | 132400 | 132352 | −48 |
| `J-bound/rollback-9` | Mallocs | 252 | 251 | −1 |

The unchanged baseline digest is
`58cd52dce5c414a6daeb0c4de66c6ab276765e875845d24fb076c3e25895aa3c`.
The measurement preceded the report-count correction in the oracle-only
Go test and the final documentation updates. The measured input digest is
`4cd17b6ab67f9376211277cd01ae155cb186fcf8431ae2a27bc9af4cdbd912a1`.
The candidate digest is
`b91ab58dfaa5d31d97a8a5777468e9ed6f6fbf7197462384895b56a78e917b48`.

### G7 failure controls

Before G7, both builds of the original driver stopped on the fixed positive
case and accepted its altered first destination constructor. All four
leaves of each regression failed on the original driver. The general
refusals already existed and still preserve their prefixes.

The following temporary compiler overlay controls each compiled and
then failed their intended test. A compilation failure gives no credit.

| Removed or changed behavior | Observed failure |
| --- | --- |
| Treat nonempty as empty, or skip cold relocation | `MoveLive/schema` and `MoveLive/cold` detected incorrect neighbours on all four replays. |
| Drop the positional anchor | `MoveResidual` lost the continuation in the new parent. |
| Remove an isolated RB member | `MoveLive/alone` refused the same-parent move in all four replays. |
| Append a new annotation over an empty one | `MoveColdMetadata` lost the selected group. |
| Ignore the next visible neighbour | `MovePermutation` observed [1,4,3] at step 1 instead of [1,3,4]. |
| Use in-order traversal or keep source metadata | `MoveTail/true` detected the wrong arrival order or a live source annotation. |
| Skip the nonmember tail | `MoveTail/false` stopped at the work limit on the unconsumed source. |
| Skip the inner link and table undo | `MoveSavepoint` detected changed roots. |

A separate admission probe read the local visit counters on return from
`attachment_inputs`, `before_inputs`, `merge2_input`, `duplicate_inputs`
and `unlink_inputs`. All readings matched main in both modes and builds.
The largest attachment used 44 visits, in `relocate`. The fixed control
used 43 attachment visits and 6 merge-dispatch visits. Its additional
line index advanced exactly 17 times. The three general refusals ended
at 11 attachment, 2 duplication and 1 before visit respectively. The
existing 4096-visit limits still apply.

### G7 verification before the comparison changes

The heavy checks ran under the shared lock with UTC on the host and in
the linux/amd64 container. The make targets used a writable container
copy with matching Git status. The first staging command exited 1
before make started because it included unreadable ignored files.
Excluding the private Docker and cost scratch directories fixed staging.
The second driver build confirmed the binaries used by the full runs.

Both make commands first hit the 30-minute data package timeout during
`TestNativeCustomSchemaSweep`. The repeats increased `GOMAXPROCS` from
1 to 4 and `-parallel` from 8 to 20. Both kept `-p=6`, the original
timeout and both driver variables. The separate Go selections used
`GOMAXPROCS=1` and `-parallel=8`.

| Check | First exit | Repeat exit | Result |
| --- | ---: | ---: | --- |
| `build.sh` | 0 | 0 | Both builds available for targeted and full checks |
| `go test -tags oracle ./data -run '^TestNativeMove\|^TestNativeCursorReports$\|^TestMergeSorted$' -count=1 -v -parallel=6` | 0 | | All move tests passed |
| `move_test.verify`, admission probe and sensitivity controls | 0 | | Each of the 12 expected failures exited 1 |
| Targeted `golangci-lint run ./data` | 1 | | Removed a signed conversion and redundant else. Full lint passed in both CI runs |
| `cost.py measure` | 0 | | Four changed cells, two above ceiling |
| `make ci` | 2 | 0 | Data oracle suite passed in 1735.858 seconds |
| `make test-oracle oracle-check` | 2 | 0 | Data oracle suite passed in 1735.743 seconds. All 3236 golden cases matched |
| `go test -tags oracle ./data -run '^TestNative\|^TestValuePrefix' -count=1 -json -parallel=8 -timeout=60m` with both driver variables | 0 | | 254 top-level tests, 1530.835 seconds |
| Same selection with only the primary driver variable | 0 | | 254 top-level tests, 1480.181 seconds |
| `sensitivity.py --moves` on each complete JSON stream | 0 | | Each stream passed all 640 required leaves with zero skips |
| `check.py` with both driver paths | 0 | | All four skip counts were zero |
| `g2_mutants.py` | 0 | | 54 controls |

Local logs and exit files are under `.build/g7/` and
`.build/g7/status/`. The replays use live requests. No manifest
entries or goldens changed.

## G8 merge and ApplyDiff evidence in the test driver

Design 18 rows 6b4m and 6b4a use the G1 table, G4 links, G5 undo
frames, G6 duplication and G7 relocation primitives. These controls
run only in tests. One work counter and one owner govern all forests
in a replay. The model pays for each comparison, table read, copied
reference and undo entry. A committed inner frame remains reversible
until the outer operation completes.

### Requests and comparison

The request-validation table lists the native calls for both sections.
Use `--quiet --edits` or `--events --edits` with either driver. Each
file in `cases/edits` selects a fixed pair of trees, an action and
`probe`. The inputs use one context, direct children, primitive values,
one string key and one optional annotation. The driver accepts no
caller-supplied node numbers, changes, options, callbacks or schemas in
this mode. Preparation costs 1 through 33 name comparisons in the order
in `edit_test.CASES`. Each subsequent line costs one dispatch check.
The line reader rejects embedded NUL and overlength input. Empty input
and each complete prefix can stop successfully.

`edit_test.verify` compares both builds in both modes. It checks five
invalid continuations at each of four boundaries. All 660 refusals per
build and mode must exit 4. Each accepted prefix and each refusal must
reproduce the exact bytes through that operation in the full replay. The
checker requires the full request, step order, counts, visit numbers,
diagnostics, logs and final JSON. It binds surviving generations to
their first completed physical positions. Only instrumented events
supply private decisions. Compare native comparison operands, match
pairs, annotation lookups, membership, callbacks and later winners.
Corruption controls substitute operands, options, statuses and visits.
The unmodified build provides surviving state and observed frees.

`TestNativeEditLive` checks the bounded raw stream with the same closed
wire schema before Go decodes it. It constructs independent typed inputs. It compares
the active trees at setup, after the action and after the probe. It
also compares callback images, values, flags, hashes, links, capacity,
chains and free slots. The four collection scripts check both operand
directions against the actual comparison calls. The last lookup uses
the tail schema. Empty results print `{}` and have no lookup.

| Requests | Decisive observation |
| --- | --- |
| `linear`, `indexed` | Equal list keys with different descendants enter the set. Linear filtering compares target then candidate. Indexed filtering compares candidate then target after the distinguished first. |
| `state`, `keyless` | Full recursion filters the unequal middle instance. After a change or move the cache still returns its second saved member, then exhaustion. |
| `sorted` | Merge 2,2,3 into 1,4. The second 2 selects the newly registered 2. `TestNativeEditPending` also checks the actual Go pending batch, flush, index and rollback. |
| `keycopy`, `keylesscopy` | Preserve a key annotation. Find a copied state list by its instance hash. |
| `empty` | Treat an empty binary predecessor as first position. |
| `pending`, `nested` | A miss publishes and consumes the new first instance before the next sibling. Equal subsequent keys survive. Two existing matches receive different leaf changes. |
| `any` | Compare through the payload container. Release the old payload and enroll the full replacement with its own table. |
| `parent`, `child`, `create` | A source table of size 16 yields a parent with its annotation and no child table at callback time. Ordinary errors retain the exact parent or child prefix. Full creation adds seven children individually. |
| `keys`, `payload` | The list callback sees its leading key only. The anydata callback sees an independent recursive payload. |
| `delete` | Replace a leaf and remove another child. The deleted child has no callback or subsequent child actions. |
| `anchor`, `position` | Resolve a typed binary anchor or a positive state position. An existing instance leaves its current table before it arrives at the new location. |
| `remote` | A synthetic live schema record in one parent selects a run under the other parent. The new child belongs to the actual anchor's parent. |
| `partial` | The physical anchor survives a collision during table construction. The index misses it. Preserve the earlier callback, error code and missing-anchor message. |

`TestNativeEditCache` covers child commit followed by outer undo,
a changed hash on the same pointer and non-user exhaustion.
`TestNativeEditRemote` starts collection in the winner's current
siblings and refuses both forms of self placement. `TestNativeEditCycle`
reuses the G1 find-next watchdog case. Repeated pointer searches
consume the governing budget and expose no partial set.
`TestNativeEditCallback` distinguishes ordinary failures from a guard
refusal, budget failure, panic or a failed final poll.

The model replays pending arrivals immediately in source order. It
uses the existing G6 opaque replacement control and preserves the
existing D-0133 and any-replace boundaries. The fixed merge requests
exclude foreign contexts, destructive pool reuse and sorted group
transfers. G7 covers sorted group movement. No public Merge or
ApplyDiff code changes here.

## G9 diff generation, merge and reversal evidence in the test driver

Design 18 rows 6b4g, 6b4d and 6b4r reuse G8 selection and
consumption. The two generation passes have separate cursors.
The user-order array key comes from the calling pass. Its initial
contents start at the schema winner selected from the supplied
instance's siblings. The private model bounds each array at 64 entries
and each ancestor path at 16 nodes. It charges array moves before
changing the sequence. The result remains private until the last
successful poll.

| Requests | Decisive observation |
| --- | --- |
| `ancestor` | Two direct `lyd_diff_add` calls reuse a missing ancestor and its leading key. This exercises the addition used by validation producers. |
| `generate`, `same` | A nested replacement plus four creations builds a result table. Probe that table later. Equal inputs yield no result owner. |
| `metadata` | A list move changes a key annotation. Select the key independently in both inputs and preserve both annotation values. |
| `compose` | Compose a create with the corresponding delete. Check each inherited child operation against the deleting subtree before recursive elimination. The result is empty. |
| `reverse`, `collision` | A recursive copy inherits capacity 16. Remove six predecessors before reinserting any. At the observed boundary only the last node remains and capacity is 8. Reinsert in reverse order after each evolving anchor. Preserve the collision diagnostics and source image. |
| `value`, `defaults` | Exchange a leaf's old and new values. Test a true original-default bit separately, including omission by the printer. |
| `tag`, `stationary` | Preserve a root annotation change and a key-only annotation replacement without a move. |
| `keylessdrop` | Cancel a create with its delete without composing the identity children. |

`TestNativeEditRun` separates the lookup schema, cache key and remote
physical run. A missing first instance follows D-0121.
`TestNativeEditPresence` removes one registration while keeping its
physical node. Only registered hits without explicit operations
inherit the previous operation. `TestNativeEditLifetime` keeps a
reversed tree alive while checking collection of the source and a
retired anydata payload.

`TestNativeEditRollback` interrupts each of 10872 charged steps in
12 cases. The two reversals cover 2481 and 2211 interruptions, including
the last-only boundary. Each failure checks the original bindings,
annotations, links, table roots, flags, values and cleared undo lists.
A failed generation or reversal returns no result. These controls
exercise a single root per forest and the create-then-delete path
of diff composition. They do not route the public diff APIs.

### Boundary with G10

G10 owns paid XPath, validation reads, canonical updates and JSON
selection. Printing and probing the fixed results here adds no such
route. Actual validation and operation producers and production
ownership remain later work. The controls use live requests only.
No manifest entries or golden files changed.

### Counted work for G8 and G9

`TestNativeEditWork` pairs the G4 selector with the consumption path
on the same index. The selection counts below agree with
`337c85924a441a196377d86f0815b3df0b1bc1c2`.
`TestNativeEditActionWork` also measures the G6 recursive copy.
Main has no private edit runner. These are component comparisons.
The frozen public measurement below covers the public routes.
Inputs and instrumentation setup are outside each measurement.
Each cell gives visits / charged units / allocations on linux/amd64.

| Input | Main selection | First set and consume | Cached consume | User-order array |
| --- | ---: | ---: | ---: | ---: |
| Descending 16 | 14/14/0 | 69/637/7 | 5/5/0 | 34/1121/1 |
| Descending 64 | 14/14/0 | 64/632/7 | 5/5/0 | 82/1169/1 |
| Descending 256 | 14/14/0 | 59/627/7 | 5/5/0 | outside array profile |
| Equal 16 | 19/19/0 | 1089/1923/22 | 7/264/2 | 39/1126/1 |
| Equal 64 | 14/14/0 | 11588/13286/70 | 7/264/2 | 82/1169/1 |
| Equal 256 | 14/14/0 | 169124/174278/262 | 7/264/2 | outside array profile |

Each native find-next re-finds the current pointer from the bucket
head. Equal input can therefore require quadratic first collection.
Every directory and record visit is charged. Reuse advances one saved
cursor without another scan.

The following action counts precede the fixes at `d3945e71`. The G6
copy code and the occurrence layout at that revision match main.

| Input | Main copy | Merge | Apply children | Generate | Reverse |
| --- | ---: | ---: | ---: | ---: | ---: |
| Descending 8 | 510/97202/192 | 1550/82581/215 | 872/77368/175 | 1123/92860/212 | 1894/248732/515 |
| Descending 24 | 1618/309798/544 | 7680/299967/719 | 3947/282611/599 | 4738/319139/684 | 4371/827377/1499 |
| Equal 8 | 550/97242/192 | 1141/78207/173 | 947/77443/175 | 1138/92875/212 | 2319/249157/515 |
| Equal 24 | 1708/309888/544 | 4857/284107/581 | 4287/282951/599 | 4683/319084/684 | 4551/827557/1499 |

The same controls after the fixes give the following counts.

| Input | G6 copy | Merge | Apply children | Generate | Reverse |
| --- | ---: | ---: | ---: | ---: | ---: |
| Descending 8 | 689/124511/246 | 1851/106734/283 | 1165/95368/211 | 1426/114455/248 | 2564/326485/692 |
| Descending 24 | 2213/398019/694 | 9089/394768/959 | 5332/358969/743 | 6149/407286/828 | 5827/1084528/2000 |
| Equal 8 | 729/124551/246 | 1442/102360/241 | 1240/95443/211 | 1441/114470/248 | 2989/326910/692 |
| Equal 24 | 2303/398109/694 | 6266/378908/821 | 5672/359309/743 | 6094/407231/828 | 6007/1084708/2000 |

The edit fixture keeps a separate descriptor index by slot. Its page
allocations, reads, writes and resize transfers use the table journal
and work counter. The shared occurrence layout stays unchanged.
The 64 and 256 child first-build controls still record 4305/21237
and 17200/58864 visits/units. A single record page touch still costs
3031 units over 13 checkpoints on amd64. Copying notes,
saving flag changes, parsing anchors and walking the copied descendants
use the same work counter as registration. The increased allocation counts
include undo entries. No private measurement resets the counter inside an action.

`TestNativeEditKeylessWork` compares the G6 recursive copy and merge with
one identity child per list. Fourteen instances fit both forests inside
the 64-binding profile. All keyless instances have the same instance hash,
so unequal descendants can require a quadratic search. The model pays
for each lookup, comparison, descendant and final hash mix.

| Input | Main G6 copy | Current G6 copy | Current merge |
| --- | ---: | ---: | ---: |
| Descending 8 | 687/132707/264 | 879/160029/318 | 3424/139589/339 |
| Descending 14 | 1219/233167/450 | 1563/281229/540 | 10308/275654/639 |
| Equal 8 | 687/132707/264 | 879/160029/318 | 1663/133813/297 |
| Equal 14 | 1219/233167/450 | 1563/281229/540 | 3746/261516/561 |

### Frozen public measurement

The first `cost.py measure` of this pass exited 0. Only
`J-bound/rollback-9` TotalAlloc exceeded the frozen ceiling, by 16 bytes.
The initial descriptor storage also increased the shared G1 page size
and failed the independent accounting tests. The edit-only index
restores the original G1 counts. The second measurement used this
layout and the updated Go coverage reader. It exited 0 with 92
scenarios and 1100 cells. All visit and charge cells matched. Seven
allocation cells differed from the frozen baseline. Three exceeded
their ceilings. The cause of the variation on these public paths
remains open. The measurement does not open G3.

| Scenario | Total metric | Baseline | Ceiling | Final | Change |
| --- | --- | ---: | ---: | ---: | ---: |
| `R-bulk/shrink` | TotalAlloc | 1117368 | 1117368 | 1117320 | −48 |
| `R-bulk/shrink` | Mallocs | 3424 | 3424 | 3423 | −1 |
| `J-bound/rollback-7` | TotalAlloc | 81144 | 81144 | 81240 | +96 |
| `J-bound/rollback-7` | Mallocs | 224 | 224 | 226 | +2 |
| `J-bound/rollback-9` | TotalAlloc | 132400 | 132400 | 132416 | +16 |
| `X-partial/partial` | TotalAlloc | 111624 | 111720 | 111704 | +80 |
| `X-partial/partial` | Mallocs | 872 | 875 | 873 | +1 |

The unchanged baseline digest appears below. The final input digest is
`738a1c9aca724c35964d821ac1c1cc76aa8743f4320ac93a311eb1954d131f67`.
The candidate digest is
`636681d6aabd8a49ccb3897c103edd130a0cae0d8085611690930f9ed72ef00c`.

Before the fixes, `cost.py measure` exited 0 with 92 scenarios and 1100 cells. All
visits and charges matched. Four total allocation cells changed
across three calls. The discard-tree pair exceeds its ceiling.
The cause of the allocation variation remains open. The G3 gate
stays closed.

| Scenario | Metric | Baseline and ceiling | Measured | Change |
| --- | --- | ---: | ---: | ---: |
| `J-bound/rollback-9` | TotalAlloc | 132400 | 132352 | −48 |
| `J-bound/rollback-9` | Mallocs | 252 | 251 | −1 |
| `X-discard/discard-tree` | TotalAlloc | 7048 | 7160 | +112 |
| `X-discard/discard-tree` | Mallocs | 65 | 66 | +1 |

The unchanged baseline digest is
`58cd52dce5c414a6daeb0c4de66c6ab276765e875845d24fb076c3e25895aa3c`.
The measured input digest is
`44026324d17e6e1efb8640ac35821c2bb0550138e94aa2038047775a4bdca319`.
The candidate digest is
`5135d16a2aa60bbfdf335225047744e251331bb4065b8fb87f062260d8b2c197`.

### Failure controls and replay

Both drivers built from `337c85924a441a196377d86f0815b3df0b1bc1c2`
rejected all 100 valid edit replays. They also accepted the standalone
`dump` in all four combinations. The new drivers accept all valid
requests and reject that line before executing a command.

A temporary Go compiler overlay changed seven decisions. The following
tests failed with the changed code and passed without the overlay.

| Changed decision | Failing test |
| --- | --- |
| Exchange indexed comparison operands | `TestNativeEditLive/indexed` |
| Omit consumption of the first new arrival | `TestNativeEditLive/pending` |
| Duplicate the parent recursively | `TestNativeEditLive/parent` |
| Require a local anchor | `TestNativeEditLive/remote` |
| Drop the right metadata lookup | `TestNativeEditModel/metadata` |
| Invert the child-presence check | `TestNativeEditPresence`, `TestNativeEditLive/compose` |
| Observe the reversal boundary before the removals | `TestNativeEditLive/reverse` |

The first integrated comparison failed on `any` and `remote` in all
four combinations. The payload comparison stopped one level early.
The image checker required every registration to belong to a local
child. The revised checks descend through anydata and resolve the
observed remote generation separately. A guard returned from the
callback initially committed a prefix because it shared the ordinary
operation error type. `TestNativeEditCallback` failed until the model
used the existing guard predicate. The independent evidence
corruption test exposed a missing preparation check. It now verifies
the matching pairs of both preparation passes.

Use `sensitivity.py --edits` on each complete Go JSON stream.
It requires the 652 earlier leaves, all 132 edit leaves, the
private tests and the four initial refusal checks. It rejects skipped
tests. The ignored directory `.build/g89/status/` holds exit codes.

The separate ordinary-work comparison used a clean archive of
`origin/main` and the worktree. Both ran
`go test -tags oracle ./data -count=5 -run '^TestNativeOrdinaryWorkBaseline$' -v`
with `GOMAXPROCS` set to 1 and 4. Every one of the 12 tuples was
identical in all 20 runs. The 256-node journaled control recorded
26608 visits, 44994 units, 4256 allocations and 1425512 bytes. The
first full oracle run measured 16 additional bytes for that control.
Its cause remains open. The ordinary ceilings are unchanged.

### Verification of the original merge and diff controls

The heavy checks ran one at a time under the shared lock. Both the
host and the linux/amd64 container used UTC. The make commands used
a writable container copy after an exact Git status comparison.
Both make commands used `-p=6 -parallel=20`, both driver variables
and the original 30-minute package timeout.

| Check | First exit | Repeat exit | Result |
| --- | ---: | ---: | --- |
| `build.sh` | 0 | | Both final binaries built. During development an ambiguous reversal marker failed a draft build. Scoping the marker to the native anchor comment fixed it. |
| `go test -tags oracle ./data -run '^TestNativeEdit\|^TestNativeCursorReports$' -count=1 -v` | 1 | 0 | Initial payload and remote image mismatches. The final targeted suite also passed with direct comparison and action work checks. |
| `cost.py measure` | 0 | | Four changed cells, two above ceiling |
| `make ci` | 2 | 0 | First timeout during the custom schema sweep. The repeat passed the data oracle suite in 1791.764 seconds and the conformance oracle suite in 559.175 seconds. All 3236 golden cases matched. |
| `make test-oracle oracle-check` | 2 | 2 | First run exceeded the ordinary allocation ceiling by 16 bytes. The repeat timed out during the custom schema sweep. Neither attempt reached the golden comparison. CI executed both targets successfully. |
| `go test -tags oracle ./data -run '^TestNative\|^TestValuePrefix' -count=1 -json -parallel=20 -timeout=60m` with both variables | 0 | | 270 top-level tests, 1547.438 seconds |
| Same selection with only the primary variable | 0 | | 270 top-level tests, 1505.623 seconds |
| `sensitivity.py --edits` on both streams | 0 | | 752 required leaves per stream, zero skips |
| `check.py --driver .build/driver --comparison-driver .build/driver-unmodified` | 0 | | 25 edit cases, 100 refusal points per combination, four zero skip counts |
| `g2_mutants.py` | 0 | | 54 controls |

The first CI run used `GOMAXPROCS=6` and disabled Python bytecode
writes. Its repeat used 4 and the default cache. The first standalone
oracle command used 4 and a temporary Python cache. The repeat used
1 with `GOGC=200` after the allocation failure. The separate Go
selections used 1 and a temporary cache. No test ceilings changed.

## G8 and G9 input validation and evidence comparison

The table groups 72 findings from the four reviews of `d3945e71`.
A refers to admission, C to encoding, E to evidence and L to lifetime.
Each number appears once. The Go test prefix is `TestNativeEdit`.
A case name identifies the live request under `cases/edits`.
`edit_api_test.verify_calls` also executes seven fixed calls with both
libraries and both modes. Its temporary driver accepts no additional
commands in the installed test driver.

| Findings | Cause and sites checked | Change and regression evidence | Exclusions |
| --- | --- | --- | --- |
| A1 C18 E2 | Python compared two potentially short prefixes. Go omitted the middle boundaries. Checked the line reader, dispatch and both replay loops. | `boundaries`, `exact_prefix` and `Live` derive the byte limit from each completed command. The old verifier credited all 400 shortened responses across 25 scripts. Check wrong actions, repetition, unknown commands, NUL and overlength input. `TestNativeCursorReports` rejects the old coverage counts and off-by-one counts. | Native dispatch already refused invalid input. Valid first-line case names stay valid. |
| A2 C1 C2 E4 E6 L14 L15 | Separate lists of members, cache hits, merges and matches lost their order relative to writes. | `decisions`, `hooks`, `editEvidence` and `editIDs` follow one generation through collection, relocation, arrivals and later lookups. The old checks accepted early use in `state`, exchanged equal survivors, early selection in `pending` and a wrong source in `nested`. | Actual low-level comparison operands are observed for collection. Other requests compare decision operands and resulting state. |
| A8 | The user-ordered `pending` case never entered the sorted batch. Checked eligibility, duplicate lookup, publication and abort. | `sorted` selects the preceding arrival for the second 2. `Pending` exercises the existing Go pending slice, identity, flush, index and rollback. | A coverage gap. No failure in the production batch was established. |
| A9 L1 | The cache stored the query pointer after a nonfirst selection. Checked lookup, insertion, advance and undo. | `consume` stores the collected first member and the original full hash. `Contracts/cache` previously consumed the second equal member. `SavedCursor` exercises a populated cache across rollback and a changed hash in the same bucket. | The nonfirst query is a private control. The native debug build expects a first member. The original cursor undo itself passed. |
| A3 C3 C4 E5 L16 | A schema match could conceal wrong callback nodes, anchor identities, key completion or move order. | `History`, `decisions`, `editEvidence` and `checkCopyBindings` compare linked owners, predecessors, callback prefixes and source pairs. The old verifier accepted a late `create` callback, a diff node as the `child` destination, wrong `keys` hash operands and an insertion before unlink in `anchor`. | Callback effects are limited to the fixed return codes. No arbitrary callbacks. |
| A4 L2 | A keyless list skipped the empty key stream's first finalization. Checked constructor and recursive copy, merge, apply, generation and reversal. | `rehash` charges the second mix. `Contracts/keyless` previously produced 532923512 in place of 1206178821. `keylesscopy` checks the native hash and index. | Schema-only hashing remains unchanged. |
| A5 A6 | Implicit placement used the queried owner. Missing leader lookup could send a linked node to the detached insertion path. | `place`, `completeKey`, `insertDiff` and `shift` select the actual destination and preserve the saved key parent. `Contracts/remote` and `fallback` formerly stopped on the guard. Native calls verify the remote owner and attached fallback. | Retained occurrences refer to live, same-context nodes only. |
| A7 L8 | Zero-valued anchors represented both absent annotations and explicit first positions. Checked construction, nested creation, insertion and reversal. | `editAnchor` stores kind and canonical text. `insertDiff` parses the serialized position, predicate or value. `reverseLevel` checks required originals. `Contracts/empty` formerly inserted after the empty value. `missing` published a failed reversal. The live `empty` request and nested-delete call cover both. | The predicate parser handles the one string key of this schema. |
| A10 A11 | Apply shared merge's acceptance of an unchanged value. A key metadata error triggered guard rollback. | `changeEdit`, `pathError`, `applyChildren` and `applyTag` stop at the right action and preserve completed writes. `Contracts/apply` formerly succeeded on a repeated replacement. `badtag` lost the completed move. Native calls verify absent and repeated leaves, callback counts and the retained move. | Resource and guard errors still undo the operation. Merge retains its own unchanged-value semantics. |
| A12 L6 L7 | Metadata-only differences disappeared. Recursive copies lost annotations or new flags. | `tagChange`, `attrs`, `generate`, `metadataDiff`, `copyNotes`, `applyTag` and `reverseLevel` preserve presence, including empty tags. `Contracts/annotations` and `copy` failed before. See `stationary`, `tag`, `metadata` and `keycopy`. | One optional annotation. The sorted-tree pointer never enters scalar encoding. |
| A13 L3 | Composition treated keyless identity children as separately editable. | `preserve` and `mergeDelete` stop at the duplicate instance. `Contracts/composition` formerly retained descendants and failed. `keylessdrop` checks the empty result and null rebinding. | Only create followed by delete is in the composition profile. |
| A15 | The bookkeeping guard omitted the schema and reported a later check first. | `attrs` identifies the affected schema and the first failed condition. `Contracts/preconditions` checks all five messages and the unchanged run. The old first failure lacked the schema. | D-0121 remains a Go refusal. Invalid native array accesses are excluded. |
| A16 | The original test read the replacement first node after a possible unlink. | `Remote` keeps the original node, links and both tables. `observeTouch` and `recordChange` detect temporary writes. An injected detachment passed before and failed at the first write afterward. | This mutation tests the private refusal path. No new native entry point. |
| L4 L5 | Payload comparison used physical order. Retiring a subtree made its indexed nodes undiscoverable through retained references. | `equalChildren`, `instance`, `bucket`, `selectSchema`, `insertBound` and resize preserve recursive selection and descriptor identity. `Contracts/order`, `opaque` and `retained` failed before. The native call compares opposite system orders both ways. | `RetainedIndex` checks a remote reference through growth and collection after removal. Only the private model re-queries a retained subtree. No native access after free. Raw table controls can still lack descriptors. |
| L9 | A generated replacement retained no original anydata payload. | `generateLevel`, `mergeDelete`, `applyChildren` and `reverseLevel` preserve U-0112. `Contracts/unsupported` previously returned a diff. `any` and `payload` exercise supported copy routes. | No new public anydata replacement representation. |
| C5 C6 E8 L12 | Independent subsequences concealed incorrect run, metadata, presence, copy and reinsertion history. | `decisions`, `hooks`, `History.primitive` and the Go decision log validate both passes, inherited capacity, detached siblings and the evolving insertion anchors. Early recursion in `compose` and early reinsertion in `reverse` passed before. | The comparison only expects private hooks in instrumented event mode. |
| A14 C7 C8 C11 E9 E15 L17 L18 | Metadata names did not identify values. A later selection could use another forest or a fabricated image. | `node_json`, `edit_action`, `expected_notes`, `lookup`, `editAnnotations` and `editIDs.tree` compare canonical values, flags, paths, output handle, returned generation and the actual tail. Stripping `value` annotations or substituting the `keys` tail passed before. `defaults` changes the original-default bit. | No process pointer values cross runs. Empty results have no later lookup. |
| C9 C10 E11 E12 E13 E14 L10 L11 | Early normalization discarded bootstrap state, provenance, reuse, cleared bindings, schema ancestry, table ownership and serials. | `edit_parse`, `edit_prepare`, `edit_action`, `seed`, `schema_set` and `History` check local identities before mapping. Old checks accepted a missing `compose` refresh, fictitious `same` binding, changed birth, reuse of a live root, removed tombstone and duplicate occurrence. | The comparison build observes survivors and frees. It cannot certify unobserved allocations or occurrence continuity. |
| C12 E1 E7 L13 | Generic events, helper errors and intermediate storage could disappear under a successful enclosing command. | `History.primitive` and `Registrations` check pairs, ownership, slots, serials, free chains, resize replay, retirement and payload clear. Old checks accepted a watchdog event in `same`, altered `partial` statuses, missing collision logs and a wrong clear in `any`. | The G7 table model supplies bucket and resize expectations. Quiet mode has no private helper sequence. |
| C13 E3 E10 | The Go decoder projected incomplete records before checking the wire contract. | `editProjection`, `replay_rows`, `shape` and `Wire` validate original bytes before typed indexing. A missing public row passed the old Go consumer in all four combinations. Test missing fields, extra fields, numeric types and invalid byte encoding. | Existing transport byte, line, record and deadline limits apply. |
| C14 C19 E17 | The edit printer bypassed error logs. The byte inventory missed the header. | `request_argument`, `print_result`, `byte_fields_test`, `printer_probes` and the Go inventory cover both call sites. Final format and growth failures changed bytes and returned success in all four old configurations. Both now stop with exit 91 before public output. | Generic printing retains its existing nonzero-status result contract. |
| C17 E16 | Diagnostic and logger normalization admitted impossible context, severity or line values. | `diagnostic_queue` validates both channels before comparison. Invalid context and logger fields in `partial` and missing `collision` messages passed before. | Bootstrap search directories vary with the working directory. Only the informational message forms allow variable paths. |
| C15 C16 E18 L19 | Rollback snapshots shared table cells. Weak references covered wrappers alone. | `Rollback`, `SavedCursor`, `watchEdit` and `Lifetime` check immutable cells, exact roots, cursor undo, raw nodes, bindings, page roots and successful reuse. In-place record corruption and a retained raw node both passed the old tests. Both fail the revised tests. | Live result storage and deliberately retained references must remain usable until released. |

The old Python checker accepted 128 of 164 altered histories in the
original 25 cases. The remaining 36 were already rejected. These are
individual checks of the altered input. They include controls beyond the
review examples. Matching truncation used a separate simulated transport.
The Go tests used temporary compiler overlays for the three injected
state faults. No fixture output was written to the corpus.

### Verification of the 23 groups

Both environments used UTC. The driver build and all large checks ran
under the shared lock with `DEV_PLATFORM=linux/amd64`. Each `./dev`
invocation read from `/dev/null`. The two make commands used a staged
copy with matching worktree status and both drivers. The native Go
selection ran with both driver variables and again with only
`YANG_NATIVE_REGISTRATION_DRIVER`. Each run used
`go test -tags oracle ./data -run '^TestNative|^TestValuePrefix' -count=1 -json -parallel=20 -timeout=60m`.

| Command or status name | First exit | Repeat exit | Result |
| --- | ---: | ---: | --- |
| `bash build.sh` | 0 | | Both binaries built from the pinned source. |
| `make ci` | 2 | 0 | The original change enlarged G1 records. The separate edit index restored both accounting controls. |
| `make test-oracle oracle-check` | 2 | 0 | The first staged copy had the same accounting issue. The coverage reader also required the earlier case count. |
| `native-both` and `native-both-evidence` | 1 | 0 | The first binary still required 25 cases and 100 refusals. The final stream passed 4954 tests, including all 784 required leaves, with zero skips. |
| `native-primary` and `native-primary-evidence` | 0 | | 4954 tests passed, including all 784 required leaves, with zero skips. |
| `python3 -B check.py --driver .build/driver --comparison-driver .build/driver-unmodified` | 0 | | 33 edit cases and 660 refused continuations per combination. Four zero skip counts. |
| `python3 -B g2_mutants.py` | 0 | | All 54 controls passed. |
| `python3 -B cost.py measure` | 0 | 0 | The second measurement used the final descriptor layout and coverage reader. See the frozen public measurement. |

The focused controls included `TestNativeEdit`, `TestNativeCursorReports`,
`TestNativePageTouchAccounting`, `TestNativeFirstBuildFrontierAccounting`,
`TestNativeMovePairs`, `TestNativeProducerWork` and `TestNativeCopyWork`.
The original refusal draft treated some valid case names as invalid first
commands. The final control uses a command outside the case set. An early
native probe depended on discovering the temporary diff in the comparison
build. The revised probe counts callbacks directly. The initial keyless
work probe exceeded the binding limit at 24 lists. Fourteen lists exercise
growth and keep both forests within the existing limit.
