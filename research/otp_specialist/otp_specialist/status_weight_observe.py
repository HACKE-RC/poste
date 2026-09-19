"""Record the original inference outputs without changing the product path."""
from __future__ import annotations

from collections import defaultdict
import hashlib

import numpy as np
import torch

from .schema import PURPOSES, STATUSES
from .tags import B, I, L, U
from .windowing import split_text


def stripped_predictions(predictions):
    """Strip measurement fields only; preserve every source/score/decision field."""
    ignored = {"latency_ms", "batch_latency_ms", "batch_size"}
    return [{key: value for key, value in row.items() if key not in ignored} for row in predictions]


def boundary_confidence(logits, start, end):
    """Same FP64 selected-tag probability as decoding, for an already decoded span."""
    row = np.asarray(logits, dtype=np.float64)
    if not 0 <= start < end <= len(row) or row.shape[1:] != (5,) or not np.isfinite(row).all():
        raise ValueError("Invalid observed boundary logits/span")
    centered = row - row.max(axis=1, keepdims=True)
    log_probs = centered - np.log(np.exp(centered).sum(axis=1, keepdims=True))
    tags = np.full(end - start, I, dtype=np.uint8)
    if len(tags) == 1:
        tags[0] = U
    else:
        tags[0], tags[-1] = B, L
    return float(np.exp(log_probs[np.arange(start, end), tags].mean()))


class ObservationProxy:
    """No gold labels, hooks, RNG draws, parameter writes or replacement outputs.

    The independent queue makes duplicate window text unambiguous. The original
    predict_rows still plans, encodes, decodes, scores and merges its own windows.
    """
    def __init__(self, model, tokenizer, rows, max_tokens=512, overlap_tokens=64):
        self.model = model
        self.rows = [{"id": row["id"], "text": row["text"]} for row in rows]
        if len({r["id"] for r in self.rows}) != len(self.rows):
            raise ValueError("Observation source IDs must be unique")
        self.queue, self.planning_errors = [], {}
        for row in self.rows:
            try:
                windows = split_text(row["text"], tokenizer, max_tokens, overlap_tokens)
            except (ValueError, RuntimeError) as exc:
                self.planning_errors[row["id"]] = type(exc).__name__
                continue
            for index, window in enumerate(windows):
                self.queue.append({"id": row["id"], "window_index": index, "text": window.text,
                                   "start": window.start, "end": window.end, "source_length": len(row["text"])})
        self.cursor, self.active, self.batches = 0, None, []
        self.errors = []

    def eval(self):
        self.model.eval()
        return self

    def release_unclassified(self):
        if self.active is not None:
            self.active[1]["unclassified_after_encode"] = True
            self.active = None

    def encode(self, inputs):
        # Original decoding can fail between encode and classify. Record that
        # gap without changing execution of the next otherwise valid batch.
        self.release_unclassified()
        sources = inputs["metadata"]
        windows = self.queue[self.cursor:self.cursor + len(sources)]
        if len(windows) != len(sources) or any(s.text != w["text"] for s, w in zip(sources, windows, strict=True)):
            self.errors.append("Source queue differs from actual encode metadata")
            raise ValueError(self.errors[-1])
        self.cursor += len(sources)
        record = {"windows": windows, "metadata": sources, "observations": None,
                  "token_counts": inputs["attention_mask"].sum(1).cpu().tolist(),
                  "byte_counts": inputs["byte_mask"].sum(1).cpu().tolist()}
        if record["byte_counts"] != [len(s.utf8_bytes) for s in sources]:
            self.errors.append("Observed source bytes were truncated")
            raise ValueError(self.errors[-1])
        self.batches.append(record)
        try:
            features = self.model.encode(inputs)
        except (ValueError, RuntimeError) as exc:
            record["error"] = type(exc).__name__
            raise
        self.active = (features, record)
        return features

    def classify(self, features, starts, ends, mask=None):
        if self.active is None or features is not self.active[0]:
            self.errors.append("Classify is not using its observed encode result")
            raise ValueError(self.errors[-1])
        _, record = self.active
        try:
            result = self.model.classify(features, starts, ends, mask)
            # These observational copies consume no randomness and leave the
            # original logits object untouched for predict_batch's own scoring.
            purpose = result["purpose_logits"].float().softmax(-1).cpu()
            status = result["status_logits"].float().softmax(-1).cpu()
            starts_cpu, ends_cpu = starts.cpu().tolist(), ends.cpu().tolist()
            real = torch.ones_like(starts, dtype=torch.bool) if mask is None else mask
            real = real.cpu().tolist()
            boundary = features.boundary_logits.detach().float().cpu().numpy()
            eligible = [i for i, value in enumerate(PURPOSES) if value in ("auth", "reset", "transaction")]
            current = STATUSES.index("current")
            observations = []
            for i, (window, source) in enumerate(zip(record["windows"], record["metadata"], strict=True)):
                values = []
                for j, valid in enumerate(real[i]):
                    if not valid:
                        continue
                    left, right = source.character_span(starts_cpu[i][j], ends_cpu[i][j])
                    confidence = boundary_confidence(boundary[i, :len(source.utf8_bytes)], starts_cpu[i][j], ends_cpu[i][j])
                    # Preserve the original two FP32 multiply roundings and sum.
                    score = float(confidence * purpose[i, j, eligible].sum() * status[i, j, current])
                    values.append({"start": window["start"] + left, "end": window["start"] + right,
                        "text": source.text[left:right], "local_start": left, "local_end": right,
                        "start_byte_local": starts_cpu[i][j], "end_byte_local": ends_cpu[i][j],
                        "purpose_probabilities": purpose[i, j].tolist(), "status_probabilities": status[i, j].tolist(),
                        "purpose": PURPOSES[int(purpose[i, j].argmax())], "status": STATUSES[int(status[i, j].argmax())],
                        "boundary_score": confidence, "score": score,
                        "complete": not ((left == 0 and window["start"] > 0) or
                                          (right == len(source.text) and window["end"] < window["source_length"]))})
                observations.append(values)
            record["observations"] = observations
            record["candidate_starts_byte"] = starts_cpu
            record["candidate_ends_byte"] = ends_cpu
            record["candidate_mask"] = real
            return result
        except (ValueError, RuntimeError) as exc:
            record["error"] = type(exc).__name__
            raise
        finally:
            self.active = None

    def partial_snapshot(self):
        """Serializable observed work, even when original inference has failed."""
        return {'complete': False, 'queued_windows': len(self.queue), 'encoded_windows': self.cursor,
                'planning_errors': self.planning_errors, 'observer_errors': self.errors,
                'batches': [{**{k:v for k,v in batch.items() if k not in ('windows','metadata')},
                             'windows': [{k:v for k,v in window.items() if k != 'text'} for window in batch['windows']]}
                            for batch in self.batches]}

    def finalize(self, predictions):
        """Join every queued window, then verify complete-only winning observations."""
        self.release_unclassified()
        if self.errors or self.cursor != len(self.queue):
            raise ValueError("Incomplete or inconsistent observed window execution: " + str(self.errors))
        if [p["id"] for p in predictions] != [r["id"] for r in self.rows]:
            raise ValueError("Product/observation source IDs differ")
        grouped = defaultdict(list)
        for batch_index, batch in enumerate(self.batches):
            for i, window in enumerate(batch["windows"]):
                record = {key: window[key] for key in ("window_index", "start", "end")}
                record.update(batch_index=batch_index, source_sha256=hashlib.sha256(window["text"].encode()).hexdigest(),
                              token_count=batch["token_counts"][i], byte_count=batch["byte_counts"][i],
                              observations=[] if batch["observations"] is None else batch["observations"][i])
                for key in ("candidate_starts_byte", "candidate_ends_byte", "candidate_mask"):
                    if key in batch:
                        record[key] = batch[key][i]
                if batch.get("error"):
                    record["error"] = batch["error"]
                if batch.get("unclassified_after_encode"):
                    record["unclassified_after_encode"] = True
                grouped[window["id"]].append(record)
        output = []
        for row, prediction in zip(self.rows, predictions, strict=True):
            windows = grouped[row["id"]]
            if [w["window_index"] for w in windows] != list(range(len(windows))):
                raise ValueError("Window observations changed source order")
            winners = reconcile_observations(windows)
            errors = [w["error"] for w in windows if w.get("error")]
            if row["id"] in self.planning_errors:
                errors.append(self.planning_errors[row["id"]])
            unclassified = any(w.get("unclassified_after_encode") for w in windows)
            if unclassified:
                if not prediction.get("error"):
                    raise ValueError("Missing classify observation without a product failure")
                errors.append("unclassified_after_encode")
            elif errors:
                if prediction.get("error") != errors[0]:
                    raise ValueError("Observed failure differs from product failure")
            else:
                verify_winners(winners, prediction)
            output.append({"id": row["id"], "source_sha256": hashlib.sha256(row["text"].encode()).hexdigest(),
                           "windows": windows, "winners": winners, "errors": errors,
                           "product_error": prediction.get("error")})
        return output


def reconcile_observations(windows):
    grouped = defaultdict(list)
    for window in windows:
        for observed in window["observations"]:
            grouped[observed["start"], observed["end"], observed["text"]].append(
                {**observed, "window_index": window["window_index"]})
    winners = []
    for key in sorted(grouped):
        values = grouped[key]
        complete = [o for o in values if o["complete"]]
        winner = dict(max(complete or values, key=lambda o: o["score"]))
        winner["merge_disposition"] = "complete" if complete else "unresolved"
        if not complete:
            winner["window_indices"] = [o["window_index"] for o in values]
        winners.append(winner)
    return winners


def verify_winners(winners, prediction):
    for field, disposition in (("spans", "complete"), ("unresolved", "unresolved")):
        observed = [w for w in winners if w["merge_disposition"] == disposition]
        actual = prediction.get(field, [])
        if len(observed) != len(actual):
            raise ValueError("Product and observed winner inventory differs")
        for expected, span in zip(observed, actual, strict=True):
            for key in ("start", "end", "text", "purpose", "status", "score", "boundary_score"):
                if expected[key] != span[key]:
                    raise ValueError("Observed winner differs from original product " + key)
            if disposition == "unresolved" and (span.get("reason") != "interior_window_boundary" or
                                                span.get("window_indices") != expected["window_indices"]):
                raise ValueError("Unresolved observation differs from original merge")
    if prediction.get("proposals") != prediction.get("spans", []) + prediction.get("unresolved", []):
        raise ValueError("Observed complete/unresolved proposal accounting differs")


def summarize_training_fit(records):
    """Oracle-label diagnostics; no proposal or unannotated-negative accounting."""
    from collections import Counter
    purpose = [[0] * len(PURPOSES) for _ in PURPOSES]
    status = [[0] * len(STATUSES) for _ in STATUSES]
    current = [[0, 0], [0, 0]]
    joint, correct_docs, nonempty, clamps = Counter(), 0, 0, 0
    for row in records:
        correct_docs += row['all_annotated_eligibility_decisions_correct']
        nonempty += bool(row['candidates'])
        for c in row['candidates']:
            p, s = PURPOSES.index(c['gold_purpose']), STATUSES.index(c['gold_status'])
            pp, ps = int(np.argmax(c['purpose_probabilities'])), int(np.argmax(c['status_probabilities']))
            purpose[p][pp] += 1; status[s][ps] += 1
            current[int(s == 0)][int(ps == 0)] += 1
            joint[(PURPOSES[p] + '/' + STATUSES[s], PURPOSES[pp] + '/' + STATUSES[ps])] += 1
            clamps += c['raw_eligibility_without_boundary'] > 1 or c['raw_eligibility_without_boundary'] < 0
    count = sum(map(sum, purpose))
    def categorical(matrix):
        return {'candidates': count, 'correct': sum(matrix[i][i] for i in range(len(matrix))),
                'confusion': matrix, 'orientation': 'rows gold, columns predicted'}
    return {'documents': len(records), 'nonempty_documents': nonempty, 'empty_trivially_correct': len(records)-nonempty,
            'all_annotated_eligibility_decisions_correct_documents': correct_docs,
            'mean_document_purpose_ce': sum(r['purpose_ce'] for r in records) / len(records) if records else None,
            'mean_document_status_ce': sum(r['status_ce'] for r in records) / len(records) if records else None,
            'purpose': categorical(purpose), 'status': categorical(status),
            'current_vs_noncurrent_confusion': {'matrix': current, 'order': ['noncurrent', 'current']},
            'purpose_status_joint': [{'gold': a, 'predicted': b, 'count': n} for (a,b), n in sorted(joint.items())],
            'raw_probability_roundoff_excursions': clamps}


@torch.inference_mode()
def training_fit(model, tokenizer, cohorts, *, device='cuda', batch_size=16):
    """One source encode per training batch, with privileged annotated candidates."""
    from .encoder_adaptation_train import full_batch, forward_documents
    from torch.nn import functional as F
    model.eval()
    result = {}
    for name, rows in cohorts.items():
        records = []
        for offset in range(0, len(rows), batch_size):
            part = rows[offset:offset+batch_size]
            batch = full_batch(tokenizer, part, device)
            _, outputs = forward_documents(model, batch, part)
            for row, output in zip(part, outputs, strict=True):
                candidates, pce, sce = [], 0., 0.
                if output is not None:
                    p_logits, s_logits = output['purpose_logits'][0].float().cpu(), output['status_logits'][0].float().cpu()
                    p, s = p_logits.softmax(-1), s_logits.softmax(-1)
                    pce = float(F.cross_entropy(p_logits, torch.tensor([PURPOSES.index(c['purpose']) for c in row['spans']])))
                    sce = float(F.cross_entropy(s_logits, torch.tensor([STATUSES.index(c['status']) for c in row['spans']])))
                    for i, span in enumerate(row['spans']):
                        q = float(p[i, :3].sum() * s[i, 0])
                        if not np.isfinite(q) or not -5e-7 <= q <= 1+5e-7:
                            raise ValueError('Materially invalid observed oracle eligibility')
                        candidates.append({'start': span['start'], 'end': span['end'], 'text': span['text'],
                            'gold_purpose': span['purpose'], 'gold_status': span['status'],
                            'gold_eligible': span['purpose'] in PURPOSES[:3] and span['status'] == 'current',
                            'purpose_probabilities': p[i].tolist(), 'status_probabilities': s[i].tolist(),
                            'raw_eligibility_without_boundary': q})
                records.append({'id': row['id'], 'purpose_ce': pce, 'status_ce': sce, 'candidates': candidates,
                    'all_annotated_eligibility_decisions_correct': all((c['raw_eligibility_without_boundary'] >= .5) == c['gold_eligible'] for c in candidates)})
        result[name] = {'summary': summarize_training_fit(records), 'records': records}
    return result
