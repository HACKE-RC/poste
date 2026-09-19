"""V10 fixed-final source-only evaluation at512 and2048, with separate gold fit."""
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
from .context_window_evaluate import compare_predictions
from .encoder_adaptation_evaluate import capture_adapted, capture_controls
from .encoder_retention import digest_json
from .evaluation import evaluate_predictions
from .experiment import code_state, read_rows, sha256, write_json, write_rows
from .inference import load_checkpoint
from .joint_context_fit import binding_inventory, training_fit
from .retained_decoder_evaluate import DATASETS, evaluate_dataset, verify_files
from .status_weight_observe import ObservationProxy

CELLS = ('extra_common', 'extra_evidence')
CONTEXTS = (512, 2048)
RECIPE = 'last_two1000_joint_context_v10'
PROTOCOL_SHA = '51091c0ec24e89d6fddbc355dd83860b0144b34370fb4fe9bb2d86d7610bfb4a'
EXPECTED_ROWS = 6496
FIT_ROWS = 16304
FIT_COHORTS = {'common_replay':4000, 'expanded_teacher':152, 'evidence_train':4000}
read_json, bind, resolve = retention.read_json, retention.bind, retention.resolve


def sources():
    from .joint_context_train import sources as training_sources
    names = ('joint_context_evaluate.py','joint_context_fit.py','joint_context_train.py',
             'joint_context_data.py','status_weight_observe.py')
    return {**expansion.sources(), **training_sources(),
            **{name:sha256(Path(__file__).with_name(name)) for name in names}}


def validate_protocol(protocol):
    settings, fitting, training = protocol['evaluation'], protocol['evaluation']['training_fit'], protocol['training']
    cell_specs = {'extra_common':{'extra_cohort':'common_replay','role':'matched extra-document control'},
                  'extra_evidence':{'extra_cohort':'evidence_train','role':'sole candidate at2048 inference'}}
    if (protocol['recipe'] != RECIPE or protocol['cells'] != cell_specs
            or training['steps_per_cell'] != 1000 or training['extra_batch_documents'] != 4
            or training['core_batch_documents'] != {'common_replay':12,'expanded_teacher':4}
            or settings['advancement_gate'] != expansion.GATES
            or (settings['models'],settings['expected_new_predictions'],settings['window_max_tokens'],
                settings['window_overlap_tokens'],settings['threshold'],settings['batch_size']) != (2,6496,[512,2048],64,.5,16)
            or settings['datasets'] != {name:spec[3] for name,spec in DATASETS.items()}
            or fitting['cohorts'] != FIT_COHORTS or fitting['messages_per_cell'] != 8152 or fitting['total_messages'] != FIT_ROWS):
        raise ValueError('V10 fixed cell/context/fit/advancement contract differs')


def validate_global(config, complete, protocol_path, config_path):
    retention.validate_determinism(config.get('determinism'))
    retention.validate_determinism(complete.get('determinism'))
    if (config.get('recipe') != RECIPE or config.get('cells') != {
                'extra_common':'common_replay','extra_evidence':'evidence_train'}
            or config.get('steps') != 1000 or config.get('execution_only_canary') is not False
            or config.get('training_budget_seconds') != 600 or config.get('head_learning_rate') != .001
            or config.get('encoder_learning_rate') != 1e-5
            or config.get('protocol_sha256') != sha256(protocol_path)
            or complete.get('protocol_sha256') != sha256(protocol_path) or complete.get('config_sha256') != sha256(config_path)
            or any(complete.get(k) is not True for k in ('complete','sources_unchanged','inputs_unchanged'))
            or complete.get('execution_only_canary') is not False or complete.get('development_evaluation_performed') is not False
            or complete.get('completed_models') != 2 or set(complete.get('cells',{})) != set(CELLS)
            or type(complete.get('training_seconds')) not in (int,float)
            or not math.isfinite(complete['training_seconds']) or not 0 < complete['training_seconds'] <= 600):
        raise ValueError('Require both completed fixed-final V10 cells within the shared budget')


def checkpoint_metadata(cell, protocol_hash, config_hash, cohorts, anchor):
    return {'cell':cell,'recipe':RECIPE,'steps':1000,'protocol_sha256':protocol_hash,'config_sha256':config_hash,
        'status_ce_weight':.25,'extra_task_weight':.25,'core_max_tokens':512,'extra_max_tokens':1024,
        'purpose_kl_weight':1.,'boundary_ce_weight':1.,'temperature':2.,
        'shared_anchor_cache_sha256':anchor['cache_sha256'],'shared_anchor_checkpoint_sha256':anchor['checkpoint_sha256'],
        'extra_cohort':'common_replay' if cell=='extra_common' else 'evidence_train',
        'cohort_ids_sha256':{name:digest_json([r['id'] for r in rows]) for name,rows in cohorts.items()},
        'determinism':retention.DETERMINISM}


def capture_training(root, protocol_path, directory):
    from . import joint_context_train as training
    protocol = read_json(protocol_path)
    if sha256(protocol_path) != PROTOCOL_SHA:
        raise ValueError('V10 protocol bytes differ from preregistration')
    validate_protocol(protocol)
    cp, dp = directory/'config.json', directory/'completion.json'
    config, complete = read_json(cp), read_json(dp)
    validate_global(config,complete,protocol_path,cp)  # Before reading any development dataset.
    files = {}
    for path in (protocol_path,cp,dp):
        bind(files,path)
    if config['source_sha256'] != training.sources():
        raise ValueError('Training source closure changed')
    for name,digest in config['source_sha256'].items():
        bind(files,Path(__file__).with_name(name),digest)
    for path,digest in config['input_files'].items():
        bind(files,resolve(root,path),digest)
    prepared = training.prepare(SimpleNamespace(protocol=protocol_path,steps=1000,preflight_only=True,canary=None))
    if (config['cohorts'] != prepared.summaries or config['orders'] != prepared.order_hashes
            or config['anchor'] != prepared.anchor_metadata
            or {name:len(rows) for name,rows in prepared.cohorts.items()} != FIT_COHORTS):
        raise ValueError('Full-source cohorts, context gates, orders or anchor differ')
    prerequisite = config['canary_prerequisite']
    checked = training.validate_completed_canary(resolve(root,prerequisite['directory']),sha256(protocol_path),
                                                  config['source_sha256'],prepared.parent['model_state'])
    if checked != prerequisite:
        raise ValueError('Completed V10 canary/input closure differs')
    prepared.closure.update(checked['closure'])
    models = {}
    for cell in CELLS:
        target, info = directory/cell, complete['cells'][cell]
        for name,field in training.ARTIFACT_KEYS.items():
            bind(files,target/name,info[field])
        training.validate_cell(target,cell,config,prepared.parent['model_state'],info,prepared.cohorts)
        record = capture_adapted(target,info['checkpoint_sha256'],arm=cell,parent=prepared.parent,
            parent_sha=sha256(prepared.parent_path),config_sha=sha256(cp))
        checkpoint = torch.load(target/'best.pt',map_location='cpu',weights_only=True)
        metadata = checkpoint_metadata(cell,sha256(protocol_path),sha256(cp),prepared.cohorts,prepared.anchor_metadata)
        trained = read_json(target/'training.json')
        if checkpoint.get('joint_context') != metadata or trained.get('joint_context') != metadata:
            raise ValueError('Checkpoint full-context/data-package metadata differs')
        files.update(record['files']); models[cell] = {**record,'joint_context':metadata}
    for path,digest in prepared.closure.items():
        bind(files,resolve(root,path),digest)
    verify_files(files)
    return protocol,models,prepared.cohorts,prepared.tokenizer,files


def source_lengths(datasets, tokenizer):
    lengths = {name:{r['id']:len(tokenizer.encode(r['text']).input_ids) for r in rows}
               for name,(rows,_) in datasets.items()}
    if any(n > 2048 for part in lengths.values() for n in part.values()):
        raise ValueError('Selected full development source exceeds2048; no truncation or dropping')
    return lengths


def prepare(root, output, protocol_path, training_run):
    if output.exists():
        raise ValueError('Preserve prior evaluation attempts')
    with chdir(root):
        protocol,models,cohorts,tokenizer,files = capture_training(root,protocol_path,training_run)
        inherited_path = resolve(root,protocol['basis']['core_data_protocol']['path'])
        bind(files,inherited_path,protocol['basis']['core_data_protocol']['sha256'])
        datasets,controls,closure,_ = capture_controls(root,read_json(inherited_path)); files.update(closure)
    if sum(len(rows) for rows,_ in datasets.values())*len(models)*len(CONTEXTS) != EXPECTED_ROWS:
        raise ValueError('Product source/context denominator differs')
    lengths = source_lengths(datasets,tokenizer)
    inventory = binding_inventory(cohorts['evidence_train'])
    verify_files(files)
    return protocol,models,datasets,cohorts,controls,lengths,inventory,files


def advancement(summaries, frozen, processing_complete):
    # Reuse unchanged action/risk/proposal floors; ONLY actual2048 arms enter.
    mapped = {profile:{'old_teacher_control':summaries['extra_common']['2048'],
                       'expanded_teacher':summaries['extra_evidence']['2048']} for profile in expansion.PROFILES}
    result = expansion.advancement(mapped,frozen,processing_complete)['prospective_gates']['no_retention']
    gates = {key.replace('old_teacher_control','extra_common_2048').replace('expanded_teacher','extra_evidence_2048'):value
             for key,value in result['gates'].items()}
    return {'eligible_cell':'extra_evidence','eligible_max_tokens':2048,'gates':gates,'all_passed':result['all_passed'],
            'selected_development_candidate':{'cell':'extra_evidence','max_tokens':2048} if result['all_passed'] else None}


def aggregate(datasets, predictions, frozen, lengths, processing):
    summaries = {cell:{str(cap):{name:evaluate_predictions(rows,predictions[cell,cap,name],threshold=.5)['summary']
                    for name,(rows,_) in datasets.items()} for cap in CONTEXTS} for cell in CELLS}
    paired = {str(cap):{name:compare_predictions(rows,predictions['extra_common',cap,name],
                       predictions['extra_evidence',cap,name],lengths[name]) for name,(rows,_) in datasets.items()} for cap in CONTEXTS}
    context = {cell:{name:compare_predictions(rows,predictions[cell,512,name],predictions[cell,2048,name],lengths[name])
                     for name,(rows,_) in datasets.items()} for cell in CELLS}
    floors = {name:evaluate_predictions(rows,frozen['audited_teacher_auxiliary',name],threshold=.5)['summary']
              for name,(rows,_) in datasets.items()}
    return {'summaries':summaries,'matched_extra_data':paired,'within_checkpoint_context':context,
        'advancement':advancement(summaries,floors,processing),
        'scope':'Two fixed training cells at two fixed inference contexts.512 is descriptive only; no isolated causal training-context or CPU-cost claim.'}


def _source_snapshots(output, runtime, files):
    folder = output/'sources'; folder.mkdir()
    copied = {}
    for name,digest in runtime.items():
        source = Path(__file__).with_name(name)
        if sha256(source) != digest:
            raise ValueError('Evaluation source changed before its snapshot')
        path = folder/name; path.write_bytes(source.read_bytes()); bind(files,path,digest)
        copied[name] = {'path':str(path),'sha256':digest}
    return copied


def evaluate_pass(model, tokenizer, rows, metadata, model_record, target, files, *, cap, device, threads, item):
    proxy = ObservationProxy(model,tokenizer,rows,max_tokens=cap,overlap_tokens=64)
    try:
        item.update(evaluate_dataset(proxy,tokenizer,rows,metadata,model_record,target,files,
                                    device=device,threads=threads,max_tokens=cap,overlap_tokens=64))
    finally:
        path = target.with_suffix('.observations-partial.json')
        write_json(path,proxy.partial_snapshot())
        item['partial_observations'] = {'path':str(path),'sha256':sha256(path)}
        item['observation_encode_batches'] = len(proxy.batches)
    predictions = read_rows(target.with_suffix('.jsonl'))
    observations = proxy.finalize(predictions)
    if retention.validate_source_records(rows,predictions) != read_json(target.with_suffix('.metrics.json')):
        raise ValueError('Saved product source/metric verification differs')
    if cap == 2048 and any(not p.get('error') and (p.get('window_count') != 1 or len(o['windows']) != 1)
                           for p,o in zip(predictions,observations,strict=True)):
        raise ValueError('Full2048 source unexpectedly split after source-length gate')
    path = target.with_suffix('.observations.jsonl'); write_rows(path,observations)
    item.update(source_records_valid=True,observations={'path':str(path),'sha256':sha256(path),
                'rows':len(observations),'windows':sum(len(r['windows']) for r in observations),'same_pass':True})
    return predictions


def run(root, output, protocol_path, training_run, *, device='cuda', threads=4, preflight_only=False):
    root,output,protocol_path,training_run = map(lambda p:Path(p).resolve(),(root,output,protocol_path,training_run))
    if os.environ.get('POSTE_OTP_DECODER','python') != 'python' or threads < 1:
        raise ValueError('Require positive threads and the Python decoder')
    try:
        protocol,models,datasets,cohorts,controls,lengths,inventory,files = prepare(root,output,protocol_path,training_run)
    except Exception as exc:
        if not output.exists():
            output.mkdir(parents=True)
            write_json(output/'preflight-failure.json',{'complete':False,'model_calls':0,'error_type':type(exc).__name__,'error':str(exc)})
        raise
    if preflight_only:
        return {'preflight_passed':True,'model_calls':0,'expected_new_predictions':EXPECTED_ROWS,
                'training_fit_messages':FIT_ROWS,'full_development_sources_fit2048':True,'binding_inventory':inventory}
    torch.set_num_threads(threads); torch.set_float32_matmul_precision('highest')
    torch.backends.cuda.matmul.allow_tf32 = torch.backends.cudnn.allow_tf32 = False
    output.mkdir(parents=True); runtime = sources(); output_files = {}
    for name,digest in runtime.items():
        bind(files,Path(__file__).with_name(name),digest)
    snapshots = _source_snapshots(output,runtime,files)
    path = output/'source-token-lengths.json'; write_json(path,lengths); bind(files,path)
    campaign = {'complete':False,'processing_complete':False,'code_state':code_state(),'runtime_before':runtime,
        'source_snapshots':snapshots,'frozen_artifacts':files,'protocol':str(protocol_path),'protocol_sha256':sha256(protocol_path),
        'training_run':str(training_run),'training_recipe':RECIPE,'models':models,'contexts':list(CONTEXTS),
        'source_token_lengths':{'path':str(path),'sha256':sha256(path)},'binding_inventory':inventory,
        'expected_new_predictions':EXPECTED_ROWS,'expected_training_fit_messages':FIT_ROWS,
        'datasets':{name:metadata for name,(_,metadata) in datasets.items()},
        'passes':[{'model':cell,'max_tokens':cap,'dataset':name,'status':'pending','expected_rows':len(rows)}
                  for cell in CELLS for cap in CONTEXTS for name,(rows,_) in datasets.items()],
        'training_fit':{cell:{'status':'pending','expected_messages':8152} for cell in CELLS}}
    write_json(output/'campaign.json',campaign); predictions = {}
    try:
        for cell in CELLS:
            verify_files(files)
            model,tokenizer,_ = load_checkpoint(models[cell]['directory'],device)
            if any(p.is_floating_point() and p.dtype != torch.float32 for p in model.parameters()):
                raise ValueError('Require original FP32 inference')
            if source_lengths(datasets,tokenizer) != lengths:
                raise ValueError('Actual checkpoint tokenizer changed full-source token counts')
            for cap in CONTEXTS:
                for name,(rows,metadata) in datasets.items():
                    item = next(p for p in campaign['passes'] if (p['model'],p['max_tokens'],p['dataset'])==(cell,cap,name))
                    item['status'] = 'running'; write_json(output/'campaign.json',campaign)
                    target = output/cell/f'tokens{cap}'/name
                    result = evaluate_pass(model,tokenizer,rows,metadata,models[cell],target,files,
                                           cap=cap,device=device,threads=threads,item=item)
                    path = target.with_suffix('.comparison.json')
                    write_json(path,{'frozen_teacher_512':compare_predictions(rows,controls['audited_teacher_auxiliary',name],result,lengths[name])})
                    item.update(status='complete',comparison=str(path),comparison_sha256=sha256(path))
                    predictions[cell,cap,name] = result
                    for suffix in ('.jsonl','.metrics.json','.provenance.json','.comparison.json','.observations.jsonl','.observations-partial.json'):
                        bind(output_files,target.with_suffix(suffix))
                    campaign['output_artifacts'] = output_files; write_json(output/'campaign.json',campaign)
                    print(json.dumps({'cell':cell,'max_tokens':cap,'dataset':name,'summary':item['summary']}),flush=True)
            fit_path,trace = output/cell/'training-fit.json',output/cell/'training-fit-attempts.jsonl'
            campaign['training_fit'][cell].update(status='running',attempt_trace=str(trace))
            write_json(output/'campaign.json',campaign)
            write_json(fit_path,{'complete':False,'expected_messages':8152,'scope':'Full-source annotated-span diagnostics; outside selector'})
            try:
                fitted = training_fit(model,tokenizer,cohorts,cell=cell,device=device,batch_size=16,trace_path=trace)
            finally:
                if trace.exists():
                    bind(output_files,trace)
                    campaign['training_fit'][cell]['attempt_trace_sha256'] = sha256(trace)
            messages = sum(part['summary']['documents'] for part in fitted.values())
            failed = sum(part['summary']['failed_documents'] for part in fitted.values())
            if messages != 8152:
                raise ValueError('Full-source oracle-fit source denominator differs')
            write_json(fit_path,{'complete':True,'processing_complete':failed==0,'model':models[cell],'cohorts':fitted,
                'threshold':.5,'max_tokens':1024,'model_messages':messages,'failed_messages':failed,
                'scope':'Gold annotated candidates; evidence is in-sample only for extra_evidence. No product/boundary accuracy or selection claim.'})
            bind(output_files,fit_path)
            campaign['training_fit'][cell].update(status='complete',path=str(fit_path),sha256=sha256(fit_path),messages=messages,failed_messages=failed)
            verify_files(files); campaign['output_artifacts'] = output_files; write_json(output/'campaign.json',campaign)
            del model,tokenizer
            if device.startswith('cuda'):
                torch.cuda.empty_cache()
        processing = all(p['summary']['failure_messages']==0 for p in campaign['passes']) and all(
            fit['failed_messages']==0 for fit in campaign['training_fit'].values())
        result = aggregate(datasets,predictions,controls,lengths,processing)
        path = output/'comparisons.json'; write_json(path,result); bind(output_files,path)
        campaign['comparisons'] = {'path':str(path),'sha256':sha256(path)}
        verify_files(files); verify_files(output_files)
        campaign['runtime_after'] = sources()
        if campaign['runtime_after'] != runtime:
            raise ValueError('V10 evaluation/observation sources changed')
        campaign.update(complete=True,processing_complete=processing,
                        selected_development_candidate=result['advancement']['selected_development_candidate'])
    except BaseException as exc:
        for item in campaign['passes']:
            if item['status']=='running': item.update(status='failed',error_type=type(exc).__name__,error=str(exc))
        for item in campaign['training_fit'].values():
            if item['status']=='running': item.update(status='failed',error_type=type(exc).__name__,error=str(exc))
        campaign.update(complete=False,error_type=type(exc).__name__,error=str(exc))
        raise
    finally:
        campaign['pass_status_counts'] = dict(Counter(p['status'] for p in campaign['passes']))
        campaign['completed_prediction_rows'] = sum(p.get('accounting',{}).get('prediction_rows',0) for p in campaign['passes'])
        campaign['completed_training_fit_messages'] = sum(p.get('messages',0) for p in campaign['training_fit'].values())
        campaign['output_artifacts'] = output_files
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
    args = parser.parse_args(); os.environ['POSTE_OTP_DECODER']='python'
    result = run(args.root,args.output,args.protocol or args.root/'experiments/joint_context_v10.json',args.training_run,
                 device=args.device,threads=args.threads,preflight_only=args.preflight_only)
    print(json.dumps({k:v for k,v in result.items() if k in ('complete','processing_complete','preflight_passed','model_calls')}),flush=True)


if __name__=='__main__':
    main()
