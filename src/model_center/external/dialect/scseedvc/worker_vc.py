"""Seed-VC V2 pure timbre voice-conversion worker (convert_style=False, AR module dropped).

Stage-2 of Sichuan timbre-preserving cascade: converts Sichuan source audio to the
original actor's timbre sliced per segment from reference.wav (original vocals).
"""
import argparse
import gc
import io
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
for p in (HERE, os.path.join(HERE, "vendor")):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import (  # noqa: E402
    build_vc_timeline, configure_local_home, parse_extra, run_worker_server,
)

DEFAULT_PARAMS = {
    "icfg": 0.5,
    "scfg": 1.0,
    "diffusion_steps": 25,
    "length_adjust": 1.0,
    "seed": 20261224,
}


def load_params(args):
    import json

    params = dict(DEFAULT_PARAMS)
    for path in (args.config, os.path.join(HERE, "params_override.json")):
        if path and os.path.isfile(path):
            with open(path, "r", encoding="utf-8") as f:
                override = json.load(f)
            if isinstance(override, dict):
                for k in params:
                    if k in override:
                        params[k] = override[k]
    params["icfg"] = float(params["icfg"])
    params["scfg"] = float(params["scfg"])
    params["diffusion_steps"] = int(params["diffusion_steps"])
    params["length_adjust"] = float(params["length_adjust"])
    params["seed"] = int(params["seed"])
    if not (0.0 <= params["icfg"] <= 10.0 and 0.0 <= params["scfg"] <= 10.0):
        raise ValueError("icfg and scfg must be in [0, 10]")
    if not (4 <= params["diffusion_steps"] <= 100):
        raise ValueError("diffusion_steps must be in [4, 100]")
    if not (0.5 <= params["length_adjust"] <= 2.0):
        raise ValueError("length_adjust must be in [0.5, 2.0]")
    return params


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="seedvc-v2")
    ap.add_argument("--device", choices=("cuda", "cpu"), required=True)
    ap.add_argument("--model-dir", required=True)
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--config", default="")
    ap.add_argument("--extra", action="append", default=[])
    return ap.parse_args()


def main():
    args = parse_args()
    configure_local_home(args.work_dir)
    cache_root = os.path.abspath(args.work_dir)
    os.environ.setdefault("NUMBA_CACHE_DIR", os.path.join(cache_root, "numba_cache"))
    os.environ.setdefault("TORCH_HOME", os.path.join(cache_root, "torch_home"))
    os.makedirs(os.environ["NUMBA_CACHE_DIR"], exist_ok=True)
    os.makedirs(os.environ["TORCH_HOME"], exist_ok=True)

    extra = parse_extra(args.extra)
    for k in ("hubert", "whisper_tok", "astral", "campplus"):
        if k not in extra or not os.path.isdir(extra[k]):
            raise SystemExit(f"missing bound extra dir: {k}")

    import torch
    import yaml
    from omegaconf import DictConfig
    from hydra.utils import instantiate

    if args.device == "cuda" and not torch.cuda.is_available():
        raise SystemExit("CUDA requested but not available in bound interpreter")
    device = torch.device("cuda" if args.device == "cuda" else "cpu")
    dtype = torch.float16 if args.device == "cuda" else torch.float32

    import modules.v2.vc_wrapper as vcw

    allowed_downloads = {
        ("Plachta/ASTRAL-quantization", "bsq32/bsq32_light.pth"): os.path.join(extra["astral"], "bsq32_light.pth"),
        ("Plachta/ASTRAL-quantization", "bsq2048/bsq2048_light.pth"): os.path.join(extra["astral"], "bsq2048_light.pth"),
        ("funasr/campplus", "campplus_cn_common.bin"): os.path.join(extra["campplus"], "campplus_cn_common.bin"),
    }

    def local_only_loader(repo_id, model_filename, *a, **kw):
        path = allowed_downloads.get((repo_id, model_filename))
        if not path or not os.path.isfile(path) or os.path.getsize(path) == 0:
            raise RuntimeError(f"unbound dependency requested: {repo_id}/{model_filename}")
        return path

    vcw.load_custom_model_from_hf = local_only_loader

    class _InMemoryPreviewSegment:
        def __init__(self, raw_bytes, frame_rate=None, sample_width=None, channels=None):
            self._raw = raw_bytes

        def export(self, format="mp3", bitrate=None):
            return io.BytesIO(self._raw)

    vcw.AudioSegment = _InMemoryPreviewSegment

    yaml_path = os.path.join(args.model_dir, "vc_wrapper.yaml")
    with open(yaml_path, "r", encoding="utf-8") as f:
        raw_cfg = yaml.safe_load(f)
    cfg = DictConfig(raw_cfg)
    cfg["content_extractor_narrow"]["tokenizer_name"] = extra["whisper_tok"]
    cfg["content_extractor_narrow"]["ssl_model_name"] = extra["hubert"]
    cfg["content_extractor_wide"]["tokenizer_name"] = extra["whisper_tok"]
    cfg["content_extractor_wide"]["ssl_model_name"] = extra["hubert"]
    cfg["vocoder"]["pretrained_model_name_or_path"] = args.model_dir

    def load_model(_args):
        wrapper = instantiate(cfg)
        wrapper.load_checkpoints(
            cfm_checkpoint_path=os.path.join(args.model_dir, "cfm_small.pth"),
            ar_checkpoint_path=os.path.join(args.model_dir, "ar_base.pth"),
        )
        del wrapper.ar
        del wrapper.ar_length_regulator
        del wrapper.content_extractor_narrow
        gc.collect()
        wrapper.to(device)
        wrapper.eval()
        if args.device == "cuda":
            torch.cuda.empty_cache()
        return wrapper

    params = load_params(args)

    def make_convert(wrapper, _args, _load_ms):
        work_dir = _args.work_dir

        def convert_one(seg, src_clip_path, prompt_wav_path, _tmpdir):
            torch.manual_seed(int(params["seed"]))
            gen = wrapper.convert_voice_with_streaming(
                source_audio_path=src_clip_path,
                target_audio_path=prompt_wav_path,
                diffusion_steps=int(params["diffusion_steps"]),
                length_adjust=float(params["length_adjust"]),
                intelligebility_cfg_rate=float(params["icfg"]),
                similarity_cfg_rate=float(params["scfg"]),
                top_p=0.9,
                temperature=1.0,
                repetition_penalty=1.0,
                convert_style=False,
                anonymization_only=False,
                device=device,
                dtype=dtype,
                stream_output=True,
            )
            last_full = None
            for _chunk, full in gen:
                last_full = full
            if last_full is None:
                raise RuntimeError(f"Seed-VC timbre VC produced no audio for {seg['id']}")
            sr_out, arr = last_full
            return arr, int(sr_out)

        def convert(payload):
            source = payload.get("source_path")
            ref = payload.get("reference_path")
            segs = payload.get("segments") or []
            if payload.get("dialect") != "sichuan":
                raise ValueError("scseedvc worker only supports sichuan dialect")
            if not source or not os.path.isfile(source) or not ref or not os.path.isfile(ref):
                raise ValueError("source (stage-1 Sichuan wav) and reference (original vocals) wav files are required")
            if not segs:
                raise ValueError("segments required")
            wav_b64, stats = build_vc_timeline(source, ref, segs, convert_one, work_dir=work_dir)
            stats["icfg"] = float(params["icfg"])
            stats["scfg"] = float(params["scfg"])
            stats["diffusion_steps"] = int(params["diffusion_steps"])
            stats["length_adjust"] = float(params["length_adjust"])
            return wav_b64, stats

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
