import copy
import string

import pytest

from otp_specialist.contextual_otp_data import (
    SECURITY, SHAPES, WORD_POOLS, _partition, generate_context_corpus,
    refresh_context_exposure, validate_group,
)
from otp_specialist.joint_graph_data import source_graph
from otp_specialist.relational_surface_data import HELD_ROLE_PAIRS, role_pair


@pytest.fixture(scope='module')
def corpus():
    return generate_context_corpus(64, 211)


def test_count_closure_and_same_literal_contextual_role_pairs(corpus):
    assert corpus['summary']['rows'] == 64 * 14
    assert len({r['id'] for r in corpus['rows']}) == len(corpus['rows'])
    for group in corpus['program_groups']:
        assert validate_group(group)
        rows = {r['id']: r for r in group['rows']}
        for p in group['programs']:
            assert role_pair(p) not in HELD_ROLE_PAIRS
            for row in p['views']:
                base = rows[row['paired_baseline_id']]
                assert [c['text'] for c in row['spans']] == [c['text'] for c in base['spans']]
                assert [c['status'] for c in row['spans']] == [c['status'] for c in base['spans']]
                for c in row['spans']:
                    assert row['text'][c['start']:c['end']] == c['text']
                target = p['role_edited_request_index']
                if target is not None:
                    left, right = base['spans'][target], row['spans'][target]
                    assert (left['purpose'] in SECURITY) != (right['purpose'] in SECURITY)
                    assert (left['eligible'] != right['eligible']) == (left['status'] == 'current')
                assert source_graph(row)['edges'] == source_graph(base)['edges']
    flips = corpus['summary']['eligibility_changing_role_pairs_by_status']
    assert flips['current'] > 0
    assert all(v == 0 for k,v in flips.items() if k != 'current')


def test_all_shapes_statuses_topologies_and_prose_absence(corpus):
    assert {p['mode'] for p in corpus['programs']} == {'separate','no_event','multi_target','unbound_event','repeated_value'}
    assert {c['status'] for r in corpus['rows'] for c in r['spans']} == {'current','old','example','unresolved'}
    assert {shape for p in corpus['programs'] for shape in p['value_shapes']} == set(SHAPES)
    for p in corpus['programs']:
        for view in p['views']:
            for shape, c in zip(p['value_shapes'], view['spans'], strict=True):
                value = c['text']
                if shape.startswith('digits'):
                    assert value.isascii() and value.isdigit() and len(value) == int(shape[6:])
                elif shape == 'mixed_alnum':
                    assert any(c.isdigit() for c in value) and any(c.islower() for c in value) and any(c.isupper() for c in value)
                elif shape == 'upper_letters':
                    assert set(value) <= set(string.ascii_uppercase)
                elif shape == 'mixed_letters':
                    assert value.isalpha() and any(c.islower() for c in value) and any(c.isupper() for c in value)
                else:
                    assert value in WORD_POOLS['train']
            if p['mode'] == 'repeated_value':
                assert view['spans'][0]['text'] == view['spans'][1]['text']
    by_id = {r['id']: r for r in corpus['rows']}
    for row in corpus['standalone_rows']:
        graph = source_graph(row)
        assert all(graph[k] == [] for k in ('codes','evidence','referents','edges'))
        assert all(value in row['text'] for value in row['matched_literals'])
        assert set(row['matched_literals']) == {c['text'] for c in by_id[row['paired_code_row_id']]['spans']}


def test_refresh_has_no_mutation_and_remains_paired(corpus):
    groups = corpus['program_groups'][:8]
    before = copy.deepcopy(groups)
    fresh = refresh_context_exposure(groups, 7, 211)
    assert groups == before
    assert fresh == refresh_context_exposure(groups, 7, 211)
    assert [r['id'] for r in fresh['rows']] == [r['id'] for g in groups for r in g['rows']]
    assert [r['text'] for r in fresh['rows']] != [r['text'] for g in groups for r in g['rows']]
    for group in fresh['program_groups']:
        assert validate_group(group)


def test_train_held_values_aliases_and_wording_are_disjoint(corpus):
    held = generate_context_corpus(32, 223, split='held_wording')
    def values(data):
        return {c['text'] for r in data['rows'] for c in r['spans']}
    assert not values(corpus) & values(held)
    for data, split in ((corpus,'train'), (held,'held_wording')):
        for p in data['programs']:
            for view in p['views']:
                for shape,c in zip(p['value_shapes'], view['spans'], strict=True):
                    if shape == 'common_word':
                        assert c['text'] in WORD_POOLS[split]
                    else:
                        assert _partition(c['text']) == int(split == 'held_wording')
    def fields(data, name):
        return {x for p in data['programs'] for x in p['surface'][name]}
    assert not fields(corpus,'event_families') & fields(held,'event_families')
    assert not fields(corpus,'issuance_ids') & fields(held,'issuance_ids')
    names = lambda data: {x for p in data['programs'] for x in (*p['renaming']['requests'], *p['renaming']['requests'].values())}
    assert not names(corpus) & names(held)
    assert {r['family'] for r in corpus['standalone_rows']}.isdisjoint(r['family'] for r in held['standalone_rows'])


def test_role_source_changes_only_the_selected_action(corpus):
    from otp_specialist.relational_pretrain_data import ACTIONS

    for group in corpus['program_groups']:
        rows = {r['id']: r for r in group['rows']}
        for p in group['programs']:
            target = p['role_edited_request_index']
            if target is None:
                continue
            for row in p['views']:
                base = rows[row['paired_baseline_id']]
                left, right = base['issuances'][target], row['issuances'][target]
                before = base['text']
                edited_clause = left['text'].replace(ACTIONS[left['purpose']], ACTIONS[right['purpose']])
                assert row['text'] == before[:left['start']] + edited_clause + before[left['end']:]


def test_bad_inputs_and_broken_group_rejected(corpus):
    with pytest.raises(ValueError):
        generate_context_corpus(1, 17, split='held_composition')
    with pytest.raises(ValueError):
        refresh_context_exposure(corpus['program_groups'][:1], -1)
    with pytest.raises(ValueError):
        refresh_context_exposure(corpus['program_groups'][:1]*2, 0)
    broken = copy.deepcopy(corpus['program_groups'][0])
    broken['programs'].pop()
    with pytest.raises(ValueError):
        validate_group(broken)
