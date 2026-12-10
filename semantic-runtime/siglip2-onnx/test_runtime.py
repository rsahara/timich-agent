"""Exercise real preprocessing without downloading model weights."""

from io import BytesIO
from contextlib import nullcontext
from pathlib import Path
import unittest
from unittest.mock import patch

import numpy as np
from PIL import Image
from transformers import SiglipImageProcessor

from server import IdleModelSession, SigLIP2ONNXRuntime


class RecordingSession:
    def run(self, outputs, inputs):
        pixels = inputs["pixel_values"]
        if pixels.shape != (1, 3, 224, 224) or not np.isfinite(pixels).all():
            raise AssertionError(f"invalid preprocessed RGB image: {pixels.shape}")
        return [np.array([[1.0, 0.0]], dtype=np.float32)]


class ImagePreprocessingTests(unittest.TestCase):
    def test_rgb_channel_axis_for_small_and_regular_images(self):
        runtime = object.__new__(SigLIP2ONNXRuntime)
        runtime.processor = SiglipImageProcessor(size={"height": 224, "width": 224})
        class ImageSession:
            def acquire(self):
                return nullcontext(RecordingSession())

        runtime.image_session = ImageSession()
        runtime.expected_dim = 2
        for size in ((1, 1), (3, 7), (224, 224)):
            with self.subTest(size=size):
                data = BytesIO()
                Image.new("RGB", size, (128, 64, 32)).save(data, format="PNG")
                self.assertEqual(runtime.embed_image(data.getvalue()), [1.0, 0.0])


class IdleModelSessionTests(unittest.TestCase):
    @patch("server.time.monotonic")
    @patch("server.ort.InferenceSession")
    def test_inspect_reports_load_failure_and_allows_retry(self, create, now):
        now.return_value = 100
        runtime = object.__new__(SigLIP2ONNXRuntime)
        runtime.layout = {"embeddingDim": 2}
        runtime.text_session = IdleModelSession(Path("text.onnx"), "cpu")
        runtime.image_session = IdleModelSession(Path("image.onnx"), "cpu")
        self.assertTrue(runtime.inspect()["canEmbed"])
        create.side_effect = [RuntimeError("cannot load model"), object()]
        with self.assertRaises(RuntimeError), runtime.text_session.acquire():
            self.fail("failed load yielded a session")
        self.assertFalse(runtime.inspect()["loaded"])
        self.assertFalse(runtime.inspect()["canEmbed"])
        with self.assertRaises(RuntimeError), runtime.text_session.acquire():
            self.fail("retry backoff was ignored")
        now.return_value += 31
        with runtime.text_session.acquire():
            self.assertTrue(runtime.inspect()["canEmbed"])
        self.assertEqual(create.call_count, 2)
        runtime.text_session.expire(now.return_value + runtime.text_session.idle_seconds)
        self.assertTrue(runtime.inspect()["canEmbed"])

    @patch("server.ort.InferenceSession")
    def test_loads_only_the_used_model_and_expires_after_the_last_lease(self, create):
        text = IdleModelSession(Path("text.onnx"), "cpu")
        image = IdleModelSession(Path("image.onnx"), "cpu")
        create.assert_not_called()
        with text.acquire() as first:
            with text.acquire() as second:
                self.assertIs(first, second)
            text.expire(float("inf"))
            self.assertIsNotNone(text.session)
        self.assertIsNone(image.session)
        text.expire(text.last_use + text.idle_seconds)
        self.assertIsNone(text.session)
        with text.acquire():
            self.assertEqual(create.call_count, 2)


if __name__ == "__main__":
    unittest.main()
