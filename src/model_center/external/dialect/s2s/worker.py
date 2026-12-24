"""Seed-VC V2 accent & style conversion worker (model-center bound assets only)."""
import argparse
import math
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
for p in (HERE, os.path.join(HERE, "vendor")):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import build_timeline, configure_local_home, parse_extra, run_worker_server, write_temp_wav  # noqa: E402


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
    extra = parse_extra(args.extra)
    for k in ("hubert", "whisper_tok", "astral", "campplus"):
        if k not in extra or not os.path.isdir(extra[k]):
            raise SystemExit(f"missing bound extra dir: {k}")

    import torch
    import yaml
    from omegaconf import DictConfig
    from hydra.utils import instantiate
    import soundfile as sf
    from scipy.signal import resample_poly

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

    import io

    class _InMemoryPreviewSegment:
        """Preview-only PCM container: avoids pydub spawning external ffmpeg for discarded mp3 previews."""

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
        wrapper.to(device)
        wrapper.eval()
        wrapper.setup_ar_caches(max_batch_size=1, max_seq_len=4096, dtype=dtype, device=device)
        return wrapper

    def make_convert(wrapper, _args, _load_ms):
        def convert(payload):
            source = payload.get("source_path")
            ref = payload.get("reference_path")
            segs = payload.get("segments") or []
            if not source or not os.path.isfile(source) or not ref or not os.path.isfile(ref):
                raise ValueError("source and reference audio files are required for dialect.s2s")
            if not segs:
                raise ValueError("segments required")

            y_ref, sr_ref = sf.read(ref, dtype="float32", always_2d=True)
            ref_mono = y_ref.mean(axis=1)[:sr_ref * 20]
            if sr_ref != 22050:
                g = math.gcd(sr_ref, 22050)
                ref_22k = resample_poly(ref_mono, 22050 // g, sr_ref // g)
            else:
                ref_22k = ref_mono

            tmpdir = tempfile.mkdtemp(prefix="s2s-ref-", dir=args.work_dir)
            ref_22k_path = os.path.join(tmpdir, "target_ref_22k.wav")
            write_temp_wav(ref_22k_path, ref_22k, 22050)

            y_all, sr_all = sf.read(source, dtype="float32", always_2d=True)
            src_mono = y_all.mean(axis=1)

            def synth_one(seg):
                s_ms, e_ms = int(seg["start_ms"]), int(seg["end_ms"])
                i0 = max(0, min(len(src_mono) - 1, int(round(s_ms * sr_all / 1000.0))))
                i1 = min(len(src_mono), max(i0 + 1, int(round(e_ms * sr_all / 1000.0))))
                seg_path = os.path.join(tmpdir, f"seg-{seg['id']}.wav")
                write_temp_wav(seg_path, src_mono[i0:i1], sr_all)
                gen = wrapper.convert_voice_with_streaming(
                    source_audio_path=seg_path,
                    target_audio_path=ref_22k_path,
                    diffusion_steps=25,
                    length_adjust=1.0,
                    intelligebility_cfg_rate=0.7,
                    similarity_cfg_rate=0.7,
                    top_p=0.9,
                    temperature=1.0,
                    repetition_penalty=1.0,
                    convert_style=True,
                    anonymization_only=False,
                    device=device,
                    dtype=dtype,
                    stream_output=True,
                )
                last_full = None
                for out in gen:
                    _, last_full = out
                if last_full is None:
                    raise RuntimeError(f"Seed-VC V2 produced no audio for segment {seg['id']}")
                sr_out, arr = last_full
                return arr, int(sr_out)

            return build_timeline(source, segs, synth_one)

        return convert

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
