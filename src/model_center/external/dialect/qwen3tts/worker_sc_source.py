"""Qwen3-TTS CustomVoice Sichuan source synthesis worker (preset speaker + codec dialect tag override).

Shared stage-1 worker for Sichuan timbre-preserving cascade routes. Bound assets only.
"""
import argparse
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
if HERE not in sys.path:
    sys.path.insert(0, HERE)

from worker_common import build_timeline, configure_local_home, run_worker_server  # noqa: E402

SOURCE_PRESETS = {
    "eric": ("Eric", False, "用自然地道的方言口语说这句话。"),
    "vivian_tag": ("Vivian", True, ""),
    "vivian_tag_ins": ("Vivian", True, "用四川话口语表达。"),
    "uncle_tag": ("Uncle_Fu", True, ""),
    "serena_ins": ("Serena", False, "请用四川话表达。"),
    "uncle_ins": ("Uncle_Fu", False, "请用四川话表达。"),
}

STYLE_INSTRUCT = {
    "": "",
    "happy": "语气开心愉快。",
    "angry": "语气愤怒生气。",
    "sad": "语气伤心低落。",
    "excited": "语气兴奋激动。",
    "serious": "语气严肃认真。",
}

DEFAULT_PARAMS = {
    "preset_override": "",
    "use_tag_override": "",
    "instruct_override": "",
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
    params["preset_override"] = str(params["preset_override"] or "").strip()
    params["instruct_override"] = str(params["instruct_override"] or "").strip()
    params["seed"] = int(params["seed"])
    ut = params["use_tag_override"]
    if isinstance(ut, bool):
        params["use_tag_override"] = "true" if ut else "false"
    else:
        params["use_tag_override"] = str(ut or "").strip().lower()
    if params["preset_override"] and params["preset_override"] not in SOURCE_PRESETS:
        raise ValueError(f"invalid preset_override {params['preset_override']!r}")
    if params["use_tag_override"] not in ("", "true", "false"):
        raise ValueError(f"invalid use_tag_override {params['use_tag_override']!r}")
    return params


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="qwen3-tts")
    ap.add_argument("--device", choices=("cuda", "cpu"), required=True)
    ap.add_argument("--model-dir", required=True)
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--config", default="")
    ap.add_argument("--extra", action="append", default=[])
    return ap.parse_args()


def main():
    args = parse_args()
    configure_local_home(args.work_dir)
    os.environ.setdefault("NUMBA_CACHE_DIR", os.path.join(os.path.abspath(args.work_dir), "numba_cache"))
    os.makedirs(os.environ["NUMBA_CACHE_DIR"], exist_ok=True)

    import torch
    from qwen_tts import Qwen3TTSModel

    if args.device == "cuda" and not torch.cuda.is_available():
        raise SystemExit("CUDA requested but not available in bound interpreter")

    def load_model(_args):
        dtype = torch.bfloat16 if args.device == "cuda" else torch.float32
        device_map = "cuda:0" if args.device == "cuda" else "cpu"
        model = Qwen3TTSModel.from_pretrained(
            args.model_dir,
            dtype=dtype,
            device_map=device_map,
            local_files_only=True,
            attn_implementation="sdpa",
        )
        tok_cfg = os.path.join(args.model_dir, "speech_tokenizer", "config.json")
        if not os.path.isfile(tok_cfg):
            raise RuntimeError("bound speech_tokenizer/config.json missing in staged model dir")
        return model

    params = load_params(args)

    def make_convert(model, _args, _load_ms):
        tc = model.model.config.talker_config

        def convert(payload):
            source = payload.get("source_path")
            segs = payload.get("segments") or []
            dialect = payload.get("dialect")
            preset = params["preset_override"] or payload.get("speaker") or "vivian_tag"
            style = payload.get("style") or ""
            if dialect != "sichuan":
                raise ValueError(f"worker_sc_source only supports sichuan dialect, got {dialect}")
            if preset not in SOURCE_PRESETS:
                raise ValueError(f"unsupported source speaker preset: {preset}")
            if not source or not os.path.isfile(source) or not segs:
                raise ValueError("source and segments required")

            speaker, use_tag, base_instruct = SOURCE_PRESETS[preset]
            if params["use_tag_override"] == "true":
                use_tag = True
            elif params["use_tag_override"] == "false":
                use_tag = False
            if params["instruct_override"]:
                base_instruct = params["instruct_override"]
            instruct = base_instruct + STYLE_INSTRUCT.get(style, "")
            key = speaker.lower()
            had_key = key in tc.spk_is_dialect
            orig_flag = tc.spk_is_dialect.get(key, False)
            tc.spk_is_dialect[key] = "sichuan_dialect" if use_tag else False
            try:
                def synth_one(seg):
                    text = (seg.get("text") or "").strip()
                    torch.manual_seed(int(params["seed"]))
                    wavs, sr = model.generate_custom_voice(
                        text=text,
                        speaker=speaker,
                        language="Chinese",
                        instruct=instruct,
                        non_streaming_mode=True,
                        max_new_tokens=1024,
                    )
                    arr = wavs[0]
                    if hasattr(arr, "detach"):
                        arr = arr.detach().cpu().float().numpy()
                    return arr, int(sr)

                wav_b64, stats = build_timeline(source, segs, synth_one)
                stats["source_preset"] = preset
                stats["use_dialect_tag"] = use_tag
                stats["source_instruct"] = instruct
                return wav_b64, stats
            finally:
                if had_key:
                    tc.spk_is_dialect[key] = orig_flag
                else:
                    tc.spk_is_dialect.pop(key, None)

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
