# -*- coding: utf-8 -*-
"""Demucs 分离包装:引擎 sidecar 契约脚本。
用法: python run_demucs.py --model htdemucs --device auto|cuda|cpu --in IN.wav --outdir DIR
产物归一化为 DIR/vocals.wav 与 DIR/accompaniment.wav(屏蔽 demucs 内部目录布局)。
"""
import argparse
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", default="htdemucs")
    ap.add_argument("--device", default="cpu")
    ap.add_argument("--in", dest="src", required=True)
    ap.add_argument("--outdir", required=True)
    a = ap.parse_args()

    outdir = Path(a.outdir)
    outdir.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=str(outdir)) as tmp:
        cmd = [
            sys.executable, "-m", "demucs",
            "--two-stems", "vocals",
            "-n", a.model,
            "--device", a.device,
            "-o", tmp,
            a.src,
        ]
        proc = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace")
        if proc.returncode != 0:
            sys.stderr.write(proc.stdout[-2000:] + proc.stderr[-2000:])
            return proc.returncode
        stem_dir = Path(tmp) / a.model / Path(a.src).stem
        vocals = stem_dir / "vocals.wav"
        accomp = stem_dir / "no_vocals.wav"
        if not vocals.exists() or not accomp.exists():
            sys.stderr.write(f"demucs 产物缺失: {stem_dir}\n")
            return 1
        shutil.move(str(vocals), str(outdir / "vocals.wav"))
        shutil.move(str(accomp), str(outdir / "accompaniment.wav"))
    print(f"OK {outdir}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
