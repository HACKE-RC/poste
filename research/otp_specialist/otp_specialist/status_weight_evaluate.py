"""Fixed V9 product comparison with same-pass probability observations."""
from __future__ import annotations

import argparse
from collections import Counter
from contextlib import chdir
import json
import math
import os
from pathlib import Path
from types import SimpleNamespace

import torch

from . import encoder_expansion_evaluate as expansion
from . import encoder_retention_evaluate as retention
from .context_window_evaluate import compare_predictions, validate_control_pass
from .encoder_adaptation_evaluate import PREFIXES, capture_adapted, capture_controls
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint
from .retained_decoder_evaluate import DATASETS, evaluate_dataset, verify_files
from .retained_decoder_train import tensor_hash
from .status_weight_observe import ObservationProxy, stripped_predictions, training_fit

CELLS = {"status_025": .25, "status_100": 1.}
RECIPE = "last_two1000_status_weight_v9"
PROTOCOL_SHA = "cb41304d04453c49795671bfee39a17f2e6551bf3800de4c02d1dd3766e36396"
EXPECTED_ROWS = 3248
read_json, bind, resolve = retention.read_json, retention.bind, retention.resolve


def sources():
    names = ("status_weight_evaluate.py", "status_weight_observe.py", "status_weight_train.py", "status_weight_loss.py")
    return {**expansion.sources(), **{name: sha256(Path(__file__).with_name(name)) for name in names}}


def validate_protocol(protocol):
    settings, training = protocol['evaluation'], protocol['training']
    if (protocol['recipe'] != RECIPE or protocol['cells'] != CELLS or training['steps_per_cell'] != 1000
            or settings['advancement_gate'] != expansion.GATES
            or (settings['models'], settings['expected_new_predictions'], settings['window_max_tokens'],
                settings['window_overlap_tokens'], settings['threshold'], settings['batch_size']) != (2, 3248, 512, 64, .5, 16)
            or settings['datasets'] != {name: item[3] for name,item in DATASETS.items()}
            or settings['training_fit']['messages_per_cell'] != 4152 or settings['training_fit']['total_messages'] != 8304):
        raise ValueError('V9 fixed model, dataset, threshold or advancement contract differs')


def validate_global(config, complete, protocol_path, config_path):
    retention.validate_determinism(config.get('determinism'))
    retention.validate_determinism(complete.get('determinism'))
    if (config.get('recipe') != RECIPE or config.get('cells') != CELLS or config.get('steps') != 1000
            or config.get('execution_only_canary') is not False or config.get('training_budget_seconds') != 600
            or config.get('head_learning_rate') != .001 or config.get('encoder_learning_rate') != 1e-5
            or config.get('threshold') != .5 or config.get('protocol_sha256') != sha256(protocol_path)
            or complete.get('protocol_sha256') != sha256(protocol_path) or complete.get('config_sha256') != sha256(config_path)
            or any(complete.get(k) is not True for k in ('complete','sources_unchanged','inputs_unchanged'))
            or complete.get('execution_only_canary') is not False or complete.get('development_evaluation_performed') is not False
            or complete.get('completed_models') != 2 or set(complete.get('cells',{})) != set(CELLS)
            or type(complete.get('training_seconds')) not in (float,int)
            or not math.isfinite(complete['training_seconds']) or not 0 < complete['training_seconds'] < 600):
        raise ValueError('Require both completed fixed-final V9 cells within the shared budget')


def validate_steps(record, steps, cohorts, orders, weight):
    expansion.validate_steps(record, steps, cohorts, orders, 'purpose_kl_boundary_ce', 'expanded_teacher')
    for index, step in enumerate(steps):
        terms = step['task_terms']
        if (set(terms) != {'legacy_task','purpose_ce','status_ce','status_ce_weight','status_addition'}
                or any(type(v) not in (float,int) or not math.isfinite(v) for v in terms.values())
                or terms['status_ce_weight'] != weight):
            raise ValueError('Status loss component or coefficient differs')
        expected = terms['legacy_task'] + (weight - .25) * terms['status_ce']
        if (not math.isclose(step['components']['task'], expected, rel_tol=1e-5, abs_tol=1e-6)
                or not math.isclose(terms['status_addition'], expected-terms['legacy_task'], rel_tol=1e-5, abs_tol=1e-6)
                or (weight == .25 and (terms['status_addition'] != 0 or step['components']['task'] != terms['legacy_task']))):
            raise ValueError('Status task arithmetic differs from fixed same-output reweighting')
        if (index+1 in (1,100,500,1000)) != ('gradient_diagnostics' in step):
            raise ValueError('Required training diagnostic steps differ')


def capture_training(root, protocol_path, directory):
    from . import status_weight_train as training
    from .encoder_retention import digest_json
    protocol = read_json(protocol_path)
    if sha256(protocol_path) != PROTOCOL_SHA:
        raise ValueError('V9 protocol bytes differ from preregistration')
    validate_protocol(protocol)
    cp, dp = directory/'config.json', directory/'completion.json'
    config, complete = read_json(cp), read_json(dp)
    validate_global(config, complete, protocol_path, cp)
    files = {}
    for path in (protocol_path,cp,dp):
        bind(files,path)
    if config['source_sha256'] != training.sources():
        raise ValueError('Training source closure changed')
    for name,digest in config['source_sha256'].items():
        bind(files,Path(__file__).with_name(name),digest)
    for path,digest in config['input_files'].items():
        bind(files,resolve(root,path),digest)
    prepared = training.prepare(SimpleNamespace(protocol=protocol_path, steps=1000, preflight_only=True, canary=None))
    _, parent_path, parent, _, cohorts, _, summaries, orders, order_hashes, _, anchor, references, closure = prepared
    if (config['cohorts'] != summaries or config['orders'] != order_hashes
            or order_hashes != protocol['training']['order_sha256'] or config['anchor'] != anchor):
        raise ValueError('Source cohort, order, full-context or anchor identity differs')
    if {k:len(v) for k,v in cohorts.items()} != {'common_replay':4000,'expanded_teacher':152}:
        raise ValueError('Training fit/source cohort denominator differs')
    prerequisite = config['canary_prerequisite']
    canary = training.validate_completed_canary(resolve(root,prerequisite['directory']), sha256(protocol_path),
                                                config['source_sha256'],parent['model_state'])
    if canary != prerequisite:
        raise ValueError('V9 completed-canary closure differs')
    closure.update(canary['closure'])
    if config['replay_references'] != {k:str(v) for k,v in references.items()}:
        raise ValueError('Frozen V7 replay reference differs')
    models = {}
    for cell,weight in CELLS.items():
        target, info = directory/cell, complete['cells'][cell]
        for filename,field in training.ARTIFACT_KEYS.items():
            bind(files,target/filename,info[field])
        trained = read_json(target/'training.json')
        if any(trained.get(k) != v for k,v in info.items() if k not in {'checkpoint_sha256','training_sha256'}):
            raise ValueError('Completion does not match actual training record')
        record = capture_adapted(target,info['checkpoint_sha256'],arm=cell,parent=parent,
                                 parent_sha=sha256(parent_path),config_sha=sha256(cp))
        state = training.v7.validate_initial_and_final(target,parent['model_state'],trained)
        metadata = {'cell':cell,'status_ce_weight':weight,'recipe':RECIPE,'protocol_sha256':sha256(protocol_path),
                    'config_sha256':sha256(cp),'steps':1000,'purpose_kl_weight':1.,'boundary_ce_weight':1.,'temperature':2.,
                    'shared_anchor_cache_sha256':anchor['cache_sha256'],'shared_anchor_checkpoint_sha256':anchor['checkpoint_sha256'],
                    'cohort_ids_sha256':digest_json([r['id'] for r in cohorts['expanded_teacher']]),'determinism':retention.DETERMINISM}
        if state.get('status_weight') != metadata or trained.get('status_weight') != metadata:
            raise ValueError('Actual checkpoint status-weight/anchor metadata differs')
        if trained['order_sha256'] != {'common_indices':order_hashes['common_replay'],'auxiliary_indices':order_hashes['expanded_teacher']}:
            raise ValueError('Cell sampling order differs')
        validate_steps(trained,read_rows(target/'steps.jsonl'),cohorts,orders,weight)
        parity = trained['initial_parity']
        if not parity['noop_forward_exact'] or not parity['noop_actual_proposals_scores_exact']:
            raise ValueError('Original no-op forward/source parity did not pass')
        files.update(record['files'])
        models[cell] = {**record,'status_weight':metadata}
    if training.v7.compare_replay(directory/'status_025',references,parent['model_state'],1000) != complete['control_replay']:
        raise ValueError('Full status0.25 historical67-tensor/loss/order replay differs')
    for path,digest in closure.items():
        bind(files,resolve(root,path),digest)
    verify_files(files)
    return protocol,models,cohorts,files


def capture_v7(root, protocol, datasets):
    files = {}
    spec = protocol['basis']['v7_recount']
    audit_path = resolve(root,spec['path']); bind(files,audit_path,spec['sha256'])
    audit = read_json(audit_path)
    paths = [p for p,d in audit['artifact_hashes'].items() if d == audit['campaign_sha256']]
    if not audit['checks_passed'] or len(paths) != 1:
        raise ValueError('V7 independent recount does not bind a unique campaign')
    path = Path(paths[0]); bind(files,path,audit['campaign_sha256']); campaign = read_json(path)
    if not campaign['complete'] or not campaign['processing_complete']:
        raise ValueError('V7 historical product evaluation is incomplete')
    files.update(campaign['frozen_artifacts']); verify_files(files)
    output = {}
    name = 'purpose_kl_boundary_ce/expanded_teacher'
    for dataset,(rows,metadata) in datasets.items():
        passes = [p for p in campaign['passes'] if p['model'] == name and p['dataset'] == dataset]
        if len(passes) != 1:
            raise ValueError('V7 comparison pass missing or duplicated')
        pp = path.parent/name/dataset
        provenance = read_json(pp.with_suffix('.provenance.json'))
        view = retention.projected_runtime(campaign,provenance,sources())
        predictions,closure = validate_control_pass(view,passes[0],path.parent,rows,metadata,campaign['models'][name])
        retention.validate_source_records(rows,predictions)
        output[dataset] = predictions; files.update(closure)
    for name,digest in campaign['runtime_before'].items():
        bind(files,Path(__file__).with_name(name),digest)
    return output,files


def advancement(summaries, frozen, processing_complete):
    # Reuse all V7 absolute/relative/both-cell proposal gates, but expose only
    # this actual two-cell intervention and never invent another candidate.
    mapped = {profile:{'old_teacher_control':summaries['status_025'], 'expanded_teacher':summaries['status_100']}
              for profile in expansion.PROFILES}
    checked = expansion.advancement(mapped,frozen,processing_complete)['prospective_gates']['no_retention']
    gates = {key.replace('old_teacher_control','status_025').replace('expanded_teacher','status_100'):value
             for key,value in checked['gates'].items()}
    return {'eligible_cell':'status_100','gates':gates,'all_passed':checked['all_passed'],
            'selected_development_cell':'status_100' if checked['all_passed'] else None}


def aggregate(datasets, predictions, frozen, lengths, processing):
    summaries = {cell:{name:evaluate_predictions(rows,predictions[cell,name],threshold=.5)['summary']
                      for name,(rows,_) in datasets.items()} for cell in CELLS}
    comparison = {name:compare_predictions(rows,predictions['status_025',name],predictions['status_100',name],lengths[name])
                  for name,(rows,_) in datasets.items()}
    floors = {name:evaluate_predictions(rows,frozen['audited_teacher_auxiliary',name],threshold=.5)['summary']
              for name,(rows,_) in datasets.items()}
    return {'summaries':summaries,'matched_status_weight':comparison,
            'advancement':advancement(summaries,floors,processing),
            'scope':'One-seed reused-development paired loss comparison; no factorial interaction is identifiable from two cells.'}


def prepare(root, output, protocol_path, training_run):
    if output.exists():
        raise ValueError('Preserve prior evaluation attempts')
    with chdir(root):
        protocol,models,cohorts,files = capture_training(root,protocol_path,training_run)
        inherited_path = resolve(root,protocol['basis']['protocol']['path'])
        bind(files,inherited_path,protocol['basis']['protocol']['sha256'])
        datasets,frozen,closure,_ = capture_controls(root,read_json(inherited_path)); files.update(closure)
        historical,closure = capture_v7(root,protocol,datasets); files.update(closure)
    if len(models) != 2 or sum(len(r) for r,_ in datasets.values())*2 != EXPECTED_ROWS:
        raise ValueError('Fixed product prediction denominator differs')
    verify_files(files)
    return protocol,models,datasets,cohorts,{'frozen':frozen,'v7':historical},files


def run(root, output, protocol_path, training_run, *, device='cuda', threads=4, preflight_only=False):
    root,output,protocol_path,training_run = map(lambda p:Path(p).resolve(),(root,output,protocol_path,training_run))
    if os.environ.get('POSTE_OTP_DECODER','python') != 'python' or threads < 1:
        raise ValueError('Require Python decoding and positive thread count')
    try:
        protocol,models,datasets,cohorts,references,files = prepare(root,output,protocol_path,training_run)
    except Exception as exc:
        if not output.exists():
            output.mkdir(parents=True)
            write_json(output/'preflight-failure.json',{'complete':False,'model_calls':0,'error_type':type(exc).__name__,'error':str(exc)})
        raise
    if preflight_only:
        return {'preflight_passed':True,'model_calls':0,'expected_new_predictions':EXPECTED_ROWS,'training_fit_messages':8304}
    torch.set_num_threads(threads); torch.set_float32_matmul_precision('highest')
    torch.backends.cuda.matmul.allow_tf32 = torch.backends.cudnn.allow_tf32 = False
    output.mkdir(parents=True)
    runtime = sources(); output_files = {}
    for name,digest in runtime.items():
        bind(files,Path(__file__).with_name(name),digest)
    campaign = {'complete':False,'processing_complete':False,'code_state':code_state(),'runtime_before':runtime,
        'frozen_artifacts':files,'protocol':str(protocol_path),'protocol_sha256':sha256(protocol_path),
        'training_run':str(training_run),'training_recipe':RECIPE,'models':models,
        'expected_new_predictions':3248,'expected_training_fit_messages':8304,
        'datasets':{name:meta for name,(_,meta) in datasets.items()},'passes':[
            {'model':cell,'dataset':name,'status':'pending','expected_rows':len(rows)}
            for cell in CELLS for name,(rows,_) in datasets.items()],
        'training_fit':{cell:{'status':'pending'} for cell in CELLS}}
    write_json(output/'campaign.json',campaign)
    predictions,lengths = {},None
    try:
        for cell in CELLS:
            model,tokenizer,_ = load_checkpoint(models[cell]['directory'],device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError('Require original FP32 inference')
            current = {name:{r['id']:len(tokenizer.encode(r['text']).input_ids) for r in rows} for name,(rows,_) in datasets.items()}
            if lengths is None:
                lengths = current; path = output/'source-token-lengths.json'; write_json(path,lengths)
                bind(files,path); campaign['source_token_lengths'] = {'path':str(path),'sha256':sha256(path)}
            elif current != lengths:
                raise ValueError('Source token lengths changed between fixed cells')
            for name,(rows,metadata) in datasets.items():
                verify_files(files)
                item = next(p for p in campaign['passes'] if p['model'] == cell and p['dataset'] == name)
                item['status'] = 'running'; write_json(output/'campaign.json',campaign)
                target = output/cell/name
                proxy = ObservationProxy(model,tokenizer,rows)
                try:
                    item.update(evaluate_dataset(proxy,tokenizer,rows,metadata,models[cell],target,files,
                                                device=device,threads=threads,max_tokens=512,overlap_tokens=64))
                finally:
                    # Preserve partial raw observation state if original inference
                    # or the adapter fails; successful records are written below.
                    partial_path = target.with_suffix('.observations-partial.json')
                    write_json(partial_path,proxy.partial_snapshot())
                    item['observation_encode_batches'] = len(proxy.batches)
                    item['partial_observations'] = {'path':str(partial_path),'sha256':sha256(partial_path)}
                result = read_rows(target.with_suffix('.jsonl'))
                observations = proxy.finalize(result)
                observation_path = target.with_suffix('.observations.jsonl'); write_rows(observation_path,observations)
                if retention.validate_source_records(rows,result) != read_json(target.with_suffix('.metrics.json')):
                    raise ValueError('Saved product metric/source recount differs')
                if cell == 'status_025' and stripped_predictions(result) != stripped_predictions(references['v7'][name]):
                    raise ValueError('Observed0.25 product predictions do not reproduce V7 exactly')
                comparisons = {'v7_control':compare_predictions(rows,references['v7'][name],result,lengths[name]),
                    'frozen_teacher':compare_predictions(rows,references['frozen']['audited_teacher_auxiliary',name],result,lengths[name])}
                path = target.with_suffix('.comparison.json'); write_json(path,comparisons)
                predictions[cell,name] = result
                item.update(status='complete',source_records_valid=True,comparison=str(path),comparison_sha256=sha256(path),
                    observations={'path':str(observation_path),'sha256':sha256(observation_path),'rows':len(observations),
                                  'windows':sum(len(r['windows']) for r in observations),'same_pass':True},
                    historical_product_parity=(cell == 'status_025'))
                for suffix in ('.jsonl','.metrics.json','.provenance.json','.comparison.json','.observations.jsonl','.observations-partial.json'):
                    bind(output_files,target.with_suffix(suffix))
                campaign['output_artifacts'] = output_files; write_json(output/'campaign.json',campaign)
                print(json.dumps({'cell':cell,'dataset':name,'summary':item['summary']}),flush=True)
            fit_path = output/cell/'training-fit.json'
            campaign['training_fit'][cell] = {'status':'running'}; write_json(output/'campaign.json',campaign)
            write_json(fit_path,{'complete':False,'scope':'Training-only oracle annotated-span fit; not selection',
                'model':models[cell],'expected_messages':4152})
            fitted = training_fit(model,tokenizer,cohorts,device=device,batch_size=16)
            if sum(part['summary']['documents'] for part in fitted.values()) != 4152:
                raise ValueError('Training-only oracle fit omitted source messages')
            write_json(fit_path,{'complete':True,'scope':'Training-only oracle annotated-span fit; no proposals/boundary or unlabeled negatives; not selection',
                'model':models[cell],'cohorts':fitted,'threshold':.5,'model_messages':4152})
            bind(output_files,fit_path)
            campaign['training_fit'][cell] = {'status':'complete','path':str(fit_path),'sha256':sha256(fit_path),'messages':4152}
            verify_files(files); campaign['output_artifacts'] = output_files; write_json(output/'campaign.json',campaign)
            del model,tokenizer
            if device.startswith('cuda'):
                torch.cuda.empty_cache()
        processing = all(p['summary']['failure_messages'] == 0 for p in campaign['passes'])
        summary = aggregate(datasets,predictions,references['frozen'],lengths,processing)
        path = output/'comparisons.json'; write_json(path,summary); bind(output_files,path)
        campaign['comparisons'] = {'path':str(path),'sha256':sha256(path)}
        verify_files(files); verify_files(output_files)
        campaign['runtime_after'] = sources()
        if campaign['runtime_after'] != runtime:
            raise ValueError('V9 evaluation/observation runtime changed')
        campaign.update(complete=True,processing_complete=processing,selected_development_cell=summary['advancement']['selected_development_cell'])
    except BaseException as exc:
        for item in campaign['passes']:
            if item['status'] == 'running':
                item.update(status='failed',error_type=type(exc).__name__,error=str(exc))
        for fit in campaign['training_fit'].values():
            if fit['status'] == 'running':
                fit.update(status='failed',error_type=type(exc).__name__,error=str(exc))
        campaign.update(complete=False,error_type=type(exc).__name__,error=str(exc))
        raise
    finally:
        campaign['pass_status_counts'] = dict(Counter(p['status'] for p in campaign['passes']))
        campaign['completed_prediction_rows'] = sum(p.get('accounting',{}).get('prediction_rows',0) for p in campaign['passes'])
        write_json(output/'campaign.json',campaign)
    return campaign


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root',type=Path,default=Path(__file__).resolve().parents[1])
    parser.add_argument('--protocol',type=Path)
    parser.add_argument('--training-run',type=Path,required=True)
    parser.add_argument('--output',type=Path,required=True)
    parser.add_argument('--device',choices=('cpu','cuda'),default='cuda')
    parser.add_argument('--threads',type=int,default=4)
    parser.add_argument('--preflight-only',action='store_true')
    args = parser.parse_args(); os.environ['POSTE_OTP_DECODER'] = 'python'
    result = run(args.root,args.output,args.protocol or args.root/'experiments/status_weight_v9.json',
                 args.training_run,device=args.device,threads=args.threads,preflight_only=args.preflight_only)
    print(json.dumps({k:v for k,v in result.items() if k in ('complete','processing_complete','preflight_passed','model_calls')}),flush=True)


if __name__ == '__main__':
    main()
