#!/usr/bin/env python3
"""Verify dialect route removal in an isolated scratch copy (never mutates real repo).

Checks:
1) Sequential partial removals (s2s -> cosy3 -> qwen3tts) in a scratch copy:
   - surviving code compiles in model_center and engine
   - affected model-center unit tests pass
   - removed model/component/scene IDs are gone while survivors remain
2) After last route removal (core auto-removed), all pre-existing Go files match
   `git show HEAD:<path>` byte-for-byte and no dialect files remain.
3) Disk cleanup scope on a synthetic lab directory under W:/QoderCN: only target
   route's component/model/venv/manifest entries are removed; other routes survive.
"""
from __future__ import annotations

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

SCRIPT_DIR = Path(__file__).resolve().parent
REPO = SCRIPT_DIR.parents[3]
PY = sys.executable
GO = r"C:\Program Files\Go\bin\go.exe" if Path(r"C:\Program Files\Go\bin\go.exe").is_file() else "go"

GO_ENV = dict(os.environ)
GO_ENV["GOTOOLCHAIN"] = "go1.25.5"
GO_ENV["GOPROXY"] = "https://goproxy.cn,direct"
GO_ENV["GOFLAGS"] = "-mod=readonly"
GO_ENV.pop("HTTP_PROXY", None)
GO_ENV.pop("HTTPS_PROXY", None)


def run(args, cwd=None, env=None):
    r = subprocess.run([str(a) for a in args], cwd=str(cwd) if cwd else None, env=env or GO_ENV, capture_output=True, text=True, encoding="utf-8", errors="replace")
    return r.returncode, r.stdout + r.stderr


def copy_module_tree(dst_root: Path):
    for mod_rel in ("src/model_center", "src/engine"):
        src_base = (REPO / mod_rel).resolve()
        dst = dst_root / mod_rel

        def ignore_cb(directory, names, _base=src_base):
            cur = Path(directory).resolve()
            out = {n for n in names if n in ("__pycache__", ".git")}
            if cur == _base:
                out.update(n for n in names if n in ("build", "bin"))
            return list(out)

        shutil.copytree(REPO / mod_rel, dst, ignore=ignore_cb)


def assert_go_files_equal_head(repo_dir: Path, label: str) -> int:
    # Enumerate all currently tracked .go files in repo's Go modules and compare blob bytes at HEAD.
    rc, out = run(["git", "ls-files", "*.go"], cwd=repo_dir, env=os.environ)
    if rc != 0:
        raise RuntimeError(f"git ls-files failed: {out}")
    tracked = [line.strip() for line in out.splitlines() if line.strip()]
    checked = 0
    for rel in tracked:
        p = repo_dir / rel
        if not p.is_file():
            continue  # deleted file checked separately below
        head_blob = subprocess.run(["git", "show", f"HEAD:{rel}"], cwd=REPO, capture_output=True)
        if head_blob.returncode == 0 and p.read_bytes() != head_blob.stdout:
            raise AssertionError(f"{label}: pre-existing file differs from HEAD after removal: {rel}")
        checked += 1
    return checked


def assert_no_leftover_go_files(repo_dir: Path):
    leftovers = []
    for base in (repo_dir / "src/model_center", repo_dir / "src/engine/modelclient", repo_dir / "src/engine/internal", repo_dir / "src/engine/cmd"):
        if not base.is_dir():
            continue
        for p in base.rglob("*dialect*"):
            if p.is_file():
                leftovers.append(str(p.relative_to(repo_dir)))
    # models/vsr or unrelated names containing dialect? None exist at base HEAD. Verify against HEAD ls-files:
    rc, out = run(["git", "ls-files"], cwd=REPO, env=os.environ)
    head_files = set(out.splitlines())
    new_leftovers = [f for f in leftovers if f.replace("\\", "/") not in head_files]
    if new_leftovers:
        raise AssertionError(f"dialect files left behind after full removal: {new_leftovers}")


def assert_route_presence(repo_dir: Path, must_have_models=(), must_not_have_models=(), must_have_scenes=(), must_not_have_scenes=()):
    # Run a tiny Go program inside model_center module to print catalog model IDs and scene IDs via tests?
    # Simpler: run targeted `go test` plus static check on catalog_test via a tiny `go run` helper in cmd package.
    cat_dir = repo_dir / "src/model_center"
    probe = cat_dir / "dialect_presence_probe_test.go"
    probe.write_text(
        "package main\n"
        "import (\"testing\"; \"github.com/aura-bootstrap/apexgod_model_center/internal/integration\")\n"
        f"func TestDialectPresenceProbe(t *testing.T) {{\n"
        "  ids := map[string]bool{}; for _, m := range catalog() { ids[m.ID] = true }\n"
        "  scenes := map[string]bool{}; for _, s := range integration.RuntimeScenes() { scenes[s.ID] = true }\n"
        f"  for _, m := range {json.dumps(list(must_have_models))} {{ if !ids[m] {{ t.Errorf('missing model %s', m) }} }}\n"
        f"  for _, m := range {json.dumps(list(must_not_have_models))} {{ if ids[m] {{ t.Errorf('leftover model %s', m) }} }}\n"
        f"  for _, s := range {json.dumps(list(must_have_scenes))} {{ if !scenes[s] {{ t.Errorf('missing scene %s', s) }} }}\n"
        f"  for _, s := range {json.dumps(list(must_not_have_scenes))} {{ if scenes[s] {{ t.Errorf('leftover scene %s', s) }} }}\n"
        "}\n",
        encoding="utf-8",
        newline="\n",
    )
    try:
        rc, out = run([GO, "test", "-count=1", "-run", "TestDialectPresenceProbe", "."], cwd=cat_dir / "cmd" / "apexgod-model-center")
        if rc != 0:
            raise AssertionError(f"presence probe failed: {out[-3000:]}")
    finally:
        if probe.exists():
            probe.unlink()


def main():
    scratch_base = Path(rf"W:\QoderCN\dialect-removal-verify-{int(time.time())}")
    if scratch_base.exists():
        shutil.rmtree(scratch_base)
    results = {"scratch": str(scratch_base), "steps": []}
    try:
        # ---- Part A: sequential partial code removal ----
        code_root = scratch_base / "code"
        copy_module_tree(code_root)
        (code_root / "src/model_center/external/dialect/dialect_experiment_ledger.json").write_text(
            (SCRIPT_DIR / "dialect_experiment_ledger.json").read_text(encoding="utf-8"), encoding="utf-8")

        sys.path.insert(0, str(SCRIPT_DIR))
        import patchset

        for step_idx, rk in enumerate(["s2s", "cosy3", "qwen3tts"]):
            patchset_py = code_root / "src/model_center/external/dialect/patchset.py"
            rc, out = run([PY, str(patchset_py), "remove", "--routes", rk, "--reason", f"自动验证模拟淘汰 {rk}"], env=dict(os.environ, PYTHONIOENCODING="utf-8"))
            if rc != 0:
                raise AssertionError(f"patchset remove {rk} failed:\n{out[-4000:]}")
            results["steps"].append({"removed": rk, "patchset_log_tail": out[-500:]})

            # Build model_center and engine packages
            rc, out = run([GO, "build", "./..."], cwd=code_root / "src/model_center")
            if rc != 0:
                raise AssertionError(f"go build model_center after removing {rk} failed:\n{out[-4000:]}")
            rc, out = run([GO, "build", "./modelclient/..."], cwd=code_root / "src/engine")
            if rc != 0:
                raise AssertionError(f"go build engine modelclient after removing {rk} failed:\n{out[-4000:]}")

            # Unit tests on affected model_center packages
            rc, out = run([GO, "test", "-count=1", "./internal/runtimejobs", "./internal/integration", "./internal/components", "./cmd/apexgod-model-center"], cwd=code_root / "src/model_center")
            if rc != 0:
                raise AssertionError(f"go test after removing {rk} failed:\n{out[-5000:]}")

            surviving_models = []
            removed_models = []
            surviving_scenes = []
            removed_scenes = []
            for k2, meta in patchset.ROUTES.items():
                if k2 in ("s2s", "cosy3", "qwen3tts") and ["s2s", "cosy3", "qwen3tts"].index(k2) < step_idx + 1:
                    removed_models += meta["models"]
                    removed_scenes += meta["scenes"]
                else:
                    surviving_models += meta["models"]
                    surviving_scenes += meta["scenes"]
            assert_route_presence(
                code_root,
                must_have_models=surviving_models, must_not_have_models=removed_models,
                must_have_scenes=surviving_scenes, must_not_have_scenes=removed_scenes,
            )
            results["steps"][-1]["build_and_tests"] = "PASS"

            if step_idx < 2:
                # Surviving engine dialect code should still compile too (incl dialect-cli)
                rc, out = run([GO, "build", "./internal/dialect/...", "./cmd/dialect-cli"], cwd=code_root / "src/engine")
                if rc != 0:
                    raise AssertionError(f"engine dialect compile failed after partial removal {rk}:\n{out[-4000:]}")

        # All routes removed: check HEAD byte equality for pre-existing files & no leftover dialect files.
        rc, out = run(["git", "ls-files", "src/model_center/*.go", "src/engine/*.go"], cwd=REPO, env=os.environ)
        if rc != 0:
            raise AssertionError(f"git ls-files failed: {out}")
        head_go = {line.strip().replace("\\", "/") for line in out.splitlines() if line.strip()}
        actual_go = set()
        for base_rel in ("src/model_center", "src/engine"):
            for p in (code_root / base_rel).rglob("*.go"):
                rel = str(p.relative_to(code_root)).replace("\\", "/")
                actual_go.add(rel)
        if actual_go != head_go:
            extra = sorted(actual_go - head_go)
            missing = sorted(head_go - actual_go)
            raise AssertionError(f".go file set mismatch after full removal: extra={extra[:20]} missing={missing[:20]}")
        touched_preexisting = sorted({it["file"] for it in patchset.HOOKS})
        check_set = sorted(set(actual_go) | set(touched_preexisting))
        checked = 0
        for rel in check_set:
            p = code_root / rel
            want = subprocess.run(["git", "rev-parse", f"HEAD:{rel}"], cwd=REPO, capture_output=True, text=True).stdout.strip()
            got = subprocess.run(["git", "hash-object", f"--path={rel}", str(p)], cwd=REPO, capture_output=True, text=True).stdout.strip()
            if want != got:
                raise AssertionError(f"file content (git clean blob id) differs from HEAD after full removal: {rel} want={want} got={got}")
            checked += 1
        results["touched_preexisting_files_checked"] = len(touched_preexisting)
        for d in ("src/engine/internal/dialect", "src/engine/cmd/dialect-cli", "src/model_center/cmd/dialect-runtime"):
            if (code_root / d).exists():
                raise AssertionError(f"directory still exists after full removal: {d}")
        results["full_removal_byte_identical_go_files_checked"] = checked
        results["code_removal"] = "PASS"

        # ---- Part B: disk cleanup scope on synthetic lab ----
        sim_lab = Path(rf"W:\QoderCN\dialect-remove-sim-{int(time.time())}")
        sim_lab.mkdir(parents=True, exist_ok=True)
        try:
            (sim_lab / ".dialect-lab-root").write_text("sim\n")
            for key, meta in patchset.ROUTES.items():
                for cid in meta["component_dirs"]:
                    (sim_lab / "components" / cid).mkdir(parents=True, exist_ok=True)
                    (sim_lab / "components" / cid / "dummy.txt").write_text("x")
                for mdir in meta["model_dirs"]:
                    (sim_lab / "assets/models" / mdir).mkdir(parents=True, exist_ok=True)
                    (sim_lab / "assets/models" / mdir / "dummy.bin").write_bytes(b"0" * 8)
            venv_s2s = sim_lab / "venvs" / "s2s"
            venv_cosy = sim_lab / "venvs" / "cosy3"
            venv_qwen3 = sim_lab / "venvs" / "qwen3"
            venv_s2s.mkdir(parents=True)
            venv_cosy.mkdir(parents=True)
            venv_qwen3.mkdir(parents=True)
            entries = [
                {"role": "weight", "model_id": "seed-vc-v2", "path": str(sim_lab / "assets/models/seed-vc-v2"), "bytes": 8},
                {"role": "weight", "model_id": "cosyvoice3", "path": str(sim_lab / "assets/models/cosyvoice3"), "bytes": 8},
                {"role": "weight", "model_id": "demucs", "path": str(sim_lab / "assets/models/demucs-existing"), "bytes": 8},
            ]
            (sim_lab / "state/model-center/execution-bindings").mkdir(parents=True)
            (sim_lab / "state/assets_manifest.json").write_text(json.dumps({"schema": 1, "root": str(sim_lab / "assets"), "entries": entries}, ensure_ascii=False), encoding="utf-8")
            (sim_lab / "state/model-center/execution-bindings/bindings.json").write_text("{}", encoding="utf-8")

            rc, out = run([PY, str(SCRIPT_DIR / "remove_dialect_routes.py"), "--routes", "s2s", "--disk-only", "--lab-root", str(sim_lab)], env=dict(os.environ, PYTHONIOENCODING="utf-8"))
            if rc != 0:
                raise AssertionError(f"disk-only removal failed:\n{out[-3000:]}")
            assert not (sim_lab / "components/dialect-s2s-runner").exists()
            assert not (sim_lab / "assets/models/seed-vc-v2").exists()
            assert not venv_s2s.exists()
            assert (sim_lab / "components/dialect-cosy3-runner").exists()
            assert (sim_lab / "assets/models/cosyvoice3").exists()
            assert venv_cosy.exists()
            assert venv_qwen3.exists()
            m2 = json.loads((sim_lab / "state/assets_manifest.json").read_text(encoding="utf-8"))
            mids = {e["model_id"] for e in m2["entries"]}
            assert "seed-vc-v2" not in mids and "cosyvoice3" in mids and "demucs" in mids
            results["disk_cleanup"] = "PASS"
        finally:
            shutil.rmtree(sim_lab, ignore_errors=True)

        # Save verification evidence next to ledger before cleaning scratch code dir.
        out_path = SCRIPT_DIR / "dialect_removal_verification.json"
        results["passed_at"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        out_path.write_text(json.dumps(results, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")
        print("REMOVAL VERIFICATION ALL PASS ->", out_path)
        print(json.dumps({k: v for k, v in results.items() if k != "steps"}, ensure_ascii=False, indent=2))
    finally:
        shutil.rmtree(scratch_base, ignore_errors=True)


if __name__ == "__main__":
    main()
