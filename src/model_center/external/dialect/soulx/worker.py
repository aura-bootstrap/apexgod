"""SoulX-Podcast-1.7B-dialect cross-dialect zero-shot voice cloning worker (Sichuan only).

Clones each segment's original actor timbre from the exact prompt slice aligned to
its original Mandarin ASR transcript (orig_text), and speaks the rewritten Sichuan
text using the <|Sichuan|> target tag plus a cross-dialect CoT bridge prompt.
"""
import argparse
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
VENDOR = os.path.join(HERE, "vendor")
for p in (VENDOR, HERE):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import (  # noqa: E402
    build_timeline, configure_local_home, parse_extra, resample_1d, run_worker_server,
)

DEFAULT_PARAMS = {
    "temperature": 0.6,
    "repetition_penalty": 1.25,
    "top_k": 100,
    "top_p": 0.9,
    "min_tokens": 8,
    "max_tokens": 3000,
    "use_ras": True,
    "win_size": 25,
    "tau_r": 0.2,
    "seed": 1988,
    "fp16_flow": False,
    "prompt_pad_ms": 120,
    # CoT 方言提示反而劣化音色与方言清晰度(r13/r14: off vs on Q85 69.56 vs 57.86, CERt 0.05 vs 0.40)；关闭后看真实演员 S3 token，target_dialect_tag 仍驱动川话。
    "use_dialect_prompt": False,
    "dialect_prompt": "<|Sichuan|>要得要得！前头几个耍洋盘，我后脚就背起铺盖卷去景德镇耍泥巴，巴适得喊老天爷！",
    "target_dialect_tag": "<|Sichuan|>",
    "use_orig_prompt_text": True,
}

_FLOAT_KEYS = ("temperature", "repetition_penalty", "top_p", "tau_r")
_INT_KEYS = ("top_k", "min_tokens", "max_tokens", "win_size", "seed", "prompt_pad_ms")
_BOOL_KEYS = ("use_ras", "fp16_flow", "use_dialect_prompt", "use_orig_prompt_text")


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="soulx-podcast")
    ap.add_argument("--device", choices=("cuda", "cpu"), required=True)
    ap.add_argument("--model-dir", required=True)
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--config", default="")
    ap.add_argument("--extra", action="append", default=[])
    return ap.parse_args()


def load_params(args):
    params = dict(DEFAULT_PARAMS)
    for path in (args.config, os.path.join(HERE, "params_override.json")):
        if path and os.path.isfile(path):
            with open(path, "r", encoding="utf-8") as f:
                override = json.load(f)
            if isinstance(override, dict):
                for k in params:
                    if k in override:
                        params[k] = override[k]
    for k in _FLOAT_KEYS:
        params[k] = float(params[k])
    for k in _INT_KEYS:
        params[k] = int(params[k])
    for k in _BOOL_KEYS:
        v = params[k]
        params[k] = v if isinstance(v, bool) else str(v).strip().lower() in ("1", "true", "yes")
    params["dialect_prompt"] = str(params["dialect_prompt"] or "").strip()
    params["target_dialect_tag"] = str(params["target_dialect_tag"] or "<|Sichuan|>").strip()
    if params["use_dialect_prompt"] and not params["dialect_prompt"]:
        params["use_dialect_prompt"] = False
    if params["use_dialect_prompt"] and not params["dialect_prompt"].startswith("<|Sichuan|>"):
        params["dialect_prompt"] = "<|Sichuan|>" + params["dialect_prompt"]
    return params


def slice_exact_prompt(src_mono, sr_src, start_ms, end_ms, prev_end_ms=None, next_start_ms=None, pad_ms=120, max_sec=15.0):
    import numpy as np

    total_s = len(src_mono) / float(sr_src)
    if total_s <= 0.05:
        raise ValueError("source audio too short")
    s = max(0.0, min(total_s, float(start_ms) / 1000.0))
    e = max(s, min(total_s, float(end_ms) / 1000.0))
    if prev_end_ms is not None and float(prev_end_ms) / 1000.0 < s:
        lo_lim = max(0.0, (float(prev_end_ms) / 1000.0 + s) / 2.0)
    else:
        lo_lim = max(0.0, s - 0.3)
    if next_start_ms is not None and float(next_start_ms) / 1000.0 > e:
        hi_lim = min(total_s, (e + float(next_start_ms) / 1000.0) / 2.0)
    else:
        hi_lim = min(total_s, e + 0.3)
    if hi_lim - lo_lim < 0.05:
        lo_lim, hi_lim = max(0.0, s - 0.05), min(total_s, e + 0.05)
    pad = max(0.0, float(pad_ms) / 1000.0)
    a = max(lo_lim, s - pad)
    b = min(hi_lim, e + pad)
    if b - a < 0.25:
        mid = (s + e) / 2.0
        a = max(lo_lim, mid - 0.125)
        b = min(hi_lim, mid + 0.125)
    if b - a > max_sec:
        mid = (s + e) / 2.0
        a = max(lo_lim, mid - max_sec / 2.0)
        b = min(hi_lim, a + max_sec)
        a = max(lo_lim, b - max_sec)
    i0 = max(0, min(len(src_mono) - 1, int(round(a * sr_src))))
    i1 = min(len(src_mono), max(i0 + 1, int(round(b * sr_src))))
    return np.asarray(src_mono[i0:i1], dtype=np.float32)


def main():
    args = parse_args()
    configure_local_home(args.work_dir)
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"

    import torch

    if args.engine != "soulx-podcast":
        raise SystemExit(f"unexpected engine for soulx worker: {args.engine}")
    if args.device != "cuda" or not torch.cuda.is_available():
        raise SystemExit("soulx route requires CUDA device")

    import soundfile as sf
    import s3tokenizer
    import torchaudio.compliance.kaldi as kaldi
    from soulxpodcast.config import SamplingParams
    from soulxpodcast.utils.audio import audio_volume_normalize, mel_spectrogram
    from soulxpodcast.utils.commons import set_all_random_seed
    from soulxpodcast.utils.infer_utils import initiate_model
    from soulxpodcast.utils.text import normalize_text

    params = load_params(args)
    extra = parse_extra(args.extra)
    s3_onnx = os.path.join(extra.get("s3tok", ""), "speech_tokenizer_v2.onnx")
    if not extra.get("s3tok") or not os.path.isfile(s3_onnx):
        raise SystemExit(f"s3tok extra dir missing speech_tokenizer_v2.onnx: {s3_onnx}")

    def _load_local_s3(_name, download_root=None):
        m = s3tokenizer.S3TokenizerV2("speech_tokenizer_v2_25hz")
        m.init_from_onnx(s3_onnx)
        return m

    s3tokenizer.load_model = _load_local_s3

    SPK0 = "<|SPEAKER_0|>"
    TEXT_START, TEXT_END, AUDIO_START = "<|text_start|>", "<|text_end|>", "<|semantic_token_start|>"
    TASK_PODCAST = "<|task_podcast|>"

    def load_model(_args):
        model, dataset = initiate_model(int(params["seed"]), args.model_dir, "hf", bool(params["fp16_flow"]))
        return {
            "model": model,
            "spk_sess": dataset.spk_model,
            "tokenizer": model.llm.tokenizer,
        }

    def make_convert(bundle, _args, _load_ms):
        model = bundle["model"]
        spk_sess = bundle["spk_sess"]
        tok = bundle["tokenizer"]
        spk_in_name = spk_sess.get_inputs()[0].name

        def build_data(seg, src_mono, sr_src, prev_end_ms, next_start_ms):
            import numpy as np

            clip = slice_exact_prompt(
                src_mono, sr_src, int(seg["start_ms"]), int(seg["end_ms"]),
                prev_end_ms=prev_end_ms, next_start_ms=next_start_ms,
                pad_ms=int(params["prompt_pad_ms"]),
            )
            prompt_text = seg.get("text") or ""
            if params["use_orig_prompt_text"] and seg.get("orig_text"):
                prompt_text = seg["orig_text"]
            prompt_text = " ".join(str(prompt_text).replace("\r", " ").replace("\n", " ").split()).strip()
            target_text = " ".join(str(seg.get("text") or "").replace("\r", " ").replace("\n", " ").split()).strip()
            tag = params["target_dialect_tag"]
            if tag and not target_text.startswith(tag):
                target_text = tag + target_text
            if not target_text or not prompt_text:
                raise ValueError(f"empty prompt/target text for segment {seg.get('id')}")

            a16 = torch.as_tensor(resample_1d(clip, int(sr_src), 16000), dtype=torch.float32)
            a16 = torch.as_tensor(audio_volume_normalize(a16), dtype=torch.float32)
            log_mel = s3tokenizer.log_mel_spectrogram(a16)
            spk_feat = kaldi.fbank(a16.unsqueeze(0), num_mel_bins=80, dither=0, sample_frequency=16000)
            spk_feat = spk_feat - spk_feat.mean(dim=0, keepdim=True)
            spk_emb = spk_sess.run(None, {spk_in_name: spk_feat.unsqueeze(0).numpy()})[0].flatten().tolist()

            a_src_norm = torch.as_tensor(audio_volume_normalize(torch.as_tensor(clip, dtype=torch.float32)), dtype=torch.float32).numpy()
            a24 = torch.as_tensor(resample_1d(a_src_norm, int(sr_src), 24000), dtype=torch.float32).unsqueeze(0)
            mel = mel_spectrogram(a24).transpose(1, 2).squeeze(0)
            if mel.shape[0] % 2 != 0:
                mel = mel[:-1]

            pm, pl = s3tokenizer.padding([log_mel])
            prompt_text_tokens = tok.encode(f"{TASK_PODCAST}{SPK0}{TEXT_START}{normalize_text(prompt_text)}{TEXT_END}{AUDIO_START}")
            text_tokens = tok.encode(f"{SPK0}{TEXT_START}{normalize_text(target_text)}{TEXT_END}{AUDIO_START}")

            sp = SamplingParams(
                temperature=float(params["temperature"]),
                repetition_penalty=float(params["repetition_penalty"]),
                top_k=int(params["top_k"]),
                top_p=float(params["top_p"]),
                min_tokens=int(params["min_tokens"]),
                max_tokens=int(params["max_tokens"]),
                use_ras=bool(params["use_ras"]),
                win_size=int(params["win_size"]),
                tau_r=float(params["tau_r"]),
            )
            data = {
                "prompt_mels_for_llm": pm,
                "prompt_mels_lens_for_llm": pl,
                "prompt_text_tokens_for_llm": [prompt_text_tokens],
                "text_tokens_for_llm": [text_tokens],
                "prompt_mels_for_flow_ori": torch.nn.utils.rnn.pad_sequence([mel], batch_first=True, padding_value=0),
                "prompt_mels_lens_for_flow": torch.tensor([mel.shape[0]]),
                "spk_emb_for_flow": torch.tensor([spk_emb], dtype=torch.float32),
                "sampling_params": sp,
                "spk_ids": [0],
                "infos": [{}],
                "use_dialect_prompt": bool(params["use_dialect_prompt"]),
            }
            if params["use_dialect_prompt"]:
                dp_tokens = tok.encode(f"{SPK0}{TEXT_START}{normalize_text(params['dialect_prompt'])}{TEXT_END}{AUDIO_START}")
                tp_tokens = tok.encode(TASK_PODCAST)
                data["dialect_prompt_text_tokens_for_llm"] = [dp_tokens]
                data["dialect_prefix"] = [tp_tokens, list(tp_tokens)]
            return data

        def synth_and_clear(payload):
            dialect = payload.get("dialect") or "sichuan"
            if dialect != "sichuan":
                raise ValueError(f"soulx route only supports sichuan, got {dialect}")
            source = payload.get("source_path")
            segs = payload.get("segments") or []
            if not source or not os.path.isfile(source) or not segs:
                raise ValueError("source and segments required")

            src, sr_src = sf.read(source, dtype="float32", always_2d=True)
            src_mono = src.mean(axis=1)
            ordered = sorted(segs, key=lambda s: (int(s["start_ms"]), str(s["id"])))
            idx_of = {str(s["id"]): i for i, s in enumerate(ordered)}

            def synth_one(seg):
                i = idx_of[str(seg["id"])]
                prev_end = int(ordered[i - 1]["end_ms"]) if i > 0 else None
                next_start = int(ordered[i + 1]["start_ms"]) if i + 1 < len(ordered) else None
                data = build_data(seg, src_mono, int(sr_src), prev_end, next_start)
                set_all_random_seed(int(params["seed"]))
                res = model.forward_longform(**data)
                wavs = res.get("generated_wavs") or []
                if not wavs:
                    raise RuntimeError(f"SoulX produced no audio for {seg['id']}")
                wav = wavs[0] if len(wavs) == 1 else torch.cat(wavs, dim=1)
                arr = wav.detach().float().cpu().numpy().reshape(-1)
                if arr.size == 0:
                    raise RuntimeError(f"SoulX produced empty waveform for {seg['id']}")
                return arr, 24000

            wav_b64, stats = build_timeline(source, segs, synth_one)
            stats["soulx_temperature"] = float(params["temperature"])
            stats["soulx_top_p"] = float(params["top_p"])
            stats["soulx_top_k"] = int(params["top_k"])
            stats["soulx_rep_penalty"] = float(params["repetition_penalty"])
            stats["soulx_use_ras"] = bool(params["use_ras"])
            stats["soulx_fp16_flow"] = bool(params["fp16_flow"])
            stats["soulx_use_dialect_prompt"] = bool(params["use_dialect_prompt"])
            stats["soulx_prompt_pad_ms"] = int(params["prompt_pad_ms"])
            return wav_b64, stats

        return synth_and_clear

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
