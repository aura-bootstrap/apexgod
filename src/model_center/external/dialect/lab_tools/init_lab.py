"""Initialize a NEW isolated lab root and generate path/port-adapted staged scripts. Pure CPU; never starts center."""
import argparse
import ast
import json
import os
from pathlib import Path
import re
import shutil
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

OLD_LAB_WIN = r"W:\QoderCN\dialect-lab"
OLD_REPO_WIN = r"W:\github.com\aura-bootstrap\apexgod"
OLD_FF_WIN = r"C:\Users\User\AppData\Local\Programs\ApexgodUser\assets\runtime_bins\ffmpeg"
OLD_SYS_PY = "C:/Python314/python.exe"


def _replace_once(src: str, old: str, new: str, label: str) -> str:
    cnt = src.count(old)
    if cnt != 1:
        raise RuntimeError(f"anchor {label!r} expected exactly 1 occurrence, found {cnt}")
    return src.replace(old, new, 1)


def _regex_once(src: str, pattern: str, repl, label: str, flags: int = 0) -> str:
    out, n = re.subn(pattern, repl, src, count=1, flags=flags)
    if n != 1:
        raise RuntimeError(f"regex anchor {label!r} expected 1 replacement, got {n}")
    return out


def generic_replace(src: str, lab_win: str, repo_win: str, port: int, ff_win: str, sys_py: str) -> str:
    lab_fwd = lab_win.replace("\\", "/")
    repo_fwd = repo_win.replace("\\", "/")
    ff_fwd = ff_win.replace("\\", "/")
    sys_fwd = sys_py.replace("\\", "/")

    pairs_win = [
        (OLD_LAB_WIN, lab_win),
        (OLD_REPO_WIN, repo_win),
        (OLD_FF_WIN, ff_win),
    ]
    # 1) Escaped backslashes inside non-raw string literals ("W:\\QoderCN\\dialect-lab")
    for old_w, new_w in pairs_win:
        src = src.replace(old_w.replace("\\", "\\\\"), new_w.replace("\\", "\\\\"))
    # 2) Single backslash inside raw strings / docstrings
    for old_w, new_w in pairs_win:
        src = src.replace(old_w, new_w)
    # 3) Forward slash forms
    src = src.replace("W:/QoderCN/dialect-lab", lab_fwd)
    src = src.replace("W:/github.com/aura-bootstrap/apexgod", repo_fwd)
    src = src.replace("C:/Users/User/AppData/Local/Programs/ApexgodUser/assets/runtime_bins/ffmpeg", ff_fwd)
    src = src.replace(OLD_SYS_PY, sys_fwd)
    # 4) Port
    src = src.replace("19531", str(int(port)))
    return src


def specific_patch(name: str, src: str, lab_win: str, repo_win: str, sys_py: str, clips_recipe: dict) -> str:
    lab_fwd = lab_win.replace("\\", "/")
    repo_fwd = repo_win.replace("\\", "/")
    ed_fwd = f"{repo_fwd}/src/model_center/external/dialect"

    if name == "lab_admin.py":
        prefix_lower = lab_win.lower()

        def _mk_is_lab(m):
            return (
                "def _is_lab_exe(path):\n"
                '    return bool(path) and path.replace("/", "\\\\").lower().startswith('
                + repr(prefix_lower) + ")\n"
            )

        src = _regex_once(src, r"def _is_lab_exe\(path\):\n    return [^\n]*\n", _mk_is_lab, "lab_admin _is_lab_exe")

        ps_code = (
            "$roots = @('" + lab_win + "'); "
            "Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and ("
            "($_.ExecutablePath -and $_.ExecutablePath.StartsWith('" + lab_win + "', [StringComparison]::OrdinalIgnoreCase)) -or "
            "($_.CommandLine -and $_.CommandLine.Contains('" + lab_win + "') -and ($_.Name -match 'apexgod|dialect|python'))) } | "
            "ForEach-Object { Write-Output $_.ProcessId }"
        )
        new_ps = "    ps = " + json.dumps(ps_code, ensure_ascii=False) + "\n"
        src = _regex_once(
            src,
            r"(def stop_lab_processes\(\):\n)    ps = \(\n(?:.*?\n)*?    \)\n",
            lambda m: m.group(1) + new_ps,
            "lab_admin stop_lab_processes ps block",
        )

    elif name == "run_formal_chunk.py":
        src = _regex_once(
            src, r"^RUN_BENCH = Path\([^\n]*\)$",
            f'RUN_BENCH = Path("{lab_fwd}/scripts/run_benchmark.py")',
            "run_formal_chunk RUN_BENCH", flags=re.M,
        )

    elif name == "run_formal_all_seq.py":
        if "\nimport os\n" not in "\n" + src:
            src = _replace_once(src, "import json\n", "import json\nimport os\n", "run_formal_all_seq import os")
        src = _replace_once(
            src, 'BA_DIR = BENCH_ROOT / "sc_all10_rich_v1"',
            'BA_DIR = Path(os.environ.get("DIALECT_BENCH_BA_DIR", str(BENCH_ROOT / "sc_all10_rich_v1")))',
            "all_seq BA_DIR",
        )
        src = _replace_once(
            src, 'C_DIR = BENCH_ROOT / "sc_all10_rich_v1_clipC"',
            'C_DIR = Path(os.environ.get("DIALECT_BENCH_C_DIR", str(BENCH_ROOT / "sc_all10_rich_v1_clipC")))',
            "all_seq C_DIR",
        )

    elif name == "post_formal_pipeline.py":
        src = _replace_once(
            src, 'BA_DIR = BENCH / "sc_all10_rich_v1"',
            'BA_DIR = Path(os.environ.get("DIALECT_BENCH_BA_DIR", str(BENCH / "sc_all10_rich_v1")))',
            "pipeline BA_DIR",
        )
        src = _replace_once(
            src, 'C_DIR = BENCH / "sc_all10_rich_v1_clipC"',
            'C_DIR = Path(os.environ.get("DIALECT_BENCH_C_DIR", str(BENCH / "sc_all10_rich_v1_clipC")))',
            "pipeline C_DIR",
        )
        src = _replace_once(
            src, 'LOG_DIR = BENCH / "post_formal_pipeline_logs"',
            'LOG_DIR = Path(os.environ.get("DIALECT_LOG_DIR", str(BENCH / "post_formal_pipeline_logs")))',
            "pipeline LOG_DIR",
        )
        src = _replace_once(
            src, 'eff_dir = BENCH / "post_effect_by_id"',
            'eff_dir = Path(os.environ.get("DIALECT_EFFECT_DIR", str(BENCH / "post_effect_by_id")))',
            "pipeline eff_dir",
        )
        src = _replace_once(
            src, 'out_prefix = BENCH / "formal_all10_summary"',
            'out_prefix = Path(os.environ.get("DIALECT_OUT_PREFIX", str(BENCH / "formal_all10_summary")))',
            "pipeline out_prefix",
        )
        old_out = r'            "--out-prefix", str(out_prefix).replace("\\", "/"),' + "\n"
        new_out = (
            old_out
            + r'            "--ba-dir", str(BA_DIR).replace("\\", "/"),' + "\n"
            + r'            "--c-dir", str(C_DIR).replace("\\", "/"),' + "\n"
        )
        src = _replace_once(src, old_out, new_out, "pipeline summarize --ba-dir/--c-dir")

    elif name == "run_mixed_gender_eval.py":
        src = _regex_once(
            src, r"^RUN_BENCH_PATH = Path\([^\n]*\)$",
            f'RUN_BENCH_PATH = Path("{lab_fwd}/scripts/run_benchmark.py")',
            "mg RUN_BENCH_PATH", flags=re.M,
        )

    elif name == "run_benchmark.py":
        c_def = clips_recipe["clips"]["C"]["default_source"]
        a_def = clips_recipe["clips"]["A"]["default_source"]
        b_def = clips_recipe["clips"]["B"]["default_source"]
        src = _regex_once(
            src,
            r"DEFAULT_CLIP_C_SRC = \(\n(?:.*?\n)*?\)\n",
            lambda m: 'DEFAULT_CLIP_C_SRC = os.environ.get("DIALECT_SOURCE_C", ' + repr(c_def) + ")\n",
            "run_benchmark DEFAULT_CLIP_C_SRC",
        )
        exp_shas = {k: v["expected_sha256"] for k, v in clips_recipe["clips"].items()}
        helper = (
            "CLIP_EXPECTED_SHA = " + repr(exp_shas) + "\n\n\n"
            "def resolve_clip(ck, default_src, dst, duration_sec, start_sec=0.0, cli_src=None):\n"
            "    env_src = os.environ.get(f'DIALECT_SOURCE_{ck}', '')\n"
            "    exp_sha = CLIP_EXPECTED_SHA.get(ck, '')\n"
            "    if ck == 'C' and (abs(start_sec - 60.0) > 1e-3 or abs(duration_sec - 24.0) > 1e-3):\n"
            "        exp_sha = ''\n"
            "    use_env_or_cli = bool(env_src) or bool(cli_src and ck == 'C' and os.path.abspath(cli_src) != os.path.abspath(default_src))\n"
            "    if use_env_or_cli:\n"
            "        src_p = env_src or cli_src\n"
            "        if not os.path.isfile(src_p):\n"
            "            raise SystemExit(f'clip {ck} explicit source missing: {src_p}')\n"
            "        return prep_input_clip(src_p, dst, duration_sec, start_sec)\n"
            "    for cand in (dst, LAB / 'inputs' / dst.name):\n"
            "        if cand.is_file() and (not exp_sha or sha256_file(cand) == exp_sha):\n"
            "            s = sha256_file(cand)\n"
            "            return {'path': str(cand), 'source': str(cand), 'start_sec': float(start_sec), 'cut_duration_sec': duration_sec, 'sha256': s}\n"
            "    if default_src and os.path.isfile(default_src):\n"
            "        return prep_input_clip(default_src, dst, duration_sec, start_sec)\n"
            "    raise SystemExit(f'clip {ck} unavailable: no source ({default_src}) and no pre-cut cache ({dst})')\n\n\n"
        )
        src = _replace_once(src, "def sha256_file(p: Path) -> str:\n", helper + "def sha256_file(p: Path) -> str:\n", "run_benchmark inject resolve_clip")

        src = _regex_once(
            src,
            r'    clip_a = prep_input_clip\(\n.*?\n        clips_dir / "clipA_rebirth_highlight\.mp4", 10\.03,\n    \)\n'
            r'    clip_b = prep_input_clip\(\n.*?\n        clips_dir / "clipB_butcher_24s\.mp4", 24\.0,\n    \)\n',
            lambda m: (
                f'    clip_a = resolve_clip("A", {a_def!r}, clips_dir / "clipA_rebirth_highlight.mp4", 10.03)\n'
                f'    clip_b = resolve_clip("B", {b_def!r}, clips_dir / "clipB_butcher_24s.mp4", 24.0)\n'
            ),
            "run_benchmark clip_a/clip_b",
        )
        old_c = (
            "            clip_c = prep_input_clip(\n"
            "                args.clip_c_src,\n"
            '                clips_dir / f"clipC_holdout_{int(args.clip_c_start)}s_{int(args.clip_c_duration)}s.mp4",\n'
            "                args.clip_c_duration, args.clip_c_start,\n"
            "            )\n"
        )
        new_c = (
            '            clip_c = resolve_clip("C", ' + repr(c_def) + ',\n'
            '                clips_dir / f"clipC_holdout_{int(args.clip_c_start)}s_{int(args.clip_c_duration)}s.mp4",\n'
            '                args.clip_c_duration, args.clip_c_start, cli_src=args.clip_c_src,\n'
            "            )\n"
        )
        src = _replace_once(src, old_c, new_c, "run_benchmark clip_c")

    elif name == "build_components_staged.py":
        src = _replace_once(src, "SCRIPT_DIR = Path(__file__).resolve().parent", f'SCRIPT_DIR = Path("{ed_fwd}")', "bc SCRIPT_DIR")
        src = _replace_once(src, "REPO = SCRIPT_DIR.parents[3]", f'REPO = Path("{repo_fwd}")', "bc REPO")

    return src


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Initialize a new isolated dialect lab directory and generate staged scripts (CPU-only, does NOT start center)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--port", type=int, default=C.DEFAULT_PORT)
    ap.add_argument("--repo", default="")
    ap.add_argument("--ffmpeg-bin", default="", help="directory containing ffmpeg.exe and ffprobe.exe (or ffmpeg.exe path)")
    ap.add_argument("--system-python", default="", help="system Python used for orchestrator scripts (default: auto-detect)")
    ap.add_argument("--source-a", default="")
    ap.add_argument("--source-b", default="")
    ap.add_argument("--source-c", default="")
    ap.add_argument("--source-mg", default="")
    ap.add_argument("--import-from-lab", nargs="?", const=str(C.SEALED_LAB), default="", help="optional existing lab to record as import source")
    ap.add_argument("--link-mode", choices=["hardlink", "copy"], default="hardlink")
    ap.add_argument("--apply-patchset", action="store_true", help="opt-in: apply repo dialect patchset if ledger lacks the 10 routes (modifies tracked repo files)")
    ap.add_argument("--force", action="store_true", help="re-stage scripts into an already initialized (non-sealed) lab root")
    args = ap.parse_args()

    port = C.validate_port(args.port)
    repo = Path(args.repo).resolve() if args.repo else C.find_repo_root()
    lab = C.validate_new_lab_root(args.lab_root, repo=repo)

    marker = lab / ".dialect-lab-root"
    if marker.exists() and not args.force:
        raise RuntimeError(f"{lab} already initialized (marker {marker} exists); pass --force to re-stage scripts without deleting data")

    ff_arg = args.ffmpeg_bin
    if ff_arg and Path(ff_arg).is_file():
        ff_arg = str(Path(ff_arg).parent)
    ff_dir = C.detect_ffmpeg_dir(ff_arg or None)
    sys_py = str(C.find_system_python(args.system_python or None))

    lab_win = str(lab.resolve())
    repo_win = str(repo.resolve())
    ff_win = str(ff_dir.resolve())
    for label, s in (("lab", lab_win), ("repo", repo_win), ("ffmpeg", ff_win), ("sys_py", sys_py)):
        if "'" in s or "\n" in s:
            raise RuntimeError(f"{label} path contains forbidden single-quote/newline: {s!r}")
    for label, s in (("lab", lab_win), ("repo", repo_win)):
        if "\\u" in s or "\\x" in s or "\\N" in s:
            raise RuntimeError(f"{label} path contains sequence that breaks non-raw Python string escape: {s}")

    ed = repo / "src" / "model_center" / "external" / "dialect"
    ledger_p = ed / "dialect_experiment_ledger.json"
    patchset_action = "not-requested"
    if args.apply_patchset:
        led = C.read_json(ledger_p)
        routes_now = set((led.get("routes") or {}).keys())
        if set(C.EXPECTED_ROUTE_KEYS).issubset(routes_now):
            patchset_action = "skipped-already-active"
            print("[patchset] ledger already contains all 10 dialect routes; skipping apply (no rewrite of tracked files)")
        else:
            ps = ed / "patchset.py"
            C.run_cmd([sys.executable, "-I", "-B", C.norm_fwd(ps), "apply"], cwd=C.norm_fwd(repo), env=C.base_env(), timeout=1800)
            led2 = C.read_json(ledger_p)
            if not set(C.EXPECTED_ROUTE_KEYS).issubset(set((led2.get("routes") or {}).keys())):
                raise RuntimeError("patchset.py apply ran but ledger still missing dialect routes")
            patchset_action = "applied"

    for sub in (
        "scripts", "state", "logs", "bin", "components", "assets", "downloads", "cache",
        "references", "inputs", "benchmarks", "probe-sc/clean_refs", "llm_speedup_prep",
        "post-asr", "native-artifacts", "tmp",
    ):
        (lab / sub).mkdir(parents=True, exist_ok=True)
    C.write_text(marker, "dialect-lab isolated root\n")

    clips_recipe = C.load_data("clips_recipe.json")
    scripts_out = {}

    for name in C.LAB_SCRIPT_NAMES:
        raw = (C.BUNDLE_DIR / "lab_scripts" / name).read_text(encoding="utf-8")
        patched = specific_patch(name, raw, lab_win, repo_win, sys_py, clips_recipe)
        patched = generic_replace(patched, lab_win, repo_win, port, ff_win, sys_py)
        dst = lab / "scripts" / name
        C.write_text(dst, patched)
        scripts_out[name] = dst

    repo_scripts = [
        (ed / "run_benchmark.py", "run_benchmark.py"),
        (ed / "build_components.py", "build_components_staged.py"),
        (ed / "summarize_benchmark.py", "summarize_benchmark.py"),
    ]
    for src_p, out_name in repo_scripts:
        if not src_p.is_file():
            raise RuntimeError(f"repo script missing: {src_p}")
        raw = src_p.read_text(encoding="utf-8")
        patched = specific_patch(out_name, raw, lab_win, repo_win, sys_py, clips_recipe)
        patched = generic_replace(patched, lab_win, repo_win, port, ff_win, sys_py)
        dst = lab / "scripts" / out_name
        C.write_text(dst, patched)
        scripts_out[out_name] = dst

    # AST + residual old-path checks on executable code (ignore comments/docstrings naturally via AST walk)
    report_scripts = {}
    bad_residuals = []
    for name, p in sorted(scripts_out.items()):
        txt = p.read_text(encoding="utf-8")
        tree = ast.parse(txt, filename=str(p))
        for node in ast.walk(tree):
            if isinstance(node, ast.Constant) and isinstance(node.value, str):
                v = node.value
                if (
                    "W:\\QoderCN\\dialect-lab" in v
                    or "w:\\qodercn\\dialect-lab" in v.lower() and "w:\\qodercn\\" in v.lower() and lab_win.lower() not in v.lower()
                    or "W:/QoderCN/dialect-lab" in v
                ):
                    # Docstring mentions (e.g. narrative text) are fine only if not a path prefix assignment; flag path-like strings
                    if len(v) < 300 and ("W:\\QoderCN\\dialect-lab" in v or "W:/QoderCN/dialect-lab" in v or "w:\\qodercn\\dialect-lab" in v):
                        bad_residuals.append({"script": name, "value_snippet": v[:160]})
        report_scripts[name] = {"bytes": p.stat().st_size, "sha256": C.sha256_file(p), "ast_ok": True}

    if bad_residuals:
        raise RuntimeError(f"staged scripts still contain executable string constants pointing at sealed lab: {bad_residuals}")

    # Static support files
    shutil.copy2(C.BUNDLE_DIR / "data" / "cues_fixture.json", lab / "llm_speedup_prep" / "cues_fixture.json")
    shutil.copy2(C.BUNDLE_DIR / "post_asr" / "main.go.txt", lab / "post-asr" / "main.go")
    gt_tpl = C.load_data("mg_ground_truth.json")
    C.write_json(lab / "inputs" / "mg_ground_truth.json", gt_tpl)

    sources = {"A": args.source_a, "B": args.source_b, "C": args.source_c, "MG": args.source_mg}
    info = {
        "schema": 1,
        "created_at": C.utc_now_iso(),
        "lab_root": lab_fwd_str(lab),
        "lab_root_win": lab_win,
        "repo": repo_win,
        "repo_fwd": repo_win.replace("\\", "/"),
        "port": port,
        "center_url": f"http://127.0.0.1:{port}",
        "ffmpeg_bin": ff_win.replace("\\", "/"),
        "system_python": sys_py.replace("\\", "/"),
        "sources": sources,
        "link_mode": args.link_mode,
        "import_from_lab": str(Path(args.import_from_lab).resolve()) if args.import_from_lab else "",
        "patchset_action": patchset_action,
        "scripts_dir": f"{lab_fwd_str(lab)}/scripts",
    }
    C.write_json(lab / "repro_config.json", info)
    C.write_json(lab / "state" / "install_info.json", info)
    C.write_json(lab / "state" / "script_staging_report.json", {"generated_at": C.utc_now_iso(), "port": port, "scripts": report_scripts})

    print(f"INIT LAB OK: lab={info['lab_root']} port={port} staged_scripts={len(scripts_out)} (center NOT started)")
    return 0


def lab_fwd_str(p: Path) -> str:
    return str(p.resolve()).replace("\\", "/")


if __name__ == "__main__":
    sys.exit(main())
