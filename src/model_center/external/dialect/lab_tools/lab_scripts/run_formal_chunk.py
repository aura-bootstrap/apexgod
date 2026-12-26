"""Run one serial chunk of formal sichuan-sc benchmark routes and verify rc==0 per pass.

Never uses -X utf8 (lab_admin subprocess text=True expects system GBK for OS tools).
Runs child run_benchmark.py sequentially (never concurrent GPU/llama jobs).
"""
import argparse
import datetime as dt
import json
import os
from pathlib import Path
import subprocess
import sys
import time

LAB = Path(r"W:\QoderCN\dialect-lab")
RUN_BENCH = Path(r"W:\github.com\aura-bootstrap\apexgod\src\model_center\external\dialect\run_benchmark.py")
ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2")


def load_ok_pairs(summary_path: Path, want_groups: list[str]) -> set[tuple[str, str]]:
    if not summary_path.is_file():
        return set()
    try:
        data = json.loads(summary_path.read_text(encoding="utf-8"))
    except Exception:
        return set()
    want = set(want_groups)
    ok = set()
    for r in data.get("runs") or []:
        if r.get("group") in want and r.get("rc") == 0 and r.get("report"):
            ok.add((r["group"], str(r.get("pass"))))
    return ok


def external_load_snapshot() -> dict:
    out = {}
    try:
        r = subprocess.run(
            ["powershell", "-NoProfile", "-Command",
             "(Get-CimInstance Win32_Processor).LoadPercentage; "
             "Get-Process python,python3,qemu-system-x86_64 -ErrorAction SilentlyContinue | Measure-Object WorkingSet64 -Sum | Select-Object -ExpandProperty Sum"],
            capture_output=True, text=True, timeout=30,
        )
        out["raw"] = (r.stdout or "").strip().splitlines()[:6]
    except Exception as e:
        out["err"] = str(e)
    return out


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", required=True)
    ap.add_argument("--routes", required=True, help="comma-separated route keys for this chunk")
    ap.add_argument("--clips-keys", default="B,A")
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--rewrite-variant", default="rich", help="empty string keeps default")
    ap.add_argument("--group-suffix", default="")
    ap.add_argument("--max-attempts", type=int, default=2)
    ap.add_argument("--clip-c-start", default="60.0")
    ap.add_argument("--clip-c-duration", default="24.0")
    args = ap.parse_args()

    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    summary_path = out_dir / "benchmark_summary.json"
    chunk_tag = args.routes.replace(",", "_")
    routes = [r.strip() for r in args.routes.split(",") if r.strip()]
    bad = [r for r in routes if r not in ALL_SC_ROUTES]
    if bad:
        raise SystemExit(f"unknown routes: {bad}")
    clip_keys = [k.strip() for k in args.clips_keys.split(",") if k.strip()]
    want_groups = [f"sc_{ck.lower()}_sichuan_{rt}{args.group_suffix}" for ck in clip_keys for rt in routes]

    env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        env.pop(k, None)
    if args.rewrite_variant:
        env["DIALECT_REWRITE_VARIANT"] = args.rewrite_variant
    else:
        env.pop("DIALECT_REWRITE_VARIANT", None)
    env["PYTHONIOENCODING"] = "utf-8"
    env["NO_PROXY"] = "*"
    env["no_proxy"] = "*"

    log_path = out_dir / f"chunk_{chunk_tag}{args.group_suffix}_{args.clips_keys.replace(',', '')}.log"
    status_path = out_dir / f"chunk_status_{chunk_tag}{args.group_suffix}_{args.clips_keys.replace(',', '')}.json"
    attempts_rec = []
    t_all0 = time.time()

    for attempt in range(1, args.max_attempts + 1):
        ok_before = load_ok_pairs(summary_path, want_groups)
        want_all = {(g, p) for g in want_groups for p in ("cold", "warm")}
        if want_all.issubset(ok_before):
            break
        cmd = [
            sys.executable, "-u", str(RUN_BENCH).replace("\\", "/"),
            "--out-dir", str(out_dir).replace("\\", "/"), "--center", args.center,
            "--profile", "sichuan-sc", "--clips-keys", args.clips_keys,
            "--routes", ",".join(routes), "--skip-completed",
            "--group-suffix", args.group_suffix,
        ]
        if "C" in clip_keys:
            cmd += ["--clip-c-start", str(args.clip_c_start), "--clip-c-duration", str(args.clip_c_duration)]
        snap = external_load_snapshot()
        rec = {"attempt": attempt, "started_at": dt.datetime.now().isoformat(), "cmd": cmd, "ok_before": sorted([list(x) for x in ok_before]), "load_before": snap}
        t0 = time.time()
        with open(log_path, "ab") as lf:
            lf.write(f"\n===== CHUNK attempt={attempt} start={rec['started_at']} routes={routes} clips={clip_keys} =====\n".encode("utf-8"))
            lf.flush()
            p = subprocess.run(cmd, cwd=str(LAB), env=env, stdout=lf, stderr=subprocess.STDOUT)
        rec["returncode"] = p.returncode
        rec["elapsed_s"] = round(time.time() - t0, 2)
        rec["finished_at"] = dt.datetime.now().isoformat()
        attempts_rec.append(rec)
        status_path.write_text(json.dumps({
            "done": False, "want_groups": want_groups, "want_pairs_count": len(want_all),
            "ok_count": len(load_ok_pairs(summary_path, want_groups)), "attempts": attempts_rec,
            "last_log": str(log_path),
        }, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(f"CHUNK_ATTEMPT_DONE routes={routes} attempt={attempt} rc={p.returncode} elapsed_s={rec['elapsed_s']}", flush=True)
        time.sleep(5)

    ok_after = load_ok_pairs(summary_path, want_groups)
    want_all = {(g, p) for g in want_groups for p in ("cold", "warm")}
    missing = sorted([list(x) for x in (want_all - ok_after)])
    final = {
        "done": not missing, "elapsed_total_s": round(time.time() - t_all0, 2),
        "want_pairs_count": len(want_all), "ok_count": len(ok_after), "missing": missing,
        "rewrite_variant": args.rewrite_variant or "(default)", "clips_keys": clip_keys, "routes": routes,
        "attempts": attempts_rec, "finished_at": dt.datetime.now().isoformat(), "log": str(log_path),
    }
    status_path.write_text(json.dumps(final, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"CHUNK_DONE done={not missing} ok={len(ok_after)}/{len(want_all)} missing={missing}", flush=True)
    return 0 if not missing else 3


if __name__ == "__main__":
    sys.exit(main())
