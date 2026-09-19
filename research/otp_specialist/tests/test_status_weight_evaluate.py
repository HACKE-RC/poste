"""Fixed V9 gates/provenance with no checkpoint forward calls."""
import copy
import json
from pathlib import Path

import pytest

from otp_specialist import status_weight_evaluate as module
from otp_specialist.experiment import sha256
from test_encoder_expansion_evaluate import step_records


def protocol():
    return json.loads((Path(__file__).parents[1]/'experiments/status_weight_v9.json').read_text())


def test_exact_two_cell_protocol_and_original_product_settings():
    module.validate_protocol(protocol())
    for key,value in [('expected_new_predictions',6496),('threshold',.3),('window_max_tokens',2048),('models',4)]:
        item=protocol();item['evaluation'][key]=value
        with pytest.raises(ValueError,match='contract'):
            module.validate_protocol(item)
    item=protocol();item['evaluation']['advancement_gate']['natural_actions_min']=96
    with pytest.raises(ValueError,match='contract'):
        module.validate_protocol(item)


def summaries():
    values={cell:{name:{'correct_actions':n,'correct_positive_actions':60,'wrong_nonempty_actions':15,
            'no_code_false_positives':10,'proposal_recall':1.}
            for name,n in [('natural-dev',98 if cell=='status_025' else 102),('v2-dev1024',1000),
                           ('evidence-dev',201),('mechanism',33)]} for cell in module.CELLS}
    return values,{d:{'proposal_recall':1.} for d in module.DATASETS}


def test_only_status100_eligible_no_control_selection_or_two_cell_factorial():
    cells,frozen=summaries()
    result=module.advancement(cells,frozen,True)
    assert result['all_passed'] and result['selected_development_cell']=='status_100'
    assert result['eligible_cell']=='status_100'
    cells['status_025']['natural-dev']['correct_actions']=103
    assert module.advancement(cells,frozen,True)['selected_development_cell'] is None


@pytest.mark.parametrize('cell,dataset,key,value',[
    ('status_100','natural-dev','correct_actions',101),('status_100','natural-dev','correct_positive_actions',59),
    ('status_100','natural-dev','wrong_nonempty_actions',16),('status_100','natural-dev','no_code_false_positives',11),
    ('status_025','natural-dev','correct_actions',99),('status_025','natural-dev','wrong_nonempty_actions',14),
    ('status_025','natural-dev','no_code_false_positives',9),('status_100','v2-dev1024','correct_actions',999),
    ('status_100','evidence-dev','correct_actions',200),('status_100','mechanism','correct_actions',32),
    ('status_025','mechanism','proposal_recall',.9),('status_100','natural-dev','proposal_recall',None)])
def test_every_preserved_floor_and_relative_risk_blocks(cell,dataset,key,value):
    values,frozen=summaries();values[cell][dataset][key]=value
    assert not module.advancement(values,frozen,True)['all_passed']


def test_processing_failure_is_a_gate_and_inputs_are_not_mutated():
    values,frozen=summaries();before=copy.deepcopy(values)
    result=module.advancement(values,frozen,False)
    assert result['selected_development_cell'] is None and values==before
    assert not result['gates']['processing_complete']['passed']


def test_completed_final_metadata_rejects_canary_partial_budget_and_recipe(tmp_path):
    pp,cp=tmp_path/'protocol.json',tmp_path/'config.json';pp.write_text(json.dumps(protocol()))
    config={'recipe':module.RECIPE,'cells':module.CELLS,'steps':1000,'execution_only_canary':False,
        'training_budget_seconds':600,'head_learning_rate':.001,'encoder_learning_rate':1e-5,
        'threshold':.5,'protocol_sha256':sha256(pp),'determinism':module.retention.DETERMINISM}
    cp.write_text(json.dumps(config))
    complete={'complete':True,'sources_unchanged':True,'inputs_unchanged':True,'execution_only_canary':False,
        'development_evaluation_performed':False,'completed_models':2,'cells':dict.fromkeys(module.CELLS,{}),
        'training_seconds':120.,'protocol_sha256':sha256(pp),'config_sha256':sha256(cp),'determinism':module.retention.DETERMINISM}
    module.validate_global(config,complete,pp,cp)
    for key,value in [('complete',False),('completed_models',1),('execution_only_canary',True),
                      ('training_seconds',float('nan')),('training_seconds',601),('protocol_sha256','changed')]:
        with pytest.raises(ValueError,match='both'):
            module.validate_global(config,{**complete,key:value},pp,cp)


@pytest.mark.parametrize('weight',[.25,1.])
def test_saved_same_output_task_arithmetic_and_diagnostic_schedule(weight):
    record,steps,cohorts,orders=step_records()
    task=.2+(weight-.25)*.1
    total=task+.1+.2
    for i,step in enumerate(steps):
        step['task_terms']={'legacy_task':.2,'purpose_ce':.175,'status_ce':.1,'status_ce_weight':weight,
                            'status_addition':task-.2}
        step['components']['task']=task;step['components']['weighted_total']=total
        step['loss']=total;record['training_loss'][i]=total
        if i+1 in (1,100,500,1000):step['gradient_diagnostics']={}
    module.validate_steps(record,steps,cohorts,orders,weight)
    steps[3]['task_terms']['status_ce_weight']=2.
    with pytest.raises(ValueError,match='coefficient'):
        module.validate_steps(record,steps,cohorts,orders,weight)


def test_training_failure_persists_preflight_error_without_development_read(monkeypatch,tmp_path):
    def fail(*args):raise ValueError('incomplete finals')
    monkeypatch.setattr(module,'capture_training',fail)
    monkeypatch.setattr(module,'capture_controls',lambda *args:pytest.fail('read development before final gate'))
    with pytest.raises(ValueError,match='finals'):
        module.run(tmp_path,tmp_path/'out',tmp_path/'protocol',tmp_path/'run',preflight_only=True)
    result=json.loads((tmp_path/'out/preflight-failure.json').read_text())
    assert result['model_calls']==0 and not result['complete']


def test_preflight_calls_no_model_and_does_not_create_outputs(monkeypatch,tmp_path):
    monkeypatch.setattr(module,'prepare',lambda *args:({}, {}, {}, {}, {}, {}))
    monkeypatch.setattr(module,'load_checkpoint',lambda *args:pytest.fail('preflight model call'))
    result=module.run(tmp_path,tmp_path/'out',tmp_path/'protocol',tmp_path/'run',preflight_only=True)
    assert result['expected_new_predictions']==3248 and result['training_fit_messages']==8304 and result['model_calls']==0
    assert not (tmp_path/'out').exists()
