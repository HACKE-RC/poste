"""Only selected embedding rows are dequantized; source weights stay immutable."""

import hashlib

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper
import onnxruntime as ort
import pytest

from otp_specialist.embedding_compression import compress_graph, quantize_rows


def original_graph(path, values, extra_consumer=False):
    nodes = [helper.make_node("Gather", ["embedding", "ids"], ["result"], axis=0)]
    if extra_consumer:
        nodes.append(helper.make_node("Identity", ["embedding"], ["other_use"]))
    graph = helper.make_graph(nodes, "embedding-test",
        [helper.make_tensor_value_info("ids", TensorProto.INT64, ["batch", "tokens"])],
        [helper.make_tensor_value_info("result", TensorProto.FLOAT, ["batch", "tokens", values.shape[1]])],
        initializer=[numpy_helper.from_array(values, "embedding")])
    model = helper.make_model(graph, opset_imports=[helper.make_opsetid("", 17)], ir_version=8)
    onnx.save(model, str(path))


def test_dynamic_selected_rows_bound_error_and_avoid_full_table_dequantization(tmp_path):
    values = np.random.default_rng(17).normal(size=(7, 5)).astype(np.float32)
    values[0] = 0
    source, destination = tmp_path / "source.onnx", tmp_path / "compressed.onnx"
    original_graph(source, values)
    before = hashlib.sha256(source.read_bytes()).hexdigest()
    report = compress_graph(source, destination, values.shape)
    assert report["full_table_float_dequantization"] is False
    assert hashlib.sha256(source.read_bytes()).hexdigest() == before
    graph = onnx.load(str(destination))
    q = next(tensor for tensor in graph.graph.initializer if tensor.data_type == TensorProto.INT8)
    assert all(node.op_type == "Gather" for node in graph.graph.node if q.name in node.input)
    assert not any(node.op_type == "Cast" and q.name in node.input for node in graph.graph.node)
    options = ort.SessionOptions()
    options.intra_op_num_threads = options.inter_op_num_threads = 1
    session = ort.InferenceSession(str(destination), options, providers=["CPUExecutionProvider"])
    quantized, scales = quantize_rows(values)
    for ids in (np.array([[0, 3, 6, 3]], dtype=np.int64), np.array([[6], [1]], dtype=np.int64), np.zeros((1, 0), dtype=np.int64)):
        actual = session.run(None, {"ids": ids})[0]
        assert actual.shape == (*ids.shape, values.shape[1])
        np.testing.assert_array_equal(actual, quantized[ids].astype(np.float32) * scales[ids, None])
        assert np.all(np.abs(actual - values[ids]) <= scales[ids, None] / 2 + 1e-6)


def test_shared_embedding_use_is_rejected_instead_of_changing_non_gather_ops(tmp_path):
    source, destination = tmp_path / "source.onnx", tmp_path / "compressed.onnx"
    values = np.ones((7, 5), dtype=np.float32)
    original_graph(source, values, extra_consumer=True)
    with pytest.raises(ValueError, match="only feed"):
        compress_graph(source, destination, values.shape)
    assert not destination.exists()


def test_nonfinite_embedding_weights_are_rejected():
    with pytest.raises(ValueError, match="finite"):
        quantize_rows(np.array([[0, np.nan]], dtype=np.float32))


def test_nonembedding_float_weights_and_matmul_are_byte_identical(tmp_path):
    source, destination = tmp_path / "source.onnx", tmp_path / "compressed.onnx"
    values = np.ones((7, 5), dtype=np.float32)
    original_graph(source, values)
    original = onnx.load(str(source))
    projection = numpy_helper.from_array(np.arange(10, dtype=np.float32).reshape(5, 2), "projection")
    matmul = helper.make_node("MatMul", ["result", "projection"], ["projected"], name="untouched_matmul")
    original.graph.initializer.append(projection)
    original.graph.node.append(matmul)
    del original.graph.output[:]
    original.graph.output.append(helper.make_tensor_value_info("projected", TensorProto.FLOAT, ["batch", "tokens", 2]))
    onnx.save(original, str(source))
    compress_graph(source, destination, values.shape)
    compressed = onnx.load(str(destination))
    assert next(t for t in compressed.graph.initializer if t.name == "projection").SerializeToString() == projection.SerializeToString()
    assert next(n for n in compressed.graph.node if n.name == "untouched_matmul").SerializeToString() == matmul.SerializeToString()
    assert all(node.op_type not in ("DynamicQuantizeLinear", "MatMulInteger", "QLinearMatMul") for node in compressed.graph.node)
