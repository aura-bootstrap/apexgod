#!/usr/bin/env python3
"""Remove rejected dialect routes from model center (code) and optional lab assets.

Default behavior removes BOTH:
1) Source registrations and dedicated code for selected routes (via patchset.py),
   recording removal history in dialect_experiment_ledger.json; core dialect files
   and hooks are also removed automatically when the last route is removed.
2) Lab runtime artifacts (components, model weights, per-route venvs, manifest weight
   entries and execution bindings) inside an explicitly allowed isolated lab root.

Safety guards for disk cleanup:
- Lab root must be under W:\\QoderCN\\ and contain a `.dialect-lab-root` marker file.
- Never touches C:\\Users, C:\\Program Files, C:\\isolated, or repository source assets.
- Every deleted directory is verified to be a direct non-symlink child of its expected
  parent inside lab root, and venv_dirs must resolve inside lab root.
- Stops only processes whose executable/script belongs to that lab root before file deletion.

Usage:
  python remove_dialect_routes.py --routes s2s --reason "S2S 效果不达标" --lab-root W:/QoderCN/dialect-lab
  python remove_dialect_routes.py --routes all --reason "整体淘汰" --code-only
  python remove_dialect_routes.py --routes s2s --disk-only --lab-root W:/QoderCN/dialect-sim
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

SCRIPT_DIR = Path(__file__).resolve().parent
REPO = SCRIPT_DIR.parents[3]
sys.path.insert(0, str(SCRIPT_DIR))
import patchset  # noqa: E402

LAB_ROOT_MARK = ".dialect-lab-root"
ALLOWED_LAB_PARENT = Path(r"W:\QoderCN").resolve()
FORBIDDEN_PREFIXES = [
    Path(r"C:\Users").resolve(),
    Path(r"C:\Program Files").resolve(),
    Path(r"C:\Program Files (x86)").resolve(),
    Path(r"C:\Windows").resolve(),
    Path(r"C:\isolated").resolve(),
]


def _is_within(child: Path, parent: Path) -> bool:
    try:
        child.resolve().relative_to(parent.resolve())
        return True
    except ValueError:
        return False


def _is_reparse_point(p: Path) -> bool:
    if p.is_symlink():
        return True
    try:
        attrs = p.lstat().st_file_attributes
        return bool(attrs & 0x400)  # FILE_ATTRIBUTE_REPARSE_POINT
    except Exception:
        return False


def validate_lab_root(raw: str) -> Path:
    lab = Path(raw).resolve()
    if not _is_within(lab, ALLOWED_LAB_PARENT) or lab == ALLOWED_LAB_PARENT:
        raise SystemExit(f"refusing lab_root outside {ALLOWED_LAB_PARENT}: {lab}")
    for bad in FORBIDDEN_PREFIXES:
        if _is_within(lab, bad):
            raise SystemExit(f"refusing protected prefix {bad}: {lab}")
    if REPO == lab or _is_within(lab, REPO) or _is_within(REPO, lab):
        raise SystemExit(f"refusing repo overlap with lab_root: {lab}")
    if not (lab / LAB_ROOT_MARK).is_file():
        raise SystemExit(f"missing {LAB_ROOT_MARK} marker in {lab}; refusing disk cleanup")
    return lab


def stop_lab_processes(lab: Path) -> None:
    root_str = str(lab)
    ps = (
        "Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and ("
        f"($_.ExecutablePath -and $_.ExecutablePath.StartsWith('{root_str}', [StringComparison]::OrdinalIgnoreCase)) -or "
        f"($_.CommandLine -and $_.CommandLine.Contains('{root_str}') -and ($_.Name -match 'python|apexgod|dialect')))"
        " } | ForEach-Object { Write-Output $_.ProcessId }"
    )
    r = subprocess.run(["powershell", "-NoProfile", "-Command", ps], capture_output=True, text=True)
    self_pid = os.getpid()
    pids = []
    for line in (r.stdout or "").splitlines():
        line = line.strip()
        if line.isdigit() and int(line) != self_pid:
            pids.append(int(line))
    for pid in sorted(set(pids)):
        subprocess.run(["taskkill", "/PID", str(pid), "/T", "/F"], capture_output=True)
    time.sleep(2)


def safe_rmtree_child(target: Path, parent: Path) -> bool:
    if not target.exists():
        return False
    if not _is_within(target, parent) or target.resolve() == parent.resolve():
        raise SystemExit(f"unsafe delete target {target} outside parent {parent}")
    if _is_reparse_point(target):
        raise SystemExit(f"refusing reparse/symlink delete target {target}")
    shutil.rmtree(target)
    print(f"deleted dir {target}")
    return True


def clean_lab_runtime(lab: Path, route_keys: list[str]) -> dict:
    stop_lab_processes(lab)
    removed_models: set[str] = set()
    removed_scenes: set[str] = set()
    removed_components: set[str] = set()

    comp_parent = (lab / "components").resolve()
    model_parent = (lab / "assets" / "models").resolve()
    for rk in route_keys:
        meta = patchset.ROUTES[rk]
        removed_models.update(meta.get("models") or [])
        removed_scenes.update(meta.get("scenes") or [])
        removed_components.update(meta.get("components") or [])
        for cid in meta.get("component_dirs") or []:
            safe_rmtree_child(comp_parent / cid, comp_parent)
        for mdir in meta.get("model_dirs") or []:
            safe_rmtree_child(model_parent / mdir, model_parent)
        for vd in meta.get("venv_dirs") or []:
            vp = (lab / vd).resolve()
            if not _is_within(vp, lab):
                raise SystemExit(f"refusing venv dir outside lab root: {vp}")
            safe_rmtree_child(vp, lab)

    # Remove core leftover cli binary if all routes removed (no active routes remain).
    ledger_path = SCRIPT_DIR / "dialect_experiment_ledger.json"
    ledger = json.loads(ledger_path.read_text(encoding="utf-8")) if ledger_path.is_file() else {"routes": {}}
    if not ledger.get("routes"):
        cli_exe = lab / "bin" / "dialect-cli.exe"
        if cli_exe.is_file() and _is_within(cli_exe, lab) and not _is_reparse_point(cli_exe):
            cli_exe.unlink()
            print(f"deleted {cli_exe}")

    # Update lab assets_manifest.json atomically, dropping removed weight model_ids.
    manifest_path = lab / "state" / "assets_manifest.json"
    if manifest_path.is_file():
        m = json.loads(manifest_path.read_text(encoding="utf-8"))
        before = len(m.get("entries") or [])
        m["entries"] = [e for e in (m.get("entries") or []) if not (e.get("role") == "weight" and e.get("model_id") in removed_models)]
        after = len(m["entries"])
        tmp = manifest_path.with_suffix(".json.tmp")
        tmp.write_text(json.dumps(m, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")
        os.replace(tmp, manifest_path)
        print(f"manifest entries {before} -> {after}")

    # Reset lab execution binding store (autoBindStartup re-binds surviving scenes at next startup).
    bind_store = lab / "state" / "model-center" / "execution-bindings"
    if bind_store.is_dir():
        for name in ("bindings.json", "bindings.lock"):
            f = bind_store / name
            if f.is_file() and not _is_reparse_point(f):
                f.unlink()
                print(f"cleared binding store file {f}")

    return {
        "removed_model_ids": sorted(removed_models),
        "removed_component_ids": sorted(removed_components),
        "removed_scene_ids": sorted(removed_scenes),
    }


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--routes", required=True, help="comma separated s2s,cosy3,qwen3tts or all")
    ap.add_argument("--reason", default="方案未通过验收，从模型中心移除")
    ap.add_argument("--lab-root", default="", help="isolated lab root under W:/QoderCN with .dialect-lab-root marker")
    ap.add_argument("--code-only", action="store_true", help="only remove source registrations/code")
    ap.add_argument("--disk-only", action="store_true", help="only clean lab assets/components/manifest (code untouched)")
    ap.add_argument("--restart-lab", action="store_true", help="restart surviving lab center after cleanup")
    args = ap.parse_args()

    if args.code_only and args.disk_only:
        raise SystemExit("--code-only and --disk-only are mutually exclusive")

    raw = args.routes.strip().lower()
    if raw == "all":
        route_keys = list(patchset.ROUTES.keys())
    else:
        route_keys = [x.strip() for x in raw.split(",") if x.strip()]
        unknown = set(route_keys) - set(patchset.ROUTES.keys())
        if unknown:
            raise SystemExit(f"unknown route keys: {sorted(unknown)}")

    if not args.disk_only:
        cmd = [sys.executable, str(SCRIPT_DIR / "patchset.py"), "remove", "--routes", raw, "--reason", args.reason]
        r = subprocess.run(cmd, cwd=str(REPO))
        if r.returncode != 0:
            raise SystemExit(f"patchset remove failed with rc={r.returncode}")
    else:
        # For --disk-only determine surviving routes from current ledger (or all minus selected if absent).
        ledger_path = SCRIPT_DIR / "dialect_experiment_ledger.json"
        if ledger_path.is_file():
            ledger = json.loads(ledger_path.read_text(encoding="utf-8"))
            active = set(ledger.get("routes", {}).keys())
            surviving = active - set(route_keys)
        else:
            surviving = set(patchset.ROUTES.keys()) - set(route_keys)
        # Mirror code-removal rule: clean lab bin CLI only if all removed.
        lab_tmp = args.lab_root
        _ = surviving

    if not args.code_only:
        if not args.lab_root:
            raise SystemExit("--lab-root is required for lab runtime cleanup (or pass --code-only)")
        lab = validate_lab_root(args.lab_root)
        result = clean_lab_runtime(lab, route_keys)
        print("lab runtime cleanup complete:", json.dumps(result, ensure_ascii=False))

    if args.restart_lab and not args.code_only:
        # Restart surviving lab center via lab_admin if present in lab scripts, else via generic restart.
        admin = lab / "scripts" / "lab_admin.py"
        if admin.is_file() and _is_within(lab, Path(r"W:\QoderCN").resolve()):
            py = sys.executable
            subprocess.run([py, str(admin), "start"], check=True)
            subprocess.run([py, str(admin), "bind"], check=True)


if __name__ == "__main__":
    main()
