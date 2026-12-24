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
    build_timeline, configure_local_home, run_worker_server, slice_reference_window, write_temp_wav,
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


def build_instruct(dialect, style):
    base = DIALECT_INSTRUCT.get(dialect)
    if not base:
        raise ValueError(f"unsupported dialect for cosy3: {dialect}")
    prefix = base.split("<|endofprompt|>")[0]
    suffix = STYLE_SUFFIX.get(style, "")
    return f"{prefix}{suffix}<|endofprompt|>"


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

    def make_convert(model, _args, _load_ms):
        import soundfile as sf

        def convert(payload):
            source = payload.get("source_path")
            segs = payload.get("segments") or []
            dialect = payload.get("dialect")
            style = payload.get("style") or ""
            instruct = build_instruct(dialect, style)
            if not source or not os.path.isfile(source) or not segs:
                raise ValueError("source and segments required")

            src, sr_src = sf.read(source, dtype="float32", always_2d=True)
            src_mono = src.mean(axis=1)
            tmpdir = tempfile.mkdtemp(prefix="cosy3-job-", dir=args.work_dir)
            ref_cache = {}

            def synth_one(seg):
                key = seg["id"]
                if key not in ref_cache:
                    clip = slice_reference_window(src_mono, sr_src, int(seg["start_ms"]), int(seg["end_ms"]))
                    ref_path = os.path.join(tmpdir, f"ref-{key}.wav")
                    write_temp_wav(ref_path, clip, sr_src)
                    ref_cache[key] = ref_path
                ref_wav = ref_cache[key]
                text = (seg.get("text") or "").strip()
                chunks = []
                for out in model.inference_instruct2(
                    text, instruct, ref_wav, stream=False, speed=1.0, text_frontend=False,
                ):
                    sp = out["tts_speech"]
                    chunks.append(sp.detach().cpu() if hasattr(sp, "detach") else sp)
                if not chunks:
                    raise RuntimeError(f"CosyVoice3 produced no audio for {key}")
                if isinstance(chunks[0], torch.Tensor):
                    full = torch.cat(chunks, dim=-1).numpy()
                else:
                    import numpy as np
                    full = np.concatenate(chunks, axis=-1)
                return full.reshape(-1), int(model.sample_rate)

            return build_timeline(source, segs, synth_one)

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
