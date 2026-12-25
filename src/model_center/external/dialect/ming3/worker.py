"""Ming-3.0-tts-0.5B DIALECT (chuanyu dialect) + CAM++ speaker-embedding cloning worker.

Only Sichuan (chuanyu dialect) is supported by this worker and its scene contract.
With prompt_text omitted, MingTTS.synthesize discards prompt_latent and passes only
the CAM++ speaker embedding to the decoder, avoiding Mandarin prosody/accent leakage.
In spk_emb_pt mode we extract CAM++ directly and pass spk_emb_path, skipping the
unused VAE prompt-latent encoding (which otherwise consumes global RNG and GPU time).
"""
import argparse
import json
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
VENDOR = os.path.join(HERE, "vendor")
for p in (VENDOR, HERE):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import (  # noqa: E402
    build_timeline, configure_local_home, resample_1d, run_worker_server, slice_segment_prompt, write_temp_wav,
)

DEFAULT_PARAMS = {
    "cfg": 2.0,
    "sigma": 0.25,
    "temperature": 0.0,
    "max_decode_steps": 1000,
    "min_prompt_sec": 2.5,
    "max_prompt_sec": 8.0,
    "seed": 1895,
    "prompt_mode": "spk_emb_pt",
    "instruction_schema": "",
    "wav_prompt_text": False,
    "wav_use_spk_emb": True,
}


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="ming3-tts")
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
    if params["prompt_mode"] not in ("spk_emb_pt", "wav_path"):
        raise ValueError(f"invalid prompt_mode {params['prompt_mode']}")
    for bk in ("wav_prompt_text", "wav_use_spk_emb"):
        v = params[bk]
        params[bk] = v if isinstance(v, bool) else str(v).strip().lower() in ("1", "true", "yes")
    return params


def main():
    args = parse_args()
    configure_local_home(args.work_dir)
    import torch

    if args.engine != "ming3-tts":
        raise SystemExit(f"unexpected engine for ming3 worker: {args.engine}")
    if args.device != "cuda" or not torch.cuda.is_available():
        raise SystemExit("ming3 route requires CUDA device")

    from ming_tts import MingTTS

    params = load_params(args)

    def load_model(_args):
        model = MingTTS(
            args.model_dir,
            device="cuda:0",
            text_normalization=False,
            cache_prompts=False,
        )
        if hasattr(model, "_prompt_cache") and isinstance(model._prompt_cache, dict):
            model._prompt_cache.clear()
        if model.sample_rate != 44100:
            raise SystemExit(f"unexpected Ming3 sample rate {model.sample_rate}, expected 44100")
        return model

    def make_convert(model, _args, _load_ms):
        def synth_and_clear(payload):
            dialect = payload.get("dialect") or "sichuan"
            if dialect != "sichuan":
                raise ValueError(f"ming3 route only supports sichuan, got {dialect}")
            source = payload.get("source_path")
            segs = payload.get("segments") or []
            if not source or not os.path.isfile(source) or not segs:
                raise ValueError("source and segments required")

            import soundfile as sf

            src, sr_src = sf.read(source, dtype="float32", always_2d=True)
            src_mono = src.mean(axis=1)
            tmpdir = tempfile.mkdtemp(prefix="ming3-job-", dir=args.work_dir)
            ref_cache = {}
            ordered = sorted(segs, key=lambda s: (int(s["start_ms"]), str(s["id"])))

            def get_ref(seg):
                key = seg["id"]
                if key not in ref_cache:
                    pos = next((i for i, x in enumerate(ordered) if x["id"] == key), 0)
                    prev_end = int(ordered[pos - 1]["end_ms"]) if pos > 0 else None
                    next_start = int(ordered[pos + 1]["start_ms"]) if pos + 1 < len(ordered) else None
                    clip = slice_segment_prompt(
                        src_mono, sr_src, int(seg["start_ms"]), int(seg["end_ms"]),
                        prev_end_ms=prev_end, next_start_ms=next_start,
                        min_prompt_sec=float(params["min_prompt_sec"]),
                        max_sec=float(params["max_prompt_sec"]),
                    )
                    if params["prompt_mode"] == "spk_emb_pt":
                        clip16 = resample_1d(clip, int(sr_src), 16000)
                        wav_t = torch.from_numpy(clip16.astype("float32")).unsqueeze(0)
                        with torch.inference_mode():
                            emb = model.spkemb_extractor(wav_t)
                        emb_path = os.path.join(tmpdir, f"emb-{key}.pt")
                        torch.save(emb, emb_path)
                        ref_cache[key] = ("emb", emb_path)
                    else:
                        ref_path = os.path.join(tmpdir, f"ref-{key}.wav")
                        write_temp_wav(ref_path, clip, sr_src)
                        ref_cache[key] = ("wav", ref_path)
                return ref_cache[key]

            def synth_one(seg):
                kind, ref_path = get_ref(seg)
                text = (seg.get("text") or "").strip()
                torch.manual_seed(int(params["seed"]))
                kwargs = dict(
                    task="DIALECT",
                    text=text,
                    controls={"dialect": "chuanyu dialect"},
                    instruction_schema=(params["instruction_schema"] or None),
                    use_spk_emb=True,
                    cfg=float(params["cfg"]),
                    sigma=float(params["sigma"]),
                    temperature=float(params["temperature"]),
                    max_decode_steps=int(params["max_decode_steps"]),
                    trim_silence=True,
                    raw_text=True,
                )
                if kind == "emb":
                    kwargs["spk_emb_path"] = ref_path
                else:
                    kwargs["prompt_wav_path"] = ref_path
                    kwargs["use_spk_emb"] = bool(params["wav_use_spk_emb"])
                    if params["wav_prompt_text"]:
                        pt = (seg.get("orig_text") or seg.get("text") or "").strip()
                        if pt:
                            kwargs["prompt_text"] = pt
                with torch.inference_mode():
                    wav = model.synthesize(**kwargs)
                if wav is None:
                    raise RuntimeError(f"Ming3 produced no audio for {seg['id']}")
                arr = wav.detach().float().cpu().numpy().reshape(-1)
                if arr.size == 0:
                    raise RuntimeError(f"Ming3 produced empty waveform for {seg['id']}")
                return arr, int(model.sample_rate)

            try:
                wav_b64, stats = build_timeline(source, segs, synth_one)
            finally:
                if hasattr(model, "_prompt_cache") and isinstance(model._prompt_cache, dict):
                    model._prompt_cache.clear()
            stats["ming3_task"] = "DIALECT"
            stats["ming3_control_dialect"] = "chuanyu dialect"
            stats["ming3_cfg"] = float(params["cfg"])
            stats["ming3_sigma"] = float(params["sigma"])
            stats["ming3_temperature"] = float(params["temperature"])
            stats["ming3_min_prompt_sec"] = float(params["min_prompt_sec"])
            stats["ming3_prompt_mode"] = params["prompt_mode"]
            stats["ming3_use_spk_emb_only"] = True
            stats["ming3_wav_prompt_text"] = bool(params["wav_prompt_text"])
            stats["ming3_wav_use_spk_emb"] = bool(params["wav_use_spk_emb"])
            return wav_b64, stats

        return synth_and_clear

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
