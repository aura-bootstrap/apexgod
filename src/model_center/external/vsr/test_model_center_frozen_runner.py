import builtins
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("vsr_frozen_runner", HERE / "model_center_frozen_runner.py")
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class EntryTests(unittest.TestCase):
    def test_metadata_does_not_import_inference_or_execute_a_job(self):
        original = builtins.__import__

        def checked(name, *args, **kwargs):
            if name.split(".")[0] in {"cv2", "torch", "torchvision", "backend", "paddle", "paddleocr"}:
                self.fail("metadata imported " + name)
            return original(name, *args, **kwargs)

        with patch.object(builtins, "__import__", checked), patch.object(
            runner, "execute", side_effect=AssertionError("inference dispatch")
        ), contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(runner.main(["--component-info"]), 0)
        self.assertEqual(json.loads(out.getvalue()), {
            "schema": 1,
            "component_id": "vsr-runner",
            "packaging": "pyinstaller-onedir",
            "protocols": ["subtitle_remove/v1"],
            "inference": "not_tested",
        })

    def test_job_is_required(self):
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as error:
            runner.main([])
        self.assertEqual(error.exception.code, 2)


class JobContractTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.input = self.root / "input.mp4"
        self.input.write_bytes(b"input")
        self.files = {
            "vsr-sttn-auto": ["infer_model.pth"],
            "vsr-sttn-det": ["sttn.pth"],
            "vsr-lama": ["big-lama.pt"],
            "vsr-propainter": ["ProPainter.pth", "raft-things.pth", "recurrent_flow_completion.pth"],
            "pp-ocrv5-mobile": ["inference.pdiparams", "inference.yml", "inference.json", "config.json"],
            "pp-ocrv5-server": ["inference.pdiparams", "inference.yml", "inference.json", "config.json"],
        }
        for asset_id, names in self.files.items():
            for name in names:
                path = self.root / asset_id / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(b"weight")

    def tearDown(self):
        self.temp.cleanup()

    def job(self, mode, ocr):
        asset_ids = set(runner.REQUIRED[mode])
        if mode != "sttn-auto":
            asset_ids.add("pp-ocrv5-mobile" if ocr == "PP_OCRv5_MOBILE" else "pp-ocrv5-server")
        return {
            "schema": 1,
            "input": str(self.input),
            "output": str(self.root / "output.mp4"),
            "inpaint_mode": mode,
            "ocr_model": ocr,
            "device": "cpu",
            "band_start": 0.58,
            "models": {
                asset_id: [str(self.root / asset_id / name) for name in self.files[asset_id]]
                for asset_id in sorted(asset_ids)
            },
        }

    def write_job(self, value):
        path = self.root / "job.json"
        path.write_text(json.dumps(value), encoding="utf-8")
        return path

    def test_every_mode_and_ocr_binding_is_accepted(self):
        for mode in sorted(runner.MODES):
            for ocr in sorted(runner.OCR_MODELS):
                with self.subTest(mode=mode, ocr=ocr):
                    loaded = runner.load_job(self.write_job(self.job(mode, ocr)))
                    self.assertEqual(loaded["inpaint_mode"], mode)
                    self.assertEqual(loaded["ocr_model"], ocr)

    def test_unknown_mode_unselected_ocr_and_extra_keys_are_rejected(self):
        values = [self.job("opencv", "PP_OCRv5_SERVER") for _ in range(3)]
        values[0]["inpaint_mode"] = "temporal"
        values[1]["ocr_model"] = "PP_OCRv5_MOBILE"
        values[2]["unknown"] = True
        for value in values:
            with self.subTest(value=value), self.assertRaises(runner.JobError):
                runner.load_job(self.write_job(value))

    def test_missing_weight_and_relative_paths_are_rejected(self):
        missing = self.job("lama", "PP_OCRv5_SERVER")
        Path(missing["models"]["vsr-lama"][0]).unlink()
        relative = self.job("sttn-auto", "PP_OCRv5_SERVER")
        relative["models"]["vsr-sttn-auto"] = ["infer_model.pth"]
        for value in (missing, relative):
            with self.subTest(value=value), self.assertRaises(runner.JobError):
                runner.load_job(self.write_job(value))

    def test_stage_uses_only_bound_files(self):
        value = self.job("propainter", "PP_OCRv5_SERVER")
        staged = runner.stage_models(value, self.root / "staged")
        self.assertEqual(set(staged), {"vsr-propainter", "pp-ocrv5-server"})
        for asset_id, names in self.files.items():
            if asset_id in staged:
                self.assertTrue(all((staged[asset_id] / name).is_file() for name in names))

    def test_empty_missing_or_different_short_path_falls_back_to_original(self):
        self.assertEqual(runner.existing_readable_path(self.input, lambda _: ""), str(self.input))
        missing = self.root / "missing"
        self.assertEqual(runner.existing_readable_path(self.input, lambda _: missing), str(self.input))
        self.assertEqual(runner.existing_readable_path(self.input, lambda _: self.root), str(self.input))
        other = self.root / "other.mp4"
        other.write_bytes(b"other")
        self.assertEqual(runner.existing_readable_path(self.input, lambda _: other), str(self.input))
        self.assertEqual(runner.existing_readable_path(self.input, lambda _: self.input), str(self.input))

    def test_job_home_does_not_depend_on_process_user_profile(self):
        class UpstreamConfig:
            file = Path("config/config.json")

        upstream = UpstreamConfig()
        with patch.dict(os.environ, {"HOME": "", "USERPROFILE": ""}):
            home = runner.configure_job_home(self.root / "job", upstream)
            self.assertEqual(Path.home(), home)
            self.assertTrue(home.is_dir())
            self.assertEqual(upstream.file, home / "config.json")
            self.assertEqual(Path(os.environ["MODELSCOPE_CACHE"]), home / ".cache" / "modelscope")


@unittest.skipUnless(importlib.util.find_spec("torch") is not None, "PyTorch is not installed")
class RaftSamplerTests(unittest.TestCase):
    def test_singleton_height_keeps_native_zero_padding_without_nan(self):
        import torch

        def native_sampler(img, coords):
            height, width = img.shape[-2:]
            xgrid, ygrid = coords.split([1, 1], dim=-1)
            xgrid = 2 * xgrid / (width - 1) - 1
            ygrid = 2 * ygrid / (height - 1) - 1
            grid = torch.cat([xgrid, ygrid], dim=-1)
            return torch.nn.functional.grid_sample(img, grid, align_corners=True)

        image = torch.tensor([[[[2.0, 4.0]]]])
        coords = torch.tensor([[[[-1.0, -1.0], [0.5, -1.0], [2.0, -1.0]], [[-1.0, 0.0], [0.5, 0.0], [2.0, 0.0]], [[-1.0, 1.0], [0.5, 1.0], [2.0, 1.0]], [[-1.0, 2.0], [0.5, 2.0], [2.0, 2.0]]]])
        self.assertTrue(torch.isnan(native_sampler(image, coords)).all())
        actual = native_sampler(runner.pad_singleton_spatial_dims(image), coords)
        expected = torch.tensor([[[[0.0, 0.0, 0.0], [0.0, 3.0, 0.0], [0.0, 3.0, 0.0], [0.0, 0.0, 0.0]]]])
        torch.testing.assert_close(actual, expected, rtol=0, atol=0)

    def test_regular_spatial_dimensions_are_not_copied(self):
        import torch
        image = torch.randn(2, 3, 4, 5)
        self.assertIs(runner.pad_singleton_spatial_dims(image), image)


class SpecContractTests(unittest.TestCase):
    def test_ocr_dependency_closure_and_only_required_runtime_sources(self):
        spec_text = (HERE / "fengshen_vsr_runner.spec").read_text(encoding="utf-8")
        for dependency in ("pypdfium2", "pyclipper", "opencv-contrib-python"):
            self.assertIn(f'"{dependency}"', spec_text)
        for source in (
            "torch/fx/experimental/_config.py",
            "torch/compiler/config.py",
            "torch/_dynamo/config.py",
            "torch/_inductor/config.py",
            "torch/_functorch/config.py",
            "torch/utils/serialization/config.py",
        ):
            self.assertIn(f'"{source}"', spec_text)
        self.assertIn("collect_all(package, include_py_files=False)", spec_text)
        self.assertIn("keep_runtime_file(item)", spec_text)
        self.assertIn('endswith((".py", ".pyc"))', spec_text)
        for source in (
            "cv2/__init__.py",
            "cv2/config.py",
            "cv2/config-3.py",
            "cv2/load_config_py3.py",
            "cv2/version.py",
        ):
            self.assertIn(f'"{source}"', spec_text)
        self.assertIn('datas.append((str(staged), "pytorch-config-sources"))', spec_text)
        self.assertIn('runtime_hooks=[str(root / "pytorch_config_runtime_hook.py")]', spec_text)
        self.assertIn('excludes=["pytest"]', spec_text)
        hook_text = (HERE / "pytorch_config_runtime_hook.py").read_text(encoding="utf-8")
        self.assertIn("inspect.getsource = _getsource", hook_text)
        self.assertIn('"torch.fx.experimental._config": "0.txt"', hook_text)


if __name__ == "__main__":
    unittest.main()
