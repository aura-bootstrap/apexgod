"""Create the 7 locked Python 3.12 venvs (+ optional demucs freeze-venv), py-runtime runtime.json and 110-entry assets_manifest.json."""
import argparse
import os
from pathlib import Path
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

BOOTSTRAP_PKGS = {"pip", "setuptools", "wheel"}


def norm_pkg_name(n: str) -> str:
    return re.sub(r"[-_.]+", "-", n.lower())


def write_runtime_and_manifest(lab_root, allow_missing_weights: bool = False) -> dict:
    """Pure CPU helper: write 11 py-runtime runtime.json files and 110-entry state/assets_manifest.json."""
    lab = Path(lab_root).resolve()
    wm = C.load_data("weight_manifest_110.json")
    p2v = C.load_data("py_runtime_to_venv.json")
    expected = wm["expected"]

    rt_written, missing_rt = [], []
    for py_rt in sorted(p2v):
        venv_name = p2v[py_rt]
        py = (lab / "venvs" / venv_name / "Scripts" / "python.exe").resolve()
        if not py.is_file():
            missing_rt.append(py_rt)
            continue
        rt_p = lab / "assets" / "models" / py_rt / "runtime.json"
        C.write_json(rt_p, {"python": str(py), "sha256": C.sha256_file(py)})
        rt_written.append(py_rt)

    entries = []
    missing_w = []
    for rel in sorted(expected):
        exp = expected[rel]
        p = (lab / "assets" / "models" / rel).resolve()
        if not p.is_file():
            missing_w.append(rel)
            continue
        entries.append({
            "role": "weight", "model_id": exp["model_id"],
            "path": str(p), "bytes": p.stat().st_size,
        })
    for py_rt in rt_written:
        rt_p = (lab / "assets" / "models" / py_rt / "runtime.json").resolve()
        entries.append({
            "role": "weight", "model_id": py_rt,
            "path": str(rt_p), "bytes": rt_p.stat().st_size,
        })

    entries.sort(key=lambda e: (e["model_id"], e["path"]))
    manifest = {
        "schema": 1,
        "generated_at": C.utc_now_iso(),
        "root": str((lab / "assets").resolve()),
        "entries": entries,
    }
    C.write_json(lab / "state" / "assets_manifest.json", manifest)

    if not allow_missing_weights:
        if missing_rt or missing_w or len(entries) != 110:
            raise RuntimeError(
                f"cannot produce complete 110-entry manifest: missing runtime={missing_rt} "
                f"missing weights={len(missing_w)} entries={len(entries)}"
            )
    return {
        "manifest_path": str(lab / "state" / "assets_manifest.json"),
        "entries_count": len(entries), "runtime_written": len(rt_written),
        "missing_runtime": missing_rt, "missing_weights_count": len(missing_w),
    }


def _installed_versions(py: Path) -> dict:
    code = (
        "import importlib.metadata as m, json; "
        "d = {dist.metadata['Name']: dist.version for dist in m.distributions() if dist.metadata.get('Name')}; "
        "print(json.dumps(d))"
    )
    cp = C.run_cmd([str(py), "-I", "-c", code], timeout=60)
    import json
    raw = json.loads(cp.stdout.strip().splitlines()[-1])
    return {norm_pkg_name(k): v for k, v in raw.items()}


def _pip_install_reqs(lab: Path, venv_py: Path, req_lines: list[str], cu_tag: str, proxy: str | None, no_proxy: bool, req_file: Path) -> None:
    req_file.parent.mkdir(parents=True, exist_ok=True)
    req_file.write_text("\n".join(req_lines) + "\n", encoding="utf-8", newline="\n")
    uv = str(C.find_uv())
    extra_idx = f"https://download.pytorch.org/whl/{cu_tag}" if cu_tag and cu_tag != "cpu" else None
    argv = [
        uv, "pip", "install", "--python", C.norm_fwd(venv_py),
        "--index-url", "https://pypi.org/simple",
    ]
    if extra_idx:
        argv += ["--extra-index-url", extra_idx]
    argv += ["-r", C.norm_fwd(req_file)]

    try:
        C.run_cmd(argv, cwd=lab, env=C.base_env(proxy=proxy or None), timeout=7200)
    except Exception as first_err:  # noqa: BLE001
        if no_proxy:
            raise
        print(f"[warn] uv pip install direct failed ({first_err}); retrying via proxy {proxy or C.DEFAULT_PROXY}", flush=True)
        C.run_cmd(argv, cwd=lab, env=C.base_env(proxy=proxy or C.DEFAULT_PROXY), timeout=7200)


def _verify_lock(py: Path, want_pkgs: dict, label: str) -> tuple[bool, dict]:
    got = _installed_versions(py)
    mismatches = {}
    warnings = {}
    for k, want_v in want_pkgs.items():
        nk = norm_pkg_name(k)
        got_v = got.get(nk)
        if got_v != want_v:
            if nk in BOOTSTRAP_PKGS:
                warnings[k] = {"want": want_v, "got": got_v}
            else:
                mismatches[k] = {"want": want_v, "got": got_v}
    return (not mismatches), {"mismatches": mismatches, "bootstrap_warnings": warnings, "label": label}


def setup_one_venv(lab: Path, name: str, vinfo: dict, uv: str, proxy: str | None, no_proxy: bool, rebuild: bool, results: dict) -> None:
    vdir = lab / "venvs" / name
    py = vdir / "Scripts" / "python.exe"
    if rebuild and vdir.is_dir():
        import shutil
        shutil.rmtree(vdir)
    if not py.is_file():
        print(f"[venv {name}] creating with uv (Python 3.12)", flush=True)
        C.run_cmd([uv, "venv", "--python", "3.12", "--seed", str(vdir)], cwd=lab, env=C.base_env(proxy=proxy or None), timeout=900)
    pkgs = dict(vinfo["packages"])
    cu_tag = vinfo.get("cu_tag") or (pkgs["torch"].split("+", 1)[1] if "+" in pkgs["torch"] else "cpu")
    ok, detail = _verify_lock(py, pkgs, name)
    if not ok or rebuild:
        req_lines = [f"{k}=={v}" for k, v in sorted(pkgs.items()) if norm_pkg_name(k) not in BOOTSTRAP_PKGS]
        print(f"[venv {name}] installing {len(req_lines)} pinned packages (cu_tag={cu_tag})", flush=True)
        _pip_install_reqs(lab, py, req_lines, cu_tag, proxy, no_proxy, lab / "state" / f"requirements_{name}.txt")
        ok, detail = _verify_lock(py, pkgs, name)
        # Second pass targeted reinstall for any stubborn packages
        if not ok and detail["mismatches"]:
            retry_lines = [f"{k}=={v['want']}" for k, v in detail["mismatches"].items()]
            print(f"[venv {name}] retrying {len(retry_lines)} mismatched pins: {list(detail['mismatches'].keys())}", flush=True)
            _pip_install_reqs(lab, py, retry_lines, cu_tag, proxy, no_proxy, lab / "state" / f"requirements_{name}_fix.txt")
            ok, detail = _verify_lock(py, pkgs, name)
    detail["ok"] = ok
    results[name] = detail
    if not ok:
        raise RuntimeError(f"venv {name} lock verification failed: {detail['mismatches']}")
    print(f"[venv {name}] LOCK VERIFIED ({len(pkgs)} packages)", flush=True)


def setup_freeze_venv(lab: Path, uv: str, proxy: str | None, no_proxy: bool, rebuild: bool, results: dict) -> None:
    fz = C.load_data("freeze_venv_pkgs.json")
    fdir = lab / "freeze-venv"
    py = fdir / "Scripts" / "python.exe"
    if rebuild and fdir.is_dir():
        import shutil
        shutil.rmtree(fdir)
    if not py.is_file():
        print("[freeze-venv] creating with uv (Python 3.12)", flush=True)
        C.run_cmd([uv, "venv", "--python", "3.12", "--seed", str(fdir)], cwd=lab, env=C.base_env(proxy=proxy or None), timeout=900)
    pkgs = dict(fz["pkgs"])
    pkgs["torch"] = fz["torch_ver"]
    cu_tag = "cu" + fz.get("cuda", "12.4").replace(".", "")
    want_check = {k: v for k, v in pkgs.items() if norm_pkg_name(k) not in BOOTSTRAP_PKGS}
    ok, detail = _verify_lock(py, want_check, "freeze-venv")
    if not ok or rebuild:
        req_lines = [f"{k}=={v}" for k, v in sorted(want_check.items())]
        _pip_install_reqs(lab, py, req_lines, cu_tag, proxy, no_proxy, lab / "state" / "requirements_freeze-venv.txt")
        ok, detail = _verify_lock(py, want_check, "freeze-venv")
        if not ok and detail["mismatches"]:
            retry_lines = [f"{k}=={v['want']}" for k, v in detail["mismatches"].items()]
            _pip_install_reqs(lab, py, retry_lines, cu_tag, proxy, no_proxy, lab / "state" / "requirements_freeze-venv_fix.txt")
            ok, detail = _verify_lock(py, want_check, "freeze-venv")
    detail["ok"] = ok
    results["freeze-venv"] = detail
    if not ok:
        raise RuntimeError(f"freeze-venv lock verification failed: {detail['mismatches']}")
    print(f"[freeze-venv] LOCK VERIFIED ({len(want_check)} packages)", flush=True)


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Setup locked Python 3.12 venvs, py-runtime runtime.json and 110-entry assets_manifest.json")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--only", default="", help="comma-separated venv names subset (default: all 7 locked venvs)")
    ap.add_argument("--rebuild", action="store_true", help="delete and recreate selected venv directories if they exist")
    ap.add_argument("--skip-freeze-venv", action="store_true", help="skip demucs freeze-venv (needed only for building demucs-runner)")
    ap.add_argument("--skip-pylibs", action="store_true", help="skip installing opencc-python-reimplemented into <lab>/pylibs")
    ap.add_argument("--make-manifest-only", action="store_true", help="only write runtime.json and assets_manifest.json from existing venvs/weights")
    ap.add_argument("--allow-missing-weights", action="store_true", help="with --make-manifest-only, write partial manifest without failing on missing files")
    ap.add_argument("--proxy", default="")
    ap.add_argument("--no-proxy", action="store_true")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    lab.mkdir(parents=True, exist_ok=True)

    if args.make_manifest_only:
        res = write_runtime_and_manifest(lab, allow_missing_weights=args.allow_missing_weights)
        print(f"MANIFEST ONLY DONE: entries={res['entries_count']} rt={res['runtime_written']} missing_w={res['missing_weights_count']} -> {res['manifest_path']}")
        if not args.allow_missing_weights and res["entries_count"] != 110:
            return 1
        return 0

    vl = C.load_data("venvs_lock.json")
    only = {s.strip() for s in args.only.split(",") if s.strip()}
    unknown = sorted(only - set(vl.keys()))
    if unknown:
        raise RuntimeError(f"unknown --only venv names: {unknown}; valid={sorted(vl.keys())}")
    names = sorted(vl.keys()) if not only else [n for n in sorted(vl.keys()) if n in only]

    uv = str(C.find_uv())
    results = {}
    for name in names:
        setup_one_venv(lab, name, vl[name], uv, args.proxy or None, args.no_proxy, args.rebuild, results)

    # opencc for post_effect_check.py (imported via <lab>/pylibs on sys.path)
    if "cosy3" in names and not args.skip_pylibs:
        pylibs = lab / "pylibs"
        cosy_py = lab / "venvs" / "cosy3" / "Scripts" / "python.exe"
        init_py = pylibs / "opencc" / "__init__.py"
        if not init_py.is_file():
            print("[pylibs] installing opencc-python-reimplemented==0.1.7 into <lab>/pylibs", flush=True)
            argv = [
                uv, "pip", "install", "--python", C.norm_fwd(cosy_py), "--target", C.norm_fwd(pylibs),
                "--index-url", "https://pypi.org/simple", "opencc-python-reimplemented==0.1.7",
            ]
            try:
                C.run_cmd(argv, cwd=lab, env=C.base_env(proxy=args.proxy or None), timeout=1800)
            except Exception:
                if args.no_proxy:
                    raise
                C.run_cmd(argv, cwd=lab, env=C.base_env(proxy=args.proxy or C.DEFAULT_PROXY), timeout=1800)

    if not args.skip_freeze_venv and (not only or "freeze-venv" in only):
        setup_freeze_venv(lab, uv, args.proxy or None, args.no_proxy, args.rebuild, results)

    C.write_json(lab / "state" / "setup_venvs_report.json", {"generated_at": C.utc_now_iso(), "venvs": results})
    res = write_runtime_and_manifest(lab, allow_missing_weights=bool(only) or args.allow_missing_weights)
    print(f"SETUP VENVS OK: built={names} runtime_written={res['runtime_written']} manifest_entries={res['entries_count']} (full 110 after fetch_weights + all 7 venvs)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
