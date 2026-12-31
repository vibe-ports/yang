# SPDX-License-Identifier: BSD-3-Clause
"""G2 audit sensitivity controls. Run inside the normal dev container.

Every Go mutant uses a temporary compiler overlay, never a tracked edit.
Native mutants change only observer context collection/cleanup. A compile
error cannot satisfy a regression's sensitivity check.
"""
from transport import decode_json, read_script, split_refusal
import json
import re
import os
import pathlib
import shlex
from sensitivity import go_result, selected_tests, subtests_after_check
from transport import run as transport_run

root = pathlib.Path(__file__).resolve().parents[3]
aux = root / "conformance/oracle/native_registration"
work = aux / ".build/g2-mutants"
# Isolated identity variants use the ordinary shared move checker and its fixture directory.
os.environ["PYTHONPATH"] = str(aux)
work.mkdir(parents=True, exist_ok=True)
(work / 'drivers.py').write_text((aux / 'drivers.py').read_text())
(work / 'protocol.py').write_text((aux / 'protocol.py').read_text())
(work / 'transport.py').write_text((aux / 'transport.py').read_text())
os.environ["YANG_NATIVE_REGISTRATION_DRIVER"] = str(aux / ".build/driver")
os.environ["YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER"] = str(aux / ".build/driver-unmodified")


REJECTIONS = {
 'current-instead-of-saved': 'wrong cursor origin or visits',
 'foreign-run-first': 'wrong cursor position',
 'cursor-wrap': 'wrong cursor position',
 'reversed-prefix-kernel': 'wrong prefix scan order',
 'reversed-native-equality': 'wrong native comparison order',
 'dropped-terminal-table-continuity': 'accepted terminal table replacement',
 'dropped-terminal-snapshot': 'missing projection [0-9]+ identity.state',
 'dropped-terminal-value': 'accepted changed terminal snapshot',
 'missing-read-completion': 'incomplete native replay',
 'empty-equality-registry': 'accepted incomplete equality identities',
 'ignored-current-hash': 'accepted changed current operand hash',
 'leading-nul': 'scanner disagreement',
 'empty-prefix-diagnostic': 'prefix comparison 3',
 'current-context-diagnostics': 'missing prefix diagnostic',
 'current-context-cleanup': 'missing prefix diagnostic',
 'unchecked-selection-identities': 'accepted corrupted evidence',
 'payload-dispatched-equality': 'accepted corrupted evidence',
 'dropped-opaque-state': 'accepted corrupted evidence',
 'dropped-context-metadata': 'accepted corrupted evidence',
 'dropped-bootstrap-channels': 'accepted corrupted evidence',
 'invalid-utf8-transport': 'accepted invalid UTF-8 native transport',
 'raw-opaque-byte-name': 'invalid UTF-8 in native transcript',
 'replaced-completed-read-storage': 'accepted corrupted evidence',
 'schema-coverage-history': 'transient observer schemas changed current evidence',
 'python-observer-function-name': 'native G2 evidence differs',
 'go-observer-function-name': 'native G2 evidence differs',
 'observer-status-obligation': 'missing raw evidence',
 'unbound-request': 'accepted both peers executing the wrong request',
 'optional-success-payload': 'accepted successful printing without output',
 'failed-read-parent': 'accepted parent on failed result',
 'unrequested-tombstone': 'accepted a different, internally consistent retired input',
 'nullable-mandatory-input': 'accepted a coherent NULL mandatory input',
 'occupied-output-slot': 'accepted a coherent replacement of an occupied output slot',
 'unrequested-new-binding': 'accepted a coherent alias created by an unrelated request',
 'unchecked-list-key-arity': 'unsafe native request must exit 4',
 'schema-name-layout': 'missing inner-node table evidence',
 'checker-schema-name-layout': 'missing child/table snapshot',
 'checker-schema-name-ancestor': 'wrong duplication allocation set',
 'NULL-start-before-schema': 'unsafe native request must exit 4',
 'foreign-schema-identities': 'wrong schema winner',
 'unobserved-context-table': 'native registration driver: exit status 124',
 'dropped-unrelated-allocation': 'native allocation callbacks=',
 'raw-public-output': 'invalid UTF-8 in native transcript'}

def run(args, **kwargs):
    result = transport_run(args, cwd=root, text=True, timeout=180, check=False, **kwargs)
    result.stdout += result.stderr
    return result



control_inventory = {}


def run_control(selector, label, *flags):
    result = run(['go', 'test', '-json', '-tags', 'oracle', *flags, './data', '-run', selector, '-count=1'])
    (work / f'control-{label}.log').write_text(result.stdout)
    return go_result(result, selector, passing=True)


def control_tests(selector):
    if selector not in control_inventory:
        records = run_control(selector, len(control_inventory))
        control_inventory[selector] = selected_tests(records, selector)
    return control_inventory[selector]


def comparison_control(name, selector):
    # Mark the point where t.Fatal can stop this command. Let Go report which
    # build/mode subtests run before and after it, including names with slashes.
    source = root / evidence
    marker = 'G2 comparison reached'
    check = (r'(?m)^([ \t]*)if err := nativeG2CompareEvidence\(.*\); err == nil \{\s+'
             r't\.Fatal\("' + re.escape(REJECTIONS[name]))
    marked, count = re.subn(check, rf'\1t.Log("{marker}")\n\g<0>', source.read_text())
    assert count == 1, ('missing or ambiguous comparison', name)
    replacement = work / f'control-{name}.go'
    replacement.write_text(marked)
    overlay = work / f'control-{name}.json'
    overlay.write_text(json.dumps({"Replace": {str(source): str(replacement)}}))
    records = run_control(selector, name, '-overlay', str(overlay))
    return selected_tests(records, selector), subtests_after_check(records, marker)


def go_mutant(name, file, before, after, test):
    after_check = None
    if name in ('nullable-mandatory-input', 'occupied-output-slot'):
        expected_tests, after_check = comparison_control(name, test)
    else:
        expected_tests = control_tests(test)
    source = root / file
    text = source.read_text()
    assert before in text, name
    replacement = work / (name + ".go")
    if name == 'ignored-ENOT-code':
        body = re.search(r'func nativeG2Evidence\(.*?\n}\n', text, re.S).group()
        replacement.write_text(text.replace(body, body.replace(before, after)))
    else:
        replacement.write_text(text.replace(before, after))
    overlay = work / (name + ".json")
    files = {str(source): str(replacement)}
    # These four controls deliberately omit a projected node field. Remove
    # the independent Go binding of just that field too, so the existing
    # comparison regression still reaches its original assertion.
    omitted = {'ignored-current-hash': ('hash',),
               'dropped-terminal-value': ('value',),
               'dropped-context-metadata': ('metadata',),
               'dropped-opaque-state': ('opaque_name', 'opaque_module', 'opaque_prefix', 'opaque_value')}
    if name in omitted:
        projection = root / 'data/native_projection_test.go'
        probe = work / (name + '-projection.go')
        body = projection.read_text()
        guard = 'if k != "" && !reflect.DeepEqual(payload[i], node[k])'
        assert body.count(guard) == 1
        skip = ' && '.join('k != "' + k + '"' for k in omitted[name])
        probe.write_text(body.replace(guard, 'if ' + skip + ' && ' + guard[3:]))
        files[str(projection)] = str(probe)
    overlay.write_text(json.dumps({"Replace": files}))
    result = run(["go", "test", "-json", "-tags", "oracle", "-overlay", str(overlay),
                  "./data", "-run", test, "-count=1"])
    (work / (name + ".log")).write_text(result.stdout)
    if name in ('ignored-ENOT-code', 'ignored-command-status', 'ignored-required-message', 'missing-required-snapshot'):
        go_result(result, test, passing=True, expected_tests=expected_tests)
        print(json.dumps({'mutant':name, 'protected_by_shared_validation':True}), flush=True)
        return
    go_result(result, test, diagnostic=REJECTIONS[name], expected_tests=expected_tests, after_check=after_check)
    print(json.dumps({"mutant": name, "rejected": True}), flush=True)


completion = "data/native_table_oracle_test.go"
evidence = "data/native_read_evidence_test.go"
flags = aux / ".build/static/CMakeFiles/yang.dir/flags.make"
config = dict(line.split(' = ', 1) for line in flags.read_text().splitlines() if line.startswith('C_'))
driver_source = aux / 'driver.c'
go_mutant('current-instead-of-saved', 'data/native_cursor_kernel_test.go',
          'from = c.saved', 'from = c.current', '^TestNativeCursorLive$/^safe$/^events=false$')
go_mutant('foreign-run-first', 'data/native_cursor_oracle_test.go',
          'if result.safe && result.current != 0 {', 'if false {', '^TestNativeCursorLive$/^foreign$/^events=false$')

# Require the live native witnesses to catch both Go defects independently.
prefix_kernel = "data/native_prefix_kernel_test.go"
go_mutant('reversed-prefix-kernel', 'data/native_prefix_oracle_test.go',
          'pay.compare(&left, &right)', 'pay.compare(&right, &left)', '^TestNativePrefixOperandOrder$')
go_mutant('leading-nul', prefix_kernel, 'if at == begin && n == 1 {', 'if false {',
          '^TestValuePrefixNativeScanner$')
go_mutant('empty-prefix-diagnostic', prefix_kernel,
          'result.message = "Invalid argument prefix_len (ly_resolve_prefix())."',
          '*result = nativePrefixResult{rc: nativeUnequal}',
          '^TestNativePrefixLive$/read-empty-prefix$')

# Removing a result mapping rejects the valid complete replay. Keep this
# positive control in its own leaf, with no unexecuted corruption descendants.
go_mutant("missing-read-completion", completion, '"read-instance": "read.selection.instance",', '',
          '^TestNativeG2ReadCompletion/read-instance/complete$')
go_mutant("ignored-ENOT-code", evidence, 'row.RC', '(row.RC != nativeOK)',
          '^TestNativeG2ExactErrorEvidence/ENOT-to-EINT$')
go_mutant("ignored-required-message", evidence,
          'v = nativeG2Location.ReplaceAllString(v.(string), "$1$2")', 'v = ""',
          '^TestNativeG2ExactErrorEvidence/required-message$')

go_mutant("ignored-command-status", evidence,
          'row.Operation, row.Event, row.RC, normalizedDiagnostics',
          'row.Operation, row.Event, nativeOK, normalizedDiagnostics',
          '^TestNativeCompletedCommandProjection/rc$')

# Self-contained recreation of the former equality shortcut: preserve completed
# requests and equality codes, but accept them without resolving operand state.
# This needs no historical branch and must fail a real rejecting regression.
body = re.search(r'func nativeG2Evidence\(.*?\n}\n', (root / evidence).read_text(), re.S).group()
shortcut = body[:body.index('\n')+1] + '''
    if err := nativeCompletedReplay(script, rows, ""); err != nil { return nil, err }
    var out []any
    for _, row := range rows { if row.Event == "read.equal" { out = append(out, row.RC) } }
    return out, nil
}
'''
go_mutant('empty-equality-registry', evidence, body, shortcut,
          '^TestNativeG2EqualityIdentityEvidence/(empty-registry|left|right|missing-left-generation|missing-right-generation|wrong-binding)$')

# Recreate each audit-3 defect in the actual Python projection reached by Go.
identity = (aux / 'identity.py').read_text()
for name, before, after, test in (
    ('missing-required-snapshot', "        if command or event == 'driver.ready.actual-children-callback':\n            assert isinstance(row.get('nodes'), list), 'missing required snapshot nodes'\n", '',
     '^TestNativeG2RequiredSnapshots/dump/nodes/both$'),
    ('ignored-current-hash', ", n['hash'],", ', 0,', '^TestNativeG2CurrentHashEvidence$'),
):
    assert before in identity, name
    path = work / (name + '.py')
    mutant = identity.replace(before, after)
    if name == 'ignored-current-hash':
        mutant = mutant.replace('nodes[g] == n for g, n', 'True for g, n')
    path.write_text(mutant)
    go_mutant(name, completion,
              'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
              json.dumps(str(path)), test)

# Removing both completion checks recreates the former completion bypass.
# The transport controls call nativeG2Unmodified itself, so testing a standalone
# comparator cannot accidentally mask this bypass.
replacements = {}
for relative, old, new in (
    (completion, 'if err := nativeCompletedReplay(script, results, terminal); err != nil {',
     'if err := error(nil); err != nil {'),
    (evidence, 'if err := nativeCompletedReplay(script, rows, terminal); err != nil {',
     'if err := error(nil); err != nil {'),
):
    original = root / relative
    text = original.read_text()
    assert old in text
    replaced = work / (original.stem + '-unchecked.go')
    replaced.write_text(text.replace(old,new))
    replacements[str(original)] = str(replaced)
overlay = work / 'unchecked-control.json'
overlay.write_text(json.dumps({'Replace':replacements}))
result = run(['go','test','-json','-tags','oracle','-overlay',str(overlay),'./data','-run',
              '^TestNativeG2UnmodifiedReplayControls/(results-only|truncated|missing-result)$','-count=1'])
(work / 'unchecked-control.log').write_text(result.stdout)
# The common validator and snapshot checks independently reject these partial
# traces. Removing only completion checks no longer creates an acceptance bug.
go_result(result, '^TestNativeG2UnmodifiedReplayControls/(results-only|truncated|missing-result)$', passing=True,
          expected_tests=control_tests('^TestNativeG2UnmodifiedReplayControls/(results-only|truncated|missing-result)$'))
print(json.dumps({'mutant':'unchecked-control','protected_by_shared_validation':True}),flush=True)


def native_driver_mutant(name, before, after, test, *, paired=False):
    expected_tests = control_tests(test)
    text = driver_source.read_text()
    assert before in text, name
    source = work / (name + '.c')
    source.write_text(text.replace(before, after))
    # Refusal controls compare the two accepted prefixes. Exercise the
    # violated precondition in each build so each failed leaf reports it.
    builds = [('YANG_NATIVE_REGISTRATION_DRIVER', name, [], 'static/libyang.a')]
    if paired:
        builds.append(('YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER', name + '-unmodified',
                       ['-DNR_UNMODIFIED'], 'libyang-unmodified.a'))
    env = dict(os.environ)
    for variable, output, defines, library in builds:
        binary = work / output
        result = run(['gcc', *defines, '-DNDEBUG', '-O3', '-std=c11', '-Wl,--wrap=free', *(['-Wl,--wrap=lyht_remove,--wrap=lyht_remove_with_resize_cb,--wrap=lyht_find_next,--wrap=lyht_find_next_with_collision_cb'] if '__wrap_lyht_remove_with_resize_cb' in text else []), '-Dlys_find_child=nr_entry_find_child', *shlex.split(config['C_INCLUDES']),
                      '-I'+str(aux), '-o', str(binary), str(source), str(aux / 'entry_contracts.c'), str(aux.parent / 'cjson/cJSON.c'),
                      str(aux / '.build' / library), '-lpcre2-8', '-lm', '-lpthread', '-ldl'])
        assert result.returncode == 0, result.stdout
        env[variable] = str(binary)
    result = run(['go', 'test', '-json', '-tags', 'oracle', './data', '-run', test, '-count=1'], env=env)
    (work / (name+'.log')).write_text(result.stdout)
    go_result(result, test, diagnostic=REJECTIONS[name], expected_tests=expected_tests)
    print(json.dumps({'mutant':name, 'rejected':True}), flush=True)


native_driver_mutant('cursor-wrap', 'node=node->prev->next?node->prev:NULL;', 'node=node->prev;',
    '^TestNativeCursorLive$/^move$/^events=false$')
native_driver_mutant('reversed-native-equality',
    'rc=lyd_compare_single(nodes[a],nodes[b],c);', 'rc=lyd_compare_single(nodes[b],nodes[a],c);',
    '^TestNativePrefixActualOrder$')
native_driver_mutant('current-context-diagnostics',
    'for(unsigned ci=1;ci<=read_context_count;++ci)for(const struct ly_err_item *e=ly_err_first(read_contexts[ci]);e;e=e->next)',
    'for(unsigned ci=context_identity(ctx);ci==context_identity(ctx);++ci)for(const struct ly_err_item *e=ly_err_first(ctx);e;e=e->next)',
    '^TestNativeG2RetainedContextDiagnostics$')
native_driver_mutant('current-context-cleanup',
    'for(unsigned i=1;i<=read_context_count;++i)ly_err_clean((struct ly_ctx*)read_contexts[i],NULL);',
    'ly_err_clean(ctx,NULL);', '^TestNativeG2RetainedContextDiagnostics$')


# Audit-5 contract mutants. Each disables one complete protection family; the
# unmodified positive controls must still run and the named regression must fail.
identity = (aux / 'identity.py').read_text()
shape_line = "        shape(row, command or event == 'driver.ready.actual-children-callback', read_context_evidence)"
# Remove only the selection table checks. Keep the public lookup,
# ordered callback replay and per-command diagnostic setup intact.
selection_begin = identity.index("            expected = completed_nodes[owner].get('table'", identity.index("        if event.startswith('read.selection.'):"))
selection_end = identity.index("            winner = row['winner']", selection_begin)
assert 'wrong selection storage/identity/continuity' in identity[selection_begin:selection_end]
selection_unchecked = identity[:selection_begin] + identity[selection_end:]
selection_unchecked = selection_unchecked.replace(shape_line, "        if not event.startswith('read.selection.'):\n    " + shape_line)
# In the payload-dispatch mutant a fake snapshot bypasses replay.start.
# Initialize its empty diagnostic list so only contract rejection counts.
payload_dispatch = identity.replace(shape_line, "        if event != 'read.equal':\n    " + shape_line)
payload_dispatch = payload_dispatch.replace('    replay = comparison or Comparison()',
                                           '    replay = comparison or Comparison()\n    replay.errors = []')
mutants = (
    ('dropped-terminal-table-continuity', identity.replace('if command or boundary_snapshot:', 'if command:')
        .replace("if boundary_snapshot and event in STABLE_STORAGE_BOUNDARIES | {'boundary.retained-dangling-links', 'boundary.new-null'}:", 'if False:')
        .replace("if (command or boundary_snapshot) and (event in STABLE_STORAGE_BOUNDARIES or req[operation - 1][0] in STABLE_STORAGE_COMMANDS):", 'if command and event in STABLE_STORAGE_COMMANDS:'), '^TestNativeTerminalTableContinuity$'),
    ('dropped-terminal-snapshot', identity.replace('if command or operation == 0 or terminal_snapshot:', 'if command or operation == 0:'), '^TestNativeTerminalSnapshotEvidence/.*/coverage$'),
    ('dropped-terminal-value', identity.replace("n.get('schema'), n.get('value'), n.get('flags'),",
        "n.get('schema'), None if terminal_snapshot else n.get('value'), n.get('flags'),"), '^TestNativeTerminalSnapshotEvidence/.*/.*/value$'),
    ('unchecked-selection-identities', selection_unchecked, '^TestNativeG2SelectionContract/(identity|occurrence)/delete$'),
    ('payload-dispatched-equality', payload_dispatch, '^TestNativeG2EqualityResultContract/add-nodes$'),
    ('dropped-opaque-state', identity.replace('def assert_capture(node, expected):', 'def assert_capture(node, expected):\n    return').replace("n.get('opaque_name'), n.get('opaque_module'), n.get('opaque_prefix'), n.get('opaque_value')", 'None, None, None, None'), '^TestNativeG2OpaqueOperandContract$'),
    ('dropped-context-metadata', identity.replace("row.get('modules')", 'None').replace("n['metadata'],", '[],') , '^TestNativeG2ContextMetadataContract/.*/.*/mutate$'),
    ('dropped-bootstrap-channels', identity.replace("(row['event'], row['rc'], row.get('modules'),", "(row['event'], row['rc'] if operation else 0, row.get('modules'),").replace("messages(row['diagnostics']), messages(row.get('logs', [])),", "messages(row['diagnostics']) if operation else [], messages(row.get('logs', [])) if operation else [],"), '^TestNativeG2BootstrapChannelsContract/.*/mutate$'),
)
for name, replaced, test in mutants:
    assert replaced != identity, name
    path = work / (name + '.py')
    path.write_text(replaced)
    go_mutant(name, completion,
              'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
              json.dumps(str(path)), test)

# The generic field sweep must catch an omission outside the five named fields.
# Keep its live requests rooted in the real case directory; only the copied
# predicate drops a chain bucket. A missing fixture/import cannot be sensitivity.
field_control = work / 'field-control'
field_control.mkdir(exist_ok=True)
(field_control / 'drivers.py').write_text((aux / 'drivers.py').read_text())
(field_control / 'transport.py').write_text((aux / 'transport.py').read_text())
(field_control / 'protocol.py').write_text((aux / 'protocol.py').read_text())
(field_control / 'producer_contract.py').write_text((aux / 'producer_contract.py').read_text())
(field_control / 'copy_contract.py').write_text((aux / 'copy_contract.py').read_text())
(field_control / 'identity.py').write_text(identity.replace("if k != 'occurrence'", "if k not in ('occurrence', 'bucket')"))
(field_control / 'evidence_test.py').write_text((aux / 'evidence_test.py').read_text().replace(
    'ROOT = pathlib.Path(__file__).resolve().parent', 'ROOT = pathlib.Path(' + repr(str(aux)) + ')'))
result = run(['python3', str(field_control / 'evidence_test.py')])
(work / 'uncompared-bucket.log').write_text(result.stdout)
assert result.returncode and "uncompared field" in result.stdout and "'bucket'" in result.stdout, result.stdout
print(json.dumps({'mutant': 'uncompared-bucket', 'rejected': True}), flush=True)

# Native opaque names may contain bytes outside UTF-8; neither the observer nor
# the Go transport may silently convert them into equal replacement text.
go_mutant('invalid-utf8-transport', 'data/native_transport_test.go', 'if !utf8.Valid(b) {',
          'if false && !utf8.Valid(b) {', '^TestNativeG2EvidenceUTF8$')
native_driver_mutant('raw-opaque-byte-name',
    'bytes_or_null(j,"opaque_name",o->name.name);',
    'if(!cJSON_AddStringToObject(j,"opaque_name",o->name.name))exit(91);',
    '^TestNativeG2OpaqueByteNames$')

# Replacing current storage with fresh, internally consistent registry IDs must
# fail even when its normalized contents match and both peers are corrupted.
path = work / 'replaced-completed-read-storage.py'
storage_read_guard = '        if (command or boundary_snapshot) and (event in STABLE_STORAGE_BOUNDARIES or req[operation - 1][0] in STABLE_STORAGE_COMMANDS):'
storage_owner_guard = '        if command or boundary_snapshot:\n            # Parent children_ht survives'
assert identity.count(storage_read_guard) == identity.count(storage_owner_guard) == 1
path.write_text(identity.replace(storage_read_guard, storage_read_guard.replace('if (command', 'if False and (command')).replace(
    storage_owner_guard, storage_owner_guard.replace('if command or boundary_snapshot:', 'if False:')))
go_mutant('replaced-completed-read-storage', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeG2ReadStorageContinuity$')

# Pin the measured observer-only exclusions independently in both consumers.
path = work / 'schema-coverage-history.py'
path.write_text(identity.replace("sorted({schema_keys[n['schema_identity']] for n in nodes.values() if n['alive'] and 'schema_identity' in n}, key=repr)",
                                 'sorted(schema_keys.values(), key=repr)'))
go_mutant('schema-coverage-history', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeG2TransientSchemaRegistry$')
name_control = work / 'function-name-control'
name_control.mkdir(exist_ok=True)
(name_control / 'identity.py').write_text(identity)
(name_control / 'transport.py').write_text((aux / 'transport.py').read_text())
protocol_source = (aux / 'protocol.py').read_text()
argument_normalizer = "if code == 3: return OBSERVER_FUNCTION.sub(r'\\1\\2\\3', value)"
assert argument_normalizer in protocol_source, 'missing native-origin argument normalizer'
(name_control / 'protocol.py').write_text(protocol_source.replace(argument_normalizer, 'if code == 3: return value'))

go_mutant('python-observer-function-name', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(name_control / 'identity.py')), '^TestNativeG2ObserverFunctionAnnotation$')
go_mutant('go-observer-function-name', evidence,
          'v = nativeG2ObserverFunction.ReplaceAllString(v.(string), "$1$2$3")',
          'v = fmt.Sprint(v)', '^TestNativeG2ObserverFunctionAnnotation$')
go_mutant('observer-status-obligation', evidence,
          'if raw == nil {', 'if raw == nil || raw["rc"] == nil {', '^TestNativeG2ObserverWithoutStatus$')

# Round-2 same-peer defects: keep the new wire format and positive native
# controls, but remove the complete request-binding / outcome requirement.
request_check = "        assert row['request'] == expected_requests[operation], 'wrong request arguments'\n"
operand_check = "            assert (row['start_generation'], row['target_generation']) == (start, target), 'wrong selection operand binding'\n"
null_start = "            if not start:\n                assert (row['rc'], winner) == (5, 0), 'null sibling must return ENOTFOUND'\n"
unbound = identity
for check in (request_check, operand_check, null_start):
    assert unbound.count(check) == 1, check
    unbound = unbound.replace(check, '')
path = work / 'unbound-request.py'
path.write_text(unbound)
go_mutant('unbound-request', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeG2SubstitutedNullStart$')

payload_control = work / 'optional-success-payload'
payload_control.mkdir(exist_ok=True)
(payload_control / 'identity.py').write_text(identity)
(payload_control / 'transport.py').write_text((aux / 'transport.py').read_text())
(payload_control / 'protocol.py').write_text((aux / 'protocol.py').read_text().replace(
    "if event == 'public.result' and row.get('rc') == 0:", "if False and event == 'public.result':").replace(
    "if event == 'public.result' and row.get('rc') != 0 else {}", "if event == 'public.result' else {}"))
go_mutant('optional-success-payload', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(payload_control / 'identity.py')), '^TestNativeG2RequiredSuccessPayload/both$')

path = work / 'failed-read-parent.py'
path.write_text(identity.replace("                assert winner or parent == 0, 'parent without winner'\n", ''))
go_mutant('failed-read-parent', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeG2FailedResultLinks/read.instance$')

path = work / 'unrequested-tombstone.py'
tombstone_begin = identity.index('                requested = input_handles(req[operation - 1])')
tombstone_end = identity.index('                assert g in last_nodes', tombstone_begin)
path.write_text(identity[:tombstone_begin] + identity[tombstone_end:])
go_mutant('unrequested-tombstone', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeG2TombstoneRequestBinding$')

path = work / 'nullable-mandatory-input.py'
null_guard = "        assert handle or position in NULLABLE_INPUTS.get(command, ()), 'NULL mandatory input'\n"
assert null_guard in identity
path.write_text(identity.replace(null_guard, ''))
go_mutant('nullable-mandatory-input', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeG2MandatoryInputs$')

for name, changed, test in (
    ('occupied-output-slot', identity.replace("                assert not old or not old['generation'] or not completed_nodes[old['generation']]['alive'], 'occupied output handle'\n", ''), '^TestNativeG2OutputSlotBindings$'),
    ('unrequested-new-binding', identity.replace("        assert bs.keys() - completed_bindings.keys() <= allowed, 'unrequested new binding'\n", ''), '^TestNativeG2UnrequestedBindings$'),
):
    assert changed != identity, name
    path = work / (name + '.py')
    path.write_text(changed)
    go_mutant(name, completion,
              'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
              json.dumps(str(path)), test)

# The generic inventory must independently reject the identical-payload defect,
# even when no named Go regression is selected.
for name, directory in (('request-substitution-control', work / 'request-control'),
                        ('success-payload-control', payload_control),
                        ('mandatory-NULL-control', work / 'mandatory-null-control')):
    directory.mkdir(exist_ok=True)
    (directory / 'drivers.py').write_text((aux / 'drivers.py').read_text())
    (directory / 'transport.py').write_text((aux / 'transport.py').read_text())
    if name == 'request-substitution-control':
        (directory / 'identity.py').write_text(unbound)
        (directory / 'protocol.py').write_text((aux / 'protocol.py').read_text())
    if name == 'mandatory-NULL-control':
        (directory / 'identity.py').write_text(identity.replace(null_guard, ''))
        (directory / 'protocol.py').write_text((aux / 'protocol.py').read_text())
    (directory / 'evidence_test.py').write_text((aux / 'evidence_test.py').read_text().replace(
        'ROOT = pathlib.Path(__file__).resolve().parent', 'ROOT = pathlib.Path(' + repr(str(aux)) + ')'))
    # Start with the small named live request instead of rerunning the full
    # field inventory merely to establish that the generic control is reached.
    control = '''
import evidence_test as e
s = e.read_script(e.ROOT / 'cases/read/read-success-payload.calls')
left, right = e.replay(s), e.replay(s, plain=True)
e.request_substitutions(s, left, right)
e.sweep(s, left)
'''
    result = transport_run(
        ['python3', '-c', control], cwd=directory, text=True,
        timeout=180, check=False)
    result.stdout += result.stderr
    (work / (name + '.log')).write_text(result.stdout)
    expected = {'request-substitution-control': 'accepted substituted request',
                'success-payload-control': 'accepted identical contract defect',
                'mandatory-NULL-control': 'accepted mandatory NULL request'}[name]
    assert result.returncode and expected in result.stdout, (name, result.stdout)
    print(json.dumps({'mutant': name, 'rejected': True}), flush=True)


# Round-4 classes: restore the unsafe schema-sized vararg read and the former
# schema-name layout dispatch. Both must fail live Go regressions.
native_driver_mutant('unchecked-list-key-arity',
    '            if(keys && key->next && (key->next->flags&LYS_KEY))return 4;',
    '            /* mutant: enter native variadic constructor with too few keys */',
    '^TestNativeDriverListArity/keys[23]/', paired=True)

path = work / 'schema-name-layout.py'
path.write_text(identity.replace("if n.get('nodetype', 0) & INNER_NODE_TYPES:",
                                 "if n.get('nodetype', 0) & INNER_NODE_TYPES or n.get('schema') in ('63', '64', '72', '6c', '6b6c'):"))
go_mutant('schema-name-layout', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeCustomSchemaKinds/reused-names$')

for name, before, after, case in (
    ('checker-schema-name-layout', "node.get('nodetype', 0) & INNER_NODE_TYPES:",
     "node.get('schema') in ('63', '64', '72', '6c', '6b6c'):", 'reused-names'),
    ('checker-schema-name-ancestor', 'n.get("schema_identity") == handles[parent].get("schema_identity")',
     'n.get("schema") == handles[parent].get("schema")', 'same-name-ancestors'),
):
    directory = work / name
    directory.mkdir(exist_ok=True)
    checker = (aux / 'check.py').read_text()
    assert before in checker, name
    (directory / 'check.py').write_text(checker.replace(before, after))
    for module in ('identity.py', 'protocol.py', 'drivers.py', 'transport.py'):
        (directory / module).write_text((aux / module).read_text())
    target = directory / 'custom_schema_test.py'
    target.write_text((aux / 'custom_schema_test.py').read_text().replace(
        'ROOT = pathlib.Path(__file__).resolve().parent', 'ROOT = pathlib.Path(' + repr(str(aux)) + ')'))
    go_mutant(name, 'data/native_custom_schema_test.go',
              'filepath.Join("..", "conformance", "oracle", "native_registration", "custom_schema_test.py")',
              json.dumps(str(target)), '^TestNativeCustomSchemaCheckerCases/' + case + '$')

# Schema-less targets must now be refused before the native value lookup.
native_driver_mutant('NULL-start-before-schema',
    'return links[target].nodetype && (!parent || (links[parent].nodetype&LYD_NODE_INNER));',
    'return !parent || (links[parent].nodetype&LYD_NODE_INNER);',
    '^TestNativeG2NullSchemaPreconditions$', paired=True)

# Removing foreign schema dispatch must fail the native linear/table regression.
path = work / 'foreign-schema-identities.py'
old = "if schemas[candidate]['context'] == schemas[schema]['context']:"
assert old in identity
path.write_text(identity.replace(old, 'if True:'))
go_mutant('foreign-schema-identities', completion,
          'filepath.Join("..", "conformance", "oracle", "native_registration", "identity.py")',
          json.dumps(str(path)), '^TestNativeDriverForeignSchemaReads$')

# Re-entering diagnostic accessors from unrelated context table allocation
# deadlocks under the native write lock; a live verbose request detects it.
native_driver_mutant('unobserved-context-table',
    'if(context_setup)return;', 'if(0)return;',
    '^TestNativeDriverContextSnapshots$')
native_driver_mutant('dropped-unrelated-allocation',
    'if(context_setup)return;', 'return;',
    '^TestNativeDriverUnrelatedAllocationEvidence$')

# Every named input-validation regression must fail against the interrupted
# change's exact base, in both native builds and both observation modes.
base_sha = '1b41fab618c3fb6418acdc5f2df2c6f8683e4424'
base = run(['git', 'show', base_sha + ':conformance/oracle/native_registration/driver.c'])
assert base.returncode == 0, base.stdout
source = work / 'admission-base.c'
# Adapt only the old observer wire contract. Native admission/preconditions stay
# byte-for-byte from the pinned base; unknown logger codes compare literally.
base_logger = 'cJSON *j=cJSON_CreateObject(); number(j,"level",level);number(j,"line",(double)line);'
assert base.stdout.count(base_logger) == 1
source.write_text(base.stdout.replace(base_logger, base_logger + 'number(j,"code",-1);'))
paths = []
for label, definitions, library in (
    ('instrumented', [], aux / '.build/static/libyang.a'),
    ('unmodified', ['-DNR_UNMODIFIED'], aux / '.build/libyang-unmodified.a'),
):
    binary = work / ('admission-base-' + label)
    built = run(['gcc', *definitions, '-DNDEBUG', '-O3', '-std=c11', '-Wl,--wrap=free', *(['-Wl,--wrap=lyht_remove,--wrap=lyht_remove_with_resize_cb,--wrap=lyht_find_next,--wrap=lyht_find_next_with_collision_cb'] if '__wrap_lyht_remove_with_resize_cb' in source.read_text() else []), '-Dlys_find_child=nr_entry_find_child',
                 *shlex.split(config['C_INCLUDES']), '-I'+str(aux), '-o', str(binary),
                 str(source), str(aux / 'entry_contracts.c'), str(aux.parent / 'cjson/cJSON.c'), str(library),
                 '-lpcre2-8', '-lm', '-lpthread', '-ldl'])
    assert built.returncode == 0, built.stdout
    paths.append(binary)
base_env = dict(os.environ, YANG_NATIVE_REGISTRATION_DRIVER=str(paths[0]),
                YANG_NATIVE_REGISTRATION_COMPARISON_DRIVER=str(paths[1]))
# The old driver predates the mixed frontier. Replay its original public
# setup for these two inputs only. Keep the final requests and the full
# build/mode inventory identical to the control above.
test_source = root / 'data/native_driver_preconditions_test.go'
test_text = test_source.read_text()
read = 'script, err := os.ReadFile(file)'
historical = [read]
for name in ('opaq-find-schema-suffix.calls', 'read-opaque-schema-suffix.calls'):
    case = aux / 'cases/preconditions' / name
    original = run(['git', 'show', 'c6e8f97b9e1050dc86aed2492c8e63a26a803d63:' + str(case.relative_to(root))])
    assert original.returncode == 0, original.stdout
    assert split_refusal(original.stdout)[1] == split_refusal(read_script(case))[1]
    historical.append('if filepath.Base(file) == %s { script = []byte(%s) }' %
                      (json.dumps(name), json.dumps(original.stdout)))
assert read in test_text
replacement = work / 'admission-base-test.go'
replacement.write_text(test_text.replace(read, '\n'.join(historical), 1))
overlay = work / 'admission-base-test.json'
overlay.write_text(json.dumps({'Replace': {str(test_source): str(replacement)}}))
result = transport_run(['go', 'test', '-json', '-tags', 'oracle', '-overlay', str(overlay),
                         './data', '-run', '^TestNativeDriverPreconditions$', '-count=1'],
                        cwd=root, env=base_env, text=True,
                        timeout=900, check=False)
result.stdout += result.stderr
(work / 'admission-base.log').write_text(result.stdout)
go_result(result, '^TestNativeDriverPreconditions$', diagnostic='unsafe native request must exit 4',
          expected_tests=control_tests('^TestNativeDriverPreconditions$'))
records = [decode_json(line) for line in result.stdout.split('\n') if line.startswith('{')]
assert not any('setup exit' in r.get('Output', '') for r in records), 'baseline setup failed before rejection test'
failed = {r.get('Test') for r in records if r.get('Action') == 'fail'}
for file in sorted((aux / 'cases/preconditions').glob('*.calls')):
    for build in ('instrumented', 'unmodified'):
        for mode in ('--quiet', '--events'):
            name = f'TestNativeDriverPreconditions/{file.name}/{build}/{mode}'
            assert name in failed, ('regression did not fail on base', name)
print(json.dumps({'mutant': 'admission-base', 'sha': base_sha,
                  'named_cases': len(list((aux / 'cases/preconditions').glob('*.calls'))),
                  'builds': 2, 'modes': 2, 'all_failed': True}), flush=True)

# Output encoding must preserve a successful native printer's invalid UTF-8.
native_driver_mutant('raw-public-output',
    'if(json)raw_bytes_or_null(j,"json",json);',
    'if(json)cJSON_AddStringToObject(j,"json",json);',
    '^TestNativeOutputInvalidXML$')

# Keep the wire correct but move hex expansion into value allocation again.
# The independent raw/main allocation comparison must detect the extra work.
raw_body = re.search(r'static cJSON \*raw_bytes_value\(.*?\n}', driver_source.read_text(), re.S).group()
eager_source = work / 'eager-native-byte-fields.c'
eager_source.write_text(driver_source.read_text().replace(raw_body,
    'static cJSON *raw_bytes_value(const char *value)\n{\n    return bytes_value(value);\n}'))
env = dict(os.environ, YANG_NATIVE_BYTE_SOURCE=str(eager_source))
result = run(['go', 'test', '-json', '-tags', 'oracle', './data', '-run', '^TestNativeOutputByteEmitters$', '-count=1'], env=env)
(work / 'eager-native-byte-fields.log').write_text(result.stdout)
go_result(result, '^TestNativeOutputByteEmitters$', diagnostic='"allocation_failure": true',
          expected_tests=control_tests('^TestNativeOutputByteEmitters$'))
print(json.dumps({'mutant': 'eager-native-byte-fields', 'rejected': True}), flush=True)
