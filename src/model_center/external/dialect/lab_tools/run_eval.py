"""Run post-benchmark evaluation stages (formal pipeline, custom summary, MG fixed-GT / per-line / full-dub ASR)."""
import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def ensure_mg_gt_in_dir(out_dir: Path, lab: Path, explicit_gt: str, ba_dir_hint: str = "") -> Path:
    out_gt = out_dir / "mg_ground_truth.json"
    src = None
    if explicit_gt and Path(explicit_gt).is_file():
        src = Path(explicit_gt).resolve()
    elif out_gt.is_file():
        src = out_gt
    else:
        for cand in (
            lab / "inputs" / "mg_ground_truth.json",
            lab / "benchmarks" / "mixed_gender_base" / "mg_ground_truth.json",
        ):
            if cand.is_file():
                src = cand
                break
    if src is None:
        raise RuntimeError("mg_ground_truth.json not found; pass --gt or run prepare_inputs.py")
    gt = C.read_json(src)
    # Ensure cut_clip_path points to an existing clip in out_dir or lab inputs
    cut = Path(gt.get("cut_clip_path") or "")
    if not cut.is_file():
        cr = C.load_data("clips_recipe.json")["clips"]["MG"]
        for cand in (out_dir / "inputs" / cr["out_name"], lab / "inputs" / cr["out_name"]):
            if cand.is_file():
                gt["cut_clip_path"] = str(cand.resolve())
                gt["clip_sha256"] = C.sha256_file(cand)
                break
    C.write_json(out_gt, gt)
    return out_gt


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Run evaluation stages on completed benchmark outputs (uses staged scripts)")
    ap.add_argument("--stage", required=True, choices=["formal-pipeline", "formal-summary", "mg-fixed-gt", "mg-effect", "mg-full-dub"])
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--ba-dir", default="", help="BA benchmark dir (default <lab>/benchmarks/sc_all10_rich_v1 or install custom)")
    ap.add_argument("--c-dir", default="", help="C benchmark dir (default <lab>/benchmarks/sc_all10_rich_v1_clipC)")
    ap.add_argument("--out-dir", default="", help="output directory (or MG formal dir for mg-* stages)")
    ap.add_argument("--formal", default="", help="explicit formal dir for mg-* stages (overrides --out-dir)")
    ap.add_argument("--gt", default="")
    ap.add_argument("--skip-center-restart", action="store_true")
    ap.add_argument("--reuse-asr", action="store_true")
    ap.add_argument("--routes", default="", help="route filter for post_effect_check in formal-summary")
    ap.add_argument("--item-timeout", default="300s")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    info = C.load_install_info(lab)
    port = int(info["port"])
    center = f"http://127.0.0.1:{port}"
    sys_py = C.norm_fwd(info["system_python"]) if info.get("system_python") else C.norm_fwd(C.find_system_python())
    cosy3_py = C.norm_fwd(lab / "venvs" / "cosy3" / "Scripts" / "python.exe")
    scripts = lab / "scripts"
    lab_fwd = C.norm_fwd(lab)

    env = C.base_env()
    env["NO_PROXY"] = "*"
    env["no_proxy"] = "*"

    ba_dir = Path(args.ba_dir).resolve() if args.ba_dir else (lab / "benchmarks" / "sc_all10_rich_v1")
    c_dir = Path(args.c_dir).resolve() if args.c_dir else (lab / "benchmarks" / "sc_all10_rich_v1_clipC")

    if args.stage == "formal-pipeline":
        argv = [sys_py, "-u", "-B", C.norm_fwd(scripts / "post_formal_pipeline.py")]
        if args.skip_center_restart:
            argv.append("--skip-center-restart")
        C.assert_forward_argv(argv)
        env["DIALECT_BENCH_BA_DIR"] = C.norm_fwd(ba_dir)
        env["DIALECT_BENCH_C_DIR"] = C.norm_fwd(c_dir)
        if args.out_dir:
            env["DIALECT_LOG_DIR"] = C.norm_fwd(Path(args.out_dir) / "post_formal_pipeline_logs")
            env["DIALECT_EFFECT_DIR"] = C.norm_fwd(Path(args.out_dir) / "post_effect_by_id")
            env["DIALECT_OUT_PREFIX"] = C.norm_fwd(Path(args.out_dir) / "formal_all10_summary")
        cp = C.run_cmd(argv, cwd=lab_fwd, env=env, timeout=172800, check=False)
        return cp.returncode

    if args.stage == "formal-summary":
        out_dir = Path(args.out_dir).resolve() if args.out_dir else (lab / "benchmarks")
        out_dir.mkdir(parents=True, exist_ok=True)
        eff_warm = out_dir / "post_effect_warm.json"
        eff_cold = out_dir / "post_effect_cold.json"
        formal_csv = f"{C.norm_fwd(ba_dir)},{C.norm_fwd(c_dir)}"
        for pk, eff_out in (("warm", eff_warm), ("cold", eff_cold)):
            argv = [
                cosy3_py, "-u", "-B", C.norm_fwd(scripts / "post_effect_check.py"),
                "--formal", formal_csv, "--pass-filter", pk,
                "--clean-ref-by-id", "--no-merge", "--item-timeout", args.item_timeout,
                "--out", C.norm_fwd(eff_out), "--center", center,
            ]
            if args.routes:
                argv += ["--routes", args.routes]
            C.assert_forward_argv(argv)
            cp = C.run_cmd(argv, cwd=lab_fwd, env=env, timeout=172800, check=False)
            if cp.returncode != 0:
                print(f"post_effect_check ({pk}) failed rc={cp.returncode}")
                return cp.returncode
        out_prefix = out_dir / "formal_all10_summary"
        sargv = [
            sys_py, "-I", "-B", C.norm_fwd(scripts / "summarize_formal_all.py"),
            "--ba-dir", C.norm_fwd(ba_dir), "--c-dir", C.norm_fwd(c_dir),
            "--effect-warm", C.norm_fwd(eff_warm), "--effect-cold", C.norm_fwd(eff_cold),
            "--out-prefix", C.norm_fwd(out_prefix),
        ]
        C.assert_forward_argv(sargv)
        cp = C.run_cmd(sargv, cwd=lab_fwd, env=env, timeout=600, check=False)
        return cp.returncode

    # MG stages
    mg_dir = Path(args.formal).resolve() if args.formal else (
        Path(args.out_dir).resolve() if args.out_dir else (lab / "benchmarks" / "mixed_gender_repro")
    )
    if not (mg_dir / "benchmark_summary.json").is_file():
        print(f"MG benchmark_summary.json missing in {mg_dir}; pass --out-dir or --formal pointing to MG benchmark output dir")
        return 2
    gt_path = ensure_mg_gt_in_dir(mg_dir, lab, args.gt)

    if args.stage == "mg-fixed-gt":
        argv = [
            cosy3_py, "-u", "-B", C.norm_fwd(scripts / "mg_fixed_gt_eval.py"),
            "--formal", C.norm_fwd(mg_dir), "--gt", C.norm_fwd(gt_path), "--center", center,
        ]
        if args.reuse_asr:
            argv.append("--reuse-asr")
    elif args.stage == "mg-effect":
        argv = [
            cosy3_py, "-u", "-B", C.norm_fwd(scripts / "mg_effect_check.py"),
            "--formal", C.norm_fwd(mg_dir), "--gt", C.norm_fwd(gt_path), "--center", center,
        ]
    else:  # mg-full-dub
        argv = [
            cosy3_py, "-u", "-B", C.norm_fwd(scripts / "mg_full_dub_asr.py"), C.norm_fwd(mg_dir),
        ]
    C.assert_forward_argv(argv)
    cp = C.run_cmd(argv, cwd=lab_fwd, env=env, timeout=172800, check=False)
    return cp.returncode


if __name__ == "__main__":
    sys.exit(main())
