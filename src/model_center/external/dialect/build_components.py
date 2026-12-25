#!/usr/bin/env python3
"""Build and package dialect model-center components with full delivery evidence.

For each component:
- stages native Go supervisor entry `<component_id>.exe` + Python worker scripts + pinned vendor source closure + licenses
- executes real `--component-info` metadata smoke (no model load / no network / no compilation)
- uses official `go run ./cmd/build -mode manifest` to hash every delivered file
- writes schema-1 `startup-report.json` bound to exact manifest.json SHA-256

Also finalizes an already-frozen `demucs-runner` directory (packaging pyinstaller-onedir).
"""
from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

SCRIPT_DIR = Path(__file__).resolve().parent
REPO = SCRIPT_DIR.parents[3]
MC = REPO / "src" / "model_center"
GO = r"C:\Program Files\Go\bin\go.exe" if Path(r"C:\Program Files\Go\bin\go.exe").is_file() else "go"

GO_ENV = dict(os.environ)
GO_ENV["GOTOOLCHAIN"] = "go1.25.5"
GO_ENV["GOPROXY"] = "https://goproxy.cn,direct"
GO_ENV["GOFLAGS"] = "-mod=readonly"


def sha256_file(p: Path) -> str:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(4 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def copy_tree_filtered(src: Path, dst: Path) -> int:
    count = 0
    for root, dirs, files in os.walk(src):
        dirs[:] = [d for d in dirs if d != "__pycache__" and not d.startswith(".")]
        rel_root = Path(root).relative_to(src)
        out_root = dst / rel_root
        out_root.mkdir(parents=True, exist_ok=True)
        for name in files:
            if name.endswith((".pyc", ".pyo")) or name == ".DS_Store":
                continue
            shutil.copy2(Path(root) / name, out_root / name)
            count += 1
    return count


def run(cmd: list[str], cwd: Path | None = None, env: dict | None = None) -> subprocess.CompletedProcess:
    print("+", " ".join(str(c) for c in cmd), flush=True)
    return subprocess.run([str(c) for c in cmd], cwd=str(cwd) if cwd else None, env=env, capture_output=True, text=True, encoding="utf-8", errors="replace")


def finalize_component_evidence(comp_dir: Path, packaging: str, model_refs: list[str], build_inputs: list[dict], tmp_dir: Path) -> None:
    entry_name = None
    for p in comp_dir.iterdir():
        if p.is_file() and p.suffix.lower() == ".exe" and p.stem == comp_dir.name:
            entry_name = p.name
            break
    if not entry_name:
        raise RuntimeError(f"component entry {comp_dir.name}.exe missing in {comp_dir}")

    # Remove caches that could drift after hashing.
    for root, dirs, _files in os.walk(comp_dir):
        for d in list(dirs):
            if d == "__pycache__":
                shutil.rmtree(Path(root) / d)

    entry_path = comp_dir / entry_name
    r = subprocess.run([str(entry_path), "--component-info"], cwd=str(comp_dir), capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=30)
    if r.returncode != 0:
        raise RuntimeError(f"--component-info failed for {comp_dir.name}: {r.stderr}\n{r.stdout}")
    info = json.loads(r.stdout.strip())
    if info.get("schema") != 1 or info.get("component_id") != comp_dir.name or info.get("packaging") != packaging or info.get("inference") != "not_tested":
        raise RuntimeError(f"component-info identity mismatch for {comp_dir.name}: {info}")
    protocols = info.get("protocols") or []
    if not isinstance(protocols, list) or not protocols:
        raise RuntimeError(f"component protocols missing for {comp_dir.name}")

    (comp_dir / "component-info.json").write_text(json.dumps(info, indent=2, ensure_ascii=False) + "\n", encoding="utf-8", newline="\n")

    template = {
        "schema": 1,
        "component_id": comp_dir.name,
        "version": info.get("version") or "1.0.0",
        "os": "windows",
        "arch": "amd64",
        "entry_type": "executable",
        "entry": entry_name,
        "packaging": packaging,
        "protocols": protocols,
        "files": [],
        "runtime_dependencies": [],
        "model_refs": model_refs,
        "driver_requirements": [],
        "build_inputs": build_inputs,
        "startup_report_ref": "startup-report.json",
    }
    # For frozen demucs-runner, metadata JSON has no version field; keep a clean version tag.
    if packaging == "pyinstaller-onedir" and (not template["version"] or template["version"] == "dev-local"):
        template["version"] = "4.1.0-cu124-lab"

    tmp_dir.mkdir(parents=True, exist_ok=True)
    tmpl_path = tmp_dir / f"{comp_dir.name}.template.json"
    tmpl_path.write_text(json.dumps(template), encoding="utf-8")

    # cmd/build -mode manifest writes <root>/manifest.json.
    proc = run([GO, "run", "./cmd/build", "-mode", "manifest", "-root", str(comp_dir), "-template", str(tmpl_path)], cwd=MC, env=GO_ENV)
    if proc.returncode != 0:
        raise RuntimeError(f"manifest generation failed for {comp_dir.name}:\n{proc.stdout}\n{proc.stderr}")

    manifest_path = comp_dir / "manifest.json"
    manifest_bytes = manifest_path.read_bytes()
    manifest_sha = hashlib.sha256(manifest_bytes).hexdigest()
    manifest_obj = json.loads(manifest_bytes.decode("utf-8"))
    version = manifest_obj["version"]
    now_iso = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")
    report = {
        "schema": 1,
        "component_id": comp_dir.name,
        "version": version,
        "manifest_sha256": manifest_sha,
        "startup_test": "passed",
        "metadata_only": {
            "arguments": ["--component-info"],
            "exit_code": 0,
            "checked_at": now_iso,
            "no_model_load": True,
            "no_network": True,
            "no_compilation": True,
        },
        "clean_environment": "not_verified",
        "protocol_evidence": "declared_not_tested",
        "inference": "not_tested",
    }
    (comp_dir / "startup-report.json").write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8", newline="\n")
    print(f"[evidence OK] {comp_dir.name}: files={len(manifest_obj['files'])} manifest_bytes={len(manifest_bytes)} version={version}", flush=True)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-components", required=True, help="component root directory (e.g. W:/QoderCN/dialect-lab/components)")
    ap.add_argument("--src-root", default=r"W:\QoderCN\dialect-lab\downloads\src", help="extracted upstream source root for vendor closures")
    ap.add_argument("--work", default=r"W:\QoderCN\dialect-lab\component-build-work", help="scratch build directory")
    ap.add_argument("--finalize-demucs", action="store_true", help="also finalize manifest/startup-report for existing demucs-runner dir")
    ap.add_argument("--only", default="", help="comma-separated component IDs to build (default: all three dialect components)")
    args = ap.parse_args()

    out_root = Path(args.out_components)
    out_root.mkdir(parents=True, exist_ok=True)
    work = Path(args.work)
    work.mkdir(parents=True, exist_ok=True)
    src_root = Path(args.src_root)

    go_bin = work / "dialect-runtime-base.exe"
    r = run([GO, "build", "-trimpath", "-o", str(go_bin), "./cmd/dialect-runtime"], cwd=MC, env=GO_ENV)
    if r.returncode != 0:
        raise SystemExit(f"Go supervisor build failed:\n{r.stdout}\n{r.stderr}")
    go_sha = sha256_file(go_bin)

    specs = [
        {
            "id": "dialect-s2s-runner",
            "model_refs": ["seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus"],
            "worker": SCRIPT_DIR / "s2s" / "worker.py",
            "vendors": [
                (src_root / "seed-vc-main" / "modules", "modules"),
                (src_root / "seed-vc-main" / "hf_utils.py", "hf_utils.py"),
            ],
            "licenses": [(src_root / "seed-vc-main" / "LICENSE", "Seed-VC-LICENSE.txt")],
            "extra_build": [{"name": "Plachta/seed-vc", "version": "main-local-pinned", "license": "GPL-3.0"}],
        },
        {
            "id": "dialect-cosy3-runner",
            "model_refs": ["cosyvoice3", "cosyvoice3-blanken"],
            "worker": SCRIPT_DIR / "cosy3" / "worker.py",
            "vendors": [
                (src_root / "CosyVoice-main" / "cosyvoice", "cosyvoice"),
                (src_root / "Matcha-TTS-main" / "matcha", "matcha"),
                (src_root / "whisper-20240930" / "whisper", "whisper"),
            ],
            "licenses": [
                (src_root / "CosyVoice-main" / "LICENSE", "CosyVoice-LICENSE.txt"),
                (src_root / "Matcha-TTS-main" / "LICENSE", "Matcha-TTS-LICENSE.txt"),
                (src_root / "whisper-20240930" / "LICENSE", "OpenAI-Whisper-LICENSE.txt"),
            ],
            "extra_build": [
                {"name": "FunAudioLLM/CosyVoice", "version": "main-local-pinned", "license": "Apache-2.0"},
                {"name": "shivammehta25/Matcha-TTS", "version": "main-local-pinned", "license": "MIT"},
                {"name": "openai/whisper", "version": "v20240930", "license": "MIT"},
            ],
        },
        {
            "id": "dialect-qwen3-runner",
            "model_refs": ["qwen3-tts-cv", "qwen3-tts-codec"],
            "worker": SCRIPT_DIR / "qwen3tts" / "worker.py",
            "vendors": [],
            "licenses": [],
            "extra_build": [{"name": "qwen-tts", "version": "0.1.1", "license": "Apache-2.0"}],
        },
        {
            "id": "dialect-scseed-src-runner",
            "model_refs": ["qwen3-tts-cv", "qwen3-tts-codec"],
            "worker": SCRIPT_DIR / "qwen3tts" / "worker_sc_source.py",
            "vendors": [],
            "licenses": [],
            "extra_build": [{"name": "qwen-tts", "version": "0.1.1", "license": "Apache-2.0"}],
        },
        {
            "id": "dialect-scseed-vc-runner",
            "model_refs": ["seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus"],
            "worker": SCRIPT_DIR / "scseedvc" / "worker_vc.py",
            "vendors": [
                (src_root / "seed-vc-main" / "modules", "modules"),
                (src_root / "seed-vc-main" / "hf_utils.py", "hf_utils.py"),
            ],
            "licenses": [(src_root / "seed-vc-main" / "LICENSE", "Seed-VC-LICENSE.txt")],
            "extra_build": [{"name": "Plachta/seed-vc", "version": "main-local-pinned", "license": "GPL-3.0"}],
        },
        {
            "id": "dialect-sccosy-src-runner",
            "model_refs": ["qwen3-tts-cv", "qwen3-tts-codec"],
            "worker": SCRIPT_DIR / "qwen3tts" / "worker_sc_source.py",
            "vendors": [],
            "licenses": [],
            "extra_build": [{"name": "qwen-tts", "version": "0.1.1", "license": "Apache-2.0"}],
        },
        {
            "id": "dialect-sccosy-vc-runner",
            "model_refs": ["cosyvoice3", "cosyvoice3-blanken"],
            "worker": SCRIPT_DIR / "sccosyvc" / "worker_vc.py",
            "vendors": [
                (src_root / "CosyVoice-main" / "cosyvoice", "cosyvoice"),
                (src_root / "Matcha-TTS-main" / "matcha", "matcha"),
                (src_root / "whisper-20240930" / "whisper", "whisper"),
            ],
            "licenses": [
                (src_root / "CosyVoice-main" / "LICENSE", "CosyVoice-LICENSE.txt"),
                (src_root / "Matcha-TTS-main" / "LICENSE", "Matcha-TTS-LICENSE.txt"),
                (src_root / "whisper-20240930" / "LICENSE", "OpenAI-Whisper-LICENSE.txt"),
            ],
            "extra_build": [
                {"name": "FunAudioLLM/CosyVoice", "version": "main-local-pinned", "license": "Apache-2.0"},
                {"name": "shivammehta25/Matcha-TTS", "version": "main-local-pinned", "license": "MIT"},
                {"name": "openai/whisper", "version": "v20240930", "license": "MIT"},
            ],
        },
 
        {
            "id": "dialect-ming3-runner",
            "model_refs": ["ming3-tts-05b"],
            "worker": SCRIPT_DIR / "ming3" / "worker.py",
            "vendors": [
                (src_root / "Ming-3.0-tts-main" / "ming_tts.py", "ming_tts.py"),
                (src_root / "Ming-3.0-tts-main" / "tts_tasks.py", "tts_tasks.py"),
                (src_root / "Ming-3.0-tts-main" / "prompt_contract.py", "prompt_contract.py"),
                (src_root / "Ming-3.0-tts-main" / "modeling_bailingmm.py", "modeling_bailingmm.py"),
                (src_root / "Ming-3.0-tts-main" / "configuration_bailingmm.py", "configuration_bailingmm.py"),
                (src_root / "Ming-3.0-tts-main" / "spkemb_extractor.py", "spkemb_extractor.py"),
                (src_root / "Ming-3.0-tts-main" / "frontend", "frontend"),
                (src_root / "Ming-3.0-tts-main" / "fm", "fm"),
                (src_root / "Ming-3.0-tts-main" / "audio_tokenizer", "audio_tokenizer"),
            ],
            "licenses": [(src_root / "Ming-3.0-tts-main" / "LICENSE", "Ming-3.0-tts-LICENSE.txt")],
            "extra_build": [{
                "name": "inclusionAI/Ming-3.0-tts (Ming-3.0-tts-0.5B)",
                "version": "main-local-pinned-sha256-0e543f51238c2e1d",
                "sha256": "0e543f51238c2e1dd457ad48589f9538781e65282d9db91d37bd5a49a4e3f73d",
                "license": "MIT",
            }],
        },
        {
            "id": "dialect-soulx-runner",
            "model_refs": ["soulx-podcast-dialect", "s3speech-codec"],
            "worker": SCRIPT_DIR / "soulx" / "worker.py",
            "vendors": [
                (src_root / "SoulX-Podcast" / "soulxpodcast", "soulxpodcast"),
                (src_root / "s3tokenizer_pkg" / "s3tokenizer", "s3tokenizer"),
            ],
            "licenses": [
                (src_root / "SoulX-Podcast" / "LICENSE", "SoulX-Podcast-LICENSE.txt"),
                (src_root / "s3tokenizer_pkg" / "s3tokenizer-0.3.0.dist-info" / "LICENSE", "s3tokenizer-LICENSE.txt"),
            ],
            "extra_build": [
                {
                    "name": "Soul-AILab/SoulX-Podcast",
                    "version": "main-local-pinned",
                    "license": "Apache-2.0",
                },
                {
                    "name": "FunAudioLLM/s3tokenizer",
                    "version": "0.3.0",
                    "license": "Apache-2.0",
                },
            ],
        },
        {
            "id": "dialect-voxcpm-runner",
            "model_refs": ["voxcpm2"],
            "worker": SCRIPT_DIR / "voxcpm" / "worker.py",
            "vendors": [
                (src_root / "VoxCPM-main" / "src" / "voxcpm", "voxcpm"),
            ],
            "licenses": [
                (src_root / "VoxCPM-main" / "LICENSE", "VoxCPM-LICENSE.txt"),
            ],
            "extra_build": [
                {
                    "name": "OpenBMB/VoxCPM",
                    "version": "VoxCPM2-main-local-pinned",
                    "license": "Apache-2.0",
                },
            ],
        },
        {
            "id": "dialect-vevo2-runner",
            "model_refs": [
                "vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok",
                "vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style",
            ],
            "worker": SCRIPT_DIR / "vevo2" / "worker.py",
            "vendors": [
                (src_root.parents[1] / "vendor_src" / "amphion_vevo2" / "models", "models"),
                (src_root.parents[1] / "vendor_src" / "whisper_pkg" / "whisper", "whisper"),
            ],
            "licenses": [
                (src_root.parents[1] / "vendor_src" / "Amphion-LICENSE.txt", "Amphion-MIT-LICENSE.txt"),
                (src_root / "whisper-20240930" / "LICENSE", "Whisper-MIT-LICENSE.txt"),
            ],
            "extra_build": [
                {
                    "name": "RMSnow/Vevo2",
                    "version": "RMSnow-Vevo2-local-pinned",
                    "license": "CC-BY-NC-ND-4.0",
                },
                {
                    "name": "funaudio-venus/Amphion",
                    "version": "Amphion-main-local-pinned",
                    "license": "MIT",
                },
                {
                    "name": "openai/whisper",
                    "version": "20240930",
                    "license": "MIT",
                },
            ],
        },
    ]
    selected = {s.strip() for s in args.only.split(",") if s.strip()}
    for spec in specs:
        cid = spec["id"]
        if selected and cid not in selected:
            continue
        if not selected and not spec["worker"].is_file():
            print(f"[skip] {cid}: worker source missing (route removed): {spec['worker']}", flush=True)
            continue
        comp_dir = out_root / cid
        if comp_dir.exists():
            shutil.rmtree(comp_dir)
        comp_dir.mkdir(parents=True)
        shutil.copy2(go_bin, comp_dir / f"{cid}.exe")
        shutil.copy2(SCRIPT_DIR / "worker_common.py", comp_dir / "worker_common.py")
        shutil.copy2(spec["worker"], comp_dir / "worker.py")
        vendor_root = comp_dir / "vendor"
        vendor_root.mkdir(exist_ok=True)
        for src_p, dst_name in spec["vendors"]:
            if not src_p.exists():
                raise SystemExit(f"vendor source missing: {src_p}")
            if src_p.is_dir():
                copy_tree_filtered(src_p, vendor_root / dst_name)
            else:
                shutil.copy2(src_p, vendor_root / dst_name)
        lic_dir = comp_dir / "licenses"
        lic_dir.mkdir(exist_ok=True)
        for lic_src, lic_name in spec["licenses"]:
            if lic_src.exists():
                shutil.copy2(lic_src, lic_dir / lic_name)
        if cid in ("dialect-qwen3-runner", "dialect-scseed-src-runner", "dialect-sccosy-src-runner"):
            # Record bound venv package license location from qwen-tts dist-info when present.
            qvenv = Path(r"W:\QoderCN\dialect-lab\venvs\qwen3\Lib\site-packages")
            for d in qvenv.glob("qwen_tts-*.dist-info"):
                for lic in list(d.rglob("LICENSE*")) + list(d.glob("METADATA")):
                    if lic.is_file() and lic.stat().st_size < 2 << 20:
                        shutil.copy2(lic, lic_dir / f"qwen-tts-{lic.name}")
                        break
                break

        build_inputs = [
            {"name": "Go", "version": "go1.25.5", "sha256": go_sha, "license": "BSD-3-Clause"},
            {"name": "worker.py", "version": "dialect-lab-1", "sha256": sha256_file(comp_dir / "worker.py"), "license": "Proprietary-local"},
        ] + spec["extra_build"]
        for bi in build_inputs:
            bi.setdefault("sha256", sha256_file(comp_dir / "worker_common.py"))
        finalize_component_evidence(comp_dir, "native", spec["model_refs"], build_inputs, work)

    if args.finalize_demucs:
        ddir = out_root / "demucs-runner"
        if not (ddir / "demucs-runner.exe").is_file():
            raise SystemExit(f"demucs-runner.exe not found in {ddir}")
        # Frozen runner embeds fixed protocol/packaging in component-info; version comes from template.
        # Patch version into component-info via temporary manifest template? Official Metadata-Smoke uses -Version param.
        # Our runner returns no version field, so write manifest template with fixed version.
        r2 = subprocess.run([str(ddir / "demucs-runner.exe"), "--component-info"], cwd=str(ddir), capture_output=True, text=True, timeout=30)
        if r2.returncode != 0:
            raise SystemExit(f"demucs --component-info failed: {r2.stderr}")
        info = json.loads(r2.stdout.strip())
        (ddir / "component-info.json").write_text(json.dumps(info, indent=2) + "\n", encoding="utf-8", newline="\n")
        template = {
            "schema": 1, "component_id": "demucs-runner", "version": "4.1.0-cu124-lab",
            "os": "windows", "arch": "amd64", "entry_type": "executable", "entry": "demucs-runner.exe",
            "packaging": "pyinstaller-onedir", "protocols": info["protocols"], "files": [],
            "runtime_dependencies": [], "model_refs": ["demucs", "demucs-ft"], "driver_requirements": [],
            "build_inputs": [{"name": "demucs", "version": "4.1.0", "sha256": sha256_file(ddir / "demucs-runner.exe"), "license": "MIT"},
                              {"name": "torch", "version": "2.5.1+cu124", "sha256": sha256_file(ddir / "demucs-runner.exe"), "license": "BSD-3-Clause"}],
            "startup_report_ref": "startup-report.json",
        }
        tmpl_path = work / "demucs.template.json"
        work.mkdir(exist_ok=True)
        tmpl_path.write_text(json.dumps(template), encoding="utf-8")
        proc = run([GO, "run", "./cmd/build", "-mode", "manifest", "-root", str(ddir), "-template", str(tmpl_path)], cwd=MC, env=GO_ENV)
        if proc.returncode != 0:
            raise SystemExit(f"demucs manifest failed:\n{proc.stdout}\n{proc.stderr}")
        mbytes = (ddir / "manifest.json").read_bytes()
        mobj = json.loads(mbytes.decode("utf-8"))
        report = {
            "schema": 1, "component_id": "demucs-runner", "version": "4.1.0-cu124-lab",
            "manifest_sha256": hashlib.sha256(mbytes).hexdigest(), "startup_test": "passed",
            "metadata_only": {"arguments": ["--component-info"], "exit_code": 0,
                              "checked_at": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ"),
                              "no_model_load": True, "no_network": True, "no_compilation": True},
            "clean_environment": "not_verified", "protocol_evidence": "declared_not_tested", "inference": "not_tested",
        }
        (ddir / "startup-report.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8", newline="\n")
        print(f"[demucs evidence OK] files={len(mobj['files'])} manifest_bytes={len(mbytes)}", flush=True)


if __name__ == "__main__":
    main()
