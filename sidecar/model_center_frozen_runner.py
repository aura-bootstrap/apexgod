"""Explicit PyInstaller entry, separate from the existing consumer wrappers.

Build two onedir products with a fixed --runner-* name. No EXE is ever treated
as a Python interpreter, and --component-info imports no inference packages.
"""
import argparse
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile


def component_id():
    name = Path(sys.executable if getattr(sys, "frozen", False) else sys.argv[0]).stem
    if name == "demucs-runner":
        return name
    if name == "seedvc-runner":
        return name
    # Source-mode tests must opt into a fixed identifier, never a module path.
    return None


def offline():
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"
    os.environ["HF_DATASETS_OFFLINE"] = "1"
    # Third-party helpers must fail closed rather than fetching missing weights.
    import socket

    def denied(*_args, **_kwargs):
        raise RuntimeError("组件离线运行：缺少输入时禁止下载模型或工具")

    socket.socket.connect = denied
    socket.socket.connect_ex = denied
    socket.create_connection = denied


def demucs(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", choices=("htdemucs", "htdemucs_ft"), default="htdemucs")
    ap.add_argument("--device", default="cpu")
    ap.add_argument("--in", dest="src", required=True)
    ap.add_argument("--outdir", required=True)
    a = ap.parse_args(argv)
    offline()
    from demucs.separate import main
    out = Path(a.outdir).resolve()
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=out) as tmp:
        main(["--two-stems", "vocals", "-n", a.model, "--device", a.device,
              "-o", tmp, str(Path(a.src).resolve())])
        stems = Path(tmp) / a.model / Path(a.src).stem
        for src, dst in (("vocals.wav", "vocals.wav"), ("no_vocals.wav", "accompaniment.wav")):
            if not (stems / src).is_file():
                raise RuntimeError("demucs 产物缺失: " + src)
            shutil.move(str(stems / src), str(out / dst))
    print("OK", out)
    return 0


def seedvc(argv):
    ap = argparse.ArgumentParser()
    ap.add_argument("--source", required=True)
    ap.add_argument("--target", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--pitch", type=float, default=0)
    ap.add_argument("--steps", type=int, default=25)
    a = ap.parse_args(argv)
    source, target, out = Path(a.source).resolve(), Path(a.target).resolve(), Path(a.out).resolve()
    offline()
    # PyInstaller imports this fixed module at build time; no bare script or -m.
    # Build collection places modules, configs and local checkpoints in seedvc.
    import seedvc_inference
    resources = Path(getattr(sys, "_MEIPASS", Path(__file__).parent)) / "seedvc"
    if not resources.is_dir():
        raise RuntimeError("Seed-VC 冻结资源缺失，待构建")
    out.parent.mkdir(parents=True, exist_ok=True)
    previous = Path.cwd()
    try:
        os.chdir(resources)
        with tempfile.TemporaryDirectory(dir=out.parent) as tmp:
            args = argparse.Namespace(source=str(source), target=str(target), output=tmp,
                diffusion_steps=a.steps, length_adjust=1.0, inference_cfg_rate=0.7,
                f0_condition=False, auto_f0_adjust=False, semi_tone_shift=int(a.pitch), fp16=True,
                checkpoint=None, config=None)
            seedvc_inference.main(args)
            produced = sorted(Path(tmp).glob("vc_*.wav"))
            if len(produced) != 1:
                raise RuntimeError("Seed-VC WAV 产物缺失或不唯一")
            shutil.move(str(produced[0]), str(out))
    finally:
        os.chdir(previous)
    print("OK", out)
    return 0


def main(argv=None, fixed_id=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    identity = fixed_id or component_id()
    if identity not in ("demucs-runner", "seedvc-runner"):
        raise RuntimeError("仅支持构建期固定的组件入口")
    if argv == ["--component-info"]:
        print(json.dumps({"schema": 1, "component_id": identity,
            "packaging": "pyinstaller-onedir", "protocols": [], "inference": "not_tested"}))
        return 0
    return demucs(argv) if identity == "demucs-runner" else seedvc(argv)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception as exc:
        print(str(exc), file=sys.stderr)
        sys.exit(1)
