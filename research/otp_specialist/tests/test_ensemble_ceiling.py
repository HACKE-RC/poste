from otp_specialist.ensemble_ceiling import bounds


def gold():
    return [{"id": "x", "text": "12 34 56", "spans": [
        {"start": 0, "end": 2, "text": "12", "purpose": "auth", "status": "current", "eligible": True},
        {"start": 3, "end": 5, "text": "34", "purpose": "auth", "status": "current", "eligible": True}]}]


def prediction(starts):
    text = "12 34 56"
    return [{"id": "x", "spans": [{"start": start, "end": start + 2,
                                    "text": text[start:start + 2], "score": .9} for start in starts]}]


def test_filtering_union_can_recover_picker_neither_output_contains():
    result = bounds(gold(), prediction([0, 6]), prediction([3]))["counts"]
    assert result["both_wrong"] == 1
    assert result["oracle_whole_output_correct"] == 0
    assert result["oracle_filter_union_correct"] == 1


def test_missing_value_cannot_be_recovered():
    result = bounds(gold(), prediction([0]), prediction([6]))["counts"]
    assert result["oracle_filter_union_correct"] == 0
    assert result["gold_missing_from_accepted_union"] == 1


def test_failed_pair_does_not_become_correct_abstention():
    result = bounds([{**gold()[0], "spans": []}], [], [{"id": "x", "error": "failed", "spans": []}])["counts"]
    assert result["left_failures"] == result["right_failures"] == 1
    assert result["oracle_filter_union_correct"] == 0
