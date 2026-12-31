# SPDX-License-Identifier: BSD-3-Clause
"""Structural evidence shared by every native replay consumer.

References are process-local generations. Cross-process keys are assigned once,
from completed-operation components, never from a mutable allocation label.
"""
import json
from bisect import bisect_left
import re
import sys
from collections import Counter
from protocol import BOUNDARIES, COMMANDS, INNER_NODE_TYPES, TERM_NODE_TYPES, ANY_NODE_TYPES, shape, messages


REUSE_DIRECTIVES = frozenset(('reuse-free', 'reuse-next', 'reuse-table-free', 'reuse-table-next'))


def requests(script, *, directives=None):
    result = []
    for line in script.split('\n'):
        assert '\x00' not in line and len(line.encode('utf-8', 'surrogateescape')) <= 1023, 'invalid physical request'
        line = line.lstrip(' \t\r\v\f')
        fields = re.findall(r'\S+', line, re.ASCII)
        if not fields: continue
        if fields[0].startswith('#'):
            # Only a standalone '#' introduces a driver directive. It acts
            # before the next request without taking an operation number.
            if directives is not None and fields[0] == '#' and len(fields) > 1 and fields[1] in REUSE_DIRECTIVES:
                directives.setdefault(len(result)+1, []).append(fields[1:])
            continue
        # These native commands pass the remainder to a parser. Whitespace
        # inside a JSON/XML/YANG string is data, unlike token separators.
        limit = 4 if fields[0] == 'parse-op' else 2 if fields[0] in ('parse', 'parse-xml') else 1 if fields[0] in ('context', 'context-keyless') else -1
        if limit < 0:
            result.append(fields)
        else:
            fields = re.split(r'[ \t\r\v\f]+', line, maxsplit=limit)
            if fields[-1] == '': fields.pop()
            result.append(fields)
    return result


def argument(value):
    return value.encode('utf-8', 'surrogateescape').hex()


def request_evidence(fields):
    return [argument(f) for f in fields]


def table_records(row):
    for entry in row.get('tables', []):
        if 'storage' in entry:
            yield 'event', entry['storage']
    for key in ('table', 'before', 'after'):
        if key in row:
            yield ('event' if key == 'table' else 'read'), row[key]
    for node in row.get('nodes', []):
        if 'table' in node:
            yield ('node', node['generation']), node['table']


# These commands may refresh handles, contexts or observer history, but never
# replace current data/generic hash storage. Mutation commands remain separate.
STABLE_STORAGE_COMMANDS = frozenset(('dump', 'child', 'schema', 'instance', 'opaq-find',
    'null-reads', 'rewind', 'print', 'check-handle', 'find-next-loop', 'context', 'context-keyless',
    'read-schema', 'read-run', 'read-instance', 'read-value', 'read-opaque', 'read-cursor', 'equal'))

# These stops precede native mutation, or finish a read-only bounded traversal.
STABLE_STORAGE_BOUNDARIES = frozenset(('boundary.merge2-driver-safe-prefix',
    'boundary.tombstoned-semantic-probe', 'boundary.primitive-free-slot-cap',
    'boundary.watchdog.find-next-cycle'))

# Closed command/result dispatch, shared by the checker and Go's comparison.
COMMAND_RESULTS = {'schema': 'read.schema', 'instance': 'read.instance',
    'opaq-find': 'read.opaque', 'null-reads': 'read.null',
    'read-cursor': 'read.cursor', 'rewind': 'read.first-sibling', 'print': 'public.result', 'equal': 'read.equal'}
SELECTIONS = frozenset(('read-schema', 'read-run', 'read-instance', 'read-value', 'read-opaque'))
COMMAND_RESULTS |= {cmd: 'read.selection.' + cmd[5:] for cmd in SELECTIONS}
# These operations have no callbacks in either mode or build. Typed value
# selection can construct and release a temporary native instance.
CURSOR_READS = (SELECTIONS - {'read-value'}) | {'read-cursor'}
PRE_ENTRY = frozenset(('boundary.tombstoned-handle', 'boundary.tombstoned-semantic-probe',
                       'boundary.merge2-driver-safe-prefix'))

# One inventory for every live input handle. Output handles and historical
# memory-reuse controls are checked separately; zero denotes a native NULL.
INPUTS = {k: (1,) for k in ('unlink', 'detach-siblings', 'change', 'I', 'U', 'free',
    'free-root', 'rewind', 'validate', 'check-handle', 'print', 'find-next-loop', 'opaq-find')}
INPUTS |= {k: (1, 2) for k in ('attach', 'before', 'schema', 'equal', 'null-reads', 'instance', 'record')}
INPUTS |= {k: (2, 3) for k in ('dup', 'dup-to-context')}
INPUTS |= {k: (2,) for k in ('term', 'list', 'opaque', 'opaque-invalid-xml', 'child', 'new-path', 'repeat-key', 'key-step', 'parse-op')}
INPUTS |= {k: (1, 2, 3) for k in ('read-schema', 'read-run', 'read-instance', 'read-value', 'read-opaque', 'record-as')}
INPUTS |= {'any-text': (1,), 'any-copy': (1, 2), 'prefix-replace': (1, 2)}
INPUTS['frontier'] = (1, 2, 3, 4, 5)

NULLABLE_INPUTS = {k: (2,) for k in ('term', 'list', 'opaque', 'opaque-invalid-xml')}
NULLABLE_INPUTS |= {k: (3,) for k in ('dup', 'dup-to-context')}
NULLABLE_INPUTS |= {'any-copy': (2,), 'instance': (1,), 'opaq-find': (1,), 'equal': (1, 2)}
NULLABLE_INPUTS |= {k: (1, 3) for k in ('read-schema', 'read-run', 'read-instance', 'read-value', 'read-opaque')}

MIN_ARGUMENTS = {k: 1 for k in ('unlink', 'detach-siblings', 'I', 'U', 'free', 'free-root',
    'rewind', 'validate', 'check-handle', 'print')}
MIN_ARGUMENTS |= {k: 2 for k in ('any-text', 'any-copy', 'prefix-replace', 'new', 'root', 'attach', 'before', 'change', 'parse', 'parse-xml',
    'instance', 'opaq-find', 'schema', 'null-reads', 'opaque-invalid-xml', 'insert', 'remove',
    'read-schema', 'read-run', 'read-instance', 'read-value', 'read-opaque')}
MIN_ARGUMENTS |= {k: 3 for k in ('equal', 'child', 'find-next-loop', 'key-step')}
MIN_ARGUMENTS |= {k: 4 for k in ('parse-op', 'new-path', 'repeat-key', 'term', 'list', 'opaque', 'dup', 'dup-to-context', 'record', 'record-as')}
MIN_ARGUMENTS |= {'frontier': 5, 'dump': 0, 'context': 0, 'context-keyless': 0, 'read-cursor': 1}
assert MIN_ARGUMENTS.keys() == COMMANDS
MAX_ARGUMENTS = MIN_ARGUMENTS | {'term': 6, 'frontier': 6, 'context': 1, 'context-keyless': 1,
    'insert': 4, 'free': 2, 'free-root': 2, 'read-schema': 3, 'read-run': 3, 'read-instance': 3,
    'read-value': 4, 'read-opaque': 4}

UINT_ARGUMENTS = INPUTS | {'new': (1, 2), 'root': (1,), 'term': (1, 2, 5, 6),
    'new-path': (1, 2), 'repeat-key': (1, 2), 'list': (1, 2), 'opaque': (1, 2), 'opaque-invalid-xml': (1, 2),
    'dup': (1, 2, 3, 4), 'dup-to-context': (1, 2, 3, 4), 'parse': (1,), 'parse-xml': (1,), 'parse-op': (1, 2, 3),
    'child': (1, 2, 3), 'key-step': (1, 2, 3), 'record': (1, 2, 3, 4), 'record-as': (1, 2, 3, 4), 'equal': (1, 2, 3),
    'find-next-loop': (1, 2, 3), 'insert': (1, 2, 3, 4), 'remove': (1, 2),
    'free': (1, 2), 'free-root': (1, 2)}
TOKEN_LIMITS = {'any-text': {2: 255}, 'read-cursor': {1: 79}, 'root': {2: 79}, 'term': {3: 79, 4: 255}, 'list': {3: 79, 4: 255},
    'opaque': {3: 79, 4: 255}, 'change': {2: 255}, 'opaq-find': {2: 79}}
TOKEN_LIMITS |= {k: {3: 79, 4: 255} for k in ('new-path', 'repeat-key')}
TOKEN_LIMITS |= {k: {4: 255} for k in ('read-value', 'read-opaque')}
OUTPUT_COMMANDS = frozenset(('root', 'term', 'list', 'new-path', 'repeat-key', 'key-step', 'opaque', 'opaque-invalid-xml', 'dup',
    'dup-to-context', 'parse', 'parse-xml', 'parse-op', 'child', 'rewind', 'validate'))
PREPARED_OUTPUTS = OUTPUT_COMMANDS - {'rewind', 'validate'}
REUSE_OPERANDS = {'term': 6, 'insert': 4}


def input_arguments(fields):
    positions = list(INPUTS.get(fields[0], ()))
    if fields[0] in ('free', 'free-root') and len(fields) > 2: positions.append(2)
    if fields[0] in ('insert', 'remove'): positions.append(1)
    return [(i, int(fields[i])) for i in positions if i < len(fields)]


def input_handles(fields):
    return [handle for _, handle in input_arguments(fields)]


def request_contract(fields):
    command = fields[0]
    assert len(fields) > MIN_ARGUMENTS[command], 'missing request argument'
    assert len(fields) <= MAX_ARGUMENTS[command] + 1, 'extra request argument'
    if command == 'frontier' and len(fields) == 7:
        assert fields[6] == 'mixed', 'invalid frontier argument'
    assert all('\x00' not in f for f in fields), 'NUL in request argument'
    for position in UINT_ARGUMENTS.get(command, ()):
        if position >= len(fields): continue
        value = fields[position]
        assert re.fullmatch(r'\+?[0-9]+', value) and int(value) <= 0xffffffff, 'invalid unsigned argument'
    for position, handle in input_arguments(fields):
        assert 0 <= handle < 4096, 'invalid input handle range'
        assert handle or position in NULLABLE_INPUTS.get(command, ()), 'NULL mandatory input'
    if command in OUTPUT_COMMANDS:
        assert 0 < int(fields[1]) < 4096, 'invalid output handle'
    reuse_position = REUSE_OPERANDS.get(command, len(fields))
    if reuse_position < len(fields):
        assert 0 < int(fields[reuse_position]) < 4096, 'invalid historical handle'
    for position, limit in TOKEN_LIMITS.get(command, {}).items():
        if position < len(fields):
            assert len(fields[position].encode('utf-8', 'surrogateescape')) <= limit, 'truncated request argument'
    if command in ('new-path', 'repeat-key'):
        assert re.fullmatch(r'[a-zA-Z_][a-zA-Z0-9_.-]*(/[a-zA-Z_][a-zA-Z0-9_.-]*)?', fields[3]), 'invalid producer name'
        assert command == 'new-path' or '/' not in fields[3], 'invalid key'
    if command == 'equal': assert int(fields[3]) <= 7, 'unsupported comparison flags'
    if command == 'read-cursor':
        assert fields[1] in ('stay', 'prev', 'next', 'first', 'run', 'saved'), 'invalid cursor action'
    if command == 'parse-op':
        assert 1 <= int(fields[3]) <= 6, 'invalid parse mode'
        if int(fields[3]) == 6:
            assert fields[4] == '<k xmlns="urn:m">B</k>', 'invalid key literal'
    if command == 'term' and len(fields) > 5:
        flags = int(fields[5])
        assert flags <= 7 and flags & 6 != 6, 'invalid terminal options'
    if command == 'child': assert int(fields[3]) < 4096, 'child traversal limit'
    if command in COPY_COMMANDS: assert int(fields[4]) <= 127, 'unsupported duplication flags'
    if command == 'new':
        size = int(fields[1])
        assert size <= 32768 and not size & (size-1) and int(fields[2]) <= 1, 'invalid constructor request range'
    if command == 'find-next-loop':
        assert int(fields[3]) <= 1024, 'invalid find-next request cap'


# All boundaries except the remote-link observation terminate native replay.
# Bind each one to its native dispatch, independently of its payload.
BOUNDARY_COMMANDS = {
    'boundary.new-null': {'new'},
    'boundary.retained-dangling-links': {'free', 'free-root'},
    'boundary.primitive-free-slot-cap': {'insert'},
    'boundary.watchdog.find-next-cycle': {'find-next-loop'},
    'boundary.remote-last-corrupting-primitive': {'term'},
    'boundary.merge2-before-uninitialized-continuation': {'attach'},
    'boundary.merge2-exhausted-forward-iterator': {'attach'},
    'boundary.merge2-successor-schema-precondition': {'attach'},
    'boundary.merge2-driver-safe-prefix': {'attach'},
    'boundary.tombstoned-handle': set(INPUTS) | {'insert', 'remove'},
    'boundary.tombstoned-semantic-probe': set(COMMANDS) - {'read-cursor', 'I', 'U', 'check-handle', 'new', 'dump', 'context', 'context-keyless', 'insert', 'remove'},
}
OBSERVATIONAL_BOUNDARY = 'boundary.remote-last-corrupting-primitive'


def boundary_policy(req, rows, *, allow_remote=False):
    for index, row in enumerate(rows):
        event, operation = row['event'], row['operation']
        assert type(event) is str, 'invalid event type'
        assert type(operation) is int, 'invalid operation type'
        if not event.startswith('boundary.'): continue
        assert event in BOUNDARY_COMMANDS, 'unknown native boundary'
        assert 0 < operation <= len(req) and req[operation - 1][0] in BOUNDARY_COMMANDS[event], 'boundary at wrong request'
        if event == 'boundary.merge2-driver-safe-prefix':
            assert index and rows[index-1]['operation'] == operation-1 and not row['rc'], 'native merge2 entry/status'
            assert not row['logs'] and not row['diagnostics']
            assert all(not r.get('rc') for r in rows if r['event'] in COMMANDS), 'merge2 setup'
            for key in ('nodes', 'bindings', 'schemas', 'tables'):
                assert rows[index-1][key] == row[key], 'merge2 changed state or table identity'
        if event == OBSERVATIONAL_BOUNDARY and allow_remote: continue
        assert index == len(rows) - 1, 'evidence after terminal boundary'


def completion(script, rows, terminal=None, *, allow_remote=False):
    """Require the caller's expected stop, or the entire requested replay."""
    req = requests(script)
    boundary_policy(req, rows, allow_remote=allow_remote)
    end, event = terminal if terminal else (len(req), req[-1][0] if req else 'driver.ready.actual-children-callback')
    count = end - 1 if terminal and event.startswith('boundary.') else end
    expected = [(i, fields[0]) for i, fields in enumerate(req[:count], 1)]
    actual = [(r['operation'], r['event']) for r in rows if r['event'] in COMMANDS]
    assert actual == expected, 'incomplete/out-of-order completed commands'
    expected_results = [(op, COMMAND_RESULTS[c]) for op, c in expected if c in COMMAND_RESULTS]
    actual_results = [(r['operation'], r['event']) for r in rows if r['event'] in COMMAND_RESULTS.values()]
    assert actual_results == expected_results, 'missing/extra/out-of-order read/public result'
    assert rows and (rows[-1]['operation'], rows[-1]['event']) == (end, event), 'unexpected terminal'
    for row in rows:
        if row['event'].startswith('boundary.') and not (allow_remote and row['event'] == OBSERVATIONAL_BOUNDARY):
            assert terminal and (row['operation'], row['event']) == terminal, 'unexpected native boundary'


# Trusted fixture descriptors are selected by the script header, never by
# native output or by spelling an XML or YANG payload a particular way.
YANG_TYPES = 'urn:ietf:params:xml:ns:yang:ietf-yang-types'
DEFAULT_NS = ((None, 'urn:m'),)


def prefix_operand(value, entries=DEFAULT_NS, fmt=3, name='u', prefix=None, module='urn:m'):
    return dict(opaque_name=argument(name), opaque_module=argument(module),
                opaque_prefix=argument(prefix) if prefix else None, opaque_value=argument(value),
                prefix_format=fmt, prefix_bound=entries is not None, prefixes=None if entries is None else
                [dict(prefix=argument(p) if p else None, uri=argument(uri)) for p, uri in entries])


# Operation -> root followed by any children in physical order.
PREFIX_CASES = {
    'read-empty-prefix': {
        1: [prefix_operand(':value')],
        5: [prefix_operand('p:value', DEFAULT_NS + (('p', 'urn:m'),))],
        8: [prefix_operand('plain')]},
    'read-retained-diagnostics': {1: [prefix_operand(':value')]},
    'read-prefix-binding': {
        1: [prefix_operand('', name='v'), prefix_operand('p:x', DEFAULT_NS + (('p', 'urn:m'),)),
            prefix_operand('p:x', DEFAULT_NS + (('p', 'urn:other'),))],
        10: [prefix_operand('p:x', DEFAULT_NS + (('p', 'urn:other'),))]},
    'read-prefix': {
        1: [prefix_operand('p:a/t:b/p:a', DEFAULT_NS + (('p', 'urn:m'), ('t', YANG_TYPES)))],
        2: [prefix_operand('q:a/y:b/q:a', DEFAULT_NS + (('q', 'urn:m'), ('y', YANG_TYPES)))],
        5: [prefix_operand('p:a/t:b/p:a', DEFAULT_NS + (('p', 'urn:m'), ('t', 'urn:m')))],
        8: [prefix_operand('p:a', DEFAULT_NS + (('p', 'urn:missing'),))],
        9: [prefix_operand('p:a')],
        13: [prefix_operand('plain', (), prefix='p')],
        17: [prefix_operand('t:a/t:b', DEFAULT_NS + (('t', YANG_TYPES),))]},
}


def prefix_modules(modules, case, context):
    expected = [('ietf-yang-types', YANG_TYPES, '2025-12-22', False, 7)]
    if case == 'read-prefix-binding' and context == 2:
        expected.append(('other', 'urn:m', '2024-01-01', True, 1))
    else:
        expected.append(('m', 'urn:m', None, True, 1))
    for name, namespace, revision, implemented, latest in expected:
        name, namespace = argument(name), argument(namespace)
        record = dict(name=name, namespace=namespace, implemented=implemented, latest=latest)
        if revision: record['revision'] = argument(revision)
        assert [m for m in modules if m['name'] == name or m.get('namespace') == namespace] == [record], 'wrong prefix module'
    assert all(m.get('namespace') not in (argument('urn:missing'), argument('urn:other')) for m in modules), 'resolved missing namespace'


OPAQUE_FIELDS = ('opaque_name', 'opaque_module', 'opaque_prefix', 'opaque_value', 'prefix_format', 'prefix_bound', 'prefixes')
COPY_COMMANDS = ('dup', 'dup-to-context')
PAYLOAD_COPIES = (*COPY_COMMANDS, 'any-copy')


def assert_capture(node, expected):
    assert all(node.get(k) == expected.get(k) for k in OPAQUE_FIELDS), 'wrong prefix operand binding'


def replaced_value(target, source):
    changed = dict(target)
    for k in ('opaque_value', 'hints', 'prefix_format', 'prefix_bound'):
        changed[k] = source[k]
    changed.pop('prefixes', None)
    if source['prefix_bound']: changed['prefixes'] = source['prefixes']
    return changed


def copy_observation(row, fields, nodes, old, copies):
    # The opaque parent may still be under construction during a child's
    # callback. The destination of this callback must already have its value.
    dst, src = row['node_generation'], row['source_generation']
    assert fields[0] in PAYLOAD_COPIES and row['allocation_scope'] == 'every-allocation', 'unexpected copy event'
    assert nodes[dst]['hints'] == old[src]['hints'], 'wrong prefix copy hints'
    assert src in old and old[src].get('prefix_bound') and nodes[dst]['source'] == src, 'wrong copy event source'
    assert dst not in old and nodes[dst]['creation_operation'] == row['operation'], 'wrong copy destination'
    if row['event'] == 'prefix.copy.before':
        assert dst not in copies and not row['rc'], 'unexpected copy start'
        assert_capture(nodes[dst], dict(old[src], prefix_bound=False, prefixes=None))
        copies[dst] = None
    else:
        assert dst in copies and copies[dst] is None, 'unpaired copy completion'
        if not row['rc']: assert_capture(nodes[dst], old[src])
        copies[dst] = row['rc']


def ordinary_first(n):
    assert 'schema' not in n or n['nodetype'] & INNER_NODE_TYPES, 'invalid ordinary parent'
    return n['first']


def owned_first(n):
    return n.get('first', 0)


def conversion_input(value, n, hints):
    # lyd_create_any_datatree dispatches on the first input byte. This
    # test excludes impossible conversions without parsing user bytes.
    return (value is not None and (n['nodetype'] == 96 or not hints & 0xfff)
            and bytes.fromhex(value).lstrip().startswith((b'{', b'<')))


def replacement_decision(before, source, replay, row):
    for n in (before, source):
        assert n['alive'] and 'schema' not in n and not n['parent'] and not n['next']
        assert n['prev'] == n['generation'] and not ordinary_first(n) and not n['tail']
    assert before['generation'] != source['generation'] and before['opaque_name'] == source['opaque_name']
    assert source.get('context_generation', 1) == before.get('context_generation', 1)
    assert source['prefix_format'] != 3 or source['prefix_bound']
    assert row['visits'] == 3 + len(source['opaque_name']) // 2
    replay.errors = []
    same = replay.opaque(source, before)
    replay.diagnostics(row)
    return same


def copy_contract(row, fields, nodes, old, bindings, context, copies, verbose, pairs=None):
    """Match lyd_dup, lyd_dup_get_local_parent and lyd_dup_r by physical allocation."""
    op = row['operation']
    payload = fields[0] == 'any-copy'
    if payload:
        dst, src = (bindings[int(x)]['generation'] for x in fields[1:])
        parent, flags = 0, 1
    else:
        src, parent, flags = map(int, fields[2:])
        src = bindings[src]['generation']
        parent = bindings[parent]['generation'] if parent else 0
        dst = row['output_generation']
    target = context if fields[0] == 'dup-to-context' else old[src].get('context_generation', 1)
    hooked = row['allocation_scope'] == 'every-allocation'
    made = set()

    def pair(s, d, ctx=target):
        assert len(made) < 4096 and d and d not in old and d not in made, 'expected fresh copy'
        made.add(d)
        orig, new = old[s], nodes[d]
        if pairs is not None: pairs[d] = s
        if orig.get('nodetype') in (4, 8) and ctx == orig.get('context_generation', 1):
            assert new['value'] == orig['value'], 'wrong copied canonical bytes'
        assert orig['alive'] and new['alive'] and new['creation_operation'] == op, 'invalid copied allocation'
        assert new['source'] == (s if hooked else 0), 'wrong duplication source'
        assert new.get('context_generation', 1) == ctx, 'wrong duplication context'
        assert new.get('schema') == orig.get('schema') and new.get('nodetype') == orig.get('nodetype'), 'wrong copied schema'
        if 'schema' not in orig:
            assert_capture(new, orig)
            assert new['hints'] == orig['hints'], 'wrong copied hints'
            if hooked and verbose and orig['prefix_bound']:
                assert copies.get(d) == 0, 'missing successful copy transition'

    # A supplied ancestor can terminate the parent walk. All newly made
    # ancestors are shallow list copies, including the complete key prefix.
    def key_prefix(s, d):
        left, right = owned_first(old[s]), owned_first(nodes[d])
        while left and old[left].get('key'):
            pair(left, right)
            assert nodes[right]['parent'] == d, 'wrong copied key parent'
            left, right = old[left]['next'], nodes[right]['next']
        return right

    local = parent
    if flags & 4:
        s, d = old[src]['parent'], nodes[dst]['parent']
        local = d
        while s and d != parent:
            pair(s, d)
            if old[s].get('nodetype') == 16: key_prefix(s, d)
            s, d = old[s]['parent'], nodes[d]['parent']
        assert d == (parent if old[src]['parent'] else 0) and bool(s) == bool(d), 'wrong copied ancestor'
        if s:
            assert old[s].get('schema') == old[d].get('schema'), 'wrong matched ancestor'
    assert payload or nodes[dst]['parent'] == local, 'wrong duplication parent'
    if old[src].get('key') and local:
        # A local list already has keys. Native returns its corresponding key.
        key = nodes[local]['first']
        for _ in range(4096):
            assert key and nodes[key].get('key'), 'missing local key'
            if nodes[key]['schema'] == old[src]['schema']: break
            key = nodes[key]['next']
        else: raise AssertionError('key traversal limit')
        assert key == dst and (dst in old or dst in made), 'wrong existing-key alias'
    else:
        if not payload: pair(src, dst)
        pending = [(src, dst, target, flags & 1)]
        while pending:
            s, d, ctx, recursive = pending.pop()
            left, right = owned_first(old[s]), owned_first(nodes[d])
            if old[s].get('nodetype') in ANY_NODE_TYPES:
                recursive = True
                if left: ctx = old[left].get('context_generation', 1)
                if left or old[s]['value'] is not None or not payload or d != dst:
                    assert nodes[d]['hints'] == old[s]['hints'], 'wrong any hints'
                if not left and right:
                    # Text was parsed in the target context. These are new
                    # parser allocations, without duplication provenance.
                    assert conversion_input(old[s]['value'], nodes[d], old[s]['hints']) and nodes[d]['value'] is None
                    fresh = [right]
                    while fresh:
                        g = fresh.pop()
                        assert g not in old and g not in made and len(made) < 4096
                        made.add(g)
                        n = nodes[g]
                        assert not n['source'] and n.get('context_generation', 1) == nodes[d].get('context_generation', 1)
                        fresh.extend(x for x in (n['next'], n.get('first')) if x)
                    continue
                assert nodes[d]['value'] == old[s]['value'], 'wrong any text'
            if recursive:
                while left:
                    pair(left, right, ctx)
                    assert nodes[right]['parent'] == d, 'wrong copied child parent'
                    pending.append((left, right, ctx, True))
                    left, right = old[left]['next'], nodes[right]['next']
            elif old[s].get('nodetype') == 16:
                right = key_prefix(s, d)
            assert not right, 'extra copied children'
    assert made == {g for g, n in nodes.items() if n['creation_operation'] == op and n['alive']}, 'wrong duplication allocation set'
    assert copies.keys() <= made, 'unrequested copy event'


def comparison_payloads(old, operands, replay):
    """candidate_tree and candidate_table inspect both sides even for shallow equality."""
    pending = [n['generation'] for n in operands]
    remaining = 4096
    while pending:
        g = pending.pop()
        n = old[g]
        assert n['alive']
        if n.get('nodetype') in ANY_NODE_TYPES:
            assert not n['first'] and n['value'] is None, 'nonempty any comparison'
        table = n.get('table', {})
        records = table.get('chains', ())
        cost = 1 + table.get('size', 0) + len(records)
        remaining -= cost
        assert remaining >= 0, 'comparison admission limit'
        replay.visit(cost)
        pending.extend(r['generation'] for r in records)
        child = n.get('first', 0)
        while child:
            assert len(pending) < remaining, 'comparison admission limit'
            pending.append(child)
            child = old[child]['next']


XML_SECTION = re.compile(r'<!--|<\?|<!\[CDATA\[')


def xml_content(text, *, check_body=True):
    """Skip leading comments and instructions. Keep the original element intact."""
    start = pos = 0
    while section := XML_SECTION.search(text, pos):
        kind = section[0]
        leading = start == pos and kind != '<![CDATA[' and not text[pos:section.start()].strip(' \t\r\n')
        # A late native error can return an envelope with a malformed body.
        if not leading and not check_body:
            break
        # Like xml.c skip_section, scan across line endings. For comments
        # require the first double hyphen to close the section (XML 1.0 §2.5).
        if kind == '<!--':
            end = text.find('--', section.end())
            assert end >= 0 and text.startswith('-->', end), 'invalid XML comment'
            end += 3
        else:
            # Comment delimiters in CDATA and processing instructions are literal.
            close = ']]>' if kind == '<![CDATA[' else '?>'
            end = text.find(close, section.end())
            assert end >= 0, 'unterminated XML section'
            end += len(close)
        if leading:
            start = end
        pos = end
    return text[start:].lstrip(' \t\r\n')


def prefix_command(row, fields, nodes, old, bindings, context, case, has_payload, replay):
    event, g = row['event'], row['output_generation']
    if event == 'parse-xml':
        if not row['rc'] and not g:
            assert not xml_content(fields[2]), 'missing XML data'
        # The compiled schema decides the layout. Only successful opaque
        # XML allocations store a set, even when no prefix was captured.
        for n in nodes.values():
            if n['creation_operation'] != row['operation'] or not n['alive'] or 'schema' in n: continue
            assert n['prefix_format'] == 3 and n['prefix_bound'], 'missing XML capture'
            assert n.get('context_generation', 1) == context, 'wrong parse context'
            if n['opaque_prefix'] is None and n['opaque_module']:
                assert n['prefixes'] and n['prefixes'][0] == dict(prefix=None, uri=n['opaque_module']), 'missing default namespace'
        if case:
            assert row['rc'] == 0 and g and context == 1, 'missing parsed prefix operand'
            root, *children = PREFIX_CASES[case][row['operation']]
            assert_capture(nodes[g], root)
            child = nodes[g]['first']
            for expected in children:
                assert child and nodes[child]['parent'] == g, 'missing prefix child'
                assert_capture(nodes[child], expected)
                child = nodes[child]['next']
            assert not child, 'extra prefix child'
    elif event in ('opaque', 'opaque-invalid-xml') and g:
        parent = int(fields[2])
        ctx = old[bindings[parent]['generation']].get('context_generation', 1) if parent else context
        assert nodes[g].get('context_generation', 1) == ctx, 'wrong constructor context'
        if event == 'opaque':
            assert_capture(nodes[g], prefix_operand(fields[4], None, fmt=4, name=fields[3], module='m'))
        else:
            assert_capture(nodes[g], prefix_operand(chr(0xdcff), None, module='urn:unknown'))
    elif event == 'child':
        child = ordinary_first(old[bindings[int(fields[2])]['generation']])
        for _ in range(int(fields[3])):
            assert child, 'invalid child index'
            child = old[child]['next']
        assert child and g == child, 'alias selected wrong child'
    elif event == 'equal':
        operands = [old[bindings[int(h)]['generation']] if int(h) else {} for h in fields[1:3]]
        if has_payload and all(operands):
            comparison_payloads(old, operands, replay)
        if {v.get('prefix_format') for v in operands} == {3, 4} and not (int(fields[3]) & 4):
            xml = next(v for v in operands if v['prefix_format'] == 3)
            if xml['opaque_value'].startswith('3a'):
                msg = argument('Invalid argument prefix_len (ly_resolve_prefix()).')
                assert row['rc'] == 11 and row['diagnostics'] == [dict(code=3, context_generation=xml['context_generation'], msg=msg)], 'missing prefix diagnostic'
                assert row['logs'] == [dict(code=3, level=0, line=0, msg=msg)], 'missing prefix log'


# Incremental comparison evidence from libyang v5.8.6 src/tree_data.c:
# 1508-1883,3181-3309 and tree_data_hash.c:91-117 (BSD-3-Clause, © CESNET).
# libyang v5.8.6 src/ly_common.c:ly_getutf8, ly_value_prefix_next,
# src/xml.h and src/xml.c:lyxml_value_compare (BSD-3-Clause, © CESNET).
def qname_char(c, continuation):
    if continuation and (c in (45, 46, 183) or 48 <= c <= 57 or 768 <= c <= 879 or 0x203f <= c <= 0x2040):
        return True
    return (65 <= c <= 90 or c == 95 or 97 <= c <= 122 or
            192 <= c <= 0x2ff and c not in (215, 247) or
            0x370 <= c <= 0x1fff and c != 0x37e or c in (0x200c, 0x200d) or
            0x2070 <= c <= 0x218f or 0x2c00 <= c <= 0x2fef or
            0x3001 <= c <= 0xd7ff or 0xf900 <= c <= 0xfdcf or
            0xfdf0 <= c <= 0xfffd or 0x10000 <= c <= 0xeffff)


def xml_token(data, begin, visit):
    at, start = begin, None
    while at < len(data):
        visit()
        pos, c = at, data[at]
        at += 1
        if c < 128:
            if c < 32 and c not in (9, 10, 13): return None
        else:
            width = 2 if 192 <= c <= 223 else 3 if 224 <= c <= 239 else 4 if 240 <= c <= 247 else 0
            if not width or pos + width > len(data): return None
            c &= 127 >> width
            for _ in range(width - 1):
                visit()
                byte = data[at]
                if byte & 192 != 128: return None
                c = c << 6 | (byte & 63)
                at += 1
            if (width == 2 and c < 128 or width == 3 and (c < 2048 or 0xd800 <= c <= 0xdfff or c > 0xfffd)
                    or width == 4 and not 0x1000 <= c <= 0x10ffff): return None
        if start is not None and c == 58:
            if start == begin: return data[begin:pos], True, at if at < len(data) else None
            return data[begin:start], False, start
        if not qname_char(c, start is not None): start = None
        elif start is None: start = pos
    return data[begin:], False, None


class Comparison:
    def __init__(self):
        self.memo, self.stamps, self.modules = {}, {}, {}
        self.visits = self.hits = self.remote = self.epoch = 0

    def visit(self, n=1):
        self.visits += n
        assert self.visits <= 1 << 26, 'comparison work limit'

    def invalidate(self, operation, old, nodes, changed):
        self.epoch = operation
        # A move dirties both paths. Stop at an already visited ancestor
        # separately in each forest. New nodes cannot have memo entries.
        dirty = set()
        for view in (old, nodes):
            seen = set()
            for g in changed:
                while g and g not in seen:
                    self.visit()
                    seen.add(g)
                    dirty.add(g)
                    g = view[g].get('parent', 0)
        for g in dirty:
            self.stamps[g] = operation
        return list(dirty)

    def start(self, nodes, schemas, calls=None):
        self.nodes, self.schemas = nodes, schemas
        self.calls, self.used, self.scratch, self.errors = calls, 0, {}, []

    def node(self, g):
        self.visit()
        n = self.scratch[g] if g < 0 else self.nodes[g]
        assert n['alive'], 'dead comparison operand'
        return n

    def schema(self, a, b, parents):
        while a and b:
            self.visit()
            x, y = self.schemas[a], self.schemas[b]
            if x['context'] == y['context']: return a == b
            if x['nodetype'] != y['nodetype']: return False
            for field in ('name', 'module'):
                if not self.same(x[field], y[field]): return False
            a, b = x['parent'], y['parent']
            if not parents: break
        return bool(a) == bool(b)

    def same(self, a, b):
        for i in range(0, min(len(a), len(b)), 2):
            self.visit(2)
            if a[i:i+2] != b[i:i+2]: return False
        return len(a) == len(b)

    def data_parent(self, s):
        while s:
            self.visit()
            s = self.schemas[s]['parent']
            if s and self.schemas[s]['nodetype'] & 0x77d: return s
        return 0

    def kind(self, n):
        s = self.schemas.get(n.get('schema_identity'), {})
        kind, flags = s.get('nodetype'), s.get('dispatch', 0)
        dup = (kind == 16 and flags & 512) or (kind == 8 and not flags & 1)
        return bool(dup), bool(kind in (8, 16) and not dup and flags & 128)

    def resolve(self, node, prefix):
        key = prefix.hex()
        for binding in reversed(node.get('prefixes', ())):
            self.visit()
            if binding['prefix'] is None or not self.same(binding['prefix'], key): continue
            for field in ('implemented', 'latest'):
                for module in self.modules[node['context_generation']]:
                    self.visit()
                    if module[field] & 1 and self.same(module['namespace'], binding['uri']):
                        return module
            break
        return None

    def opaque(self, a, b):
        if 3 not in (a['prefix_format'], b['prefix_format']):
            return self.same(a['opaque_value'], b['opaque_value'])
        self.visit((len(a['opaque_value']) + len(b['opaque_value'])) // 2)
        left, right = bytes.fromhex(a['opaque_value']), bytes.fromhex(b['opaque_value'])
        if a['prefix_format'] != b['prefix_format']:
            if b['prefix_format'] == 3: a, left, right = b, right, left
            pos = left.find(b':')
            if pos == 0:
                self.errors.append(a['context_generation'])
                return False
            if pos < 0: return left == right
            module = self.resolve(a, left[:pos])
            return bool(module and bytes.fromhex(module['name']) + left[pos:] == right)
        x = y = 0
        while x is not None and y is not None:
            first = xml_token(left, x, self.visit)
            if first is None: return False
            second = xml_token(right, y, self.visit)
            if second is None or first[1] != second[1]: return False
            if first[1]:
                lm, rm = self.resolve(a, first[0]), self.resolve(b, second[0])
                if not lm or not rm or not self.same(lm['name'], rm['name']): return False
                if not self.same(lm.get('revision', ''), rm.get('revision', '')): return False
            elif first[0] != second[0]: return False
            x, y = first[2], second[2]
        return x == y

    def diagnostics(self, row):
        msg = argument('Invalid argument prefix_len (ly_resolve_prefix()).')
        assert row['diagnostics'] == [dict(code=3, context_generation=c, msg=msg) for c in sorted(self.errors)], 'missing prefix diagnostic'
        assert row['logs'] == [dict(code=3, level=0, line=0, msg=msg) for _ in self.errors], 'missing prefix log'

    def callback(self, left, right, options):
        if self.calls is None: return
        self.visit()
        assert self.used < len(self.calls) and self.calls[self.used] == (left, right, options), 'wrong nested comparison candidate'
        self.used += 1

    def single(self, left, right, options):
        self.visit()
        if not left or not right: return left == right
        a, b = self.node(left), self.node(right)
        if options & 4 and ('schema' not in a or 'schema' not in b):
            if ('schema' in a) != ('schema' in b) and not self.same(a.get('schema') or a['opaque_name'], b.get('schema') or b['opaque_name']): return False
            raise AssertionError('unsupported opaque schema resolution')
        if not self.schema(a.get('schema_identity'), b.get('schema_identity'), True): return False
        # Each frame saves the two physical positions independently of
        # the winner. Only a completed frame can supply retained evidence.
        stack = []
        while True:
            self.visit()
            key = (left, right, options, self.calls is not None)
            version = self.stamps.get(left), self.stamps.get(right)
            prior = self.memo.get(key)
            if prior and prior[0] == version and prior[1] in (None, self.epoch):
                self.hits += 1
                _, external, equal, trace, begin, end = prior
                if external is not None: self.remote += 1
                for at in range(begin, end): self.callback(*trace[at])
                if not equal: return False
            else:
                a, b = self.node(left), self.node(right)
                kind = a.get('nodetype')
                equal = options & 4 or a['hash'] == b['hash']
                if equal and not kind:
                    equal = self.opaque(a, b)
                if equal and kind in (4, 8):
                    if options & 2 and (a['flags'] ^ b['flags']) & 1: equal = False
                    else: equal = self.same(a['value'], b['value'])
                if left > 0 and right > 0:
                    if equal and (not kind or kind & INNER_NODE_TYPES) and (options & 1 or kind == 16 and not self.kind(a)[0]):
                        stack.append([key, version, self.remote, self.used, a['first'], b['first']])
                    else:
                        self.save(key, version, bool(equal), self.used)
                elif equal and kind == 16:
                    # Scratch keys are the only children of a typed target.
                    stack.append([key, version, self.remote, self.used, a['first'], b['first']])
                if not equal: return False
            while stack:
                self.visit()
                frame = stack[-1]
                key, version, remote, begin, x, y = frame
                options = key[2]
                if not options & 1 and (not x or not self.node(x).get('key')): x = y = 0
                if not x or not y:
                    if bool(x) != bool(y): return False
                    stack.pop()
                    self.save(key, version, True, begin, self.remote != remote)
                    continue
                a, b = self.node(x), self.node(y)
                assert not options & 4 or ('schema' in a and 'schema' in b), 'unsupported nested opaque schema'
                if not self.schema(a.get('schema_identity'), b.get('schema_identity'), False): return False
                frame[4], frame[5] = a['next'], b['next']
                if options & 1 and self.kind(a)[1]:
                    y = self.find(y, x)
                    if not y: return False
                left, right = x, y
                break
            else: return True

    def save(self, key, version, equal, begin, external=False):
        if key[0] < 0 or key[1] < 0 or self.errors: return
        self.visit()
        if len(self.memo) >= 4096: self.memo.popitem()
        # A range into the immutable callback sequence avoids copying a
        # nested subtree's trace at every level of its ancestry.
        # A detached candidate can change without either compared subtree
        # changing. Reuse its enclosing trace only in the same forest.
        self.memo[key] = version, self.epoch if external else None, equal, self.calls, begin, self.used

    def find(self, start, target):
        if not start: return 0
        n, t = self.node(start), self.node(target)
        a, b = n.get('schema_identity'), t.get('schema_identity')
        if a and b and not self.schema(self.data_parent(a), self.data_parent(b), True): return 0
        owner = n['parent']
        if owner:
            parent = self.node(owner)
            first, table = parent['first'], parent.get('table', {})
        else:
            first, count = cursor_first(self.nodes, start)
            self.visit(count)
            table = {}
        duplicate, _ = self.kind(t)
        if b and table.get('present'):
            assert t['hash'], 'zero indexed target'
            if duplicate:
                g = cursor_selection(dict(event='read.selection.schema', start_generation=first,
                                          target_generation=self.handle if target < 0 else target), self.nodes, self.schemas, self)
                while g:
                    candidate = self.node(g)
                    if not self.schema(candidate.get('schema_identity'), b, False): break
                    self.callback(target, g, 1)
                    if self.single(target, g, 1): return g
                    g = candidate['next']
                return 0
            records = table['chains']
            bucket = t['hash'] & (table['size'] - 1)
            def group(item):
                self.visit()
                return item['bucket']
            for i in range(bisect_left(records, bucket, key=group), len(records)):
                item = records[i]
                if group(item) != bucket: break
                if item['hash'] != t['hash']: continue
                g = item['generation']
                candidate = self.node(g)
                # Rejected foreign candidates are dependencies too.
                if candidate['parent'] != owner: self.remote += 1
                if t['nodetype'] in (8, 16):
                    self.callback(target, g, 0)
                    if self.single(target, g, 0): return g
                elif self.schema(b, candidate['schema_identity'], True): return g
        else:
            g = first
            while g:
                self.callback(g, target, int(duplicate))
                if self.single(g, target, int(duplicate)): return g
                g = self.node(g)['next']
        return 0

    def selection(self, row):
        start, target = row['start_generation'], row['target_generation']
        self.handle = target
        n = self.node(target)
        value = row['event'] == 'read.selection.value'
        typed = bool(start and value and row['value'] is not None and n.get('nodetype') in (8, 16))
        assert ('typed' in row) == typed, 'wrong typed construction boundary'
        if not start: return 0, 5
        if typed:
            scratch = row['typed']
            if scratch['rc']: return 0, scratch['rc']
            # Reuse the validated schema handle's key *layout*, never its
            # current values, stored instance hash or non-key descendants.
            values = scratch['values']
            temp = self.scratch[-1] = dict(n, hash=scratch['hash'], parent=0, next=0, flags=0)
            if n['nodetype'] == 8:
                assert len(values) == 1, 'typed leaf-list arity'
                temp['value'] = values[0]
            else:
                g = n['first']
                temp['first'] = -2 if values else 0
                for i, value in enumerate(values):
                    assert g and self.node(g).get('key'), 'extra typed key'
                    k = self.node(g)
                    self.scratch[-2-i] = dict(k, value=value, flags=0, parent=-1,
                                               next=-3-i if i+1 < len(values) else 0)
                    g = k['next']
                assert not g or not self.node(g).get('key'), 'missing typed key'
            target = -1
        elif value:
            g = cursor_selection(row, self.nodes, self.schemas, self)
            return g, 0 if g else 5
        g = self.find(start, target)
        return g, 0 if g else 5


def public_operand(row, old, history, instrumented):
    """Match the public call to its scratch observation and live temporary."""
    typed = row.get('typed')
    public = instrumented and typed is not None
    assert ('comparisons' in row) == (public or instrumented and row['event'] == 'read.selection.instance')
    assert ('observed' in row) == ('temporary' in row) == public
    if not public: return
    assert row['observed'] == typed, 'public constructor disagrees with scratch'
    g = row['temporary']
    assert bool(g) == (typed['rc'] == 0), 'wrong public construction boundary'
    if not g:
        assert not row['comparisons'], 'comparison after failed constructor'
        return
    assert g not in old and g > 0, 'non-temporary public target'
    schema = old[row['target_generation']]
    values = typed['values']
    expected, key = {}, schema.get('first')
    if schema['nodetype'] == 16:
        for i, value in enumerate(values):
            expected[old[key]['schema_identity']] = i, value
            key = old[key]['next']
    for event, nodes in history:
        n = nodes.get(g)
        if not n or not n['alive']: continue
        assert n['schema_identity'] == schema['schema_identity'], 'wrong public target schema'
        if n['nodetype'] == 8:
            assert [n['value']] == values and n['hash'] == typed['hash'], 'wrong public leaf-list'
            continue
        if event.startswith('lyd_unlink'):
            assert n['hash'] == typed['hash'], 'wrong initialized public hash'
        assert n['hash'] in (0, typed['hash']), 'wrong public list hash'
        # Predicates may arrive out of order. Intermediate children
        # form an ordered subsequence until the list hash is initialized.
        child, last, count = n['first'], -1, 0
        while child:
            c = nodes[child]
            i, value = expected[c['schema_identity']]
            assert i > last and c.get('key') and c['parent'] == g, 'wrong public key order'
            assert c['value'] == value, 'wrong public key'
            last, child, count = i, c['next'], count + 1
        assert not n['hash'] or count == len(values), 'incomplete initialized list'


# Cursor evidence from libyang v5.8.6 src/tree_data_common.c:1086-1155,
# tree_data.c:1508-1543,3387-3421 and hash_table.c:48-78 (BSD-3-Clause, © CESNET).
def cursor_schema_hash(schema):
    value = 0
    mask = 0xffffffff
    for component in ('module', 'name'):
        for byte in bytes.fromhex(schema[component]):
            value = (value + (byte if byte < 128 else byte - 256)) & mask
            value = (value + (value << 10)) & mask
            value ^= value >> 6
    value = (value + (value << 3)) & mask
    value ^= value >> 11
    return (value + (value << 15)) & mask


def cursor_first(nodes, current):
    parent = nodes[current]['parent']
    if parent:
        assert nodes[parent].get('nodetype', 0) & INNER_NODE_TYPES, 'invalid cursor parent'
        return nodes[parent]['first'], 1
    for visits in range(1, 4097):
        prev = nodes[current]['prev']
        if not nodes[prev]['next']: return current, visits
        current = prev
    raise AssertionError('cursor rewind limit')


def cursor_selection(row, nodes, schemas, comparison=None):
    start, target = row['start_generation'], row['target_generation']
    opaque = row['event'] == 'read.selection.opaque'
    schema = nodes[target].get('schema_identity')
    assert opaque or schema, 'missing cursor schema'
    if not start: return 0
    if opaque:
        current = start
        if 'schema' in nodes[start]:
            # Compiled entry rewinds, then inspects only the trailing block.
            for _ in range(4096):
                prev = nodes[current]['prev']
                if not nodes[prev]['next']: break
                current = prev
            else: raise AssertionError('opaque rewind limit')
            current = prev
            if 'schema' in nodes[current]: return 0
            for _ in range(4096):
                prev = nodes[current]['prev']
                if 'schema' in nodes[prev]: break
                current = prev
            else: raise AssertionError('opaque tail limit')
        for _ in range(4096):
            if not current: return 0
            assert 'opaque_name' in nodes[current], 'invalid opaque suffix'
            if nodes[current]['opaque_name'] == row['name']: return current
            current = nodes[current]['next']
        raise AssertionError('opaque scan limit')

    # The optional observer parent is independent of the actual lookup.
    owner = nodes[start]['parent']
    table = nodes[owner]['table'] if owner else {'present': False}
    wanted = schemas[schema]
    if table['present']:
        if comparison: comparison.visit((len(wanted['module']) + len(wanted['name'])) // 2)
        full_hash = cursor_schema_hash(wanted)
        size = table['size']
        assert 8 <= size < 65536 and not size & (size - 1), 'invalid cursor table'
        bucket = full_hash & (size - 1)
        records = table['chains']
        def group(item):
            if comparison: comparison.visit()
            return item['bucket']
        first = bisect_left(records, bucket, key=group)
        slot = table['buckets'][bucket]['first']
        for index in range(first, len(records)):
            record = records[index]
            if group(record) != bucket: break
            assert record['slot'] == slot and record['ordinal'] == index - first, 'wrong cursor bucket order'
            assert record['hash'] & (size - 1) == bucket, 'misplaced cursor occurrence'
            stored = table['slots'][slot]
            assert (record['node'], record['hash']) == (stored['node'], stored['hash']), 'wrong cursor slot'
            slot = stored['next']
            if record['hash'] != full_hash: continue
            current = record['generation']
            left, right = schema, nodes[current]['schema_identity']
            if comparison:
                if comparison.schema(left, right, True): return current
                continue
            if schemas[right]['context'] == wanted['context']:
                if left == right: return current
                continue
            while left and right:
                a, b = schemas[left], schemas[right]
                if any(a[k] != b[k] for k in ('nodetype', 'name', 'module')): break
                left, right = a['parent'], b['parent']
            if not left and not right: return current
        assert slot == 0xffffffff, 'incomplete cursor bucket'
        return 0

    current, visits = cursor_first(nodes, start)
    if comparison: comparison.visit(visits)
    for _ in range(4096):
        if comparison: comparison.visit()
        if not current or 'schema_identity' not in nodes[current]: return 0
        candidate = nodes[current]['schema_identity']
        actual = schemas[candidate]
        if comparison and actual['context'] != wanted['context']:
            if all(comparison.same(actual[k], wanted[k]) for k in ('name', 'module')): return current
            current = nodes[current]['next']
            continue
        if candidate == schema or (actual['context'] != wanted['context'] and
                (actual['name'], actual['module']) == (wanted['name'], wanted['module'])):
            return current
        current = nodes[current]['next']
    raise AssertionError('schema scan limit')


def selection_inputs(fields, row, bindings, nodes, retained):
    """Match the driver's ordered handle checks before inspecting storage."""
    generations = []
    for h in input_handles(fields):
        g = bindings.get(h, {}).get('generation', 0)
        assert not h or g, 'unbound selection input'
        if g and not nodes[g]['alive']:
            assert row['event'] == 'boundary.tombstoned-handle' and (row['handle'], row['generation']) == (h, g), 'retired selection input'
            return None
        generations.append(g)
    start, target = generations[:2]
    explicit = generations[2] if len(generations) > 2 else 0
    parent = nodes[start]['parent'] if start else 0
    assert not explicit or nodes[explicit].get('nodetype', 0) & INNER_NODE_TYPES, 'invalid selection observer'
    if fields[0] in ('read-run', 'read-schema', 'read-value'):
        assert 'schema' in nodes[target], 'missing selection schema'
        assert not parent or nodes[parent].get('nodetype', 0) & INNER_NODE_TYPES, 'invalid schema start parent'
    assert (row['event'] == 'boundary.tombstoned-semantic-probe') == retained, 'wrong selection stop'
    assert row['event'] != 'boundary.tombstoned-handle', 'unexpected selection tombstone'
    return start, target, explicit or parent


def cursor_step(row, action, position, nodes):
    assert position, 'unseeded cursor'
    selection, current, saved, schema, safe = position
    assert action != 'run' or schema, 'run without schema selection'
    source = saved if action == 'saved' else current
    assert (row['selection_operation'], row['from_generation']) == (selection, source), 'wrong cursor origin'
    assert not source or nodes[source]['alive'], 'retired cursor generation'
    result, visits = source, int(bool(source))
    if source:
        if action == 'first':
            result, visits = cursor_first(nodes, source)
        elif action == 'prev':
            prev = nodes[source]['prev']
            result = prev if nodes[prev]['next'] else 0
        elif action in ('next', 'run'):
            result = nodes[source]['next']
        if result and (action == 'run' or (safe and action == 'saved')):
            if nodes[result].get('schema_identity') != schema: result = 0
    assert (row['winner'], row['rc'], row['visits']) == (result, 0 if result else 5, visits), 'wrong cursor position'
    assert not result or nodes[result]['alive'], 'dead cursor result'
    for field, link in (('current_parent', 'parent'), ('prev_generation', 'prev'), ('next_generation', 'next')):
        assert row[field] == (nodes[result][link] if result else 0), 'wrong cursor link'
    return selection, result, row['next_generation'], schema, safe


def reuse_target(nodes, generation, selector):
    assert generation and nodes[generation]['alive'], 'invalid reuse source'
    assert selector in ('self', 'parent', 'child'), 'invalid reuse selector'
    if selector != 'self':
        generation = nodes[generation].get('first' if selector == 'child' else 'parent')
    assert generation and nodes[generation]['alive'], 'invalid reuse target'
    return generation


def node_reservation(reserved, directives, fields, old, bindings, nodes, current, replacement):
    """Keep the selected incarnation and layout after retirement drops its schema."""
    def arm(handle, selector):
        assert handle in bindings and not reserved, 'invalid reuse reservation'
        g = reuse_target(old, bindings[handle]['generation'], selector)
        kind = old[g].get('nodetype', 0)
        assert kind & (INNER_NODE_TYPES | TERM_NODE_TYPES), 'invalid reuse layout'
        return g, kind

    event = fields[0]
    directed = None
    table_next = False
    for directive, *args in directives:
        if directive == 'reuse-next':
            assert len(args) == 1 and not directed, 'invalid reuse-next'
            directed = args[0]
        elif directive == 'reuse-table-next':
            # Table reservations are independent. Only a pending table
            # constructor conflicts with consumption of a node reservation.
            table_next = True
        elif directive == 'reuse-free':
            assert len(args) == 2 and re.fullmatch(r'\+?[0-9]+', args[0]), 'invalid reuse-free'
            reserved = arm(int(args[0]), args[1])

    if event in ('free', 'free-root') and len(fields) == 3:
        reserved = arm(int(fields[2]), 'self')
        assert not nodes[reserved[0]]['alive'], 'free did not release reuse target'

    index = REUSE_OPERANDS.get(event, len(fields))
    if index < len(fields):
        h = int(fields[index])
        assert not directed and not table_next and h in bindings, 'invalid historical reuse operand'
        g = bindings[h]['generation']
        assert reserved and g == reserved[0] and reserved[1] & TERM_NODE_TYPES, 'invalid historical reuse binding'
        directed = 'self'
    elif directed:
        assert not table_next and event in ('root', 'term', 'list', 'dup', 'parse', 'validate'), 'invalid reuse constructor'
    else:
        return reserved
    assert reserved and not old[reserved[0]]['alive'], 'reuse before release'
    target = reuse_target(nodes, current[int(fields[1])]['generation'], directed)
    assert replacement == target, 'missing reserved address reuse'
    return None


def reply_descendant(node, owner, row, context, schemas, branch_parent):
    # lydxml_env_netconf_reply enables opaque XML for the whole reply.
    # Only ok and rpc-error are children of the returned envelope.
    assert node['creation_operation'] == row['operation'] and not node['id']
    assert node['context'] and node.get('context_generation', 1) == context
    if owner['generation'] == row['output_generation']:
        assert node.get('opaque_module') == owner['opaque_module']
        if node['opaque_name'] == argument('ok'):
            assert owner['first'] == owner['tail'] and not node['first'] and not node['tail']
            assert node['prefix_format'] == 3 and not node['prefix_bound'] and not node['opaque_value']
            return
        assert node['opaque_name'] == argument('rpc-error'), 'wrong NETCONF reply child'
    if 'schema_identity' in node:
        parent = branch_parent(schemas[node['schema_identity']])
        if owner['generation'] == row['parse_parent']:
            assert parent and schemas[parent]['nodetype'] == 8192, 'expected RPC output'
            parent = schemas[parent]['parent']
        # lydxml_subtree_get_snode starts at the schema root below an opaque parent.
        assert parent == owner.get('schema_identity', 0), 'wrong reply schema parent'
    else:
        assert node['prefix_format'] == 3 and node['prefix_bound'], 'incomplete reply XML'
        if not node['opaque_prefix'] and node['opaque_module']:
            assert node['prefixes'] and node['prefixes'][0] == dict(prefix=None, uri=node['opaque_module'])
        assert not node['first'] or not node['opaque_value']
    assert bool(node.get('first')) == bool(node.get('tail')), 'inconsistent reply children'


def parse_effect(fields, row, old, bindings, nodes, schemas):
    from producer_contract import children
    # Keep input/output in the path. Choice and case have no data node.
    parents = {}
    def branch_parent(sn):
        i = sn['parent']
        path = []
        while i and i not in parents and schemas[i]['nodetype'] in (2, 128):
            assert len(path) < len(schemas), 'cyclic parse schema'
            path.append(i)
            i = schemas[i]['parent']
        result = parents.get(i, i)
        for choice in path:
            parents[choice] = result
        return result
    mode = int(fields[3])
    parent = bindings[int(fields[2])]['generation']
    n = old[parent]
    desc = schemas[n['schema_identity']]
    assert n['nodetype'] == (16 if mode == 6 else 256) and n['context'], 'wrong parse parent'
    assert (row['parse_parent'], row['parse_context'], row['parse_format'], row['parse_type'], row['parse_options']) == (
        parent, desc['context'], 2 if mode in (1, 3) else 1, {3: 7, 4: 7, 5: 6}.get(mode, 1), 0x20000), 'wrong parse entry'
    rejected_key = False
    if mode == 6:
        assert row['rc'] == 7 and n['parent'] and old[n['parent']]['nodetype'] == 1
        g, remaining = parent, 4096
        while g:
            owner = old[g]['parent']
            sn = schemas[old[g]['schema_identity']]
            assert old[g]['context'] and sn['nodetype'] in (1, 16) and remaining > 0
            remaining -= 1
            if owner:
                members = children(old, owner)
                assert g in members and branch_parent(sn) == old[owner]['schema_identity']
                remaining -= len(members)
            else:
                assert not branch_parent(sn)
            g = owner
        before = children(old, parent)
        keys = children(nodes, parent)
        assert before and old[before[0]]['key'] and old[before[0]]['schema'] == argument('k')
        # lydxml_subtree_term creates and validates the term before insertion.
        # Both a rejected value and a later missing operation return LY_EVALID.
        rejected_key = len(keys) == len(before)
        if rejected_key:
            assert len(row['diagnostics']) == 1, 'expected one key validation error'
            diagnostic = row['diagnostics'][0]
            assert diagnostic['code'] == 7 and diagnostic['context_generation'] == desc['context']
            assert diagnostic['path'].endswith(argument('/k')), 'missing key validation path'
            assert row['logs'] == [dict(code=7, level=0, line=1, msg=diagnostic['msg'], path=diagnostic['path'])]
            assert len(nodes) == len(old) + (row['allocation_scope'] == 'every-allocation')
        else:
            assert len(keys) == len(before) + 1 and keys[0] == before[0]
            assert nodes[keys[0]]['key'] and nodes[keys[1]]['key'] and keys[1] not in old
            assert nodes[keys[0]]['schema_identity'] == nodes[keys[1]]['schema_identity']
            assert nodes[keys[1]]['value'] == argument('B')
    else:
        assert not n['parent'], 'not an RPC root'
    out = row['output_generation']
    envelope_only = False
    if out:
        assert mode in (3, 4, 5) and out not in old
        envelope = nodes[out]
        assert envelope['alive'] and envelope['id'] == int(fields[1]) and envelope['creation_operation'] == row['operation']
        assert not envelope['parent'] and not envelope['next'] and envelope['prev'] == out
        envelope_only = mode == 5 and bool(envelope['first'])
        if not envelope_only:
            assert not envelope['first'] and not envelope['tail']
        module = desc['module']
        ns = next((m['namespace'] for m in row.get('modules', ()) if m['name'] == module and m['implemented']), argument('urn:m'))
        prefix = module
        if mode != 3:
            # Envelope construction preserves the literal XML name prefix.
            text = xml_content(fields[4], check_body=not row['rc'])
            opening = re.match(r'<(?:([^\s:<>/]+):)?(input|rpc-reply)(?=[\s/>])', text, re.ASCII)
            assert opening and opening[2] == ('rpc-reply' if mode == 5 else 'input'), 'missing XML envelope'
            prefix = argument(opening[1]) if opening[1] else None
        if mode == 5:
            ns = argument('urn:ietf:params:xml:ns:netconf:base:1.0')
        expected = dict(opaque_name=argument('rpc-reply' if mode == 5 else 'input'), opaque_value='',
                        opaque_module=module if mode == 3 else ns, opaque_prefix=prefix,
                        prefix_format=4 if mode == 3 else 3, prefix_bound=False, prefixes=None)
        assert_capture(envelope, expected)
        assert envelope['context'] and envelope.get('context_generation', 1) == desc['context']
    else:
        assert row['rc'] or mode not in (3, 4, 5), 'missing operation envelope'
    # The operation may touch the enclosing table on key completion.
    # No other existing component may change, even on failure.
    affected = {parent}
    if mode == 6:
        affected.add(n['parent'])
        affected.update(before)
    else:
        pending = [parent]
        while pending:
            owner = pending.pop()
            leaders = {}
            for g in children(old, owner):
                assert len(affected) < 4096 and g not in affected
                affected.add(g)
                if 'rb_root' in old[g]:
                    sid = old[g]['schema_identity']
                    assert sid not in leaders
                    leaders[sid] = (g, cursor_schema_hash(schemas[sid]))
                if old[g].get('first'):
                    pending.append(g)
            table = old[owner].get('table', {})
            if leaders and table.get('present'):
                winners = set()
                for x in table['chains']:
                    sid = old[x['generation']]['schema_identity']
                    if sid in leaders and x['hash'] == leaders[sid][1]:
                        assert sid not in winners and x['generation'] == leaders[sid][0], 'competing parse leader'
                        winners.add(sid)
                assert winners == leaders.keys(), 'missing parse leader'
    # Neither a rejected key nor an ok/rpc-error reply can change the
    # original subtree, including its table and occurrence identities.
    unchanged = old if envelope_only or rejected_key else old.keys() - affected
    for g in unchanged:
        assert old[g] == nodes[g], 'unrelated parse mutation'
    reachable = set()
    pending = [out if envelope_only else parent]
    while pending:
        owner = pending.pop()
        for g in children(nodes, owner):
            assert len(reachable) < 4096 and g not in reachable
            reachable.add(g)
            if mode == 5 and (envelope_only or g not in old):
                reply_descendant(nodes[g], nodes[owner], row, desc['context'], schemas, branch_parent)
            elif owner == parent and g not in old and mode != 6:
                assert 'schema_identity' in nodes[g], 'expected RPC input schema'
                branch = schemas[branch_parent(schemas[nodes[g]['schema_identity']])]
                assert branch['parent'] == n['schema_identity'] and branch['nodetype'] == 4096
            if nodes[g].get('first'):
                pending.append(g)
    assert all(g == out or not nodes[g]['alive'] or g in reachable for g in nodes.keys() - old), 'wrong insertion destination'


def validate(script, rows, refs=None, *, project=True, read_context=None, dirty=None, comparison=None, events=None, pending_eof=False):
    directives = {}
    req = requests(script, directives=directives)
    assert all(f[0] in COMMANDS for f in req), 'unknown request command'
    boundary_policy(req, rows, allow_remote=True)
    if rows and rows[-1]['event'] in BOUNDARIES:
        # The driver never reads the suffix after a semantic stop.
        req = req[:rows[-1]['operation']]
    if any(r['event'] == 'repeat-key' for r in rows):
        assert req[-1][0] == 'repeat-key' and all(f[0] != 'repeat-key' for f in req[:-1]), 'request after repeated key'
        assert len(req)+1 not in directives, 'reuse after repeated key'
    for fields in req: request_contract(fields)
    stopped = rows and rows[-1]['event'] in BOUNDARIES
    if not stopped and not pending_eof:
        assert len(req)+1 not in directives, 'outstanding reuse directive'
    for i, fields in enumerate(req, 1):
        if fields[0] == 'parse-op' and int(fields[3]) == 6:
            assert i == len(req), 'request after key cleanup'
    expected_requests = [[]] + [request_evidence(fields) for fields in req]
    inferred_context = any(f[0].startswith('read-') or f[0] in ('equal', 'context', 'context-keyless') for f in req)
    assert read_context is None or type(read_context) is bool, 'invalid read-context mode'
    assert read_context is not False or not inferred_context, 'read-context mode contradicts requests'
    read_context_evidence = inferred_context if read_context is None else read_context
    assert rows and rows[0]['event'] == 'driver.ready.actual-children-callback', 'missing bootstrap evidence'
    assert rows[0]['operation'] == 0 and sum(r['event'] == 'driver.ready.actual-children-callback' for r in rows) == 1, 'invalid bootstrap count/operation'
    # Match the trusted request before consulting the trace. Reject missing
    # callbacks by count before expanding the remaining nested snapshots.
    move = None
    if 4 <= len(req) <= 24 and req[0][0] in ('root','context') and any(f[0] in ('attach', 'before', 'detach-siblings', 'dup') for f in req):
        from move_contract import profile
        move = profile(req)
        if move and events is not None:
            hooks = events and rows[0]['allocation_scope'] == 'every-allocation'
            assert len(rows) == 1+sum(hooks or not step[2] for step in move.steps), 'move callback inventory'
    # Check every closed layout before walking history. A malformed late row
    # must not require constructing all earlier registries just to reject it.
    for row in rows:
        event, operation = row['event'], row.get('operation', 0)
        assert type(operation) is int, 'invalid operation type'
        assert 0 <= operation <= len(req), 'invalid request operation'
        assert operation or event == 'driver.ready.actual-children-callback', 'record without executing request'
        assert row['request'] == expected_requests[operation], 'wrong request arguments'
    module_mode = None
    for row in rows:
        event, operation = row['event'], row.get('operation', 0)
        command = 0 < operation <= len(req) and event == req[operation - 1][0]
        assert event not in COMMANDS or command, 'command at wrong request'
        if event.startswith(('move.', 'lyds_merge_nodes2_')):
            assert (operation and req[operation-1][0] == 'attach' and events is not False and
                    rows[0]['allocation_scope'] == 'every-allocation' and not row['rc']), 'unexpected move callback'
            assert move is not None, 'move callback outside scheduled replay'
        shape(row, command or event == 'driver.ready.actual-children-callback', read_context_evidence)
        if 'nodes' in row:
            if module_mode is None:
                module_mode = read_context_evidence or any('module' in n for n in row['nodes'])
            assert all(('module' in n) == module_mode for n in row['nodes'] if 'schema' in n), 'schema mode drift'
    # A reuse notice may precede discovery in a quiet native call, but its
    # first following snapshot must belong to this operation. Never borrow
    # allocation/retirement evidence from a later request.
    next_snapshots, upcoming = {}, None
    for index in range(len(rows) - 1, -1, -1):
        if 'nodes' in rows[index]: upcoming = rows[index]
        if rows[index]['event'] in ('allocation.address-reuse', 'table.address-reuse'):
            next_snapshots[index] = upcoming
    headers = [line[14:] for line in script.split('\n', 2)[:2] if line.startswith('# prefix-case ')]
    case = headers[0] if headers else None
    if headers:
        assert len(headers) == 1 and case in PREFIX_CASES, 'unknown prefix case'
        # A caller may replay just an accepted prefix before a refusal or
        # watchdog stop. Full-case completion belongs to the case runner.
        assert {i for i, f in enumerate(req, 1) if f[0] == 'parse-xml'} <= PREFIX_CASES[case].keys(), 'wrong prefix schedule'
    context_number, modules, copies = 1, None, {}
    instrumented = rows[0]['allocation_scope'] == 'every-allocation'
    # Legacy offline traces may have no launch metadata. Live callers
    # supply the requested mode even if every copy hook disappeared.
    verbose = events if events is not None else any(
        'nodes' in r and r['event'].endswith(('.before', '.after')) for r in rows)
    if move:
        from move_contract import compare
        compare(move, rows, instrumented and verbose)
    compared, history, captures = {}, [], {}
    prefix_update = prefix_verdict = None
    replay = comparison or Comparison()
    checking = any(f[0] in ('equal', 'read-instance', 'read-value') for f in req)
    previous, provenance, labels, retired, table_owners, serials = {}, {}, {}, set(), {}, {}
    previous_tables, bindings, keys, indexes, creations = {}, {}, {}, Counter(), {}
    normalized, last_nodes, completed_nodes, completed_bindings = {}, {}, {}, {}
    completed_row = {}
    schemas, schema_keys, schema_nodes = {}, {}, {}
    position = None
    retained = False
    reserved, replacement = None, None
    table_reserved, table_replacement, table_next = None, None, None
    ordinals = Counter()
    hash_pair = None
    results, completed_operation, generic_present = {}, 0, False
    reuse_snapshot, reuse_nodes, reuse_tables = None, {}, {}
    for row_index, row in enumerate(rows):
        event, operation = row['event'], row.get('operation', 0)
        boundary_snapshot = event in BOUNDARIES and 'nodes' in row
        unsafe = event == 'boundary.retained-dangling-links'
        if unsafe:
            assert row is rows[-1] and req[operation - 1][0] in ('free', 'free-root'), 'invalid unsafe boundary'
        command = 0 < operation <= len(req) and event == req[operation - 1][0]
        assert operation == (completed_operation + 1 if operation else 0), 'out-of-order operation'
        if operation:
            fields = req[operation - 1]
            if rows[row_index-1]['operation'] != operation:
                actions = directives.get(operation, ())
                if fields[0] == 'parse-op':
                    assert not (actions or reserved or table_reserved), 'reuse across parse-op'
                for directive, *args in actions:
                    if directive not in ('reuse-table-free', 'reuse-table-next'):
                        continue
                    assert len(args) == 1 and re.fullmatch(r'\+?[0-9]+', args[0])
                    owner = completed_bindings[int(args[0])]['generation']
                    n = completed_nodes[owner]
                    assert n['alive'] and n['nodetype'] & INNER_NODE_TYPES
                    if directive == 'reuse-table-free':
                        assert not table_reserved and n['table']['present']
                        table_reserved = n['table']['identity']
                    else:
                        from producer_contract import children
                        assert table_reserved and not table_next and fields[0] == 'term' and len(fields) < 7
                        assert completed_bindings[int(fields[2])]['generation'] == owner
                        assert not n['table']['present'] and len(children(completed_nodes, owner)) == 3
                        table_next = owner
            if fields[0] in BOUNDARY_COMMANDS['boundary.tombstoned-semantic-probe'] - SELECTIONS:
                assert retained == (event == 'boundary.tombstoned-semantic-probe'), 'wrong retained occurrence stop'
            if fields[0] in PREPARED_OUTPUTS:
                old = completed_bindings.get(int(fields[1]))
                assert not old or not old['generation'] or not completed_nodes[old['generation']]['alive'], 'occupied output handle'
            result_kind = COMMAND_RESULTS.get(fields[0])
            if event in PRE_ENTRY:
                assert rows[row_index - 1]['operation'] < operation, 'native entry before refusal'
            if fields[0] in CURSOR_READS:
                assert command or event == result_kind or event in PRE_ENTRY, 'intermediate cursor event'
            if fields[0] in SELECTIONS and (event == result_kind or event in PRE_ENTRY):
                operands = selection_inputs(fields, row, completed_bindings, completed_nodes, retained)
            if event in COMMAND_RESULTS.values():
                assert operation == completed_operation + 1 and event == result_kind, 'result at wrong request'
                assert operation not in results, 'duplicate result'
                results[operation] = row
            if command:
                assert operation == completed_operation + 1, 'duplicate completed command'
                assert (operation in results) == bool(result_kind), 'missing/unexpected request result'
                if result_kind and 'rc' in results[operation]:
                    assert results[operation]['rc'] == row['rc'], 'result/command status mismatch'
                completed_operation = operation
        # Snapshot obligations come from the protocol/request, never field presence.
        if command or event == 'driver.ready.actual-children-callback':
            assert isinstance(row.get('nodes'), list), 'missing required snapshot nodes'
        if event == 'read.cursor':
            position = cursor_step(row, fields[1], position, completed_nodes)
        if event.startswith('read.selection.'):
            fields = req[operation - 1]
            assert event == 'read.selection.' + fields[0].removeprefix('read-'), 'wrong selection request'
            start, target, owner = operands
            assert (row['start_generation'], row['target_generation']) == (start, target), 'wrong selection operand binding'
            assert row['queried_parent'] == owner, 'wrong selection queried parent'
            if fields[0] == 'read-value':
                assert row['value'] == (argument(fields[4]) if len(fields) > 4 else None), 'wrong selection value'
            if fields[0] == 'read-opaque':
                assert row['name'] == argument(fields[4] if len(fields) > 4 else 'unknown'), 'wrong selection name'
            expected = completed_nodes[owner].get('table', {'present': False}) if owner else {'present': False}
            assert row['before'] == row['after'] == expected, 'wrong selection storage/identity/continuity'
            for _, table in table_records(row):
                if not table['present']: continue
                t = table['identity']
                assert type(t) is int and t > 0 and previous_tables[t]['alive'], 'invalid selection table identity'
                assert table_owners[t] == ('node', owner), 'wrong selection table owner'
                for x in table['chains']:
                    assert type(x['occurrence']) is int and x['occurrence'] > 0, 'missing selection occurrence'
                    assert serials[x['occurrence']] == (t, x['generation'], x['hash']), 'wrong selection occurrence'
            winner = row['winner']
            safe = fields[0] == 'read-run'
            schema = None
            if fields[0] in ('read-run', 'read-schema', 'read-opaque'):
                expected = cursor_selection(row, completed_nodes, schemas)
                if fields[0] != 'read-opaque':
                    schema = completed_nodes[row['target_generation']]['schema_identity']
                if safe and expected and completed_nodes[expected].get('schema_identity') != schema:
                    expected = 0
                assert (winner, row['rc']) == (expected, 0 if expected else 5), 'wrong cursor selection'
            else:
                calls = [tuple(c) for c in row['comparisons']] if 'comparisons' in row else None
                replay.start(completed_nodes, schemas, calls)
                assert (winner, row['rc']) == replay.selection(row), 'wrong instance selection'
                assert replay.used == len(calls or ()), 'extra selection comparison'
                public_operand(row, completed_nodes, history, instrumented)
                history.clear()
            position = operation, winner, row['next_generation'], schema, safe
            if not start:
                assert (row['rc'], winner) == (5, 0), 'null sibling must return ENOTFOUND'
            assert row['rc'] != 0 or winner, 'successful selection without winner'
            assert not winner or row['rc'] == 0, 'failed selection with winner'
            for field, label in (('winner', 'winner_script'), ('current_parent', 'parent_script'), ('next_generation', 'next_script')):
                g = row[field]
                assert not g or (g in keys and last_nodes[g]['alive']), 'invalid selection reference'
                assert row[label] == (last_nodes[g]['id'] if g else 0), 'wrong selection label'
            if winner:
                assert row['current_parent'] == last_nodes[winner]['parent'] and row['next_generation'] == last_nodes[winner]['next'], 'wrong selection links'
            else:
                assert row['current_parent'] == row['next_generation'] == 0, 'links without winner'
        if 'nodes' not in row:
            # Shape validation above dispatches by event, never payload presence.
            # Preserve every semantic result field; local table/occurrence IDs
            # have already been bound to the retained snapshot registry.
            def read_ref(g):
                assert not g or g in keys, 'unbound result reference'
                return keys[g] if g else 0
            def read_table(t):
                if not t['present']: return t
                return {k: ([{a: read_ref(b) if a == 'generation' else b for a, b in x.items() if a != 'occurrence'} for x in v]
                            if k == 'chains' else v)
                        for k, v in t.items() if k not in ('identity', 'continuity')}
            references = {'from_generation', 'prev_generation', 'generation', 'start_generation', 'target_generation', 'left_generation', 'right_generation', 'winner', 'current_parent', 'next_generation', 'queried_parent', 'target', 'supplied', 'schema_winner', 'instance_winner', 'value_winner'}
            if project and event not in ('read.compare', 'allocation.address-reuse', 'table.address-reuse'):
                normalized[operation, event + '.complete'] = {k: read_ref(v) if k in references else read_table(v) if k in ('before', 'after') else v for k, v in row.items() if k not in ('comparisons', 'temporary', 'observed')}
            if event in ('read.null', 'read.schema'):
                fields = req[operation - 1]
                assert fields[0] == ('schema' if event == 'read.schema' else 'null-reads'), 'read at wrong operation'
                for field, index in (('queried_parent', 1), ('target', 2)):
                    g = completed_bindings[int(fields[index])]['generation']
                    assert row[field] == g and g in keys and last_nodes[g]['alive'], 'wrong requested ' + field
            if event in ('read.instance', 'read.opaque'):
                # These are finite native dispatch controls, not a G2 general
                # comparison model. Their exact winners/order are pinned by the
                # sweep independently on each side before control comparison.
                supplied, winner, parent = row['supplied'], row['winner'], row['current_parent']
                fields = req[operation - 1]
                assert fields[0] == ('instance' if event == 'read.instance' else 'opaq-find'), 'read at wrong operation'
                handle = int(fields[1])
                expected_start = completed_bindings[handle]['generation'] if handle else 0
                assert supplied == expected_start, 'read skipped/replaced requested start'
                if event == 'read.instance':
                    target = completed_bindings[int(fields[2])]['generation']
                    assert row['target'] == target and target in keys and last_nodes[target]['alive'], 'wrong requested target'
                else:
                    assert row['name'] == argument(fields[2]), 'wrong opaque name'
                for g in (supplied, winner, parent):
                    assert not g or (g in keys and last_nodes[g]['alive']), 'invalid read identity'
                if not supplied:
                    assert (winner, row['rc'], parent) == (0, 5, 0), 'null sibling must return ENOTFOUND'
                assert row['rc'] == (0 if winner else 5), 'wrong read status'
                assert winner or parent == 0, 'parent without winner'
                assert not winner or last_nodes[winner]['parent'] == parent, 'wrong current parent'
                assert row['before'] == row['after'], 'lookup mutated storage'
                owner = last_nodes[supplied]['parent'] if supplied else 0
                expected_table = last_nodes[owner].get('table', {'present': False}) if owner else {'present': False}
                assert row['before'] == expected_table, 'wrong queried storage'
                normalized[operation, event] = (operation, row['rc'], keys.get(supplied, 0), keys.get(winner, 0), keys.get(parent, 0),
                                                keys[target] if event == 'read.instance' else row['name'])
            if event == 'read.compare':
                assert instrumented and fields[0] in ('instance', 'equal'), 'comparison at wrong operation'
                assert operation not in results and operation == completed_operation + 1, 'late comparison entry'
                assert all(not g or (g in keys and last_nodes[g]['alive']) for g in (row['left'], row['right'])), 'retired comparison operand'
                if fields[0] == 'equal' and operation not in compared:
                    args = tuple(completed_bindings[h]['generation'] if h else 0 for h in map(int, fields[1:3]))
                    assert (row['left'], row['right'], row['options']) == (*args, int(fields[3])), 'wrong native comparison order'
                    compared[operation] = row_index
                else:
                    assert all(g in keys and last_nodes[g]['alive'] for g in (row['left'], row['right'])), 'invalid comparison operands'
                    if fields[0] == 'equal':
                        # Only keyed lists and config leaf-lists enter this
                        # lookup. Neither takes the duplicate-instance branch.
                        assert int(fields[3]) & 1 and row['options'] == 0, 'unexpected nested comparison'
            if event == 'read.null':
                parent = row['queried_parent']
                assert last_nodes[parent]['alive'] and last_nodes[parent]['first'] == 0, 'non-null supplied sibling'
                assert row['before'] == row['after'] == last_nodes[parent]['table'], 'null read changed retained history'
                for kind in ('schema', 'instance', 'value'):
                    assert (row[kind + '_winner'], row[kind + '_rc']) == (0, 5), 'null sibling must return ENOTFOUND'
                normalized[operation, event] = (operation, keys[parent], 0, 5)
            if event in ('allocation.address-reuse', 'table.address-reuse'):
                following = next_snapshots[row_index]
                assert following and following['operation'] == operation, 'reuse lacks current-operation snapshot'
                # Quiet native calls can emit many reuse notices before one
                # snapshot. Index that snapshot once for both allocation kinds.
                if following is not reuse_snapshot:
                    reuse_snapshot = following
                    reuse_nodes = {n['generation']: n for n in following['nodes']}
                    reuse_tables = {t['identity']: t for t in following['tables']}
            if event == 'allocation.address-reuse':
                old, new = row['old_generation'], row['new_generation']
                observed = reuse_nodes
                assert 0 < old < new and old in observed and new in observed and not observed[old]['alive'], 'invalid reuse identities'
                assert new not in last_nodes and observed[new]['creation_operation'] == operation, 'reuse replacement not born in operation'
                assert old in last_nodes or observed[old]['creation_operation'] == operation, 'reuse of unobserved past allocation'
                if reserved and old == reserved[0]:
                    assert not replacement, 'duplicate reserved address reuse'
                    replacement = new
            if event == 'table.address-reuse':
                old, new = row['old_identity'], row['new_identity']
                observed = reuse_tables
                assert 0 < old < new and old in observed and new in observed and not observed[old]['alive'] and observed[new]['alive'], 'invalid table reuse identities'
                assert new not in previous_tables, 'already observed table replacement'
                if table_reserved == old:
                    assert table_next and not table_replacement, 'unrequested table replacement'
                    table_replacement = new

            if event == 'boundary.tombstoned-handle':
                g = row['generation']
                requested = input_handles(req[operation - 1])
                assert row['handle'] in requested, 'unrequested tombstone handle'
                for h in requested:
                    if not h: continue
                    assert h in completed_bindings and completed_bindings[h]['generation'], 'unbound input before tombstone'
                    if not completed_nodes[completed_bindings[h]['generation']]['alive']:
                        assert row['handle'] == h, 'wrong tombstone check order'
                        break
                assert g in last_nodes and not last_nodes[g]['alive'] and bindings[row['handle']]['generation'] == g, 'invalid tombstone probe'
            if event == 'read.equal':
                fields = req[operation - 1]
                assert (operation in compared) == instrumented, 'missing native comparison entry'
                assert fields[0] == 'equal' and row['options'] == int(fields[3]), 'wrong comparison request'
                operands = []
                for field, handle in zip(('left_generation', 'right_generation'), map(int, fields[1:3]), strict=True):
                    g = row[field]
                    assert type(g) is int and g == (bindings[handle]['generation'] if handle else 0), 'wrong comparison operand binding'
                    assert not g or (g in last_nodes and last_nodes[g]['alive'] and g in keys), 'invalid comparison operand'
                    operands.append(keys[g] if g else 0)
                calls = None
                if instrumented:
                    calls = [(r['left'], r['right'], r['options']) for r in rows[compared[operation]+1:row_index]
                             if r['event'] == 'read.compare']
                replay.start(completed_nodes, schemas, calls)
                equal = replay.single(row['left_generation'], row['right_generation'], row['options'])
                assert replay.used == len(calls or ()), 'extra nested comparison'
                assert row['rc'] == (0 if equal else 11), 'wrong incremental equality'
                normalized[operation, event] = (operation, row['rc'], *operands, row['options'])
            if event in ('read.schema', 'read.first-sibling'):

                def live(g):
                    assert g == 0 or (g in last_nodes and last_nodes[g]['alive'] and g in keys), ('invalid read identity', g)
                    return keys[g] if g else 0
                winner = row['winner']
                live(winner)
                if event == 'read.schema':
                    assert row['rc'] == (0 if winner else 5), 'wrong schema status'
                    assert winner or row['current_parent'] == 0, 'parent without winner'
                    parent = row['queried_parent']
                    live(parent); live(row['current_parent'])
                    assert not winner or last_nodes[winner]['parent'] == row['current_parent'], 'wrong current parent'
                    # §2.1 preflight precedes table selection and target
                    # preparation. Storage evidence is still checked below.
                    assert parent == completed_bindings[int(fields[1])]['generation'], 'wrong schema owner'
                    target = completed_bindings[int(fields[2])]['generation']
                    assert row['target'] == target, 'wrong schema operand'
                    assert row['schema_hash'] == cursor_schema_hash(schemas[last_nodes[target]['schema_identity']]), 'wrong schema query hash'
                    first = last_nodes[parent]['first']
                    if not first:
                        assert (winner, row['rc'], row['current_parent']) == (0, 5, 0), 'null sibling must return ENOTFOUND'
                    # Independently resolve the schema lookup through the recorded
                    # table run, or physical siblings when no table exists.
                    assert row['before'] == row['after'], 'lookup mutated storage'
                    table = row['before']
                    assert table == last_nodes[parent]['table'], 'wrong queried storage'
                    for _, t in table_records(row):
                        if not t['present']: continue
                        assert t['identity'] > 0 and t['identity'] in previous_tables and previous_tables[t['identity']]['alive'], 'invalid read table identity'
                        assert len(t['chains']) == t['used'], 'incomplete read occurrences'
                        for x in t['chains']:
                            assert x['generation'] in last_nodes and x['generation'] > 0 and x['occurrence'] > 0, 'invalid read occurrence'
                            assert x['alive'] == last_nodes[x['generation']]['alive'], 'invalid read liveness'
                            assert serials.get(x['occurrence']) == (t['identity'], x['generation'], x['hash']), 'unknown read occurrence'

                    if not first:
                        normalized[operation, event] = (operation, row['rc'], live(parent), 0, 0)
                        continue
                    target = bindings[int(req[operation - 1][2])]['generation']
                    schema = last_nodes[target]['schema_identity']
                    def matches(g):
                        n = last_nodes[g]
                        candidate = n.get('schema_identity')
                        if not candidate: return False
                        if schemas[candidate]['context'] == schemas[schema]['context']:
                            return candidate == schema
                        # Native table callback compares complete schema ancestry
                        # across contexts; the linear path compares names only.
                        left, right = candidate, schema
                        while left and right:
                            a, b = schemas[left], schemas[right]
                            if (a['module'], a['name']) != (b['module'], b['name']): return False
                            if not table['present']: return True
                            if a['nodetype'] != b['nodetype']: return False
                            left, right = a['parent'], b['parent']
                        return left == right
                    if table['present']:
                        candidates = [x['generation'] for x in table['chains'] if x['hash'] == row['schema_hash'] and matches(x['generation'])]
                        assert not winner or winner in candidates, 'winner outside queried schema run'
                    else:
                        candidates, g, seen = [], last_nodes[parent]['first'], set()
                        while g and last_nodes[g].get('schema'):
                            assert g not in seen and len(seen) < 4096, 'schema sibling traversal limit/cycle'
                            seen.add(g)
                            if matches(g): candidates.append(g)
                            g = last_nodes[g]['next']
                    assert winner == (candidates[0] if candidates else 0), 'wrong schema winner'
                    assert row['rc'] == (0 if winner else 5), 'wrong schema status'
                    normalized[operation, event] = (operation, row['rc'], live(parent), live(winner), live(row['current_parent']))
                else:
                    assert req[operation - 1][0] == 'rewind', 'rewind at wrong operation'
                    h = int(req[operation - 1][1]); g = bindings[h]['generation']
                    if last_nodes[g]['parent']:
                        expected = last_nodes[last_nodes[g]['parent']]['first']
                    else:
                        expected, seen = g, set()
                        while last_nodes[expected]['prev'] and last_nodes[last_nodes[expected]['prev']]['next']:
                            assert expected not in seen and len(seen) < 4096, 'sibling traversal limit/cycle'
                            seen.add(expected); expected = last_nodes[expected]['prev']
                    assert winner == expected, 'wrong first sibling'
                    normalized[operation, event] = (operation, live(winner))
            continue
        if row is reuse_snapshot:
            reuse_snapshot, reuse_nodes, reuse_tables = None, {}, {}
        if command and event == 'new':
            generic_present = row['rc'] == 0
        if event == 'boundary.new-null':
            generic_present = False
        if command or event.startswith('boundary.'):
            assert ('table' in row) == generic_present, 'missing/unrequested generic storage'
            if generic_present: assert row['table']['present'], 'missing generic storage'
        assert 'diagnostics' in row and isinstance(row['diagnostics'], list), 'missing diagnostics'
        for diagnostic in row['diagnostics']:
            assert {'code', 'context_generation'} <= diagnostic.keys(), 'missing diagnostic context identity'
            assert type(diagnostic['code']) is int and type(diagnostic['context_generation']) is int and 0 < diagnostic['context_generation'] < 16, 'invalid diagnostic identity'
        if read_context_evidence: assert 'modules' in row, 'missing read context evidence'
        assert row['allocation_scope'] in ('every-allocation', 'survivors-and-observed-frees')
        assert type(row['node_count']) is int and 0 < row['node_count'] < 65536, 'invalid allocation count'
        assert type(row['table_count']) is int and 0 <= row['table_count'] < 65536, 'invalid table count'
        assert row['allocation_scope'] == rows[0]['allocation_scope'], 'allocation coverage drift'
        if command and event in ('context', 'context-keyless'):
            context_number += 1
            modules = None
        if 'modules' in row:
            if modules is None:
                assert operation == 0 or command, 'intermediate context inventory'
                modules = replay.modules[context_number] = row['modules']
                if case: prefix_modules(modules, case, context_number)
            else:
                assert row['modules'] == modules, 'module inventory drift'
        nodes = {n['generation']: n for n in row['nodes']}
        if operation and fields[0] == 'read-value' and not command:
            assert instrumented and operation not in results, 'unexpected value construction snapshot'
            history.append((event, nodes))
        registry_schemas = {s['identity']: s for s in row['schemas']}
        assert len(registry_schemas) == len(row['schemas']), 'collapsed schema registry'
        assert set(registry_schemas) == set(range(1, len(registry_schemas) + 1)), 'invalid schema registry'
        assert schemas.keys() <= registry_schemas.keys(), 'lost schema registry'
        current_schema_keys, unique_schemas = {}, set()
        for s, record in sorted(registry_schemas.items()):
            context = record['context']
            assert type(s) is int and s > 0 and type(context) is int and 0 < context < 16, 'invalid schema identity/context'
            assert context == 1 or read_context_evidence, 'invalid schema identity/context'
            assert record['module'] and record['name'] and record['nodetype'] > 0, 'incomplete schema descriptor'
            parent = record['parent']
            assert type(parent) is int and 0 <= parent < s, 'invalid compiled schema ancestry'
            key = (record['context'], record['module'], record['name'], record['nodetype'], current_schema_keys.get(parent))
            assert key not in unique_schemas, 'split compiled schema identity'
            unique_schemas.add(key)
            assert s not in schemas or schemas[s] == record, 'schema registry drift'
            current_schema_keys[s] = (*key, record.get("dispatch"))
        schemas, schema_keys = registry_schemas, current_schema_keys
        for field in ('node_generation', 'source_generation', 'working_rb_root', 'output_generation'):
            ref = row.get(field, 0)
            assert type(ref) is int and (not ref or ref in nodes), ('invalid event reference', field)
        assert len(nodes) == len(row['nodes']) == row['node_count'] and previous.keys() <= nodes.keys(), 'missing/duplicate allocation evidence'
        assert set(nodes) == set(range(1, row['node_count'] + 1)), 'generation gap'
        bootstrap = [n for n in nodes.values() if n['creation_operation'] == 0]
        assert len(bootstrap) == 5 and all(n['alive'] for n in bootstrap), 'missing bootstrap identities'
        seed = [n for n in bootstrap if n.get('nodetype', 0) & INNER_NODE_TYPES and not n['parent']]
        assert len(seed) == 1, 'missing bootstrap root'
        seed_table = seed[0]['table']
        assert seed_table['present'] and seed_table['identity'] == 1 and seed_table['used'] == 5 and seed_table['size'] == 8, 'missing bootstrap table evidence'
        updates = []
        has_payload = False
        for g, n in nodes.items():
            if event == 'equal' and n.get('nodetype') in ANY_NODE_TYPES and (n['first'] or n['value'] is not None):
                has_payload = True
            if command and checking and event not in CURSOR_READS and event not in ('equal', 'read-value', 'child', 'rewind') and g in completed_nodes and completed_nodes[g] != n:
                updates.append(g)
            assert type(g) is int and g > 0 and n['creation_ordinal'] > 0 and 0 <= n['creation_operation'] <= operation, 'invalid allocation provenance'
            creation = n['creation_operation'], n['creation_ordinal']
            assert creations.setdefault(creation, g) == g, 'ambiguous allocation provenance'
            if g not in provenance:
                ordinals[operation] += 1
                assert creation == (operation, ordinals[operation]), 'wrong allocation operation/ordinal'
                creator = fields[0] if operation else None
                if creator not in (*PAYLOAD_COPIES, 'insert', 'remove') or not instrumented:
                    assert not n['source'], 'unexpected allocation source'
                if creator in ('any-text', 'any-copy'):
                    assert n['attempt'] == 0, 'unexpected any allocation attempt'
                if creator in ('dup', 'dup-to-context', 'parse', 'parse-xml', 'opaque-invalid-xml', 'new-path', 'repeat-key', 'key-step', 'parse-op', 'term', 'list', 'root', 'opaque', 'insert', 'remove'):
                    assert n['attempt'] == int(fields[1]), 'wrong allocation attempt'
            origin = (*creation, n['source'], n['attempt'])
            assert provenance.setdefault(g, origin) == origin, 'mutable provenance'
            if n['source']: assert n['source'] in nodes and n['source'] < g, 'invalid source'
            if g in labels and labels[g]: assert labels[g] == n['id'], 'overwritten allocation label'
            if n['id']:
                assert n['creation_operation'] > 0 and n['attempt'] == n['id'], 'label not allocation provenance'
                if not labels.get(g):
                    assert n['creation_operation'] == operation, 'late alias changed provenance'
                    assert any(b['handle'] == n['id'] and b['generation'] == g for b in row['bindings']), 'incidental allocation label'
            labels[g] = n['id']
            assert g not in retired or not n['alive'], 'revived tombstone'
            if not n['alive']: retired.add(g)
            if n['alive']:
                if n.get('current') == 'constructing':
                    assert not command and not boundary_snapshot and fields[0] in PAYLOAD_COPIES and instrumented, 'unfinished node'
                    assert n['creation_operation'] == operation and g not in completed_nodes and completed_nodes[n['source']].get('prefix_format'), 'invalid construction'
                    assert g not in previous or previous[g].get('current') == 'constructing', 'restarted construction'
                    continue
                if unsafe and n['creation_operation']:
                    assert n['current'] == 'unsafe-native-links', 'missing unsafe availability'
                    continue
                assert n.get('current') != 'unsafe-native-links', 'unsafe current state outside boundary'
                assert {'context', 'hash', 'flags', 'parent', 'prev', 'next', 'metadata'} <= n.keys(), 'missing live node state'
                if read_context_evidence or 'modules' in row:
                    assert 'context_generation' in n and type(n['context_generation']) is int and 0 < n['context_generation'] < 16, 'missing read context identity'
                if n.get('schema'):
                    assert {'nodetype', 'key'} <= n.keys(), 'missing native node kind'
                    if n['nodetype'] & TERM_NODE_TYPES: assert 'value' in n, 'missing terminal value'
                else:
                    assert {'first', 'tail', 'prefix_format', 'prefix_bound'} <= n.keys(), 'missing opaque state'
                    if 'prefix_format' in previous.get(g, {}):
                        assert n.get('context_generation') == previous[g].get('context_generation'), 'opaque context changed'
                    assert n.get('context_generation', 1) <= context_number and n['context'] == int(n.get('context_generation', 1) == context_number), 'wrong current prefix context'
                if operation and fields[0] == 'prefix-replace' and g == completed_bindings[int(fields[1])]['generation'] and (command or event == 'prefix.replace.after'):
                    captures.pop(g, None)
                elif g in captures:
                    assert n.get('context_generation') == captures[g].get('context_generation'), 'capture context drift'
                    # lydxml_subtree_opaq links an opaque reply node before
                    # binding its text and prefixes, after all its children.
                    if (not captures[g]['prefix_bound'] and n.get('prefix_bound') and n['parent'] and
                            n['creation_operation'] == operation and fields[0] == 'parse-op' and int(fields[3]) == 5):
                        assert_capture(captures[g], n | dict(opaque_value='', prefix_bound=False, prefixes=None))
                        captures[g] = n
                    else:
                        assert_capture(n, captures[g])
                elif 'prefix_format' in n and (n['prefix_bound'] or n['prefix_format'] == 4 or operation and fields[0] == 'parse-op') and copies.get(g, 0) == 0:
                    captures[g] = n
                if g in completed_nodes and 'prefix_format' in completed_nodes[g] and not (
                        fields[0] == 'prefix-replace' and g == completed_bindings[int(fields[1])]['generation'] and
                        (command or event == 'prefix.replace.after')):
                    assert_capture(n, completed_nodes[g])
                    assert n['hints'] == completed_nodes[g]['hints'], 'opaque hints changed'
                    assert n.get('context_generation') == completed_nodes[g].get('context_generation'), 'opaque context changed'
                if g in copies and copies[g] == 0:
                    assert_capture(n, completed_nodes[n['source']])
                if n.get('schema'):
                    s = n['schema_identity']
                    assert type(s) is int and s > 0 and s in schemas, 'missing schema identity'
                    descriptor = schemas[s]
                    assert (n['schema'], n['nodetype'], n.get('context_generation', n['context'])) == (descriptor['name'], descriptor['nodetype'], descriptor['context']), 'node/schema descriptor mismatch'
                    assert 'module' not in n or n['module'] == descriptor['module'], 'node/schema module mismatch'
                    assert schema_nodes.setdefault(g, s) == s, 'node/schema identity drift'
                # libyang v5.8.6 tree_data.h:LYD_NODE_INNER / tree_schema.h.
                if n.get('nodetype', 0) & INNER_NODE_TYPES:
                    assert {'first', 'tail', 'table'} <= n.keys(), 'missing inner-node table evidence'
                for field in ('parent', 'prev', 'next', 'first', 'tail', 'rb_root', 'rb_stored_root'):
                    ref = n.get(field, 0)
                    assert ref == 0 or ref in nodes, ('missing link identity', field, ref)
                    if command: assert ref == 0 or nodes[ref]['alive'], ('live link to tombstone', field, ref)
                for slot in n.get('rb_slots', ()):
                    assert slot['owner'] == g and slot['origin'] in nodes
                    for field in ('rb_root', 'rb_stored_root'):
                        assert not slot[field] or slot[field] in nodes
                for member in (m for slot in n.get('rb_slots', (n,)) for m in slot.get('rb', ())):
                    for field in ('owner', 'node', 'parent', 'left', 'right'):
                        ref = member[field]
                        assert not ref or ref in nodes, 'missing RB identity'
                        if command: assert not ref or nodes[ref]['alive'], 'RB tombstone'
        # Native replay can intentionally retain foreign sibling links and
        # stale child endpoints. Preserve them as evidence; graph consumers
        # below enforce their own visited/4096 traversal allowance instead of
        # assuming that every completed snapshot is a consistent native tree.
        live_labels = [n['id'] for n in nodes.values() if n['alive'] and n['id']]
        assert len(set(live_labels)) == len(live_labels), 'ambiguous allocation labels'
        registry = {t['identity']: t for t in row['tables']}
        assert len(registry) == len(row['tables']) == row['table_count'], 'missing table registry'
        assert set(registry) == set(range(1, row['table_count'] + 1)), 'invalid/collapsed table identity'
        if boundary_snapshot and event in STABLE_STORAGE_BOUNDARIES | {'boundary.retained-dangling-links', 'boundary.new-null'}:
            # Destruction/allocation failure may retire storage, but cannot
            # allocate a replacement table. Unsafe links expose registry only.
            assert row['table_count'] <= completed_row['table_count'], 'terminal allocated replacement table identity'
        for entry in registry.values():
            assert ('storage' in entry) == (unsafe and entry['alive']), 'unexpected registry storage presence'
        if unsafe:
            for t, entry in registry.items():
                if entry['alive']:
                    assert entry['storage']['present'] and entry['storage']['identity'] == t, 'missing retained table evidence'
        for t, old in previous_tables.items():
            assert t in registry and (old['alive'] or not registry[t]['alive']), 'revived/lost table'
        if command: retained = False
        for owner, table in table_records(row):
            if not table['present']: continue
            t = table['identity']
            assert type(t) is int and t > 0 and t in registry, 'invalid table identity'
            if table.get('retired'):
                assert not registry[t]['alive'] and not command, 'retired table referenced as live storage'
                continue
            assert registry[t]['alive'], 'live storage with retired identity'
            if owner == 'event' and (command or boundary_snapshot) and table is row.get('table'): owner = 'generic'
            if isinstance(owner, tuple) or owner == 'generic':
                assert table_owners.setdefault(t, owner) == owner, 'table identity aliases owners'
            assert table['continuity'] in ('observed', 'observed-generic', 'unknown'), 'missing continuity assurance'
            if row['allocation_scope'] == 'survivors-and-observed-frees' and isinstance(owner, tuple):
                assert table['continuity'] == 'unknown', 'unproved occurrence continuity'
            chains = table['chains']
            assert len(chains) == table['used'] and len(table['slots']) == len(table['buckets']) == table['size'], 'incomplete table'
            assert len({x['occurrence'] for x in chains}) == len(chains), 'duplicate occurrence identity'
            for x in chains:
                g, serial = x['generation'], x['occurrence']
                assert type(g) is int and type(serial) is int and g > 0 and g in nodes and serial > 0, 'missing occurrence identity'
                assert x['alive'] == nodes[g]['alive'] and x['node'] == nodes[g]['id'], 'occurrence target mismatch'
                if command and not x['alive']: retained = True
                assert 0 <= x['slot'] < table['size'], 'invalid occurrence slot'
                assert serials.setdefault(serial, (t, g, x['hash'])) == (t, g, x['hash']), 'occurrence changed ownership'
        bs = {b['handle']: b for b in row['bindings']}
        assert len(bs) == len(row['bindings']), 'ambiguous handle'
        allowed = set()
        if operation and req[operation - 1][0] in OUTPUT_COMMANDS | {'insert', 'remove'}:
            allowed.add(int(req[operation - 1][1]))
        assert bs.keys() - completed_bindings.keys() <= allowed, 'unrequested new binding'
        for h, old in completed_bindings.items():
            if h not in allowed: assert bs[h] == old, 'unrequested binding refresh'
        for h, b in bs.items():
            assert 0 < h < 4096 and b['revision'] > 0 and b['operation'] <= operation, 'invalid binding'
            assert b['generation'] == 0 or b['generation'] in nodes, 'missing binding allocation'
            if h not in bindings:
                assert b['revision'] == 1 and b['operation'] == operation, 'missing binding history'
            if h in bindings:
                old = bindings[h]
                if b['generation'] == old['generation']:
                    assert b == old, 'unnecessary binding revision'
                else:
                    assert b['revision'] == old['revision'] + 1 and b['operation'] == operation, 'unstable binding'
        assert bindings.keys() <= bs.keys(), 'lost retained binding'
        if command:
            fields = req[operation - 1]
            inputs = input_handles(fields)
            if event in ('insert', 'remove'):
                inputs = [h for h in inputs if h in completed_bindings and (g := completed_bindings[h]['generation']) and completed_nodes[g]['alive']]
            for h in inputs:
                if h:
                    assert h in completed_bindings, 'missing input binding'
                    g = completed_bindings[h]['generation']
                    assert g and g in completed_nodes and completed_nodes[g]['alive'], 'invalid input identity'
            if operation in directives or event in ('free', 'free-root') or len(fields) > REUSE_OPERANDS.get(event, len(fields)):
                reserved = node_reservation(reserved, directives.get(operation, ()), fields,
                                            completed_nodes, completed_bindings, nodes, bs, replacement)
            if table_next:
                assert table_replacement and nodes[table_next]['table']['identity'] == table_replacement
                table_reserved, table_replacement, table_next = None, None, None
            assert not (reserved and replacement), 'unrequested reserved address reuse'
            replacement = None
            outputs = OUTPUT_COMMANDS
            changed = int(fields[1]) if event in outputs else 0
            lazy = int(fields[1]) if event in ('insert', 'remove') else 0
            for h, old in completed_bindings.items():
                if h not in (changed, lazy): assert bs[h] == old, 'unrequested binding refresh'

            if event in outputs:
                h = int(fields[1])
                assert h in bs, 'missing output binding'
                assert row['output_handle'] == h and row['output_generation'] == bs[h]['generation'], 'binding differs from returned pointer'
                g = bs[h]['generation']
                if row['rc'] == 0:
                    assert g or event in ('parse', 'parse-xml', 'parse-op', 'validate'), 'invalid returned binding'
                    if g: assert nodes[g]['alive'], 'invalid returned binding'
                if g and event in ('root', 'term', 'list', 'new-path', 'repeat-key', 'key-step', 'opaque', 'opaque-invalid-xml', 'parse', 'parse-xml') and row['rc'] == 0:
                    assert nodes[bs[h]['generation']]['creation_operation'] == operation, 'returned wrong incarnation'
                if event == 'rewind':
                    assert keys[bs[h]['generation']] == normalized[operation, 'read.first-sibling'][1], 'rewind binding not refreshed'
            else:
                assert row['output_handle'] == row['output_generation'] == 0, 'unrequested output binding'
        if event == 'prefix.compare':
            assert fields[0] == 'prefix-replace' and verbose and instrumented and prefix_verdict is None
            dst, src = (completed_bindings[int(h)]['generation'] for h in fields[1:])
            assert (row['node_generation'], row['source_generation'], row['options']) == (src, dst, 0)
            assert nodes == completed_nodes and row['rc'] in (0, 11)
            prefix_verdict = row
        if event.startswith('prefix.replace.'):
            assert prefix_verdict and prefix_verdict['rc'] == 11
            assert fields[0] == 'prefix-replace' and verbose and instrumented and not row['rc'], 'unrequested merge hook'
            dst, src = (completed_bindings[int(h)]['generation'] for h in fields[1:])
            assert (row['node_generation'], row['source_generation']) == (dst, src)
            if event == 'prefix.replace.before':
                assert prefix_update is None and nodes == completed_nodes
                prefix_update = 'started'
            else:
                assert prefix_update == 'started'
                prefix_update = nodes[dst]
                assert prefix_update == replaced_value(completed_nodes[dst], completed_nodes[src])
        if event in ('prefix-replace', 'any-copy', 'any-text'):
            assert 0 < row['visits'] <= 4096, 'invalid copy visits'
            if project: normalized[operation, 'producer.visits'] = [row['visits']]
            dst = completed_bindings[int(fields[1])]['generation']
            before = completed_nodes[dst]
            if event == 'prefix-replace':
                src = completed_bindings[int(fields[2])]['generation']
                same = replacement_decision(before, completed_nodes[src], replay, row)
                expected = before if same else replaced_value(before, completed_nodes[src])
                assert not row['rc'] and nodes == completed_nodes | {dst: expected}, 'wrong prefix replacement'
                if verbose and instrumented:
                    assert prefix_verdict and prefix_verdict['rc'] == (0 if same else 11)
                    replay.diagnostics(prefix_verdict)
                    assert prefix_update == (None if same else expected), 'missing prefix replacement'
                prefix_update = prefix_verdict = None
            else:
                assert before['nodetype'] in ANY_NODE_TYPES
                if event == 'any-copy':
                    src = int(fields[2])
                    if src:
                        s = completed_bindings[src]['generation']
                        assert s != dst and completed_nodes[s]['nodetype'] in ANY_NODE_TYPES
                    if not src or (not completed_nodes[s]['first'] and completed_nodes[s]['value'] is None):
                        assert nodes[dst] == dict(before, first=0, tail=0, value=None), 'wrong empty copy'
                elif not row['rc']:
                    assert row['visits'] == 1 and not nodes[dst]['hints']
                    if nodes[dst]['first']:
                        assert conversion_input(argument(fields[2]), before, 0), 'impossible text conversion'
                    else:
                        assert nodes[dst]['value'] == argument(fields[2]), 'wrong payload text'
        if event.startswith('prefix.copy.'):
            assert verbose, 'copy hook outside events mode'
            src = row['source_generation']
            # The completed physical walk checks the mapped context at
            # each edge, including the independent any sibling forest.
            if fields[0] != 'dup-to-context':
                assert nodes[row['node_generation']].get('context_generation', 1) == completed_nodes[src].get('context_generation', 1), 'wrong copy context'
            copy_observation(row, fields, nodes, completed_nodes, copies)
        if event.startswith('producer.'):
            assert instrumented and verbose and row['rc'] == 0, 'producer event outside instrumented run'
            g, src = row['node_generation'], row['source_generation']
            assert g and nodes[g]['alive'], 'missing producer node'
            if event.startswith('producer.value.'):
                assert not src and nodes[g]['nodetype'] in (4, 8), 'invalid terminal replacement'
            elif event.startswith('producer.hash.'):
                assert src and nodes[src]['alive'], 'invalid hash source'
                if fields[0] == 'change':
                    assert src == completed_bindings[int(fields[1])]['generation'], 'wrong changed terminal'
                if fields[0] == 'repeat-key':
                    assert src not in completed_nodes and g == completed_bindings[int(fields[2])]['generation'], 'wrong repeated key'
                if nodes[g]['nodetype'] == 8:
                    assert src == g, 'leaf-list hash operand'
                    operands = [(g, nodes[g]['value'])]
                else:
                    assert nodes[g]['nodetype'] == 16 and nodes[src]['key'] and nodes[src]['parent'] == g, 'key hash operand'
                    operands = []
                    k = nodes[g]['first']
                    while k and nodes[k].get('key'):
                        assert len(operands) < 4096 and nodes[k]['parent'] == g, 'invalid hash prefix'
                        operands.append((k, nodes[k]['value']))
                        k = nodes[k]['next']
                    assert any(k == src for k, _ in operands), 'key missing from hash prefix'
                if event.endswith('.before'):
                    assert hash_pair is None, 'duplicate hash entry'
                    hash_pair = operation, g, src, operands
                else:
                    assert hash_pair == (operation, g, src, operands), 'changed hash input'
                    hash_pair = None
            else:
                assert src and nodes[src]['alive'] and nodes[src]['schema_identity'] == nodes[g]['schema_identity'], 'wrong RB owner'
        if command:
            assert hash_pair is None, 'incomplete producer hash'
            if event in ('new-path', 'repeat-key', 'key-step', 'parse-op'):
                assert 0 < row['visits'] <= 4096, 'invalid producer visits'
                if project: normalized[operation, 'producer.visits'] = [row['visits']]
                if event == 'parse-op':
                    parse_effect(fields, row, completed_nodes, completed_bindings, nodes, schemas)
                elif event == 'key-step':
                    if operation == 3:
                        assert len(req) <= 6 and not directives and all(f[0] == event for f in req[2:]), 'invalid key-step suffix'
                    assert 3 <= operation <= 6 and req[2][0] == event, 'invalid key-step setup'
                else:
                    from producer_contract import path_effect
                    path_effect(fields, row, completed_nodes, completed_bindings, nodes, schemas)
            if event in PREPARED_OUTPUTS - {'child'} and row['output_generation'] and not row['rc']:
                out = nodes[row['output_generation']]
                if out['creation_operation'] == operation:
                    assert out['id'] == int(fields[1]), 'missing returned allocation label'
            if event in PAYLOAD_COPIES:
                assert all(rc is not None for rc in copies.values()), 'unfinished copy observation'
                if not row['rc'] and (event != 'any-copy' or int(fields[2])):
                    copy_contract(row, fields, nodes, completed_nodes, completed_bindings, context_number, copies, verbose)
                copies.clear()
            prefix_command(row, fields, nodes, completed_nodes, completed_bindings, context_number, case, has_payload, replay)
            if event in ('equal', 'read-instance'): replay.diagnostics(row)
            if event == 'read-value' and results[operation].get('temporary'):
                g = results[operation]['temporary']
                assert not nodes[g]['alive'] and nodes[g]['creation_operation'] == operation, 'unretired public target'
            if event in ('child', 'rewind', 'equal', 'read-value'):
                assert all(nodes[g] == n for g, n in completed_nodes.items()), 'read changed operand state'
                assert all(g in completed_nodes or not n['alive'] for g, n in nodes.items()), 'read added live operand'
        if command or boundary_snapshot:
            # Parent children_ht survives insertions, removals and resizing;
            # only destroying its owner ends that table lifetime. Generic new
            # explicitly destroys/replaces the standalone table.
            for g, old in completed_nodes.items():
                old_table = old.get('table', {})
                if old['alive'] and nodes[g]['alive'] and old_table.get('present'):
                    if unsafe and nodes[g].get('current') == 'unsafe-native-links':
                        # The retained registry is authoritative here. A free
                        # may retire a foreign table while its owner survives.
                        continue
                    assert nodes[g].get('table', {}).get('identity') == old_table['identity'], 'mutation replaced owned table identity'
            old_table = completed_row.get('table', {})
            if old_table.get('present') and event not in ('new', 'boundary.new-null'):
                assert row.get('table', {}).get('identity') == old_table['identity'], 'mutation replaced generic table identity'
        if (command or boundary_snapshot) and (event in STABLE_STORAGE_BOUNDARIES or req[operation - 1][0] in STABLE_STORAGE_COMMANDS):
            if event in CURSOR_READS:
                assert nodes == completed_nodes and all(row[k] == completed_row[k] for k in ('tables', 'schemas', 'bindings')), 'read changed cursor storage'
                if event != 'read-instance':
                    assert not row['diagnostics'] and not row['logs'], 'unexpected cursor diagnostics'
            # Bind result observations to the completed snapshot as well as the
            # preceding one. Fresh local IDs with identical layout are still a
            # storage replacement; they must not disappear in normalization.
            for g, old in completed_nodes.items():
                if old['alive'] and 'prefix_format' in old:
                    assert nodes[g]['alive'], 'read retired opaque allocation'
                if old['alive'] and 'table' in old:
                    assert nodes[g]['alive'] and nodes[g].get('table') == old['table'], 'read replaced/changed owned storage'
            assert row.get('table') == completed_row.get('table'), 'read replaced/changed generic storage'
        # Assign injective cross-process keys in physical component order, once
        # per generation. Handles select traversal anchors; aliases do not label
        # allocations, and a reused handle gets a new allocation incarnation.
        # A driver stop is shared evidence even though its request did not
        # complete. Intermediate observer snapshots remain validation-only.
        terminal_snapshot = row_index == len(rows) - 1 and event in BOUNDARIES
        if command or operation == 0 or terminal_snapshot:
            visited = set()
            def walk(g):
                pending = [g]
                while pending:
                    g = pending.pop()
                    if not g or g in visited or not nodes[g]['alive']: continue
                    assert len(visited) < 4096, 'normalization traversal limit'
                    visited.add(g)
                    if g not in keys:
                        origin = nodes[g]['creation_operation']; indexes[origin] += 1
                        keys[g] = (origin, indexes[origin])
                    pending.append(nodes[g]['next'])
                    pending.append(nodes[g].get('first', 0))
            def component(g):
                if g in visited: return
                seen = set()
                while nodes[g]['parent']:
                    assert g not in seen and len(seen) < 4096, 'parent traversal limit/cycle'
                    seen.add(g); g = nodes[g]['parent']
                seen = set()
                while nodes[g]['prev'] and nodes[nodes[g]['prev']]['next']:
                    assert g not in seen and len(seen) < 4096, 'sibling traversal limit/cycle'
                    seen.add(g); g = nodes[g]['prev']
                walk(g)
            for h, b in sorted(bs.items()):
                if not unsafe and b['generation'] and nodes[b['generation']]['alive']: component(b['generation'])
            for g, n in nodes.items():
                if n['alive'] and not unsafe: component(g)
            assert len(set(keys.values())) == len(keys), 'ambiguous normalization'
            def ref(g):
                assert not g or g in keys, 'incomplete normalization'
                return keys[g] if g else 0
            # Keep reference completeness checks in the validation lane too.
            for field in ('node_generation', 'source_generation', 'output_generation', 'working_rb_root'):
                ref(row.get(field, 0))
            for n in nodes.values():
                if not n['alive'] or n.get('current') == 'unsafe-native-links': continue
                for field in ('parent', 'prev', 'next', 'first', 'tail', 'rb_root', 'rb_stored_root'):
                    ref(n.get(field, 0))
                for member in n.get('rb', []):
                    for field in ('owner', 'node', 'parent', 'left', 'right'): ref(member[field])
            for _, t in table_records(row):
                if t['present']:
                    for x in t['chains']: ref(x['generation'])
            if refs is not None: refs[operation] = dict(keys)
            if project:
                def storage(table):
                    if not table or not table['present']: return None
                    return (table['size'], table['used'], table['mode'], table['free'], table['buckets'], table['slots'],
                            [{k: ref(v) if k == 'generation' else v for k, v in x.items() if k != 'occurrence'} for x in table['chains']],
                            table['free_chain'], table['free_terminal'])
                live = {}
                for g, n in nodes.items():
                    if n['alive'] and n.get('current') == 'unsafe-native-links':
                        live[ref(g)] = ('unsafe-native-links',)
                    elif n['alive']:
                        live[ref(g)] = (schema_keys.get(n.get('schema_identity')), n.get('module'), n.get('schema'), n.get('value'), n.get('flags'),
                                        tuple(ref(n.get(f, 0)) for f in ('parent', 'prev', 'next', 'first', 'tail')),
                                        n.get('context_generation', n.get('context')), n.get('nodetype'), n.get('key'),
                                        n.get('prefix_format'), n.get('prefix_bound'), n.get('prefixes'), storage(n.get('table')), n['hash'],
                                        n['context'], n['metadata'], n.get('opaque_name'), n.get('opaque_module'), n.get('opaque_prefix'), n.get('opaque_value'),
                                        ref(n.get('rb_root', 0)), ref(n.get('rb_stored_root', 0)),
                                        [{f: ref(v) if f != 'color' else v for f, v in r.items()} for r in n.get('rb', [])])
                        if 'rb_slots' in n:
                            live[ref(g)] += ([(ref(slot['origin']), ref(slot['owner']), ref(slot['rb_root']),
                                               ref(slot['rb_stored_root']),
                                               [(ref(e['owner']), ref(e['node']), ref(e['parent']),
                                                 ref(e['left']), ref(e['right']), e['color']) for e in slot['rb']]) for slot in n['rb_slots']],)
                        if 'hints' in n: live[ref(g)] += (n['hints'],)
                normalized[operation, 'identity.state'] = (live, {h: (ref(b['generation']), b['revision'], b['operation']) for h, b in bs.items()})
                normalized[operation, 'envelope'] = (row['event'], row['rc'], row.get('modules'),
                    messages(row['diagnostics']), messages(row.get('logs', [])),
                    {f: ref(row[f]) for f in ('node_generation', 'source_generation', 'output_generation')},
                    row['output_handle'], ref(row['working_rb_root']) if 'working_rb_root' in row else None, storage(row.get('table')),
                    sorted({schema_keys[n['schema_identity']] for n in nodes.values() if n['alive'] and 'schema_identity' in n}, key=repr))
                if unsafe:
                    # Unsafe links are unavailable, never recovered by walking
                    # native pointers. Compare the retained live table evidence.
                    normalized[operation, 'retained.storage'] = [
                        (ref(table_owners[t][1]) if isinstance(table_owners.get(t), tuple) else 'generic',
                         entry['alive'], storage(entry.get('storage'))) for t, entry in registry.items()]
        if updates:
            touched = replay.invalidate(operation, completed_nodes, nodes, updates)
            if dirty is not None: dirty[operation] = touched
        if command or operation == 0: completed_row, completed_nodes, completed_bindings = row, nodes, bs
        previous, previous_tables, bindings, last_nodes = nodes, registry, bs, nodes
    if completed_operation < len(req):
        assert rows[-1]['event'] in BOUNDARIES and rows[-1]['operation'] == completed_operation + 1, 'incomplete request without native boundary'
        assert completed_operation + 1 not in results, 'result before terminal boundary'
    else:
        assert rows[-1]['event'] == (req[-1][0] if req else 'driver.ready.actual-children-callback'), 'unexpected trailing record'
    if not stopped:
        assert bool(reserved or table_reserved) == pending_eof, 'wrong reservation state at EOF'
    if req and req[-1][0] == 'key-step':
        from producer_contract import key_steps
        key_steps(req, rows, instrumented and verbose)
    return normalized


if __name__ == '__main__':
    payload_bytes = sys.stdin.buffer.read((64 << 20) + 1)
    assert len(payload_bytes) <= 64 << 20, 'identity input exceeds byte budget'
    from transport import decode_json
    payload = decode_json(payload_bytes.decode('utf-8', 'strict'))
    refs = {} if payload.get('project') else None
    script = bytes.fromhex(payload['script_hex']).decode('utf-8', 'surrogateescape')
    dirty = {}
    modes = {(): None, ('--events',): True, ('--quiet',): False}
    options = sys.argv[1:]
    case = options.pop()[len('--producer='):] if options and options[-1].startswith('--producer=') else None
    parsing = options.pop()[len('--parsing='):] if options and options[-1].startswith('--parsing=') else None
    events = modes[tuple(options)]
    result = validate(script, payload['rows'], refs, project=bool(payload.get('project')),
                      read_context=payload.get('read_context'), dirty=dirty, events=events, pending_eof=case == 'pending')
    if parsing:
        from parsing_test import check, setup
        rows = payload['rows']
        if parsing == 'refusal':
            setup(script, rows)
        else:
            check(parsing, rows, events and rows[0]['allocation_scope'] == 'every-allocation', script)
    if case == 'move-prefix':
        from move_contract import profile, compare
        from producer_test import setup
        rows = payload['rows']
        setup(script, rows)
        if requests(script):
            compare(profile(requests(script)), rows, events and rows[0]['allocation_scope']=='every-allocation')
    elif case and case.startswith('move/'):
        from move_test import check
        rows = payload['rows']
        check(case[5:], rows, events and rows[0]['allocation_scope'] == 'every-allocation', script)
    elif case and case.startswith('copy/'):
        from copy_test import profile
        profile(case[5:], script, payload['rows'], events)
    elif case in ('refusal', 'pending'):
        from producer_test import setup
        setup(script, payload['rows'])
    elif case is not None:
        from producer_contract import schedule
        rows = payload['rows']
        schedule(case, rows, events and rows[0]['allocation_scope'] == 'every-allocation', events)
    if refs is not None:
        def canonical(value):
            if isinstance(value, dict):
                return [[canonical(k), canonical(v)] for k, v in sorted(value.items(), key=lambda x: repr(x[0]))]
            if isinstance(value, (tuple, list)): return [canonical(x) for x in value]
            return value
        json.dump({'states': [[op, event, canonical(value)] for (op, event), value in result.items()],
                   'refs': refs, 'dirty': dirty}, sys.stdout)
