# SPDX-License-Identifier: BSD-3-Clause
"""Attribute go-test JSON results to the selected sensitivity regressions."""
from transport import decode_json
import re

SETUP_FAILURES = ('[build failed]', 'ModuleNotFoundError', 'ImportError', 'SyntaxError',
                  'FileNotFoundError', 'NameError', 'setup exit', 'no tests to run',
                  'native ABI/role mismatch', 'native ABI exit', 'native ABI JSON')


def selected_tests(records, selector):
    patterns = selector.split('/')
    def selected(name):
        fields = name.split('/')
        return len(fields) >= len(patterns) and all(re.search(pattern, field) for pattern, field in zip(patterns, fields))
    return {r['Test'] for r in records if r.get('Action') == 'run' and selected(r.get('Test', ''))}


def subtests_after_check(records, marker):
    """Index the later descendants of each marked, sequential control by its exact Go name."""
    later = {}
    parent = None
    for event in records:
        name = event.get('Test')
        if event.get('Action') == 'output' and event['Output'].rstrip().endswith(': ' + marker):
            assert name and parent is None and name not in later, ('ambiguous control check', name)
            parent = name
            later[name] = set()
        elif parent and event.get('Action') == 'run' and name.startswith(parent + '/'):
            later[parent].add(name)
        elif parent and parent == name and event.get('Action') == 'pass':
            parent = None
    assert later and parent is None, ('missing or unfinished control check', marker)
    return later


def go_result(result, selector, *, passing=False, diagnostic=None, expected_tests=None, after_check=None):
    records = [decode_json(line) for line in result.stdout.split('\n') if line.startswith('{')]
    assert records, 'missing go test JSON events'
    output = ''.join(r.get('Output', '') for r in records)
    assert not any(failure in output for failure in SETUP_FAILURES), ('unrelated setup failure', output)
    assert not any(r.get('Action') == 'skip' for r in records), ('skipped sensitivity regression', output)
    assert not any(r.get('Action') == 'build-fail' for r in records), 'build failure in sensitivity stream'
    packages = [r['Action'] for r in records if not r.get('Test') and r.get('Action') in ('pass', 'fail')]
    assert packages == ['pass' if passing else 'fail'], 'inconsistent package terminal'
    ran = selected_tests(records, selector)
    assert all(any(name == r['Test'] or name.startswith(r['Test'] + '/') for name in ran)
               for r in records if r.get('Test') and r.get('Action') == 'fail'), 'unrelated test failed'
    if expected_tests is not None and (passing or after_check is None):
        assert ran == expected_tests, ('changed intended test inventory', selector, ran, expected_tests)
    assert ran, ('selected sensitivity regression did not run', selector, output)
    terminal = {r['Test']: r['Action'] for r in records if r.get('Test') in ran and r.get('Action') in ('pass', 'fail', 'skip')}
    assert ran == terminal.keys(), ('unfinished sensitivity regression', ran, terminal)
    if passing:
        assert result.returncode == 0 and all(action == 'pass' for action in terminal.values()), output
        assert any(r.get('Action') == 'pass' and not r.get('Test') for r in records), 'missing package pass'
    else:
        failed = {name for name, action in terminal.items() if action == 'fail'}
        assert result.returncode == 1 and failed, ('mutant did not fail selected regression', output)
        assert diagnostic, 'missing intended rejection diagnostic'
        leaves = {name for name in failed if not any(other.startswith(name + '/') for other in failed)}
        for name in leaves:
            intended = ''.join(r.get('Output', '') for r in records if r.get('Test') == name)
            assert re.search(diagnostic, intended), ('missing intended rejection diagnostic', name, diagnostic, intended)
        if after_check is not None:
            # Only a direct rejection can terminate a branch. Propagated parent
            # failures cannot excuse missing siblings or earlier subtests.
            assert leaves <= after_check.keys(), ('rejection outside intended check', leaves, after_check.keys())
            reachable = expected_tests.difference(*(after_check[name] for name in leaves))
            assert ran == reachable, ('changed intended test inventory', selector, ran, reachable)
    return records


def producer_leaves():
    """Keep the caller's required inventory independent of the checker summary."""
    live = 'anchor cleanup flags key-change keys path remove repeat repeat-before sort value'.split()
    return {f'{test}/{case}/{role}/{mode}'
            for test, cases, verbose in (
                ('TestNativeProducerLive', live, True),
                ('TestNativeProducerTwoKeys', ('missing', 'opaque', 'nonkey', 'complete'), True),
                ('TestNativeProducerKeyStepGuards', ('one-key', 'alias', 'wrong-owner', 'early-gap',
                                                    'repeat', 'extra-gap', 'ordinary', 'terminal'), False),
                ('TestNativeProducerReuse', ('self',), True),
                ('TestNativeProducerReuse', ('unarmed',), False),
                ('TestNativeProducerRefusals', range(1, 18), False),
                ('TestNativeProducerGuards', range(1, 10), False),
                ('TestNativeProducerGuards', ('identifiers', 'comments'), True))
            for case in cases for role in ('instrumented', 'unmodified')
            for mode in (('verbose=false', 'verbose=true') if verbose else ('--quiet', '--events'))}


def copy_leaves():
    live = 'capacity partial keys parents order late suffix payload nested adopt prefix'.split()
    return {f'TestNativeCopy{kind}/{case}/{role}/{mode}'
            for kind, cases in (('Live', live), ('Refusals', range(1, 18)), ('Admission', (4, 8, 16)))
            for case in cases for role in ('instrumented', 'unmodified')
            for mode in (('--quiet', '--events') if kind == 'Refusals' else ('verbose=false', 'verbose=true'))}


def parsing_leaves():
    live = ('json xml rest-json rest-xml netconf netconf-opaque netconf-ok netconf-error fail-rest fail-json fail-xml '
            'ordered opaque forward backward partial key key-pattern').split()
    comments = 'reply only late-error late-table late-plain late-opaque before-close nested after-enrollment'.split()
    return {f'{test}/{case}/{role}/{mode}'
            for test, cases, verbose in (('TestNativeParsingLive', live, True),
                                         ('TestNativeParsingXMLComments', comments, True),
                                         ('TestNativeParsingRefusal', range(17), False),
                                         ('TestNativeParsingGuards', range(4), False))
            for case in cases for role in ('instrumented', 'unmodified')
            for mode in (('verbose=false', 'verbose=true') if verbose else ('--quiet', '--events'))}


def move_leaves():
    live = 'empty-slot two-slots cold-origin empty schema relocate single alone descendant cold retained postorder mixed defined'.split()
    return {f'TestNativeMove{kind}/{case}/{role}/{mode}'
            for kind, cases, verbose in (('Live', live, True),
                                         ('Pairs', ('defined', 'successor', 'before', 'unsorted'), True),
                                         ('Refusals', range(3), False), ('FixedRefusals', range(10), False))
            for case in cases for role in ('instrumented', 'unmodified')
            for mode in (('verbose=false', 'verbose=true') if verbose else ('--quiet', '--events'))}


def edit_leaves():
    live = ('linear indexed state keyless pending nested any parent child create keys payload delete '
            'anchor position remote partial ancestor generate metadata same compose reverse collision value defaults empty stationary tag keycopy keylesscopy keylessdrop sorted').split()
    return {f'TestNativeEditLive/{case}/{role}/{mode}' for case in live
            for role in (0, 1) for mode in ('--quiet', '--events')}


def private_edits():
    names = 'Model Cache Cycle Run Rollback Lifetime Callback Presence Remote Work ActionWork Wire SavedCursor Contracts Pending KeylessWork RetainedIndex'.split()
    required = {'TestNativeEdit'+name for name in names}
    required |= {'TestNativeEditContracts/'+case for case in
                 ('keyless composition cache remote fallback empty missing apply badtag annotations '
                  'copy unsupported retained order opaque preconditions').split()}
    required |= {f'TestNativeEditRefusal/{role}/{mode}' for role in (0, 1) for mode in ('--quiet', '--events')}
    required |= {'TestNativeEditRollback/'+case for case in
                 'reverse collision create anchor remote generate pending compose any delete metadata sorted'.split()}
    return required


def private_moves():
    names = ('Evidence Permutation Tail Rollback Savepoint Lifetime Budget Guards Work ColdMetadata '
             'Residual EmptyTransfer IndexedSavepoint').split()
    required = {'TestNativeMove'+name for name in names}
    required |= {'TestNativeMoveRollback/'+kind
                 for kind in ('permutation', 'postorder', 'cold', 'relocation', 'indexed')}
    for flag in ('false', 'true'):
        required.add('TestNativeMoveTail/'+flag)
        for other in ('false', 'true'):
            required.add(f'TestNativeMovePermutation/existing={flag}/opaque={other}')
        for size in (64, 256):
            required.add(f'TestNativeMoveWork/{size}/repeated={flag}')
    return required


def replay_results(records, expected, private=()):
    """Check one successful, unskipped data package and the exact replay leaves."""
    pending, passed = set(), set()
    terminal = False
    for event in records:
        assert not terminal and event.get('Package') == 'github.com/vibe-ports/yang/data', 'unexpected Go package'
        action, name = event['Action'], event.get('Test')
        assert action not in ('fail', 'skip', 'build-fail'), ('unsuccessful Go evidence', name)
        if action == 'run':
            assert name and name not in pending and name not in passed, ('duplicate Go test', name)
            pending.add(name)
        if action == 'pass':
            if not name:
                terminal = True
                continue
            assert name in pending, ('missing Go run', name)
            pending.remove(name)
            passed.add(name)
    assert terminal and not pending, ('unfinished Go evidence', pending)
    roots = {n.split('/')[0] for n in expected}
    actual = {n for n in passed if n.split('/')[0] in roots and n.count('/') >= 3}
    assert actual == expected, ('wrong replay leaves', expected ^ actual)
    assert not set(private)-passed, ('missing private tests', set(private)-passed)
    return len(actual)


def producer_results(records):
    return replay_results(records, producer_leaves() | copy_leaves())


if __name__ == '__main__':
    import sys
    assert sys.argv[1:] in ([], ['--parsing'], ['--moves'], ['--edits'])
    required = producer_leaves() | copy_leaves()
    if sys.argv[1:]:
        required |= parsing_leaves()
    private = set()
    if sys.argv[1:] in (['--moves'], ['--edits']):
        private = private_moves()
        required |= move_leaves()
    if sys.argv[1:] == ['--edits']:
        private |= private_edits()
        required |= edit_leaves()
    count = replay_results((decode_json(line) for line in sys.stdin), required, private)
    print(f'{count} required leaves passed, zero skips')
