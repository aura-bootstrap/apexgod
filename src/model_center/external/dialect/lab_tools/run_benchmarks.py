"""Run dialect benchmarks (smoke / suite / formal-seq / mg) against the isolated lab center."""
import argparse
import importlib.util
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def load_module(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, C.norm_fwd(path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def ensure_mg_gt(lab: Path, out_dir: Path, mg_input: Path, explicit_gt: str) -> Path:
    gt_src = Path(explicit_gt).resolve() if explicit_gt else (lab / "inputs" / "mg_ground_truth.json")
    if gt_src.is_file():
        gt = C.read_json(gt_src)
    else:
        gt = C.load_data("mg_ground_truth.json")
    local_copy = out_dir / "inputs" / mg_input.name
    gt["cut_clip_path"] = str((local_copy if local_copy.is_file() else mg_input).resolve())
    gt["clip_sha256"] = C.sha256_file(Path(gt["cut_clip_path"]))
    out_gt = out_dir / "mg_ground_truth.json"
    C.write_json(out_gt, gt)
    return out_gt


def routes_to_chunk_plan(routes_csv: str) -> str:
    rts = [r.strip() for r in routes_csv.split(",") if r.strip()]
    chunks = []
    for i in range(0, len(rts), 2):
        chunks.append(",".join(rts[i:i + 2]))
    return ";".join(chunks)


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Run dialect benchmarks on isolated lab center (forward-slash argv only)")
    ap.add_argument("--mode", required=True, choices=["smoke", "suite", "formal-seq", "mg"])
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--out-dir", default="")
    ap.add_argument("--routes", default="", help="comma-separated route keys (smoke/suite/mg); converted to --chunk-plan for suite")
    ap.add_argument("--clips-keys", default="", help="e.g. A,B or C")
    ap.add_argument("--passes", default="cold,warm", help="for mg mode (cold,warm or cold)")
    ap.add_argument("--rewrite-variant", default="rich")
    ap.add_argument("--chunk-plan", default="")
    ap.add_argument("--group-suffix", default="")
    ap.add_argument("--source-mg", default="", help="MG clip mp4 path (defaults to <lab>/inputs/<MG out_name>)")
    ap.add_argument("--gt", default="")
    ap.add_argument("--ba-dir", default="", help="formal-seq custom BA dir (sets DIALECT_BENCH_BA_DIR)")
    ap.add_argument("--c-dir", default="", help="formal-seq custom C dir (sets DIALECT_BENCH_C_DIR)")
    ap.add_argument("--run-effect", action="store_true", help="mg mode: run mg_effect_check after conversions")
    ap.add_argument("--allow-during-formal", action="store_true")
    ap.add_argument("--skip-precheck", action="store_true")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    info = C.load_install_info(lab)
    port = int(info["port"])
    center = f"http://127.0.0.1:{port}"
    sys_py = C.norm_fwd(info["system_python"]) if info.get("system_python") else C.norm_fwd(C.find_system_python())
    scripts = lab / "scripts"
    lab_fwd = C.norm_fwd(lab)

    env = C.base_env()
    env["NO_PROXY"] = "*"
    env["no_proxy"] = "*"

    if not args.skip_precheck:
        suite_mod = load_module(scripts / "run_formal_suite.py", "staged_suite_precheck")
        errs = suite_mod.precheck()
        if errs:
            print("PRECHECK FAILED (refusing GPU benchmark run):")
            for e in errs:
                print(" -", e)
            return 2

    if args.mode in ("smoke", "suite"):
        out_dir = Path(args.out_dir).resolve() if args.out_dir else (lab / "benchmarks" / ("smoke_repro" if args.mode == "smoke" else "suite_custom"))
        argv = [
            sys_py, "-u", "-B", C.norm_fwd(scripts / "run_formal_suite.py"),
            "--out-dir", C.norm_fwd(out_dir), "--center", center,
            "--rewrite-variant", args.rewrite_variant,
        ]
        if args.group_suffix:
            argv += ["--group-suffix", args.group_suffix]
        if args.clips_keys:
            argv += ["--clips-keys", args.clips_keys]
        cp = args.chunk_plan
        if not cp and args.routes:
            cp = routes_to_chunk_plan(args.routes)
        if not cp and args.mode == "smoke":
            cp = "vevo2,s2s"
        if cp:
            argv += ["--chunk-plan", cp]
        if args.clips_keys and "C" in [c.strip().upper() for c in args.clips_keys.split(",")]:
            argv += ["--clip-c-start", "60", "--clip-c-duration", "24"]
        C.assert_forward_argv(argv)
        cp_res = C.run_cmd(argv, cwd=lab_fwd, env=env, timeout=86400, check=False)
        return cp_res.returncode

    if args.mode == "formal-seq":
        argv = [sys_py, "-u", "-B", C.norm_fwd(scripts / "run_formal_all_seq.py")]
        C.assert_forward_argv(argv)
        if args.ba_dir:
            env["DIALECT_BENCH_BA_DIR"] = C.norm_fwd(args.ba_dir)
        if args.c_dir:
            env["DIALECT_BENCH_C_DIR"] = C.norm_fwd(args.c_dir)
        cp_res = C.run_cmd(argv, cwd=lab_fwd, env=env, timeout=172800, check=False)
        return cp_res.returncode

    # mode == mg
    cr = C.load_data("clips_recipe.json")["clips"]["MG"]
    mg_input = Path(args.source_mg).resolve() if args.source_mg else (lab / "inputs" / cr["out_name"])
    if not mg_input.is_file():
        print(f"MG clip missing: {mg_input}; pass --source-mg or run prepare_inputs.py")
        return 2
    out_dir = Path(args.out_dir).resolve() if args.out_dir else (lab / "benchmarks" / "mixed_gender_repro")
    out_dir.mkdir(parents=True, exist_ok=True)
    gt_path = ensure_mg_gt(lab, out_dir, mg_input, args.gt)

    argv = [
        sys_py, "-u", "-B", C.norm_fwd(scripts / "run_mixed_gender_eval.py"),
        "--input", C.norm_fwd(mg_input), "--out-dir", C.norm_fwd(out_dir),
        "--center", center, "--passes", args.passes,
        "--rewrite-variant", args.rewrite_variant, "--gt", C.norm_fwd(gt_path),
    ]
    if args.routes:
        argv += ["--routes", args.routes]
    if args.group_suffix:
        argv += ["--group-suffix", args.group_suffix]
    if args.run_effect:
        argv += ["--run-effect"]
    if args.allow_during_formal:
        argv += ["--allow-during-formal"]
    C.assert_forward_argv(argv)
    cp_res = C.run_cmd(argv, cwd=lab_fwd, env=env, timeout=86400, check=False)
    return cp_res.returncode


if __name__ == "__main__":
    sys.exit(main())
