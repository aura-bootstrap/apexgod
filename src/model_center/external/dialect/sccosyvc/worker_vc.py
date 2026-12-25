"""CosyVoice3 Flow voice-conversion worker (frontend_vc + token2wav, no LLM text synthesis).

Stage-2 of Sichuan timbre-preserving cascade: converts Sichuan source audio tokens to the
original actor's timbre conditioned on per-segment original-voice prompt from reference.wav.
"""
import argparse
import os
import sys
import uuid

HERE = os.path.dirname(os.path.abspath(__file__))
VENDOR = os.path.join(HERE, "vendor")
for p in (VENDOR, HERE):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import build_vc_timeline, configure_local_home, run_worker_server  # noqa: E402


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
    os.environ.setdefault("NUMBA_CACHE_DIR", os.path.join(os.path.abspath(args.work_dir), "numba_cache"))
    os.makedirs(os.environ["NUMBA_CACHE_DIR"], exist_ok=True)

    import torch
    import onnxruntime

    if args.device == "cuda" and not torch.cuda.is_available():
        raise SystemExit("CUDA requested but not available in bound interpreter")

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
        work_dir = _args.work_dir

        def convert_one(seg, src_clip_path, prompt_wav_path, _tmpdir):
            torch.manual_seed(20261224)
            mi = model.frontend.frontend_vc(src_clip_path, prompt_wav_path, model.sample_rate)
            u = f"sccosyvc-{seg['id']}-{uuid.uuid4().hex[:8]}"
            model.model.hift_cache_dict[u] = None
            try:
                wav = model.model.token2wav(
                    token=mi["source_speech_token"],
                    prompt_token=mi["flow_prompt_speech_token"],
                    prompt_feat=mi["prompt_speech_feat"],
                    embedding=mi["flow_embedding"],
                    token_offset=0,
                    uuid=u,
                    stream=False,
                    finalize=True,
                )
            finally:
                model.model.hift_cache_dict.pop(u, None)
            arr = wav.detach().cpu().numpy() if hasattr(wav, "detach") else wav
            return arr, int(model.sample_rate)

        def convert(payload):
            source = payload.get("source_path")
            ref = payload.get("reference_path")
            segs = payload.get("segments") or []
            if payload.get("dialect") != "sichuan":
                raise ValueError("sccosyvc worker only supports sichuan dialect")
            if not source or not os.path.isfile(source) or not ref or not os.path.isfile(ref):
                raise ValueError("source (stage-1 Sichuan wav) and reference (original vocals) wav files are required")
            if not segs:
                raise ValueError("segments required")
            return build_vc_timeline(source, ref, segs, convert_one, work_dir=work_dir)

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
