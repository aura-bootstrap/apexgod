# -*- coding: utf-8 -*-
"""Seed-VC 零样本音色转换包装:引擎 sidecar 契约脚本。
用法: python run_seedvc.py --source SRC.wav --target REF.wav --out OUT.wav [--pitch SEMITONES]
Seed-VC 仓库位置: 环境变量 SEEDVC_DIR,缺省取本脚本旁 seed-vc/ 目录。
权重缓存固定在仓库目录 ./checkpoints(inference.py 内部 cwd 相对),故 cwd 必须切到仓库根。
"""
import argparse
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--source", required=True)
    ap.add_argument("--target", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--pitch", type=float, default=0)
    ap.add_argument("--steps", type=int, default=25)
    a = ap.parse_args()

    repo = Path(os.environ.get("SEEDVC_DIR", Path(__file__).resolve().parent / "seed-vc"))
    inference = repo / "inference.py"
    if not inference.exists():
        sys.stderr.write(f"seed-vc 仓库不存在: {repo}\n")
        return 1

    out = Path(a.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=str(out.parent)) as tmp:
        cmd = [
            sys.executable, str(inference),
            "--source", str(Path(a.source).resolve()),
            "--target", str(Path(a.target).resolve()),
            "--output", tmp,
            "--diffusion-steps", str(a.steps),
            "--length-adjust", "1.0",
            "--inference-cfg-rate", "0.7",
            "--f0-condition", "False",
            "--auto-f0-adjust", "False",
            "--semi-tone-shift", str(int(a.pitch)),
            "--fp16", "True",
        ]
        env = dict(os.environ)
        env.setdefault("HF_ENDPOINT", "https://hf-mirror.com")
        proc = subprocess.run(cmd, cwd=str(repo), env=env,
                              capture_output=True, text=True, encoding="utf-8", errors="replace")
        if proc.returncode != 0:
            sys.stderr.write(proc.stdout[-2000:] + proc.stderr[-2000:])
            return proc.returncode
        produced = list(Path(tmp).glob("vc_*.wav"))
        if not produced:
            sys.stderr.write(f"seed-vc 无产物: {proc.stdout[-1000:]}\n")
            return 1
        shutil.move(str(produced[0]), str(out))
    print(f"OK {out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
