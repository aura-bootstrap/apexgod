"""Qwen3-TTS 1.7B CustomVoice native dialect speaker worker (model-center bound assets only)."""
import argparse
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
if HERE not in sys.path:
    sys.path.insert(0, HERE)

from worker_common import build_timeline, configure_local_home, run_worker_server  # noqa: E402

SPEAKER_MAP = {
    "sichuan": "Eric",
    "beijing": "Dylan",
}

STYLE_INSTRUCT = {
    "": "",
    "happy": "语气开心愉快。",
    "angry": "语气愤怒生气。",
    "sad": "语气伤心低落。",
    "excited": "语气兴奋激动。",
    "serious": "语气严肃认真。",
}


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
        # Local bound directory check for speech tokenizer config.
        tok_cfg = os.path.join(args.model_dir, "speech_tokenizer", "config.json")
        if not os.path.isfile(tok_cfg):
            raise RuntimeError("bound speech_tokenizer/config.json missing in staged model dir")
        return model

    def make_convert(model, _args, _load_ms):
        def convert(payload):
            segs = payload.get("segments") or []
            dialect = payload.get("dialect")
            speaker = payload.get("speaker") or SPEAKER_MAP.get(dialect)
            if speaker != SPEAKER_MAP.get(dialect):
                raise ValueError(f"speaker {speaker} does not match dialect {dialect}")
            style = payload.get("style") or ""
            base_instruct = "用自然地道的方言口语说这句话。" + STYLE_INSTRUCT.get(style, "")
            source = payload.get("source_path")

            def synth_one(seg):
                text = (seg.get("text") or "").strip()
                wavs, sr = model.generate_custom_voice(
                    text=text,
                    speaker=speaker,
                    language="Chinese",
                    instruct=base_instruct,
                    non_streaming_mode=True,
                    max_new_tokens=1024,
                )
                return wavs[0], int(sr)

            return build_timeline(source, segs, synth_one)

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
