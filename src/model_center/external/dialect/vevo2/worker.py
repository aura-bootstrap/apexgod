"""Vevo2 (Amphion code MIT; RMSnow/Vevo2 weights CC BY-NC-ND 4.0 research-only) Sichuan dialect timbre-preserving worker.

Follows official Amphion `models/svc/vevo2/vevo2_utils.py` and `infer_vevo2_ar.py` math directly without importing
`vevo2_utils` (which pulls IPython/torchvision/parselmouth). Disentangles:
  - style_ref: curated Sichuan accent reference (content_style codes + optional style prosody prefix + optional text)
  - prosody_wav: optional original actor segment slice (prosody codes with optional duration alignment)
  - timbre_ref: original actor vocal slice (content_style codes + prompt mel) -> FM prompt + Vocos
Sichuan-only by contract; no external speaker or non-Sichuan dialect accepted.
"""
from __future__ import annotations

import argparse
import json
import math
import os
import re
import shutil
import sys
import tempfile
import time
from pathlib import Path

os.environ.setdefault("HF_HUB_OFFLINE", "1")
os.environ.setdefault("TRANSFORMERS_OFFLINE", "1")
os.environ.setdefault("HF_HUB_DISABLE_TELEMETRY", "1")
os.environ["TOKENIZERS_PARALLELISM"] = "false"

HERE = os.path.dirname(os.path.abspath(__file__))
VENDOR = os.path.join(HERE, "vendor")


def _bootstrap_sys_path() -> None:
    candidates = []
    if os.path.isdir(os.path.join(VENDOR, "models")) or os.path.isdir(os.path.join(VENDOR, "whisper")):
        candidates.append(VENDOR)
    candidates.extend([
        HERE,
        os.path.dirname(HERE),
        r"W:\QoderCN\dialect-lab\vendor_src\amphion_vevo2",
        r"W:\QoderCN\dialect-lab\vendor_src\whisper_pkg",
    ])
    for p in reversed(candidates):
        ap = os.path.abspath(p)
        if os.path.isdir(ap) and ap not in sys.path:
            sys.path.insert(0, ap)


_bootstrap_sys_path()

import numpy as np  # noqa: E402
import soundfile as sf  # noqa: E402

from worker_common import (  # noqa: E402
    build_timeline, configure_local_home, parse_extra, run_worker_server,
    slice_reference_window, slice_segment_prompt,
)


DEFAULT_PARAMS = {
    'text_mode': 'target',
    'prosody_source': 'orig',
    'prosody_target_duration_mode': 'win',
    'prosody_dur_ratio': 1.0,
    'prosody_stretch_mode': 'chroma',
    'prosody_pad_ms': 0,
    'prosody_style_prefix': True,
    'style_ref_index': 5,
    'style_ref_mode': 'fixed',
    'use_pitch_shift': False,
    'style_pitch_shift': True,
    'style_pitch_shift_max_semitones': 6,
    'style_cs_repeat': 1,
    'style_ref_max_codes': 0,
    'omit_style_ref_text': False,
    'timbre_ref_mode': 'window_bounded',
    'timbre_window_sec': 8.0,
    'min_prompt_sec': 2.0,
    'max_prompt_sec': 8.0,
    'trim_timbre_silence': False,
    'trim_style_silence': False,
    'top_k': 25,
    'top_p': 0.8,
    'temperature': 1.0,
    'do_sample': True,
    'min_new_tokens': 15,
    'max_new_tokens': 600,
    'max_out_dur_ratio': 1.25,
    'dynamic_max_tokens_from_win': True,
    'max_token_margin': 10,
    'min_out_codes_floor': 16,
    'min_new_tokens_auto': True,
    'fm_seed_fixed': True,
    'whisper_dtype': 'bf16',
    'flow_matching_steps': 32,
    'fm_cfg': 1.0,
    'fm_rescale_cfg': 0.75,
    'seed': 20261225,
    'seed_step': 1,
    'trim_output_silence': False,
    'trim_top_db': 35.0,
    'max_seg_retries': 2,
}

_FLOAT_KEYS = (
    "prosody_dur_ratio", "top_p", "temperature", "max_out_dur_ratio",
    "fm_cfg", "fm_rescale_cfg", "min_prompt_sec", "max_prompt_sec", "trim_top_db",
    "timbre_window_sec",
)
_INT_KEYS = (
    "prosody_pad_ms", "style_ref_index", "style_pitch_shift_max_semitones",
    "style_cs_repeat", "style_ref_max_codes", "top_k", "min_new_tokens", "max_new_tokens",
    "flow_matching_steps", "seed", "seed_step", "max_seg_retries",
    "max_token_margin", "min_out_codes_floor",
)
_BOOL_KEYS = (
    "prosody_style_prefix", "use_pitch_shift", "style_pitch_shift", "omit_style_ref_text",
    "trim_timbre_silence", "trim_style_silence", "do_sample", "trim_output_silence",
    "dynamic_max_tokens_from_win", "min_new_tokens_auto", "fm_seed_fixed",
)


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="vevo2")
    ap.add_argument("--device", choices=("cuda", "cpu"), required=True)
    ap.add_argument("--model-dir", required=True)
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--config", default="")
    ap.add_argument("--extra", action="append", default=[])
    return ap.parse_args()


def _to_bool(v) -> bool:
    return v if isinstance(v, bool) else str(v).strip().lower() in ("1", "true", "yes")


def normalize_params(params: dict) -> dict:
    p = dict(DEFAULT_PARAMS)
    for k in DEFAULT_PARAMS:
        if k in params:
            p[k] = params[k]
    p["text_mode"] = str(p["text_mode"] or "target").strip().lower()
    if p["text_mode"] not in ("target", "orig"):
        raise ValueError(f"invalid text_mode {p['text_mode']!r}")
    p["prosody_source"] = str(p["prosody_source"] or "none").strip().lower()
    if p["prosody_source"] not in ("none", "orig", "style_ref"):
        raise ValueError(f"invalid prosody_source {p['prosody_source']!r}")
    p["prosody_target_duration_mode"] = str(p["prosody_target_duration_mode"] or "none").strip().lower()
    if p["prosody_target_duration_mode"] not in ("none", "win", "text_ratio"):
        raise ValueError(f"invalid prosody_target_duration_mode {p['prosody_target_duration_mode']!r}")
    p["prosody_stretch_mode"] = str(p["prosody_stretch_mode"] or "chroma").strip().lower()
    if p["prosody_stretch_mode"] not in ("chroma", "waveform"):
        raise ValueError(f"invalid prosody_stretch_mode {p['prosody_stretch_mode']!r}")
    p["style_ref_mode"] = str(p["style_ref_mode"] or "fixed").strip().lower()
    if p["style_ref_mode"] not in ("fixed", "closest_f0", "closest_rate", "round_robin", "rotate_seg"):
        raise ValueError(f"invalid style_ref_mode {p['style_ref_mode']!r}")
    p["timbre_ref_mode"] = str(p["timbre_ref_mode"] or "segment").strip().lower()
    if p["timbre_ref_mode"] not in ("segment", "window", "window_bounded", "reference"):
        raise ValueError(f"invalid timbre_ref_mode {p['timbre_ref_mode']!r}")
    for k in _FLOAT_KEYS:
        p[k] = float(p[k])
    for k in _INT_KEYS:
        p[k] = int(p[k])
    for k in _BOOL_KEYS:
        p[k] = _to_bool(p[k])
    if p["min_prompt_sec"] <= 0.2 or p["max_prompt_sec"] < p["min_prompt_sec"]:
        raise ValueError("invalid min_prompt_sec / max_prompt_sec")
    if p["max_prompt_sec"] > 20.0:
        p["max_prompt_sec"] = 20.0
    if p["style_cs_repeat"] < 1:
        p["style_cs_repeat"] = 1
    if p["style_cs_repeat"] > 4:
        p["style_cs_repeat"] = 4
    if p["style_ref_max_codes"] < 0:
        p["style_ref_max_codes"] = 0
    if p["flow_matching_steps"] < 1 or p["flow_matching_steps"] > 128:
        raise ValueError(f"flow_matching_steps out of range: {p['flow_matching_steps']}")
    if p["top_k"] < 0:
        p["top_k"] = 0
    if p["min_new_tokens"] < 1:
        p["min_new_tokens"] = 1
    if p["max_new_tokens"] < p["min_new_tokens"]:
        p["max_new_tokens"] = p["min_new_tokens"]
    if p["max_seg_retries"] < 0:
        p["max_seg_retries"] = 0
    if p["prosody_pad_ms"] < 0:
        p["prosody_pad_ms"] = 0
    if p["timbre_window_sec"] < 1.0:
        p["timbre_window_sec"] = 1.0
    p["whisper_dtype"] = str(p["whisper_dtype"] or "fp32").strip().lower()
    if p["whisper_dtype"] not in ("fp32", "bf16"):
        raise ValueError(f"invalid whisper_dtype {p['whisper_dtype']!r}")
    if p["max_token_margin"] < 0:
        p["max_token_margin"] = 0
    if p["min_out_codes_floor"] < 1:
        p["min_out_codes_floor"] = 1
    return p


def load_params(args) -> dict:
    params = dict(DEFAULT_PARAMS)
    for path in (args.config, os.path.join(HERE, "params_override.json")):
        if path and os.path.isfile(path):
            with open(path, "r", encoding="utf-8") as f:
                override = json.load(f)
            if isinstance(override, dict):
                if isinstance(override.get("params"), dict):
                    override = override["params"]
                for k in params:
                    if k in override:
                        params[k] = override[k]
    extra = parse_extra(getattr(args, "extra", None))
    for k in params:
        if k in extra:
            params[k] = extra[k]
    return normalize_params(params)


class AttrDict(dict):
    def __getattr__(self, k):
        try:
            return self[k]
        except KeyError as e:
            raise AttributeError(k) from e

    def __setattr__(self, k, v):
        self[k] = v


def _to_attr(x):
    if isinstance(x, dict):
        return AttrDict({k: _to_attr(v) for k, v in x.items()})
    if isinstance(x, list):
        return [_to_attr(v) for v in x]
    return x


def load_jsonc(path: Path):
    text = Path(path).read_text(encoding="utf-8")
    out = []
    i = 0
    n = len(text)
    in_str = False
    while i < n:
        ch = text[i]
        if in_str:
            out.append(ch)
            if ch == "\\" and i + 1 < n:
                out.append(text[i + 1])
                i += 2
                continue
            if ch == '"':
                in_str = False
            i += 1
            continue
        if ch == '"':
            in_str = True
            out.append(ch)
            i += 1
            continue
        if ch == "/" and i + 1 < n and text[i + 1] == "/":
            while i < n and text[i] not in "\r\n":
                i += 1
            continue
        out.append(ch)
        i += 1
    clean = re.sub(r",(\s*[}\]])", r"\1", "".join(out))
    return _to_attr(json.loads(clean))


def load_st(mod, ckpt_file: Path, expect_unexpected_prefixes=(), label=""):
    from safetensors.torch import load_file
    sd = load_file(str(ckpt_file), device="cpu")
    missing, unexpected = mod.load_state_dict(sd, strict=False)
    real_unexp = [k for k in unexpected if not any(k.startswith(p) for p in expect_unexpected_prefixes)]
    if missing or real_unexp:
        raise RuntimeError(f"{label} state_dict mismatch: missing={missing[:8]} real_unexp={real_unexp[:8]}")
    return mod.eval()


def _clean_text(s) -> str:
    return " ".join(str(s or "").replace("\r", " ").replace("\n", " ").split()).strip()


def _f0_median(speech24: np.ndarray, sr: int = 24000) -> float:
    import librosa
    y = np.asarray(speech24, dtype=np.float32).reshape(-1)
    if y.size < 1024:
        return 200.0
    try:
        f0 = librosa.yin(y, fmin=60.0, fmax=700.0, sr=int(sr), frame_length=2048, hop_length=240)
        rms = librosa.feature.rms(y=y, frame_length=2048, hop_length=240)[0]
        n = min(len(f0), len(rms))
        f0, rms = f0[:n], rms[:n]
        good = f0[(rms > 0.01) & (f0 > 65.0) & (f0 < 680.0)]
        if good.size >= 3:
            return float(np.median(good))
        good2 = f0[(f0 > 65.0) & (f0 < 680.0)]
        if good2.size >= 1:
            return float(np.median(good2))
    except Exception:
        pass
    return 200.0


def compute_shift_steps(src_f0_med: float, ref_f0_med: float, max_semitones: int = 12) -> int:
    if src_f0_med <= 0 or ref_f0_med <= 0:
        return 0
    steps = int(round(12.0 * math.log2(ref_f0_med / src_f0_med)))
    if steps > 12:
        steps = steps % 12
    elif steps < -12:
        steps = steps % -12
    ms = int(max_semitones)
    if ms > 0:
        steps = max(-ms, min(ms, steps))
    return int(steps)


def _to_speech24(arr: np.ndarray, sr_in: int) -> np.ndarray:
    import librosa
    y = np.asarray(arr, dtype=np.float32).reshape(-1)
    if int(sr_in) != 24000 and y.size > 0:
        y = librosa.resample(y, orig_sr=int(sr_in), target_sr=24000).astype(np.float32)
    return np.ascontiguousarray(y, dtype=np.float32)


def load_wav_speech24(wav_path: str) -> np.ndarray:
    import librosa
    speech, _ = librosa.load(str(wav_path), sr=24000, mono=True)
    return np.asarray(speech, dtype=np.float32)


def _trim_np(speech: np.ndarray, top_db: float = 30.0) -> np.ndarray:
    import librosa
    if speech.size < 2400:
        return speech
    y2, _ = librosa.effects.trim(speech, top_db=float(top_db))
    if y2.size >= int(0.3 * 24000):
        return y2.astype(np.float32)
    return speech


def _slice_exact_bounded(src_mono: np.ndarray, sr_src: int, start_ms: int, end_ms: int, pad_ms: int,
                         prev_end_ms, next_start_ms) -> np.ndarray:
    total = len(src_mono)
    s = max(0.0, min(total / float(sr_src), start_ms / 1000.0))
    e = max(s, min(total / float(sr_src), end_ms / 1000.0))
    lo_lim = 0.0 if (prev_end_ms is None or prev_end_ms / 1000.0 >= s) else max(0.0, (prev_end_ms / 1000.0 + s) / 2.0)
    hi_lim = total / float(sr_src) if (next_start_ms is None or next_start_ms / 1000.0 <= e) else min(total / float(sr_src), (e + next_start_ms / 1000.0) / 2.0)
    a = max(lo_lim, s - pad_ms / 1000.0)
    b = min(hi_lim, e + pad_ms / 1000.0)
    i0, i1 = int(round(a * sr_src)), max(int(round(a * sr_src)) + 1, int(round(b * sr_src)))
    return np.asarray(src_mono[i0:i1], dtype=np.float32)


def extract_mel_feature(bundle: dict, s24):
    import torch
    mel_feature = bundle["mel_model"](s24)
    mel_feature = mel_feature.transpose(1, 2)
    vp = bundle["voc_cfg"].preprocess
    return (mel_feature - float(vp.mel_mean)) / math.sqrt(float(vp.mel_var))


def get_chromagram(speech_np: np.ndarray, speech_frames: int, fmt_pre) -> np.ndarray:
    from librosa.feature import chroma_stft
    speech_frames = max(1, int(speech_frames))
    chromagram = chroma_stft(
        y=speech_np, sr=int(fmt_pre.sample_rate), n_fft=int(fmt_pre.n_fft),
        hop_length=int(fmt_pre.hop_size), win_length=int(fmt_pre.win_size), n_chroma=24,
    ).T
    if chromagram.shape[0] == 0:
        chromagram = np.zeros((1, 24), dtype=np.float32)
    if chromagram.shape[0] < speech_frames:
        chromagram = np.pad(chromagram, (0, speech_frames - chromagram.shape[0]), mode="edge")
    else:
        chromagram = chromagram[:speech_frames]
    return chromagram.astype(np.float32)


def _ensure_whisper_dtype(bundle: dict, dtype_name: str):
    import torch
    want = torch.bfloat16 if str(dtype_name) == "bf16" else torch.float32
    cur = bundle.get("_whisper_dtype_cur")
    if cur is not want:
        bundle["whisper_model"].to(dtype=want)
        bundle["_whisper_dtype_cur"] = want
        bundle["feat_cache"].clear()


def extract_whisper_features(bundle: dict, s16, frame_len: int):
    import torch
    import whisper
    device = bundle["device"]
    dt_want = str(bundle.get("whisper_dtype", "fp32"))
    _ensure_whisper_dtype(bundle, dt_want)
    want_dtype = torch.bfloat16 if dt_want == "bf16" else torch.float32
    wavs = whisper.pad_or_trim(s16.float())
    batch_mel = whisper.log_mel_spectrogram(wavs, device=device).to(dtype=want_dtype)
    with torch.no_grad():
        with torch.autocast(device_type="cuda", dtype=torch.bfloat16, enabled=(want_dtype == torch.bfloat16)):
            features = bundle["whisper_model"].embed_audio(batch_mel).float()
    max_len = max(1, int(frame_len))
    frame_lens = torch.tensor([frame_len], dtype=torch.long, device=features.device)
    mask = torch.arange(features.size(1), device=features.device).expand(features.size(0), -1) < frame_lens.unsqueeze(1)
    features = torch.where(mask.unsqueeze(-1), features, torch.zeros_like(features))
    if features.shape[1] >= max_len:
        features = features[:, :max_len, :]
    else:
        pad_n = max_len - features.shape[1]
        features = torch.cat([features, features[:, -1:, :].repeat(1, pad_n, 1)], dim=1)
    if bundle["use_normed_whisper"]:
        features = (features - bundle["whisper_mean"].to(features.dtype)) / bundle["whisper_std"].to(features.dtype)
    return features


def _chroma_tensor(speech24_np: np.ndarray, bundle: dict, pitch_shift_steps: int = 0, frame_len_ratio: float = 1.0):
    import librosa
    import torch
    fmt_pre = bundle["fmt_cfg"].preprocess
    frame_len = max(1, len(speech24_np) // int(fmt_pre.hop_size))
    wav_for_chroma = speech24_np
    if pitch_shift_steps and len(speech24_np) > 4096:
        wav_for_chroma = librosa.effects.pitch_shift(speech24_np, sr=24000, n_steps=int(pitch_shift_steps))
    chroma = get_chromagram(wav_for_chroma, frame_len, fmt_pre)
    ct = torch.tensor(chroma, dtype=torch.float32, device=bundle["device"]).unsqueeze(0)
    if abs(float(frame_len_ratio) - 1.0) > 1e-9:
        raw_len = ct.shape[1]
        target_frames = max(8, int(round(raw_len * float(frame_len_ratio))))
        ct = torch.nn.functional.interpolate(ct.transpose(1, 2), size=target_frames, mode="linear", align_corners=False).transpose(1, 2)
    return ct, frame_len


def extract_cs_codes(bundle: dict, speech24_np: np.ndarray, s16, pitch_shift_steps: int = 0):
    import torch
    ct, frame_len = _chroma_tensor(speech24_np, bundle, pitch_shift_steps=pitch_shift_steps, frame_len_ratio=1.0)
    with torch.no_grad():
        wf = extract_whisper_features(bundle, s16, frame_len)
        codes, _ = bundle["cs_tok"].quantize(wf.to(torch.float32), ct.to(torch.float32))
    return codes.long()


def extract_pr_codes(bundle: dict, speech24_np: np.ndarray, pitch_shift_steps: int = 0, frame_len_ratio: float = 1.0):
    import torch
    ct, _ = _chroma_tensor(speech24_np, bundle, pitch_shift_steps=pitch_shift_steps, frame_len_ratio=frame_len_ratio)
    with torch.no_grad():
        codes, _ = bundle["pr_tok"].quantize(ct.to(torch.float32))
    return codes.long()


def _pr_tensor_for_ref(bundle: dict, ref_idx: int, shift: int):
    key = ("pr_ref", int(ref_idx), int(shift))
    if key not in bundle["feat_cache"]:
        r = bundle["style_refs"][ref_idx]
        bundle["feat_cache"][key] = extract_pr_codes(bundle, r["speech24"], pitch_shift_steps=int(shift), frame_len_ratio=1.0)
    return bundle["feat_cache"][key]


def _cs_tensor_for_ref(bundle: dict, ref_idx: int, shift: int):
    key = ("cs_ref", int(ref_idx), int(shift))
    if key not in bundle["feat_cache"]:
        import torch
        import torchaudio
        r = bundle["style_refs"][ref_idx]
        sp = r["speech24"]
        s24_t = torch.tensor(sp, dtype=torch.float32, device=bundle["device"]).unsqueeze(0)
        s16 = torchaudio.functional.resample(s24_t, 24000, 16000)
        # Official use_shifted_wav_to_extract_whisper=False: pitch-shift chroma only, keep Whisper input unshifted.
        bundle["feat_cache"][key] = extract_cs_codes(bundle, sp, s16, pitch_shift_steps=int(shift))
    return bundle["feat_cache"][key]


def load_vevo2_bundle(model_dir: str, extra_dirs: dict, device: str = "cuda:0", whisper_dtype: str = "fp32") -> dict:
    import torch
    import torchaudio  # noqa: F401
    import whisper
    from transformers import AutoModelForCausalLM, AutoTokenizer
    from models.codec.coco.rep_coco_model import CocoContentStyle, CocoStyle
    from models.svc.flow_matching_transformer.fmt_model import FlowMatchingTransformer
    from models.codec.melvqgan.melspec import MelSpectrogram
    from models.codec.amphion_codec.vocos import Vocos
    from models.svc.vevo2.qwen_utils import gen_chat_prompt

    for k in ("fm", "cs", "pr", "voc", "whisper", "sc_style"):
        if not extra_dirs.get(k) or not os.path.isdir(extra_dirs[k]):
            raise RuntimeError(f"vevo2 extra dir {k!r} missing or not a directory: {extra_dirs.get(k)!r}")
    ar_dir = Path(model_dir)
    fm_dir = Path(extra_dirs["fm"])
    cs_dir = Path(extra_dirs["cs"])
    pr_dir = Path(extra_dirs["pr"])
    voc_dir = Path(extra_dirs["voc"])
    wh_dir = Path(extra_dirs["whisper"])
    sc_dir = Path(extra_dirs["sc_style"])

    ar_cfg = load_jsonc(ar_dir / "amphion_config.json")
    fmt_cfg = load_jsonc(fm_dir / "config.json")
    voc_cfg = load_jsonc(voc_dir / "config.json")

    dev = torch.device(device if device != "cuda" else "cuda:0")
    t0 = time.time()

    cs_tok = load_st(
        CocoContentStyle(cfg=fmt_cfg.model.coco, construct_only_for_quantizer=True),
        cs_dir / "model.safetensors",
        expect_unexpected_prefixes=("decoder.", "whisper_output_layer.", "chromagram_output_layer."),
        label="cs_tok",
    ).to(dev)
    pr_tok = load_st(
        CocoStyle(cfg=ar_cfg.model.coco_style, construct_only_for_quantizer=True),
        pr_dir / "model.safetensors",
        expect_unexpected_prefixes=("decoder.", "chromagram_output_layer.", "whisper_output_layer.", "whisper_input_layer."),
        label="pr_tok",
    ).to(dev)
    fm = load_st(
        FlowMatchingTransformer(cfg=fmt_cfg.model.flow_matching_transformer),
        fm_dir / "model.safetensors",
        label="fm",
    ).to(dev)
    voc = load_st(
        Vocos(cfg=voc_cfg.model.vocos),
        voc_dir / "model.safetensors",
        label="voc",
    ).to(dev)

    mel_model = MelSpectrogram(
        sampling_rate=voc_cfg.preprocess.sample_rate,
        n_fft=voc_cfg.preprocess.n_fft,
        num_mels=voc_cfg.preprocess.num_mels,
        hop_size=voc_cfg.preprocess.hop_size,
        win_size=voc_cfg.preprocess.win_size,
        fmin=voc_cfg.preprocess.fmin,
        fmax=voc_cfg.preprocess.fmax,
    ).eval().to(dev)

    ar_model = AutoModelForCausalLM.from_pretrained(str(ar_dir), torch_dtype=torch.bfloat16, local_files_only=True).eval().to(dev)
    ar_tok = AutoTokenizer.from_pretrained(str(ar_dir), local_files_only=True)

    whisper_model = whisper.load_model(str(wh_dir / "medium.pt"), device=str(dev)).eval()
    wh_dtype_cur = torch.bfloat16 if str(whisper_dtype) == "bf16" else torch.float32
    if wh_dtype_cur != torch.float32:
        whisper_model = whisper_model.to(dtype=wh_dtype_cur).eval()

    use_normed = bool(getattr(fmt_cfg.model.coco, "use_normed_whisper", False))
    ws = torch.load(str(fm_dir / "whisper_stats.pt"), map_location="cpu", weights_only=True)
    wh_mean = ws["mean"].float().reshape(-1).to(dev)
    wh_std = ws["std"].float().reshape(-1).to(dev)

    fmt_use_text = bool(getattr(fmt_cfg.model.flow_matching_transformer, "use_text_as_condition", False))
    if fmt_use_text:
        raise RuntimeError("Vevo2 FM config unexpectedly enables use_text_as_condition; text_cond_emb not initialized")

    refs_path = sc_dir / "refs.json"
    raw_refs = json.loads(refs_path.read_text(encoding="utf-8"))
    ref_list = raw_refs.get("refs") if isinstance(raw_refs, dict) else raw_refs
    if not isinstance(ref_list, list) or not ref_list:
        raise RuntimeError(f"empty style refs in {refs_path}")
    style_refs = []
    for i, item in enumerate(ref_list):
        fname = str(item.get("file") or f"sc_ref_{i:02d}.wav")
        wav_path = sc_dir / fname
        if not wav_path.is_file():
            raise RuntimeError(f"style ref wav missing: {wav_path}")
        speech = load_wav_speech24(str(wav_path))
        rtext = _clean_text(item.get("text") or "")
        rchars = len(re.sub(r"[^0-9A-Za-z一-鿿]", "", rtext))
        style_refs.append({
            "file": fname,
            "path": str(wav_path),
            "text": rtext,
            "char_rate": float(rchars) / max(0.2, len(speech) / 24000.0),
            "id": str(item.get("id") or f"ref_{i:02d}"),
            "speech24_raw": speech,
            "speech24": speech,
            "f0_med": _f0_median(speech, 24000),
        })

    bundle = {
        "device": dev,
        "ar_cfg": ar_cfg,
        "fmt_cfg": fmt_cfg,
        "voc_cfg": voc_cfg,
        "cs_tok": cs_tok,
        "pr_tok": pr_tok,
        "fm": fm,
        "vocoder_model": voc,
        "mel_model": mel_model,
        "ar_model": ar_model,
        "ar_tok": ar_tok,
        "whisper_model": whisper_model,
        "whisper_dtype": str(whisper_dtype),
        "_whisper_dtype_cur": wh_dtype_cur,
        "use_normed_whisper": use_normed,
        "whisper_mean": wh_mean,
        "whisper_std": wh_std,
        "style_refs": style_refs,
        "feat_cache": {},
        "gen_chat_prompt": gen_chat_prompt,
        "load_ms": round((time.time() - t0) * 1000.0, 2),
    }
    # Precompute base (unshifted) style cs and pr codes once at load time.
    for idx in range(len(style_refs)):
        _cs_tensor_for_ref(bundle, idx, 0)
        _pr_tensor_for_ref(bundle, idx, 0)
    return bundle


def _get_style_cs(bundle: dict, ref_idx: int, shift: int, trim_silence: bool, max_codes: int) -> "torch.Tensor":
    import torch
    if trim_silence:
        r = bundle["style_refs"][ref_idx]
        sp = _trim_np(r["speech24_raw"], 30.0)
        import torchaudio
        s24_t = torch.tensor(sp, dtype=torch.float32, device=bundle["device"]).unsqueeze(0)
        s16 = torchaudio.functional.resample(s24_t, 24000, 16000)
        codes = extract_cs_codes(bundle, sp, s16, pitch_shift_steps=int(shift))
    else:
        codes = _cs_tensor_for_ref(bundle, ref_idx, shift)
    if max_codes > 0 and codes.shape[1] > max_codes:
        codes = codes[:, :max_codes]
    return codes


def _get_style_pr(bundle: dict, ref_idx: int, shift: int) -> torch.Tensor:
    if shift == 0:
        return _pr_tensor_for_ref(bundle, ref_idx, 0)
    import torch
    r = bundle["style_refs"][ref_idx]
    return extract_pr_codes(bundle, r["speech24"], pitch_shift_steps=int(shift), frame_len_ratio=1.0)


def synth_vevo2_segment(bundle: dict, seg: dict, src_mono: np.ndarray, sr_src: int,
                        prev_end_ms, next_start_ms, params: dict, tmpdir: str,
                        seg_index: int = 0, reference_mono=None, reference_sr: int = 0) -> tuple:
    import torch
    import torchaudio

    p = normalize_params(params)
    dev = bundle["device"]
    sr_src = int(sr_src)
    start_ms, end_ms = int(seg["start_ms"]), int(seg["end_ms"])
    win_sec = max(0.05, (end_ms - start_ms) / 1000.0)

    prep_t0 = time.perf_counter()
    orig_text = _clean_text(seg.get("orig_text"))
    target_text = orig_text if (p["text_mode"] == "orig" and orig_text) else _clean_text(seg.get("text"))
    if not target_text:
        target_text = orig_text or _clean_text(seg.get("text"))
    synth_text = target_text

    tmode = p["timbre_ref_mode"]
    if tmode == "reference" and reference_mono is not None and len(reference_mono) > int(0.2 * max(1, reference_sr)):
        timbre_np = _slice_exact_bounded(
            reference_mono, int(reference_sr), start_ms, end_ms, 400, prev_end_ms, next_start_ms,
        )
        if timbre_np.size < int(0.5 * reference_sr):
            timbre_np = slice_reference_window(
                reference_mono, int(reference_sr), start_ms, end_ms,
                target_sec=min(6.0, p["max_prompt_sec"]), min_sec=p["min_prompt_sec"], max_sec=p["max_prompt_sec"],
            )
        timbre_sr = int(reference_sr)
    elif tmode == "window":
        timbre_np = slice_reference_window(
            src_mono, sr_src, start_ms, end_ms,
            target_sec=min(6.0, p["max_prompt_sec"]), min_sec=p["min_prompt_sec"], max_sec=p["max_prompt_sec"],
        )
        timbre_sr = sr_src
    elif tmode == "window_bounded":
        total_s = len(src_mono) / float(sr_src)
        s = max(0.0, min(total_s, start_ms / 1000.0))
        e = max(s, min(total_s, end_ms / 1000.0))
        lo_lim = 0.0 if (prev_end_ms is None or prev_end_ms / 1000.0 >= s) else max(0.0, (prev_end_ms / 1000.0 + s) / 2.0)
        hi_lim = total_s if (next_start_ms is None or next_start_ms / 1000.0 <= e) else min(total_s, (e + next_start_ms / 1000.0) / 2.0)
        span = max(0.05, hi_lim - lo_lim)
        want = min(span, max(e - s, min(float(p["timbre_window_sec"]), float(p["max_prompt_sec"]))))
        mid = (s + e) / 2.0
        w0 = max(lo_lim, min(mid - want / 2.0, hi_lim - want))
        w1 = min(hi_lim, w0 + want)
        i0 = max(0, min(len(src_mono) - 1, int(round(w0 * sr_src))))
        i1 = max(i0 + 1, min(len(src_mono), int(round(w1 * sr_src))))
        timbre_np = np.asarray(src_mono[i0:i1], dtype=np.float32)
        timbre_sr = sr_src
    else:
        timbre_np = slice_segment_prompt(
            src_mono, sr_src, start_ms, end_ms, prev_end_ms=prev_end_ms, next_start_ms=next_start_ms,
            min_prompt_sec=p["min_prompt_sec"], max_sec=p["max_prompt_sec"],
        )
        timbre_sr = sr_src
    timbre_speech = _to_speech24(timbre_np, timbre_sr)
    if p["trim_timbre_silence"]:
        timbre_speech = _trim_np(timbre_speech, 30.0)
    timbre_f0 = _f0_median(timbre_speech, 24000)

    n_refs = len(bundle["style_refs"])
    smode = p["style_ref_mode"]
    if smode == "closest_f0":
        ref_idx = min(range(n_refs), key=lambda i: abs(math.log(max(30.0, bundle["style_refs"][i]["f0_med"]) / max(30.0, timbre_f0))))
    elif smode == "closest_rate":
        n_tchars = max(1, len(re.sub(r"[^0-9A-Za-z一-鿿]", "", target_text)))
        target_rate = max(0.3, float(n_tchars) / max(0.2, win_sec))
        ref_idx = min(
            range(n_refs),
            key=lambda i: abs(math.log(max(0.3, float(bundle["style_refs"][i].get("char_rate") or 4.0)) / target_rate)),
        )
    elif smode == "round_robin":
        ref_idx = int(seg_index) % n_refs
    elif smode == "rotate_seg":
        ref_idx = (int(p["style_ref_index"]) + int(seg_index)) % n_refs
    else:
        ref_idx = max(0, min(n_refs - 1, int(p["style_ref_index"])))

    sref = bundle["style_refs"][ref_idx]
    use_prosody = p["prosody_source"] != "none"
    prosody_speech = None
    prosody_shift_steps = 0
    prosody_ratio = 1.0
    if use_prosody:
        if p["prosody_source"] == "orig":
            prosody_np = _slice_exact_bounded(
                src_mono, sr_src, start_ms, end_ms, p["prosody_pad_ms"], prev_end_ms, next_start_ms,
            )
            prosody_speech = _to_speech24(prosody_np, sr_src)
            if prosody_speech.size < 4800:
                prosody_speech = timbre_speech
        else:
            prosody_speech = sref["speech24"]
        prosody_dur = max(0.05, prosody_speech.size / 24000.0)
        if p["prosody_target_duration_mode"] == "win":
            target_dur = win_sec * float(p["prosody_dur_ratio"])
            target_dur = max(0.4 * win_sec, min(2.0 * win_sec, target_dur))
            prosody_ratio = target_dur / prosody_dur
        elif p["prosody_target_duration_mode"] == "text_ratio":
            ratio_txt = len(target_text) / max(1, len(orig_text))
            target_dur = win_sec * ratio_txt * float(p["prosody_dur_ratio"])
            target_dur = max(0.4 * win_sec, min(2.0 * win_sec, target_dur))
            prosody_ratio = target_dur / prosody_dur
        if p["use_pitch_shift"]:
            prosody_shift_steps = compute_shift_steps(
                _f0_median(prosody_speech, 24000), timbre_f0, p["style_pitch_shift_max_semitones"],
            )
    style_shift_steps = 0
    if p["use_pitch_shift"] or p["style_pitch_shift"]:
        style_shift_steps = compute_shift_steps(sref["f0_med"], timbre_f0, p["style_pitch_shift_max_semitones"])

    style_text = "" if p["omit_style_ref_text"] else sref["text"]
    input_text = (style_text + " " + target_text) if style_text else target_text
    prep_ms = (time.perf_counter() - prep_t0) * 1000.0

    ar_ms_total = 0.0
    fm_ms_total = 0.0
    voc_ms_total = 0.0
    model_t0 = time.perf_counter()
    last_err = None
    attempts_used = 0
    y = None
    gen_cs_len = 0
    timbre_cs_len = 0
    prompt_tok_len = 0
    sliced_hard = False
    max_attempts = max(1, int(p["max_seg_retries"]) + 1)
    bundle["whisper_dtype"] = p["whisper_dtype"]
    _ensure_whisper_dtype(bundle, p["whisper_dtype"])

    max_new_tok = int(p["max_new_tokens"])
    win_codes = win_sec * 12.5
    if p["dynamic_max_tokens_from_win"] and p["max_out_dur_ratio"] > 0:
        margin = int(p["max_token_margin"])
        floor_max = 12
        if win_codes < 16.0:
            margin = min(margin, max(2, int(round(win_codes * 0.25))))
            floor_max = 6
        win_budget = int(round(win_codes * float(p["max_out_dur_ratio"]))) + max(0, margin)
        max_new_tok = min(max_new_tok, max(floor_max, win_budget))
    min_new_tok = int(p["min_new_tokens"])
    if p["min_new_tokens_auto"]:
        min_new_tok = min(min_new_tok, max(4, int(round(win_sec * 12.5 * 0.8))))
    min_new_tok = max(1, min(min_new_tok, max(1, max_new_tok - 4)))

    with torch.no_grad():
        timbre_s24_t = torch.tensor(timbre_speech, dtype=torch.float32, device=dev).unsqueeze(0)
        timbre_s16_t = torchaudio.functional.resample(timbre_s24_t, 24000, 16000)
        timbre_cs_codes = extract_cs_codes(bundle, timbre_speech, timbre_s16_t, pitch_shift_steps=0)
        timbre_ref_mels = extract_mel_feature(bundle, timbre_s24_t)
        timbre_cs_len = int(timbre_cs_codes.shape[1])

        style_cs_codes = _get_style_cs(bundle, ref_idx, style_shift_steps, p["trim_style_silence"], p["style_ref_max_codes"])
        style_cs_ids = style_cs_codes[0].tolist()
        cs_block = "".join(f"<|content_style_{int(i)}|>" for i in style_cs_ids) * int(p["style_cs_repeat"])
        llm_prompt_contentstyle = "<|content_style_start|>" + cs_block

        if use_prosody:
            style_pr_ids = []
            if p["prosody_style_prefix"]:
                style_pr_ids = [int(i) for i in _get_style_pr(bundle, ref_idx, style_shift_steps)[0].tolist()]
            pr_input_speech = prosody_speech
            pr_frame_ratio = prosody_ratio
            if p["prosody_stretch_mode"] == "waveform" and abs(float(prosody_ratio) - 1.0) > 1e-9:
                import librosa
                target_samples = max(4800, int(round(prosody_speech.size * float(prosody_ratio))))
                stretch_rate = float(prosody_speech.size) / float(target_samples)
                stretched = librosa.effects.time_stretch(
                    np.asarray(prosody_speech, dtype=np.float32), rate=float(stretch_rate),
                ).astype(np.float32)
                if stretched.size > target_samples:
                    stretched = stretched[:target_samples]
                elif stretched.size < target_samples:
                    stretched = np.pad(stretched, (0, target_samples - stretched.size))
                pr_input_speech = np.ascontiguousarray(stretched, dtype=np.float32)
                pr_frame_ratio = 1.0
            prosody_wav_pr = extract_pr_codes(bundle, pr_input_speech, pitch_shift_steps=prosody_shift_steps, frame_len_ratio=pr_frame_ratio)
            pr_ids = style_pr_ids + [int(i) for i in prosody_wav_pr[0].tolist()]
            llm_prompt_prosody = "<|prosody_start|>" + "".join(f"<|prosody_{i}|>" for i in pr_ids) + "<|prosody_end|>" if pr_ids else ""
        else:
            llm_prompt_prosody = ""

        llm_prompt_text = bundle["gen_chat_prompt"](input_text, True, use_prosody)
        llm_prompt = llm_prompt_text + llm_prompt_prosody + llm_prompt_contentstyle
        enc_ids = bundle["ar_tok"].encode(llm_prompt, add_special_tokens=True)
        llm_input_ids = torch.tensor(enc_ids, dtype=torch.long, device=dev).unsqueeze(0)
        prompt_tok_len = int(llm_input_ids.shape[1])

        for attempt in range(max_attempts):
            attempts_used = attempt + 1
            seed = int(p["seed"]) + int(seg_index) * int(p["seed_step"]) + attempt * 10007
            torch.manual_seed(seed)
            if torch.cuda.is_available():
                torch.cuda.manual_seed_all(seed)
            try:
                ta0 = time.perf_counter()
                gen_kwargs = dict(
                    input_ids=llm_input_ids,
                    min_new_tokens=min_new_tok,
                    max_new_tokens=max_new_tok,
                    eos_token_id=bundle["ar_tok"].eos_token_id,
                    do_sample=bool(p["do_sample"]),
                )
                if p["do_sample"]:
                    gen_kwargs["top_k"] = int(p["top_k"])
                    gen_kwargs["top_p"] = float(p["top_p"])
                    gen_kwargs["temperature"] = float(p["temperature"])
                generated_ids = bundle["ar_model"].generate(**gen_kwargs)
                gen_part = generated_ids[:, llm_input_ids.shape[1]:]
                gen_text = bundle["ar_tok"].decode(gen_part[0], skip_special_tokens=False)
                cs_ids = [int(x) for x in re.findall(r"<\|content_style_(\d+)\|>", gen_text)]
                torch.cuda.synchronize() if dev.type == "cuda" else None
                ar_ms_total += (time.perf_counter() - ta0) * 1000.0
                if len(cs_ids) < 4:
                    last_err = RuntimeError(f"AR produced too few content_style codes ({len(cs_ids)}) for {seg.get('id')}")
                    continue
                if p["max_out_dur_ratio"] > 0:
                    floor_codes = int(p["min_out_codes_floor"])
                    if win_codes < float(floor_codes):
                        floor_codes = min(floor_codes, max(6, int(round(win_codes))))
                    max_codes = max(floor_codes, int(round(win_codes * float(p["max_out_dur_ratio"]))))
                    if len(cs_ids) > max_codes:
                        cs_ids = cs_ids[:max_codes]
                        sliced_hard = True
                gen_cs_codes = torch.tensor(cs_ids, dtype=torch.long, device=dev).unsqueeze(0)
                gen_cs_len = int(gen_cs_codes.shape[1])

                diffusion_input_codecs = torch.cat([timbre_cs_codes, gen_cs_codes], dim=1)
                fm_model = bundle["fm"]
                diffusion_cond = fm_model.cond_emb(diffusion_input_codecs)
                if fm_model.do_resampling:
                    diffusion_cond = fm_model.resampling_layers(diffusion_cond.transpose(1, 2)).transpose(1, 2)
                if diffusion_cond.shape[1] <= timbre_ref_mels.shape[1] + 4:
                    raise RuntimeError(f"degenerate diffusion cond length {diffusion_cond.shape[1]} vs prompt {timbre_ref_mels.shape[1]}")

                if p["fm_seed_fixed"]:
                    fm_seed = seed + 424243
                    torch.manual_seed(fm_seed)
                    if torch.cuda.is_available():
                        torch.cuda.manual_seed_all(fm_seed)
                tf0 = time.perf_counter()
                predict_mel_feat = fm_model.reverse_diffusion(
                    cond=diffusion_cond,
                    prompt=timbre_ref_mels,
                    text_embedding=None,
                    n_timesteps=int(p["flow_matching_steps"]),
                    cfg=float(p["fm_cfg"]),
                    rescale_cfg=float(p["fm_rescale_cfg"]),
                )
                torch.cuda.synchronize() if dev.type == "cuda" else None
                fm_ms_total += (time.perf_counter() - tf0) * 1000.0

                tv0 = time.perf_counter()
                wav_t = bundle["vocoder_model"](predict_mel_feat.transpose(1, 2)).detach().float().cpu()
                torch.cuda.synchronize() if dev.type == "cuda" else None
                voc_ms_total += (time.perf_counter() - tv0) * 1000.0
                arr = wav_t.numpy().reshape(-1).astype(np.float32)
                arr = np.nan_to_num(arr, nan=0.0, posinf=0.0, neginf=0.0)
                if arr.size < 2400:
                    last_err = RuntimeError(f"vocoder produced too short audio ({arr.size}) for {seg.get('id')}")
                    continue
                y = arr
                break
            except Exception as e:
                last_err = e
                if attempt + 1 < max_attempts and dev.type == "cuda":
                    torch.cuda.empty_cache()

    if dev.type == "cuda":
        torch.cuda.synchronize()
    model_ms = (time.perf_counter() - model_t0) * 1000.0
    if y is None:
        raise RuntimeError(f"Vevo2 failed segment {seg.get('id')} after {attempts_used} attempts: {last_err}")

    if p["trim_output_silence"] and y.size > int(0.4 * 24000):
        import librosa
        y2, _ = librosa.effects.trim(y, top_db=float(p["trim_top_db"]), frame_length=1024, hop_length=256)
        if y2.size >= int(0.1 * 24000) and y2.size < y.size:
            pad_n = int(0.03 * 24000)
            y = np.pad(y2, (pad_n, pad_n)).astype(np.float32)

    if sliced_hard and y.size > 2400:
        fade_n = min(int(0.03 * 24000), y.size // 4)
        ramp = np.linspace(1.0, 0.0, fade_n, dtype=np.float32)
        y[-fade_n:] = y[-fade_n:] * ramp

    info = {
        "prep_ms": round(prep_ms, 2),
        "model_ms": round(model_ms, 2),
        "ar_ms": round(ar_ms_total, 2),
        "fm_ms": round(fm_ms_total, 2),
        "voc_ms": round(voc_ms_total, 2),
        "synth_text": synth_text,
        "style_ref_idx": int(ref_idx),
        "style_ref_id": sref["id"],
        "style_shift_steps": int(style_shift_steps),
        "prosody_shift_steps": int(prosody_shift_steps),
        "use_prosody_code": bool(use_prosody),
        "prosody_stretch_mode": str(p["prosody_stretch_mode"]),
        "prosody_ratio": round(float(prosody_ratio), 6),
        "pr_codes": int(prosody_wav_pr.shape[1]) if use_prosody else 0,
        "style_shift_steps": int(style_shift_steps),
        "timbre_f0_hz": round(timbre_f0, 1),
        "style_f0_hz": round(sref["f0_med"], 1),
        "prompt_tokens": int(prompt_tok_len),
        "gen_cs_codes": int(gen_cs_len),
        "timbre_cs_codes": int(timbre_cs_len),
        "attempts_used": int(attempts_used),
        "sliced_hard": bool(sliced_hard),
        "gen_wav_sec": round(y.size / 24000.0, 4),
    }
    return y, 24000, info


def main() -> None:
    args = parse_args()
    configure_local_home(args.work_dir)
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"

    import torch

    if args.engine != "vevo2":
        raise SystemExit(f"unexpected engine for vevo2 worker: {args.engine}")
    if args.device != "cuda" or not torch.cuda.is_available():
        raise SystemExit("vevo2 worker requires CUDA device")

    params = load_params(args)
    extra_map = parse_extra(args.extra)
    extra_keys = ("fm", "cs", "pr", "voc", "whisper", "sc_style")
    missing = [k for k in extra_keys if not extra_map.get(k)]
    if missing:
        raise SystemExit(f"vevo2 worker missing --extra dir bindings: {missing}")

    def load_model(_args):
        return load_vevo2_bundle(
            _args.model_dir, {k: extra_map[k] for k in extra_keys}, device="cuda:0",
            whisper_dtype=str(params.get("whisper_dtype") or "fp32"),
        )

    def make_convert(bundle, _args, load_ms):
        def synth_and_clear(payload):
            dialect = str(payload.get("dialect") or "sichuan").strip().lower()
            if dialect != "sichuan":
                raise ValueError(f"vevo2 worker supports Sichuan only, got dialect={dialect!r}")
            segs_in = payload.get("segments") or []
            if not segs_in:
                raise ValueError("vevo2 convert requires non-empty segments")
            source = str(payload.get("source_path") or "")
            if not source or not os.path.isfile(source):
                raise ValueError(f"vevo2 source_path not found: {source!r}")
            ref_path = str(payload.get("reference_path") or "")
            ref_mono, ref_sr = None, 0
            if ref_path and os.path.isfile(ref_path):
                ref_data, ref_sr_val = sf.read(ref_path, dtype="float32", always_2d=True)
                ref_mono = ref_data.mean(axis=1)
                ref_sr = int(ref_sr_val)

            ordered = sorted(segs_in, key=lambda s: (int(s["start_ms"]), str(s["id"])))
            idx_of = {str(s["id"]): i for i, s in enumerate(ordered)}
            bounds_of = {}
            for i, s in enumerate(ordered):
                prev_end = int(ordered[i - 1]["end_ms"]) if i > 0 else None
                next_start = int(ordered[i + 1]["start_ms"]) if i + 1 < len(ordered) else None
                bounds_of[str(s["id"])] = (prev_end, next_start)

            src_data, sr_src_val = sf.read(source, dtype="float32", always_2d=True)
            src_mono = src_data.mean(axis=1)
            sr_src = int(sr_src_val)

            tmpdir = tempfile.mkdtemp(prefix="vevo2-job-", dir=_args.work_dir)
            agg = {"ar_ms": 0.0, "fm_ms": 0.0, "voc_ms": 0.0, "prep_ms": 0.0}
            ref_counts = {}

            def synth_one(seg):
                key = str(seg["id"])
                prev_end, next_start = bounds_of.get(key, (None, None))
                y, sr_y, info = synth_vevo2_segment(
                    bundle, seg, src_mono, sr_src, prev_end, next_start, params, tmpdir,
                    seg_index=idx_of.get(key, 0), reference_mono=ref_mono, reference_sr=ref_sr,
                )
                agg["ar_ms"] += float(info["ar_ms"])
                agg["fm_ms"] += float(info["fm_ms"])
                agg["voc_ms"] += float(info["voc_ms"])
                agg["prep_ms"] += float(info["prep_ms"])
                ridx = str(info["style_ref_idx"])
                ref_counts[ridx] = ref_counts.get(ridx, 0) + 1
                return y, sr_y

            try:
                wav_b64, stats = build_timeline(source, ordered, synth_one)
            finally:
                shutil.rmtree(tmpdir, ignore_errors=True)
            stats.update({
                "vevo2_ar_ms_sum": round(agg["ar_ms"], 2),
                "vevo2_fm_ms_sum": round(agg["fm_ms"], 2),
                "vevo2_voc_ms_sum": round(agg["voc_ms"], 2),
                "vevo2_prep_ms_sum": round(agg["prep_ms"], 2),
                "vevo2_style_ref_idx_counts": ref_counts,
                "vevo2_prosody_source": params["prosody_source"],
                "vevo2_style_ref_mode": params["style_ref_mode"],
                "vevo2_use_pitch_shift": params["use_pitch_shift"],
                "vevo2_text_mode": params["text_mode"],
                "vevo2_flow_matching_steps": params["flow_matching_steps"],
                "vevo2_fm_cfg": params["fm_cfg"],
                "vevo2_sr_model": 24000,
            })
            return wav_b64, stats

        return synth_and_clear

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
