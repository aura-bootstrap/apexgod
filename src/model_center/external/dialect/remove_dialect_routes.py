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


def _norm_rel(v: str) -> str:
    return str(v).replace("\\", "/").strip("/").lower()


def compute_disk_removal_plan(route_keys: list[str], surviving_keys: set[str]) -> dict:
    """Pure cross-route protection plan (touches no files).

    Owned fields (`models`, `model_dirs`, `component_dirs`, `venv_dirs`) of removed routes are
    deleted ONLY IF no surviving route owns OR references them via `uses_*`.
    Assets owned by already-removed routes that were previously skipped for sharing are retried
    on every later cleanup so they are reclaimed once the last referencing route is removed.
    """
    protected_models: set[str] = set()
    protected_model_dirs: set[str] = set()
    protected_comp_dirs: set[str] = set()
    protected_venvs: set[str] = set()
    for sk in surviving_keys:
        meta = patchset.ROUTES.get(sk) or {}
        protected_models.update(meta.get("models") or [])
        protected_models.update(meta.get("uses_models") or [])
        for d in (meta.get("model_dirs") or []) + (meta.get("uses_model_dirs") or []):
            protected_model_dirs.add(_norm_rel(d))
        for d in (meta.get("component_dirs") or []) + (meta.get("uses_component_dirs") or []):
            protected_comp_dirs.add(_norm_rel(d))
        for v in (meta.get("venv_dirs") or []) + (meta.get("uses_venvs") or []):
            protected_venvs.add(_norm_rel(v))

    out = {
        "models": set(),
        "scenes": set(),
        "components": set(),
        "component_dirs": [],
        "model_dirs": [],
        "venv_dirs": [],
        "skipped_shared": {
            "models": [],
            "component_dirs": [],
            "model_dirs": [],
            "venv_dirs": [],
        },
    }
    seen_cd, seen_md, seen_vd = set(), set(), set()
    skipped_m, skipped_cd, skipped_md, skipped_vd = set(), set(), set(), set()
    for rk in route_keys:
        meta = patchset.ROUTES[rk]
        out["scenes"].update(meta.get("scenes") or [])
        out["components"].update(meta.get("components") or [])
    asset_pool = sorted((set(patchset.ROUTES.keys()) - surviving_keys) | set(route_keys))
    for rk in asset_pool:
        meta = patchset.ROUTES[rk]
        for mid in meta.get("models") or []:
            if mid in protected_models:
                skipped_m.add(mid)
            else:
                out["models"].add(mid)
        for cid in meta.get("component_dirs") or []:
            key = _norm_rel(cid)
            if key in protected_comp_dirs:
                skipped_cd.add(cid)
            elif key not in seen_cd:
                seen_cd.add(key)
                out["component_dirs"].append(cid)
        for md in meta.get("model_dirs") or []:
            key = _norm_rel(md)
            if key in protected_model_dirs:
                skipped_md.add(md)
            elif key not in seen_md:
                seen_md.add(key)
                out["model_dirs"].append(md)
        for vd in meta.get("venv_dirs") or []:
            key = _norm_rel(vd)
            if key in protected_venvs:
                skipped_vd.add(vd)
            elif key not in seen_vd:
                seen_vd.add(key)
                out["venv_dirs"].append(vd)
    out["skipped_shared"] = {
        "models": sorted(skipped_m),
        "component_dirs": sorted(skipped_cd),
        "model_dirs": sorted(skipped_md),
        "venv_dirs": sorted(skipped_vd),
    }
    return out


def clean_lab_runtime(lab: Path, route_keys: list[str], surviving_keys: set[str] | None = None) -> dict:
    ledger_path = SCRIPT_DIR / "dialect_experiment_ledger.json"
    ledger = json.loads(ledger_path.read_text(encoding="utf-8")) if ledger_path.is_file() else {"routes": {}}
    active_keys = set((ledger.get("routes") or {}).keys()) or set(patchset.ROUTES.keys())
    if surviving_keys is None:
        surviving_keys = (active_keys - set(route_keys)) & set(patchset.ROUTES.keys())
    stop_lab_processes(lab)
    return _clean_lab_files(lab, route_keys, surviving_keys, remaining_ledger_routes=surviving_keys)


def _clean_lab_files(lab: Path, route_keys: list[str], surviving_keys: set[str], remaining_ledger_routes: set[str] | None = None) -> dict:
    plan = compute_disk_removal_plan(route_keys, surviving_keys)
    if remaining_ledger_routes is None:
        remaining_ledger_routes = surviving_keys
    removed_models = plan["models"]
    removed_scenes = plan["scenes"]
    removed_components = plan["components"]

    comp_parent = (lab / "components").resolve()
    model_parent = (lab / "assets" / "models").resolve()
    for cid in plan["component_dirs"]:
        safe_rmtree_child(comp_parent / cid, comp_parent)
    for mdir in plan["model_dirs"]:
        safe_rmtree_child(model_parent / mdir, model_parent)
    for vd in plan["venv_dirs"]:
        vp = (lab / vd).resolve()
        if not _is_within(vp, lab):
            raise SystemExit(f"refusing venv dir outside lab root: {vp}")
        safe_rmtree_child(vp, lab)
    if plan["skipped_shared"] != {"models": [], "component_dirs": [], "model_dirs": [], "venv_dirs": []}:
        print(f"preserved shared assets still referenced by surviving routes: {json.dumps(plan['skipped_shared'], ensure_ascii=False)}")

    # Remove core leftover cli binary only if no surviving routes remain in ledger.
    if not remaining_ledger_routes:
        cli_exe = lab / "bin" / "dialect-cli.exe"
        if cli_exe.is_file() and _is_within(cli_exe, lab) and not _is_reparse_point(cli_exe):
            cli_exe.unlink()
            print(f"deleted {cli_exe}")

    # Update lab assets_manifest.json atomically. A weight entry is dropped only when its model_id
    # is actually removed AND its backing path no longer exists on disk (never drop live weights).
    manifest_path = lab / "state" / "assets_manifest.json"
    if manifest_path.is_file():
        m = json.loads(manifest_path.read_text(encoding="utf-8"))
        before = len(m.get("entries") or [])

        def keep_entry(e: dict) -> bool:
            if e.get("role") != "weight" or e.get("model_id") not in removed_models:
                return True
            p = e.get("path") or ""
            if p and Path(p).exists():
                print(f"manifest keep (file still on disk): {p}")
                return True
            return False

        m["entries"] = [e for e in (m.get("entries") or []) if keep_entry(e)]
        after = len(m["entries"])
        tmp = manifest_path.with_suffix(".json.tmp")
        tmp.write_text(json.dumps(m, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")
        os.replace(tmp, manifest_path)
        print(f"manifest entries {before} -> {after}")

    # Surgically drop only bindings belonging to removed scenes/components/models or pointing at deleted files.
    bind_store = lab / "state" / "model-center" / "execution-bindings"
    bf = bind_store / "bindings.json"
    if bf.is_file() and not _is_reparse_point(bf):
        b = json.loads(bf.read_text(encoding="utf-8"))
        bindings = b.get("bindings") or {}
        kept = {}
        for scene, item in bindings.items():
            comp_id = ((item or {}).get("component") or {}).get("id") or ""
            fids = {f.get("model_id") for f in ((item or {}).get("files") or []) if isinstance(f, dict)}
            gone = (
                scene in removed_scenes
                or comp_id in removed_components
                or any(mid in removed_models for mid in fids if mid)
            )
            if gone:
                print(f"removed stale binding scene={scene}")
            else:
                kept[scene] = item
        if kept != bindings:
            b["bindings"] = kept
            b["revision"] = int(b.get("revision") or 0) + 1
            tmp_b = bf.with_suffix(".json.tmp")
            tmp_b.write_text(json.dumps(b, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")
            os.replace(tmp_b, bf)

    return {
        "removed_model_ids": sorted(removed_models),
        "removed_component_ids": sorted(removed_components),
        "removed_scene_ids": sorted(removed_scenes),
        "preserved_shared": plan["skipped_shared"],
    }


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--routes", required=True, help="comma separated s2s,cosy3,qwen3tts or all")
    ap.add_argument("--reason", default="方案未通过验收，从模型中心移除")
    ap.add_argument("--lab-root", default="", help="isolated lab root under W:/QoderCN with .dialect-lab-root marker")
    ap.add_argument("--code-only", action="store_true", help="only remove source registrations/code")
    ap.add_argument("--disk-only", action="store_true", help="only clean lab assets/components/manifest (code untouched)")
    ap.add_argument("--restart-lab", action="store_true", help="restart surviving lab center after cleanup")
    ap.add_argument("--cascade-dependents", action="store_true",
                    help="also remove active routes whose code_deps depend on selected routes")
    args = ap.parse_args()

    if args.code_only and args.disk_only:
        raise SystemExit("--code-only and --disk-only are mutually exclusive")

    raw = args.routes.strip().lower()
    if raw != "all":
        unknown = {x.strip() for x in raw.split(",") if x.strip()} - set(patchset.ROUTES.keys())
        if unknown:
            raise SystemExit(f"unknown route keys: {sorted(unknown)}")

    # Pre-validate dependency policy BEFORE any code or disk mutation (also for --disk-only / --code-only).
    ledger_path = SCRIPT_DIR / "dialect_experiment_ledger.json"
    cur_ledger = json.loads(ledger_path.read_text(encoding="utf-8")) if ledger_path.is_file() else {"routes": {}}
    eff_ledger = cur_ledger
    if args.disk_only and not (cur_ledger.get("routes") or {}):
        eff_ledger = dict(cur_ledger, routes={k: {} for k in patchset.ROUTES})
    selected_set, _rc, _added, blocked = patchset.compute_removal_plan(eff_ledger, raw, args.cascade_dependents)
    if blocked:
        details = "; ".join(f"{k} depends on {v}" for k, v in blocked.items())
        raise SystemExit(
            f"refusing removal: surviving routes still depend on selected routes via code_deps: {details}. "
            f"Pass --cascade-dependents to remove dependents too."
        )
    route_keys = sorted(rk for rk in selected_set if rk in patchset.ROUTES)
    active_for_surviving = set((eff_ledger.get("routes") or {}).keys()) or set(patchset.ROUTES.keys())
    surviving_keys = (active_for_surviving - set(route_keys)) & set(patchset.ROUTES.keys())

    if not args.disk_only:
        cmd = [sys.executable, str(SCRIPT_DIR / "patchset.py"), "remove", "--routes", raw, "--reason", args.reason]
        if args.cascade_dependents:
            cmd.append("--cascade-dependents")
        r = subprocess.run(cmd, cwd=str(REPO))
        if r.returncode != 0:
            raise SystemExit(f"patchset remove failed with rc={r.returncode}")

    if not args.code_only:
        if not args.lab_root:
            raise SystemExit("--lab-root is required for lab runtime cleanup (or pass --code-only)")
        lab = validate_lab_root(args.lab_root)
        result = clean_lab_runtime(lab, route_keys, surviving_keys)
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
