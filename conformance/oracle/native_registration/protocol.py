# SPDX-License-Identifier: BSD-3-Clause
"""Closed JSON contracts for the test-only native driver (not libyang code)."""
import re
from functools import lru_cache

if not __debug__:
    raise RuntimeError('native evidence checks require Python assertions')

# libyang v5.8.6 tree_data.h:LYD_NODE_INNER / LYD_NODE_TERM.
INNER_NODE_TYPES = 0x0711
TERM_NODE_TYPES = 0x000c
ANY_NODE_TYPES = (0x20, 0x60)


def record(value, required, optional=None):
    assert type(value) is dict, 'expected object'
    if optional:
        assert required.keys() <= value.keys() <= required.keys() | optional.keys(), 'invalid fields'
        contract = required | optional
    else:
        assert value.keys() == required.keys(), 'invalid fields'
        contract = required
    for key, kind in contract.items():
        if key not in value: continue
        item = value[key]
        if isinstance(kind, type):
            assert type(item) is kind, ('invalid type', key)
        else:
            kind(item)


def required_record(fields):
    # Compile trusted layout descriptions once; no trace data is retained.
    keys = fields.keys()
    scalars = tuple((k, t) for k, t in fields.items() if isinstance(t, type))
    nested = tuple((k, t) for k, t in fields.items() if not isinstance(t, type))
    def check(value):
        assert type(value) is dict and value.keys() == keys, 'invalid fields'
        for key, kind in scalars:
            assert type(value[key]) is kind, ('invalid type', key)
        for key, kind in nested:
            kind(value[key])
    return check


def array(kind):
    def check(value):
        assert type(value) is list, 'expected array'
        for item in value:
            if isinstance(kind, type):
                assert type(item) is kind, 'invalid array member'
            else:
                kind(item)
    return check


def nullable_string(value):
    assert value is None or type(value) is str, 'expected nullable string'


def opaque_bytes(value):
    nullable_string(value)
    assert value is None or re.fullmatch(r'(?:[0-9a-f]{2})*', value), 'invalid opaque byte string'


def native_bytes(value):
    assert type(value) is str, 'expected native byte string'
    opaque_bytes(value)


def text(value):
    """Lossless view for native byte comparisons; never a transport decoder."""
    return bytes.fromhex(value).decode('utf-8', 'surrogateescape')


def encoded(value):
    return value.encode('utf-8', 'surrogateescape').hex()


def opaque_name(value):
    assert type(value) is str and value, 'missing opaque name'
    opaque_bytes(value)


BUCKET_FIELDS = {'first': int, 'last': int}
SLOT_FIELDS = {'next': int, 'node': int, 'hash': int}
CHAIN_FIELDS = dict.fromkeys(('bucket', 'slot', 'ordinal', 'node', 'generation', 'occurrence', 'hash'), int) | {'alive': bool}
RB_FIELDS = dict.fromkeys(('owner', 'node', 'parent', 'left', 'right', 'color'), int)
PROVENANCE = dict.fromkeys(('generation', 'id', 'creation_operation', 'creation_ordinal', 'source', 'attempt'), int) | {'alive': bool}
UNAVAILABLE = PROVENANCE | {'current': str}
bucket = required_record(BUCKET_FIELDS)
slot = required_record(SLOT_FIELDS)
chain = required_record(CHAIN_FIELDS)
rb_member = required_record(RB_FIELDS)
unavailable = required_record(UNAVAILABLE)
ABSENT_TABLE = {'present': bool}
RETIRED_TABLE = {'present': bool, 'identity': int, 'retired': bool}
ACTIVE_TABLE = {'present': bool, 'identity': int, 'continuity': str, 'size': int, 'used': int, 'mode': int, 'free': int,
    'chains': array(chain),
    'buckets': array(bucket),
    'slots': array(slot), 'free_chain': array(int), 'free_terminal': int}

absent_table = required_record(ABSENT_TABLE)
retired_table = required_record(RETIRED_TABLE)
active_table = required_record(ACTIVE_TABLE)


def table(value):
    assert type(value) is dict and type(value.get('present')) is bool, 'missing table presence'
    if not value['present']: absent_table(value)
    elif value.get('retired'): retired_table(value)
    else: active_table(value)


@lru_cache(maxsize=128)
def node_fields(read_context, module, schema, nodetype, sorted_metadata, bound):
    # Cache only immutable layout descriptions, never trace data or identities.
    fields = PROVENANCE | dict.fromkeys(('context', 'hash', 'flags', 'prev', 'next', 'parent'), int)
    fields['metadata'] = array(native_bytes)
    if read_context: fields['context_generation'] = int
    if schema:
        fields |= {'nodetype': int, 'key': bool, 'schema': native_bytes, 'schema_identity': int}
        if module: fields['module'] = native_bytes
        if nodetype in ANY_NODE_TYPES:
            fields |= {'first': int, 'tail': int, 'value': opaque_bytes, 'hints': int}
        if nodetype & TERM_NODE_TYPES: fields['value'] = native_bytes
        if nodetype & INNER_NODE_TYPES: fields |= {'first': int, 'tail': int, 'table': table}
    else:
        fields |= {'first': int, 'tail': int, 'prefix_format': int, 'prefix_bound': bool,
                   'hints': int, 'opaque_name': opaque_name, 'opaque_module': opaque_bytes, 'opaque_prefix': opaque_bytes, 'opaque_value': native_bytes}
        if bound:
            fields['prefixes'] = array(required_record({'prefix': opaque_bytes, 'uri': native_bytes}))
    if sorted_metadata > 1:
        fields['rb_slots'] = array(required_record({'origin': int, 'owner': int, 'rb_stored_root': int,
                                                    'rb_root': int, 'rb': array(rb_member)}))
    elif sorted_metadata:
        fields |= {'rb_stored_root': int, 'rb_root': int, 'rb': array(rb_member)}
    return required_record(fields)


def node(value, read_context, module, edits=False):
    assert type(value) is dict, 'expected node object'
    if not value.get('alive') or 'current' in value:
        unavailable(value)
        assert value['current'] in ('unavailable', 'unsafe-native-links', 'constructing'), 'invalid availability'
        assert value['alive'] or value['current'] == 'unavailable', 'invalid tombstone'
        return
    metadata = value.get('metadata')
    assert type(metadata) is list
    if edits:
        assert not module and 'schema' in value
        value = value.copy()
        annotations = value.pop('annotations', None)
        array(required_record({'origin': native_bytes, 'canonical': native_bytes}))(annotations)
        assert len(annotations) == len(metadata) - metadata.count(encoded('lyds_tree'))
    count = metadata.count(encoded('lyds_tree'))
    fields = node_fields(read_context, module, 'schema' in value, value.get('nodetype', 0), min(count, 2), value.get('prefix_bound') is True)
    fields(value)
    if count > 1:
        assert len(value['rb_slots']) == count
        for slot in value['rb_slots']:
            assert slot['owner'] == value['generation'] and slot['origin'] > 0
            assert all(e['color'] in (0, 1) and e['owner'] == slot['owner'] for e in slot['rb'])
    if 'hints' in value: assert 0 <= value['hints'] <= 0xffffffff, 'invalid hints'
    if value.get('nodetype') in ANY_NODE_TYPES:
        assert not value['first'] or value['value'] is None, 'dual any representation'
    if 'prefix_bound' in value:
        assert value['prefix_format'] in (3, 4), 'invalid opaque format'
        if value['prefix_bound']:
            entries = value['prefixes']
            assert value['prefix_format'] == 3 and len(entries) <= 4096, 'invalid XML capture'
            seen = set()
            for index, entry in enumerate(entries):
                prefix = entry['prefix']
                assert prefix not in seen and (prefix or (prefix is None and not index)), 'invalid XML prefix'
                seen.add(prefix)


def diagnostic(value):
    record(value, {'code': int, 'context_generation': int}, dict.fromkeys(('msg', 'path', 'apptag'), native_bytes))
    assert 0 < value['context_generation'] < 16, 'invalid diagnostic context'


def log(value):
    record(value, {'level': int, 'line': int, 'code': int}, dict.fromkeys(('msg', 'path', 'schema_path'), native_bytes))


def module(value):
    record(value, {'name': native_bytes, 'implemented': bool, 'latest': int}, {'namespace': native_bytes, 'revision': native_bytes})
    assert value['name'], 'empty module name'


RESULTS = {
    'read.cursor': dict.fromkeys(('rc', 'selection_operation', 'from_generation', 'winner',
                                    'current_parent', 'prev_generation', 'next_generation', 'visits'), int),
    'read.equal': dict.fromkeys(('rc', 'left_generation', 'right_generation', 'options'), int),
    'read.schema': dict.fromkeys(('rc', 'queried_parent', 'target', 'schema_hash', 'winner', 'current_parent'), int) | {'before': table, 'after': table},
    'read.instance': dict.fromkeys(('rc', 'supplied', 'winner', 'current_parent', 'target'), int) | {'before': table, 'after': table},
    'read.opaque': dict.fromkeys(('rc', 'supplied', 'winner', 'current_parent'), int) | {'name': opaque_name, 'before': table, 'after': table},
    'read.null': dict.fromkeys(('queried_parent', 'target', 'schema_rc', 'schema_winner', 'instance_rc', 'instance_winner', 'value_rc', 'value_winner'), int) | {'before': table, 'after': table},
    'read.first-sibling': {'winner': int},
    'read.compare': dict.fromkeys(('left', 'right', 'options'), int),
    'public.result': {'rc': int},
}
for kind in ('schema', 'run', 'instance', 'value', 'opaque'):
    RESULTS['read.selection.' + kind] = dict.fromkeys(('rc', 'start_generation', 'target_generation', 'queried_parent', 'winner', 'winner_script', 'current_parent', 'parent_script', 'next_generation', 'next_script'), int) | {'before': table, 'after': table}
RESULTS['read.selection.value']['value'] = opaque_bytes
RESULTS['read.selection.opaque']['name'] = opaque_name

COMMANDS = frozenset(('new', 'root', 'term', 'list', 'new-path', 'repeat-key', 'key-step', 'frontier', 'opaque', 'opaque-invalid-xml',
    'any-copy', 'any-text', 'prefix-replace', 'dup', 'dup-to-context', 'unlink', 'attach', 'before', 'detach-siblings', 'change', 'parse-op', 'parse',
    'parse-xml', 'context', 'context-keyless', 'child', 'record', 'record-as', 'insert', 'remove',
    'I', 'U', 'free', 'free-root', 'validate', 'check-handle', 'dump', 'find-next-loop', 'schema',
    'instance', 'opaq-find', 'null-reads', 'read-schema', 'read-instance', 'read-value',
    'read-opaque', 'read-run', 'read-cursor', 'equal', 'rewind', 'print'))
BOUNDARIES = frozenset('boundary.' + x for x in ('tombstoned-handle', 'tombstoned-semantic-probe',
    'new-null', 'retained-dangling-links', 'primitive-free-slot-cap', 'watchdog.find-next-cycle',
    'remote-last-corrupting-primitive', 'merge2-before-uninitialized-continuation',
    'merge2-exhausted-forward-iterator', 'merge2-successor-schema-precondition', 'merge2-driver-safe-prefix'))


def typed_target(value):
    assert type(value) is dict and type(value.get('rc')) is int
    # LY_EPLUGIN qualifies a real error. Scratch refuses LY_EMEM/LY_EINT.
    code = value['rc'] & ~128
    assert not value['rc'] or (0 < code <= 12 and code not in (1, 6)), 'invalid constructor status'
    if value['rc']:
        record(value, {'rc': int})
    else:
        record(value, {'rc': int, 'hash': int, 'values': array(native_bytes)})
        assert 0 <= value['hash'] <= 0xffffffff and len(value['values']) <= 4096


def schema(value, read):
    fields = dict.fromkeys(('identity', 'context', 'parent', 'nodetype'), int) | {'module': native_bytes, 'name': native_bytes}
    if read and type(value) is dict and value.get('nodetype') in (8, 16):
        fields['dispatch'] = int
    record(value, fields)
    if 'dispatch' in fields:
        flags = value['dispatch']
        assert flags in (0, 1, 128, 129) or (value['nodetype'] == 16 and flags == 512), 'invalid dispatch'


EDIT_STEPS = frozenset(('edit.prepare', 'edit.action', 'edit.probe'))
EDIT_EVENTS = EDIT_STEPS | frozenset('edit.' + name for name in
    ('callback', 'lookup', 'member', 'used', 'merge', 'match', 'run', 'metadata', 'presence', 'reverse'))


def shape(row, snapshot, read_context, *, edits=False):
    event = row['event']
    common = {'event': str, 'operation': int, 'request': array(opaque_name)}
    if event == 'allocation.address-reuse':
        record(row, common | {'old_generation': int, 'new_generation': int})
    elif event == 'table.address-reuse':
        record(row, common | {'old_identity': int, 'new_identity': int})
    elif event == 'boundary.tombstoned-handle':
        record(row, common | {'handle': int, 'generation': int, 'current': str})
        assert row['current'] == 'unavailable', 'invalid tombstone availability'
    elif event in RESULTS:
        fields = common | RESULTS[event]
        if event == 'public.result' and row.get('rc') == 0:
            fields = fields | {'json': native_bytes}
        optional = {'json': native_bytes} if event == 'public.result' and row.get('rc') != 0 else {}
        if event in ('read.selection.instance', 'read.selection.value'):
            optional['comparisons'] = array(array(int))
        if event == 'read.selection.value':
            optional.update(typed=typed_target, observed=typed_target, temporary=int)
        record(row, fields, optional)
    else:
        assert event in SNAPSHOTS or edits and event in EDIT_EVENTS, 'unknown snapshot kind'
        # Native event snapshots use exactly the same contract as completed commands.
        module_evidence = read_context or any(type(x) is dict and 'module' in x for x in row.get('nodes', []))
        required = common | dict.fromkeys(('rc', 'node_generation', 'source_generation', 'output_handle', 'output_generation', 'node_count', 'table_count'), int)
        required |= {'allocation_scope': str, 'nodes': array(lambda n: node(n, read_context or edits, module_evidence, edits)),
                     'bindings': array(lambda b: record(b, dict.fromkeys(('handle', 'generation', 'revision', 'operation'), int))),
                     'schemas': array(lambda s: schema(s, read_context)),
                     'tables': array(lambda t: record(t, {'identity': int, 'alive': bool}, {'storage': table})),
                     'diagnostics': array(diagnostic), 'logs': array(log)}
        optional = {'table': table, 'working_rb_root': int}
        if event in ('new-path', 'repeat-key', 'key-step', 'parse-op', 'any-text', 'any-copy', 'prefix-replace'): required['visits'] = int
        if edits and event in EDIT_STEPS: required['visits'] = int
        if event == 'any.cleared':
            required.update(input_value=opaque_bytes, input_hints=int, input_generation=int)
        if event == 'prefix.compare': required['options'] = int
        if event == 'parse-op':
            required.update(dict.fromkeys(('parse_parent', 'parse_context', 'parse_format', 'parse_type', 'parse_options'), int))
        if read_context: required['modules'] = array(module)
        else: optional['modules'] = array(module)
        record(row, required, optional)
        if read_context:
            assert row['modules'] and len({(m['name'], m.get('revision')) for m in row['modules']}) == len(row['modules']), 'incomplete modules'
    if snapshot:
        assert event not in RESULTS, 'result masquerading as snapshot'


LOCATION = re.compile(r'^(Internal error) \([^()]*\.(?:c|h):[0-9]+\)(\.)\Z')


# Only wrap() in instrument.py adds this suffix to __func__ in LOGARG.
OBSERVER_FUNCTIONS = ('lyd_insert_hash', 'lyd_unlink_hash', 'lyd_insert_hash_add', 'lyht_resize', '_lyht_insert_with_resize_cb', 'lyht_remove_with_resize_cb', 'lyht_find_next_with_collision_cb', 'lyd_insert_after_node', 'lyd_insert_before_node', 'lyd_unlink_ignore_lyds', 'lyd_insert_only_child', 'lyd_insert_node_last', 'lyds_move_meta', 'lyds_merge_nodes2_front', 'lyds_merge_nodes2_among', 'lyds_merge_nodes2_back', 'lyd_validate_duplicates')
OBSERVER_FUNCTION = re.compile(r'^(Invalid argument .+ \()(' + '|'.join(OBSERVER_FUNCTIONS) + r')_nr_impl(\(\)\)\.)\Z')
SNAPSHOTS = COMMANDS | (BOUNDARIES - {'boundary.tombstoned-handle'}) | frozenset(
    name + phase for name in OBSERVER_FUNCTIONS for phase in ('.before', '.after')) | frozenset((
    'driver.ready.actual-children-callback', 'table.allocate', 'table.retire', 'node.retiring', 'node.free',
    'move.nodes1', 'move.nodes3', 'move.released',
    'producer.hash.before', 'producer.hash.after', 'producer.value.before', 'producer.value.after',
    'producer.rb.select', 'prefix.compare', 'any.cleared', 'any.adopt', 'dup.hash.final', 'dup.table.initialized', 'prefix.copy.before', 'prefix.copy.after', 'prefix.replace.before',
    'prefix.replace.after', 'merge2.back.no-successor', 'merge2.among.exhausted-forward',
    'merge2.among.successor-schema', 'remote.nonlast.before', 'remote.last.before'))


def message(value, code):
    if code == 6: return LOCATION.sub(r'\1\2', value)
    if code == 3: return OBSERVER_FUNCTION.sub(r'\1\2\3', value)
    return value


def messages(items):
    return [{k: encoded(message(text(v), item['code'])) if k == 'msg' else v for k, v in item.items()} for item in items]
