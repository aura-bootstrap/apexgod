"""Fun-CosyVoice3-0.5B instruct2 dialect cloning worker (model-center bound assets only)."""
import argparse
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
VENDOR = os.path.join(HERE, "vendor")
for p in (VENDOR, HERE):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import (  # noqa: E402
    build_timeline, configure_local_home, run_worker_server, slice_segment_prompt, write_temp_wav,
)

DIALECT_INSTRUCT = {
    "sichuan": "You are a helpful assistant. 请用四川话表达。<|endofprompt|>",
    "cantonese": "You are a helpful assistant. 请用广东话表达。<|endofprompt|>",
    "dongbei": "You are a helpful assistant. 请用东北话表达。<|endofprompt|>",
    "tianjin": "You are a helpful assistant. 请用天津话表达。<|endofprompt|>",
    "shanghai": "You are a helpful assistant. 请用上海话表达。<|endofprompt|>",
}

STYLE_SUFFIX = {
    "": "",
    "happy": " 请非常开心地说一句话。",
    "angry": " 请非常生气地说一句话。",
    "sad": " 请非常伤心地说一句话。",
    "excited": " 请非常开心地说一句话。",
    "serious": " 请非常严肃地说一句话。",
}

INSTRUCT_PRESETS = {
    "official_sc": "请用四川话表达。",
    "natural_sc": "请用自然地道的四川话口语表达。",
    "chengdu_sc": "请用成都话口语表达，语气自然亲切。",
    "sc_accent_strong": "请严格用四川方言口音朗读，川话声调地道自然。",
    "official_sc_happy": "请用四川话表达。 请非常开心地说一句话。",
    "official_sc_calm": "请用四川话表达。 请平静自然地说话。",
}

DEFAULT_PARAMS = {
    "instruct_override": "",
    "instruct_preset": "",
    # style 空会劣化川话 instruct(r19: 空 vs sichuan_natural Q85 54.57 vs 67.96, cos 0.674 vs 0.755, CERt 0.37 vs 0.067)；sichuan_natural 是音色/方言清晰度命脉。
    "style": "sichuan_natural",
    "text_mode": "target",
    "flow_prompt_mode": "default",
    "flow_prompt_sec": 2.0,
    "speed": 1.0,
    "min_prompt_sec": 1.2,
    "max_prompt_sec": 8.0,
    # seed>0 才设 manual_seed(确定性)；123 是 r20/r21 逐位同的综合冠军(Q85 70.34/cos 0.770/f0err 0.0418)，全指标主导 seed42，音色+语气同时改善。seed0 随机不可复现。
    "seed": 123,
    "text_frontend": False,
    "trim_output_silence": False,
    "trim_top_db": 35.0,
}

_FLOAT_KEYS = ("speed", "min_prompt_sec", "max_prompt_sec", "trim_top_db", "flow_prompt_sec")
_BOOL_KEYS = ("text_frontend", "trim_output_silence")


def normalize_params(raw):
    params = dict(DEFAULT_PARAMS)
    if isinstance(raw, dict):
        for k in params:
            if k in raw:
                params[k] = raw[k]
    params["instruct_override"] = str(params["instruct_override"] or "").strip()
    params["instruct_preset"] = str(params["instruct_preset"] or "").strip()
    params["style"] = str(params["style"] or "").strip()
    params["text_mode"] = str(params["text_mode"] or "target").strip()
    if params["text_mode"] not in ("target", "orig"):
        raise ValueError(f"invalid text_mode {params['text_mode']!r}")
    params["flow_prompt_mode"] = str(params["flow_prompt_mode"] or "default").strip()
    if params["flow_prompt_mode"] not in ("default", "trim", "spk_emb_only"):
        raise ValueError(f"invalid flow_prompt_mode {params['flow_prompt_mode']!r}")
    for k in _FLOAT_KEYS:
        params[k] = float(params[k])
    params["seed"] = int(params["seed"])
    for k in _BOOL_KEYS:
        v = params[k]
        if isinstance(v, str):
            params[k] = v.strip().lower() in ("1", "true", "yes", "on")
        else:
            params[k] = bool(v)
    if params["instruct_preset"] and params["instruct_preset"] not in INSTRUCT_PRESETS:
        raise ValueError(f"invalid instruct_preset {params['instruct_preset']!r}")
    if not (0.2 <= params["flow_prompt_sec"] <= 20.0):
        raise ValueError(f"flow_prompt_sec out of range: {params['flow_prompt_sec']}")
    if not (0.5 <= params["speed"] <= 2.0):
        raise ValueError(f"speed out of range: {params['speed']}")
    if not (0.5 <= params["min_prompt_sec"] <= 15.0):
        raise ValueError(f"min_prompt_sec out of range: {params['min_prompt_sec']}")
    if not (2.0 <= params["max_prompt_sec"] <= 30.0) or params["max_prompt_sec"] < params["min_prompt_sec"]:
        raise ValueError(f"invalid max_prompt_sec: {params['max_prompt_sec']}")
    if not (10.0 <= params["trim_top_db"] <= 60.0):
        raise ValueError(f"trim_top_db out of range: {params['trim_top_db']}")
    return params


def load_params(args):
    import json

    merged = {}
    for path in (getattr(args, "config", ""), os.path.join(HERE, "params_override.json")):
        if path and os.path.isfile(path):
            with open(path, "r", encoding="utf-8") as f:
                data = json.load(f)
            if isinstance(data, dict):
                merged.update(data)
    return normalize_params(merged)


def resolve_instruct(dialect, style, params):
    if not style:
        style = params.get("style") or ""
    ov = params.get("instruct_override") or ""
    if not ov and params.get("instruct_preset"):
        ov = INSTRUCT_PRESETS[params["instruct_preset"]]
    if ov:
        body = ov
        if "<|endofprompt|>" in body:
            body = body.split("<|endofprompt|>")[0].strip()
        if not body.startswith("You are a helpful assistant"):
            body = "You are a helpful assistant. " + body
        return body + "<|endofprompt|>"
    return build_instruct(dialect, style)


def build_instruct(dialect, style):
    if dialect == "sichuan" and style == "sichuan_natural":
        return "You are a helpful assistant. 请自然口语表达。<|endofprompt|>"
    base = DIALECT_INSTRUCT.get(dialect)
    if not base:
        raise ValueError(f"unsupported dialect for cosy3: {dialect}")
    prefix = base.split("<|endofprompt|>")[0]
    suffix = STYLE_SUFFIX.get(style, "")
    return f"{prefix}{suffix}<|endofprompt|>"


def synth_cosy3_segment(model, seg, ref_wav, instruct, params, torch_mod=None):
    import numpy as np

    if torch_mod is None:
        import torch as torch_mod
    if int(params["seed"]) > 0:
        torch_mod.manual_seed(int(params["seed"]))
    text = (seg.get("text") or "").strip()
    chunks = []
    flow_mode = params.get("flow_prompt_mode", "default")
    if flow_mode == "default":
        outputs = (
            out for out in model.inference_instruct2(
                text, instruct, ref_wav, stream=False, speed=float(params["speed"]), text_frontend=bool(params["text_frontend"]),
            )
        )
    else:
        def _gen():
            for chunk_text in model.frontend.text_normalize(text, split=True, text_frontend=bool(params["text_frontend"])):
                mi = model.frontend.frontend_instruct2(chunk_text, instruct, ref_wav, model.sample_rate, "")
                tok_full = mi["flow_prompt_speech_token"]
                feat_full = mi["prompt_speech_feat"]
                if flow_mode == "spk_emb_only":
                    mi["flow_prompt_speech_token"] = tok_full[:, :0].contiguous()
                    mi["prompt_speech_feat"] = feat_full[:, :0, :].contiguous()
                elif flow_mode == "trim":
                    tok_rate = float(tok_full.shape[1]) / max(float(feat_full.shape[1]) / 50.0, 1e-3)
                    keep_tok = max(1, min(tok_full.shape[1], int(round(float(params["flow_prompt_sec"]) * tok_rate))))
                    keep_mel = min(feat_full.shape[1], 2 * keep_tok)
                    keep_tok = min(keep_tok, keep_mel // 2)
                    keep_mel = 2 * keep_tok
                    mi["flow_prompt_speech_token"] = tok_full[:, :keep_tok].contiguous()
                    mi["prompt_speech_feat"] = feat_full[:, :keep_mel, :].contiguous()
                for out in model.model.tts(**mi, stream=False, speed=float(params["speed"])):
                    yield out
        outputs = _gen()
    for out in outputs:
        sp = out["tts_speech"]
        chunks.append(sp.detach().cpu() if hasattr(sp, "detach") else sp)
    if not chunks:
        raise RuntimeError(f"CosyVoice3 produced no audio for {seg.get('id')}")
    if isinstance(chunks[0], torch_mod.Tensor):
        full = torch_mod.cat(chunks, dim=-1).numpy()
    else:
        full = np.concatenate(chunks, axis=-1)
    arr = full.reshape(-1).astype(np.float32)
    sr_out = int(model.sample_rate)
    if params.get("trim_output_silence") and arr.size > int(0.4 * sr_out):
        import librosa
        y2, _ = librosa.effects.trim(arr, top_db=float(params["trim_top_db"]), frame_length=1024, hop_length=256)
        if y2.size >= int(0.1 * sr_out) and y2.size < arr.size:
            pad_n = int(0.03 * sr_out)
            arr = np.pad(y2, (pad_n, pad_n)).astype(np.float32)
    return arr, sr_out


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="cosyvoice3")
    ap.add_argument("--device", choices=("cuda", "cpu"), required=True)
    ap.add_argument("--model-dir", required=True)
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--config", default="")
    ap.add_argument("--extra", action="append", default=[])
    return ap.parse_args()


def main():
    args = parse_args()
    configure_local_home(args.work_dir)
    import torch
    import onnxruntime

    if args.device == "cuda" and not torch.cuda.is_available():
        raise SystemExit("CUDA requested but not available in bound interpreter")

    # Use only ONNX Runtime providers actually available in the bound venv.
    _orig_session = onnxruntime.InferenceSession

    def _filtered_session(path, sess_options=None, providers=None, **kw):
        avail = onnxruntime.get_available_providers()
        use = [p for p in (providers or ["CPUExecutionProvider"]) if p in avail]
        if "CPUExecutionProvider" not in use:
            use.append("CPUExecutionProvider")
        return _orig_session(path, sess_options=sess_options, providers=use, **kw)

    onnxruntime.InferenceSession = _filtered_session

    from cosyvoice.cli.cosyvoice import AutoModel

    def load_model(_args):
        return AutoModel(model_dir=args.model_dir, load_trt=False, load_vllm=False, fp16=(args.device == "cuda"))

    params = load_params(args)

    def make_convert(model, _args, _load_ms):
        import soundfile as sf

        def convert(payload):
            source = payload.get("source_path")
            segs = payload.get("segments") or []
            dialect = payload.get("dialect")
            style = payload.get("style") or ""
            instruct = resolve_instruct(dialect, style, params)
            if not source or not os.path.isfile(source) or not segs:
                raise ValueError("source and segments required")

            src, sr_src = sf.read(source, dtype="float32", always_2d=True)
            src_mono = src.mean(axis=1)
            tmpdir = tempfile.mkdtemp(prefix="cosy3-job-", dir=args.work_dir)
            ref_cache = {}
            ordered = sorted(segs, key=lambda s: (int(s["start_ms"]), str(s["id"])))

            def synth_one(seg):
                key = seg["id"]
                if key not in ref_cache:
                    pos = next((i for i, x in enumerate(ordered) if x["id"] == key), 0)
                    prev_end = int(ordered[pos - 1]["end_ms"]) if pos > 0 else None
                    next_start = int(ordered[pos + 1]["start_ms"]) if pos + 1 < len(ordered) else None
                    clip = slice_segment_prompt(
                        src_mono, sr_src, int(seg["start_ms"]), int(seg["end_ms"]),
                        prev_end_ms=prev_end, next_start_ms=next_start,
                        min_prompt_sec=params["min_prompt_sec"], max_sec=params["max_prompt_sec"],
                    )
                    ref_path = os.path.join(tmpdir, f"ref-{key}.wav")
                    write_temp_wav(ref_path, clip, sr_src)
                    ref_cache[key] = ref_path
                ref_wav = ref_cache[key]
                arr, sr_out = synth_cosy3_segment(model, seg, ref_wav, instruct, params, torch)
                return arr, sr_out

            wav_b64, stats = build_timeline(source, segs, synth_one)
            stats["cosy3_instruct"] = instruct
            stats["cosy3_speed"] = params["speed"]
            stats["cosy3_min_prompt_sec"] = params["min_prompt_sec"]
            stats["cosy3_max_prompt_sec"] = params["max_prompt_sec"]
            stats["cosy3_text_frontend"] = params["text_frontend"]
            stats["cosy3_text_mode"] = params["text_mode"]
            stats["cosy3_flow_prompt_mode"] = params["flow_prompt_mode"]
            stats["cosy3_flow_prompt_sec"] = params["flow_prompt_sec"]
            return wav_b64, stats

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
