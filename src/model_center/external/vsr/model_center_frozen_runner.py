import argparse
import contextlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import traceback
from pathlib import Path

os.environ["PADDLE_PDX_DISABLE_MODEL_SOURCE_CHECK"] = "True"
os.environ["PADDLE_PDX_CACHE_HOME"] = os.path.join(tempfile.gettempdir(), "fengshen-vsr-paddlex")
os.environ["FLAGS_use_mkldnn"] = "0"
os.environ["PYTHONUNBUFFERED"] = "1"

MODES = {"sttn-auto", "sttn-det", "lama", "propainter", "opencv"}
OCR_MODELS = {"PP_OCRv5_MOBILE", "PP_OCRv5_SERVER"}
ASSET_IDS = {
    "vsr-sttn-auto", "vsr-sttn-det", "vsr-lama", "vsr-propainter",
    "pp-ocrv5-mobile", "pp-ocrv5-server",
}
REQUIRED = {
    "sttn-auto": {"vsr-sttn-auto"},
    "sttn-det": {"vsr-sttn-det"},
    "lama": {"vsr-lama"},
    "propainter": {"vsr-propainter"},
    "opencv": set(),
}
JOB_KEYS = {
    "schema", "input", "output", "inpaint_mode", "ocr_model", "device",
    "band_start", "models",
}


class JobError(Exception):
    pass


def load_job(path):
    with open(path, "r", encoding="utf-8") as handle:
        job = json.load(handle)
    if not isinstance(job, dict) or set(job) != JOB_KEYS:
        raise JobError("invalid_job")
    if job["schema"] != 1 or job["inpaint_mode"] not in MODES or job["ocr_model"] not in OCR_MODELS:
        raise JobError("invalid_job")
    if job["device"] not in {"cpu", "auto", "cuda"} and re.fullmatch(r"cuda:[0-9]+", job["device"]) is None:
        raise JobError("invalid_device")
    if not isinstance(job["band_start"], (int, float)) or not 0 <= job["band_start"] < 1:
        raise JobError("invalid_band")
    if not isinstance(job["models"], dict) or not set(job["models"]) <= ASSET_IDS:
        raise JobError("invalid_models")
    ocr_id = "pp-ocrv5-mobile" if job["ocr_model"] == "PP_OCRv5_MOBILE" else "pp-ocrv5-server"
    required = set(REQUIRED[job["inpaint_mode"]])
    if job["inpaint_mode"] != "sttn-auto":
        required.add(ocr_id)
    if set(job["models"]) != required:
        raise JobError("model_binding_mismatch")
    for key in ("input", "output"):
        if not isinstance(job[key], str) or not Path(job[key]).is_absolute():
            raise JobError("invalid_path")
    if not Path(job["input"]).is_file():
        raise JobError("input_not_found")
    for asset_id, paths in job["models"].items():
        if not isinstance(paths, list) or not paths:
            raise JobError("empty_model")
        for value in paths:
            if not isinstance(value, str) or not Path(value).is_absolute() or not Path(value).is_file():
                raise JobError("model_not_found")
    return job


def link_file(source, target):
    target.parent.mkdir(parents=True, exist_ok=True)
    try:
        os.link(source, target)
    except OSError:
        shutil.copy2(source, target)


def numbered_part(path):
    match = re.match(r"^(.*)_(\d+)(\.[^.]+)$", path.name)
    return (match.group(1), int(match.group(2)), match.group(3)) if match else None


def join_parts(paths, target):
    parts = sorted(paths, key=lambda path: numbered_part(path)[1])
    with open(target, "wb") as output:
        for path in parts:
            with open(path, "rb") as source:
                shutil.copyfileobj(source, output, 8 * 1024 * 1024)


def stage_asset(paths, target):
    target.mkdir(parents=True, exist_ok=True)
    paths = [Path(value) for value in paths]
    grouped = {}
    plain = []
    for path in paths:
        part = numbered_part(path)
        if part:
            grouped.setdefault((part[0], part[2]), []).append(path)
        else:
            plain.append(path)
    for path in plain:
        link_file(path, target / path.name)
    for (stem, suffix), parts in grouped.items():
        expected = list(range(1, len(parts) + 1))
        actual = sorted(numbered_part(path)[1] for path in parts)
        if actual != expected:
            raise JobError("invalid_model_parts")
        join_parts(parts, target / f"{stem}{suffix}")


def require_files(root, names):
    missing = [name for name in names if not (root / name).is_file() or (root / name).stat().st_size == 0]
    if missing:
        raise JobError("model_incomplete")


def stage_models(job, root):
    staged = {}
    for asset_id, paths in job["models"].items():
        target = root / asset_id
        stage_asset(paths, target)
        staged[asset_id] = target
    if "vsr-sttn-auto" in staged:
        require_files(staged["vsr-sttn-auto"], ["infer_model.pth"])
    if "vsr-sttn-det" in staged:
        require_files(staged["vsr-sttn-det"], ["sttn.pth"])
    if "vsr-lama" in staged:
        require_files(staged["vsr-lama"], ["big-lama.pt"])
    if "vsr-propainter" in staged:
        require_files(staged["vsr-propainter"], ["ProPainter.pth", "raft-things.pth", "recurrent_flow_completion.pth"])
    for asset_id in ("pp-ocrv5-mobile", "pp-ocrv5-server"):
        if asset_id in staged:
            require_files(staged[asset_id], ["inference.pdiparams", "inference.yml"])
    return staged


def emit(stream, completed, total):
    stream.write(json.dumps({"completed": int(completed), "total": int(total)}, separators=(",", ":")) + "\n")
    stream.flush()


def existing_readable_path(path, convert):
    source = str(path)
    converted = convert(source)
    if converted and os.path.isfile(converted):
        try:
            if os.path.samefile(source, converted):
                return str(converted)
        except OSError:
            pass
    return source


def configure_job_home(root, upstream_config):
    home = root / "home"
    home.mkdir(parents=True, exist_ok=True)
    upstream_config.file = home / "config.json"
    os.environ["HOME"] = str(home)
    os.environ["USERPROFILE"] = str(home)
    os.environ["MODELSCOPE_CACHE"] = str(home / ".cache" / "modelscope")
    os.environ["PADDLE_PDX_CACHE_HOME"] = str(root / "paddlex-cache")
    return home


def pad_singleton_spatial_dims(tensor):
    import torch
    if tensor.shape[-2] == 1:
        tensor = torch.cat((tensor, tensor), dim=-2)
    if tensor.shape[-1] == 1:
        tensor = torch.cat((tensor, tensor), dim=-1)
    return tensor


def media_info(path):
    import cv2
    capture = cv2.VideoCapture(str(path))
    if not capture.isOpened():
        raise JobError("invalid_media")
    frames = int(capture.get(cv2.CAP_PROP_FRAME_COUNT) + 0.5)
    fps = capture.get(cv2.CAP_PROP_FPS)
    width = int(capture.get(cv2.CAP_PROP_FRAME_WIDTH))
    height = int(capture.get(cv2.CAP_PROP_FRAME_HEIGHT))
    ok, frame = capture.read()
    capture.release()
    if not ok or frame is None or frames <= 0 or fps <= 0 or width <= 0 or height <= 0:
        raise JobError("invalid_media")
    return frames, fps, width, height


def execute(job, protocol):
    import cv2
    from backend.config import config
    from backend.tools.constant import InpaintMode, SubtitleDetectMode
    from backend.tools import model_config, subtitle_detect
    from backend.tools.hardware_accelerator import HardwareAccelerator
    from backend.tools.subtitle_detect import SubtitleDetect
    from backend.inpaint.opencv_inpaint import OpenCVInpaint
    from backend import main as vsr_main

    original_capture = cv2.VideoCapture
    original_find = SubtitleDetect.find_subtitle_frame_no
    original_readable_path = vsr_main.get_readable_path

    def readable_path(path):
        return existing_readable_path(path, original_readable_path)

    vsr_main.get_readable_path = readable_path
    subtitle_detect.get_readable_path = readable_path

    def safe_find_subtitle_frames(self, *args, **kwargs):
        captures = []

        def tracked_capture(*capture_args, **capture_kwargs):
            capture = original_capture(*capture_args, **capture_kwargs)
            captures.append(capture)
            return capture

        cv2.VideoCapture = tracked_capture
        succeeded = False
        try:
            result = original_find(self, *args, **kwargs)
            succeeded = True
            return result
        finally:
            cv2.VideoCapture = original_capture
            if not succeeded:
                for capture in captures:
                    capture.release()

    SubtitleDetect.find_subtitle_frame_no = safe_find_subtitle_frames
    HardwareAccelerator.onnx_providers = property(
        lambda self: list(self._HardwareAccelerator__onnx_providers)
        if self._HardwareAccelerator__enabled else []
    )
    source_frames, source_fps, source_width, source_height = media_info(job["input"])
    with tempfile.TemporaryDirectory(prefix="fengshen-vsr-") as temporary:
        work = Path(temporary)
        configure_job_home(work, config)
        staged = stage_models(job, work / "models")
        mode = InpaintMode(job["inpaint_mode"])
        ocr = SubtitleDetectMode(job["ocr_model"])
        if job["device"].startswith("cuda"):
            import torch
            if not torch.cuda.is_available():
                raise JobError("cuda_unavailable")
        if mode == InpaintMode.PROPAINTER:
            import torch
            from backend.inpaint.video.raft import corr as corr_module
            # Upstream align_corners normalization divides by H-1/W-1, which is 0/0 on a 1px pyramid.
            native_bilinear_sampler = corr_module.bilinear_sampler

            def singleton_safe_bilinear_sampler(img, coords, mode="bilinear", mask=False):
                return native_bilinear_sampler(pad_singleton_spatial_dims(img), coords, mode=mode, mask=mask)

            corr_module.bilinear_sampler = singleton_safe_bilinear_sampler
            if job["device"] == "cpu":
                import torchvision
                torch.set_num_threads(1)
                torch.set_num_interop_threads(1)
                native_deform_conv2d = torchvision.ops.deform_conv2d

                def contiguous_deform_conv2d(input, offset, weight, bias=None, stride=(1, 1), padding=(0, 0), dilation=(1, 1), mask=None):
                    if not torch.isfinite(input).all() or not torch.isfinite(offset).all() or not torch.isfinite(weight).all() or not torch.isfinite(mask).all():
                        raise JobError("propainter_nonfinite")
                    return native_deform_conv2d(
                        input.contiguous(), offset.contiguous(), weight.contiguous(),
                        bias.contiguous() if bias is not None else None,
                        stride, padding, dilation, mask.contiguous(),
                    )

                torchvision.ops.deform_conv2d = contiguous_deform_conv2d
        config.set(config.inpaintMode, mode)
        config.set(config.subtitleDetectMode, ocr)
        config.set(config.hardwareAcceleration, job["device"] != "cpu")
        config.set(config.checkUpdateOnStartup, False)
        config.set(config.propainterMaxLoadNum, 10 if job["device"] == "cpu" else 20)

        def bound_model_config(self):
            self.LAMA_MODEL_DIR = str(staged.get("vsr-lama", work / "unused-lama"))
            self.STTN_AUTO_MODEL_PATH = str(staged.get("vsr-sttn-auto", work / "unused-auto") / "infer_model.pth")
            self.STTN_DET_MODEL_PATH = str(staged.get("vsr-sttn-det", work / "unused-det") / "sttn.pth")
            self.PROPAINTER_MODEL_DIR = str(staged.get("vsr-propainter", work / "unused-propainter"))
            if ocr == SubtitleDetectMode.PP_OCRv5_MOBILE:
                self.DET_MODEL_NAME = "PP-OCRv5_mobile_det"
                self.DET_MODEL_DIR = str(staged.get("pp-ocrv5-mobile", work / "unused-ocr"))
            else:
                self.DET_MODEL_NAME = "PP-OCRv5_server_det"
                self.DET_MODEL_DIR = str(staged.get("pp-ocrv5-server", work / "unused-ocr"))

        model_config.ModelConfig.__init__ = bound_model_config
        OpenCVInpaint.inpaint = lambda self, frame, mask: cv2.inpaint(frame, mask, 3, cv2.INPAINT_TELEA)

        input_path = work / "input.mp4"
        link_file(Path(job["input"]), input_path)
        generated_path = work / "input_no_sub.mp4"

        def merge_audio(self):
            command = [
                self.ffmpeg_path if hasattr(self, "ffmpeg_path") else vsr_main.FFmpegCLI.instance().ffmpeg_path,
                "-y", "-i", str(self.video_temp_file.name), "-i", str(input_path),
                "-map", "0:v:0", "-map", "1:a?", "-c", "copy", "-movflags", "+faststart",
                "-loglevel", "error", str(generated_path),
            ]
            completed = subprocess.run(command, stdin=subprocess.DEVNULL, capture_output=True, timeout=600)
            if completed.returncode != 0:
                raise JobError("ffmpeg_merge_failed")
            self.is_successful_merged = True
            self.video_temp_file.close()

        vsr_main.SubtitleRemover.merge_audio_to_video = merge_audio
        remover = vsr_main.SubtitleRemover(str(input_path), gui_mode=False)
        if remover.frame_count != source_frames or remover.size != (source_width, source_height):
            readable_input = vsr_main.get_readable_path(str(input_path))
            raise JobError(
                "input_changed "
                f"source={source_frames},{source_width}x{source_height} "
                f"actual={remover.frame_count},{remover.size[0]}x{remover.size[1]} "
                f"opened={remover.video_cap.isOpened()} "
                f"linked={input_path} bytes={input_path.stat().st_size} "
                f"readable={readable_input!r} temp={tempfile.gettempdir()}"
            )
        remover.sub_areas = [(int(source_height * job["band_start"]), source_height, 0, source_width)]
        last = [-1]

        def progress(completed, finished):
            value = max(0, min(source_frames, round(completed * source_frames / 100)))
            if value > last[0] or finished:
                emit(protocol, value, source_frames)
                last[0] = value

        remover.add_progress_listener(progress)
        emit(protocol, 0, source_frames)
        try:
            remover.run()
        except Exception:
            traceback.print_exc()
            raise
        finally:
            remover.video_cap.release()
            remover.video_writer.release()
        if not remover.isFinished or not generated_path.is_file() or generated_path.stat().st_size == 0:
            raise JobError("missing_output")
        output_frames, output_fps, output_width, output_height = media_info(generated_path)
        if abs(output_frames - source_frames) > 1 or abs(output_fps - source_fps) > 0.01:
            raise JobError("output_timeline_mismatch")
        if (output_width, output_height) != (source_width, source_height):
            raise JobError("output_dimensions_mismatch")
        output = Path(job["output"])
        output.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(generated_path, output)
        emit(protocol, source_frames, source_frames)


def main(argv=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    if argv == ["--component-info"]:
        print(json.dumps({
            "schema": 1,
            "component_id": "vsr-runner",
            "packaging": "pyinstaller-onedir",
            "protocols": ["subtitle_remove/v1"],
            "inference": "not_tested",
        }, separators=(",", ":")))
        return 0
    parser = argparse.ArgumentParser()
    parser.add_argument("--job", required=True)
    args = parser.parse_args(argv)
    protocol = sys.stdout
    try:
        job = load_job(args.job)
        if job["device"].startswith("cuda:"):
            os.environ["CUDA_VISIBLE_DEVICES"] = job["device"].split(":", 1)[1]
        log_path = str(Path(job["output"]).with_suffix(".runner.log"))
        with open(log_path, "w", encoding="utf-8") as log:
            with contextlib.redirect_stdout(log), contextlib.redirect_stderr(log):
                sys.__stdout__ = log
                try:
                    execute(job, protocol)
                except Exception:
                    traceback.print_exc()
                    raise
    except Exception as error:
        protocol.write(json.dumps({"error": "subtitle_remove_failed"}) + "\n")
        protocol.flush()
        sys.stderr.write(f"{type(error).__name__}: {error}\n")
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
