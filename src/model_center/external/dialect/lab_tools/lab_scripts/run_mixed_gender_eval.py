"""Male+female dialogue Sichuan dialect conversion runner (outside repo, zero repo edits).

Drives model-center dialect-cli.exe serially with cold/warm passes, identical VRAM
sampling and center-restart protocol to formal run_benchmark.py.

Hard safety gate: refuses to start if formal benchmark processes are still alive.
Run outer with: PYTHONIOENCODING=utf-8 C:/Python314/python.exe -B W:/QoderCN/dialect-lab/scripts/run_mixed_gender_eval.py ...
All command-line arguments must use forward slashes; never pass -X utf8.
"""
from __future__ import annotations

import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import time

if any("\\" in a for a in sys.argv):
    raise SystemExit("FATAL: all command-line arguments must use forward slashes")

LAB = Path("W:/QoderCN/dialect-lab")
SCRIPTS = LAB / "scripts"
sys.path.insert(0, str(SCRIPTS).replace("/", "\\"))  # sys.path only (not CommandLine)

RUN_BENCH_PATH = Path("W:/github.com/aura-bootstrap/apexgod/src/model_center/external/dialect/run_benchmark.py")
COSY3_PY = "W:/QoderCN/dialect-lab/venvs/cosy3/Scripts/python.exe"
FFMPEG_BIN = r"C:\Users\User\AppData\Local\Programs\ApexgodUser\assets\runtime_bins\ffmpeg"
ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2")


def load_run_bench_module():
    spec = importlib.util.spec_from_file_location("formal_run_bench_readonly", str(RUN_BENCH_PATH))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def formal_benchmark_running() -> list[str]:
    ps = (
        "Get-CimInstance Win32_Process -Filter \"Name like '%python%'\" | "
        "Where-Object { $_.CommandLine -match 'run_formal_all_seq|run_formal_suite|run_formal_chunk' } | "
        "ForEach-Object { \"$($_.ProcessId): $($_.CommandLine)\" }"
    )
    r = subprocess.run(["powershell", "-NoProfile", "-Command", ps], capture_output=True, text=True)
    out = []
    for line in (r.stdout or "").splitlines():
        line = line.strip()
        if not line:
            continue
        pid_s = line.split(":", 1)[0].strip()
        if pid_s.isdigit() and int(pid_s) == os.getpid():
            continue
        out.append(line)
    # also check benchmark_summary writer run_benchmark.py processes
    ps2 = (
        "Get-CimInstance Win32_Process -Filter \"Name like '%python%'\" | "
        "Where-Object { $_.CommandLine -match 'external[/\\\\]dialect[/\\\\]run_benchmark\\.py' } | "
        "ForEach-Object { \"$($_.ProcessId): $($_.CommandLine)\" }"
    )
    r2 = subprocess.run(["powershell", "-NoProfile", "-Command", ps2], capture_output=True, text=True)
    for line in (r2.stdout or "").splitlines():
        line = line.strip()
        if line and line.split(":", 1)[0].strip().isdigit() and int(line.split(":", 1)[0].strip()) != os.getpid():
            out.append(line)
    return out


def sha256_file(p: Path) -> str:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--input", default="")
    ap.add_argument("--out-dir", default="W:/QoderCN/dialect-lab/benchmarks/mixed_gender_base")
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--routes", default=",".join(ALL_SC_ROUTES))
    ap.add_argument("--passes", default="cold,warm", help="cold,warm or cold")
    ap.add_argument("--group-suffix", default="")
    ap.add_argument("--rewrite-variant", default="rich", help="'rich' or empty string for default")
    ap.add_argument("--dialect", default="sichuan")
    ap.add_argument("--run-effect", action="store_true", help="run mg_effect_check.py serially after conversions")
    ap.add_argument("--gt", default="", help="ground-truth JSON passed to mg_effect_check.py")
    ap.add_argument("--allow-during-formal", action="store_true", help="debug only; never use for real runs")
    args = ap.parse_args()

    if not args.input:
        raise SystemExit("FATAL: --input is required (pre-cut MG clip mp4, forward slashes)")

    if not args.allow_during_formal:
        running = formal_benchmark_running()
        if running:
            raise SystemExit("FATAL: formal benchmark still running, refusing GPU overlap:\n" + "\n".join(running))

    rb = load_run_bench_module()
    import lab_admin

    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    inputs_dir = out_dir / "inputs"
    inputs_dir.mkdir(exist_ok=True)
    # keep benchmark_summary.json naming so post tools and readers recognize it
    summary_path = out_dir / "benchmark_summary.json"

    input_p = Path(args.input)
    if not input_p.is_file():
        raise SystemExit(f"FATAL: input missing: {input_p}")
    local_input = inputs_dir / input_p.name
    if local_input.resolve() != input_p.resolve():
        if not local_input.is_file() or sha256_file(local_input) != sha256_file(input_p):
            import shutil
            shutil.copy2(input_p, local_input)

    clip_info = {
        "path": str(local_input).replace("\\", "/"),
        "source": args.input,
        "sha256": sha256_file(local_input),
        "ffprobe": rb.ffprobe_info(str(local_input)),
    }
    clip_key = "MG"
    suffix = args.group_suffix
    route_list = [r.strip() for r in args.routes.split(",") if r.strip()]
    bad = [r for r in route_list if r not in ALL_SC_ROUTES]
    if bad:
        raise SystemExit(f"FATAL: unknown routes {bad}")
    pass_list = [p.strip() for p in args.passes.split(",") if p.strip() in ("cold", "warm")]
    if not pass_list:
        raise SystemExit("FATAL: empty --passes")

    refs = json.loads((LAB / "references" / "reference_summary.json").read_text(encoding="utf-8"))
    ref_notes = {
        "sichuan": "MagicData Sichuanese TTS Lite 真人四川话切片 (12.7s, 非商业研究)",
    }
    cli = str(LAB / "bin" / "dialect-cli.exe")
    center_log = LAB / "logs" / "lab-center.err.log"

    cli_env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        cli_env.pop(k, None)
    cli_env["PYTHONIOENCODING"] = "utf-8"
    cli_env["NO_PROXY"] = "*"
    cli_env["no_proxy"] = "*"
    if args.rewrite_variant:
        cli_env["DIALECT_REWRITE_VARIANT"] = args.rewrite_variant
    else:
        cli_env.pop("DIALECT_REWRITE_VARIANT", None)

    all_records = []
    if summary_path.is_file():
        try:
            all_records = json.loads(summary_path.read_text(encoding="utf-8")).get("runs", [])
        except Exception:
            all_records = []
    inputs_meta = {"MG": clip_info}
    if summary_path.is_file():
        try:
            old_meta = json.loads(summary_path.read_text(encoding="utf-8")).get("inputs", {})
            if isinstance(old_meta, dict):
                inputs_meta.update(old_meta)
                inputs_meta["MG"] = clip_info
        except Exception:
            pass

    matrix = []
    for route in route_list:
        group = f"sc_mg_{args.dialect}_{route}{suffix}"
        matrix.append((group, route, args.dialect))

    sampler = rb.GlobalVramSampler(interval_ms=200)
    sampler.start()
    try:
        for group, route, dialect_name in matrix:
            want_passes = [p for p in pass_list]
            # check skip-completed against existing ok records for this group
            ok_passes = {
                r.get("pass") for r in all_records
                if r.get("group") == group and r.get("rc") == 0 and r.get("report")
            }
            need = [p for p in want_passes if p not in ok_passes]
            if not need:
                print(f"SKIP completed group {group}", flush=True)
                continue

            # Cold start always restarts center so first needed pass runs on clean unloaded models.
            print(f"\n================ GROUP {group} (restart center for clean cold baseline) ================", flush=True)
            lab_admin.stop_lab_processes()
            time.sleep(3)
            lab_admin.start_center()
            lab_admin.bind_all()
            time.sleep(3)

            passes_to_run = ["cold", "warm"] if "warm" in need else need
            if "cold" not in need and "warm" in need:
                passes_to_run = ["warm"]

            for pass_kind in passes_to_run:
                if pass_kind not in need:
                    continue
                run_name = f"{group}_{pass_kind}"
                run_dir = out_dir / "runs" / run_name
                run_dir.mkdir(parents=True, exist_ok=True)
                out_mp4 = run_dir / "output_dialect.mp4"
                report_json = run_dir / "report.json"
                log_path = run_dir / "cli.log"
                ref_arg, ref_note = "", ""
                if route == "s2s":
                    ref_arg = refs["sichuan"]["path"]
                    ref_note = ref_notes["sichuan"]

                time.sleep(2.5)
                pre_baseline = sampler.median_recent(3.0)
                clean_idle_baseline = pre_baseline
                if pass_kind == "warm":
                    for r in reversed(all_records):
                        if r["group"] == group and r["pass"] == "cold" and r.get("clean_idle_baseline_mib"):
                            clean_idle_baseline = r["clean_idle_baseline_mib"]
                            break

                offset = center_log.stat().st_size if center_log.exists() else 0
                cmd = [
                    cli, "--center", args.center, "--input", clip_info["path"], "--out", str(out_mp4),
                    "--work-dir", str(run_dir / "work"), "--ffmpeg-bin", FFMPEG_BIN,
                    "--route", route, "--dialect", dialect_name, "--report", str(report_json),
                ]
                if route == "s2s":
                    cmd += ["--ref", ref_arg, "--ref-note", ref_note]
                t0 = time.time()
                with open(log_path, "wb") as lf:
                    p = subprocess.run(cmd, env=cli_env, stdout=lf, stderr=subprocess.STDOUT)
                t1 = time.time()
                time.sleep(0.5)
                vs = sampler.window_stats(t0, t1, clean_idle_baseline)
                worker_stats = rb.read_new_center_stats(center_log, offset)

                rec = {
                    "run_name": run_name, "group": group, "pass": pass_kind,
                    "clip_key": clip_key, "clip_path": clip_info["path"], "clip_source": args.input,
                    "clip_sha256": clip_info["sha256"],
                    "route": route, "dialect": dialect_name, "ref_wav": ref_arg, "ref_note": ref_note,
                    "rewrite_variant": args.rewrite_variant or "(default)",
                    "rc": p.returncode, "wall_s_external": round(t1 - t0, 3),
                    "pre_pass_resident_baseline_mib": pre_baseline,
                    "clean_idle_baseline_mib": clean_idle_baseline,
                    "orchestrator_vram": vs,
                    "worker_center_stats": worker_stats,
                    "cli_log": str(log_path).replace("\\", "/"),
                    "report_path": str(report_json).replace("\\", "/"),
                    "output_mp4": str(out_mp4).replace("\\", "/"),
                }
                if report_json.is_file():
                    try:
                        rec["report"] = json.loads(report_json.read_text(encoding="utf-8"))
                    except Exception as e:
                        rec["report_error"] = str(e)
                if out_mp4.is_file():
                    try:
                        rec["output_ffprobe"] = rb.ffprobe_info(str(out_mp4))
                    except Exception as e:
                        rec["ffprobe_error"] = str(e)
                all_records = [r for r in all_records if r["run_name"] != run_name] + [rec]
                summary_path.write_text(json.dumps({"inputs": inputs_meta, "runs": all_records}, ensure_ascii=False, indent=2), encoding="utf-8")
                print(f"RUN {run_name} rc={p.returncode} wall_s={rec['wall_s_external']} vram_above_idle_mib={vs['peak_above_baseline_mib']}", flush=True)
    finally:
        sampler.stop()

    if args.run_effect:
        eff_out = out_dir / "mg_effect_summary.json"
        cmd = [
            COSY3_PY, "-u", "-B",
            "W:/QoderCN/dialect-lab/scripts/mg_effect_check.py",
            "--formal", str(out_dir).replace("\\", "/"),
            "--out", str(eff_out).replace("\\", "/"),
            "--center", args.center,
        ]
        if args.gt:
            cmd += ["--gt", args.gt.replace("\\", "/")]
        print("Running effect check:", " ".join(cmd), flush=True)
        rc = subprocess.run(cmd, env=cli_env).returncode
        print(f"MG_EFFECT_CHECK rc={rc} out={eff_out}", flush=True)
        if rc != 0:
            raise SystemExit(rc)

    ok_count = sum(1 for r in all_records if r.get("clip_key") == "MG" and r.get("rc") == 0 and r.get("report"))
    print(f"MG_RUNS_DONE ok_records={ok_count} out_dir={out_dir}", flush=True)


if __name__ == "__main__":
    main()
