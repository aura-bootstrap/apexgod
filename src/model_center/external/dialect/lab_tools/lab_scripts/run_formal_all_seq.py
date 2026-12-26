"""Sequentially run formal BA suite then held-out Clip C suite on port 19531, with GPU load logging.

Pure stdlib; never imports lab_admin directly. All path args must use forward slashes.
Outer invocation: plain C:/Python314/python.exe -u (never -X utf8).
"""
import datetime as dt
import json
from pathlib import Path
import subprocess
import sys
import threading
import time

if any("\\" in a for a in sys.argv):
    raise SystemExit("FATAL: all command-line arguments must use forward slashes")

LAB = Path("W:/QoderCN/dialect-lab")
SCRIPTS = LAB / "scripts"
BENCH_ROOT = LAB / "benchmarks"
BA_DIR = BENCH_ROOT / "sc_all10_rich_v1"
C_DIR = BENCH_ROOT / "sc_all10_rich_v1_clipC"
MONITOR_JSONL = BENCH_ROOT / "formal_gpu_monitor.jsonl"
RUN_SUITE = SCRIPTS / "run_formal_suite.py"

STOP_MON = threading.Event()


def now_iso() -> str:
    return dt.datetime.now().isoformat()


def gpu_snapshot() -> dict:
    try:
        r = subprocess.run(
            ["nvidia-smi",
             "--query-gpu=utilization.gpu,utilization.memory,memory.used,power.draw,clocks.sm,temperature.gpu",
             "--format=csv,noheader,nounits"],
            capture_output=True, text=True, timeout=15,
        )
        line = (r.stdout or "").strip().splitlines()[0]
        parts = [float(x.strip()) for x in line.split(",")]
        return {
            "util_gpu": parts[0], "util_mem": parts[1], "mem_used_mib": parts[2],
            "power_w": parts[3], "clock_sm_mhz": parts[4], "temp_c": parts[5], "rc": r.returncode,
        }
    except Exception as e:
        return {"error": str(e)}


def mon_loop(stage_ref: list[str]) -> None:
    while not STOP_MON.is_set():
        snap = gpu_snapshot()
        snap["ts"] = now_iso()
        snap["stage"] = stage_ref[0]
        try:
            BENCH_ROOT.mkdir(parents=True, exist_ok=True)
            with open(MONITOR_JSONL, "a", encoding="utf-8") as f:
                f.write(json.dumps(snap, ensure_ascii=False) + "\n")
        except Exception:
            pass
        STOP_MON.wait(60.0)


def wait_gpu_quiet(stage_label: str, max_wait_s: float = 900.0, mem_thresh_mib: float = 8000.0, util_thresh: float = 30.0) -> dict:
    t0 = time.time()
    snap = gpu_snapshot()
    while time.time() - t0 < max_wait_s:
        mu = snap.get("mem_used_mib")
        ug = snap.get("util_gpu")
        if mu is not None and ug is not None and mu < mem_thresh_mib and ug < util_thresh:
            print(f"[{stage_label}] GPU_QUIET_OK mem_used_mib={mu} util_gpu={ug}", flush=True)
            return snap
        print(f"[{stage_label}] GPU_BUSY_WAIT mem_used_mib={mu} util_gpu={ug} waited_s={int(time.time()-t0)}", flush=True)
        time.sleep(60)
        snap = gpu_snapshot()
    print(f"[{stage_label}] GPU_BUSY_PROCEED_AFTER_WAIT snapshot={json.dumps(snap)}", flush=True)
    return snap


def suite_done(status_path: Path) -> tuple[bool, dict]:
    try:
        st = json.loads(status_path.read_text(encoding="utf-8"))
    except Exception as e:
        return False, {"read_error": str(e)}
    chunks = st.get("chunks") or []
    ok = bool(st.get("done")) and len(chunks) == 5 and all(
        c.get("chunk_done") and c.get("returncode") == 0 and c.get("ok_count") == c.get("want_pairs_count")
        for c in chunks
    )
    summary = {
        "done": ok,
        "chunks_finished": len(chunks),
        "bad_chunks": [
            {"routes": c.get("routes"), "rc": c.get("returncode"), "ok": c.get("ok_count"),
             "want": c.get("want_pairs_count"), "missing": c.get("missing")}
            for c in chunks if not (c.get("chunk_done") and c.get("returncode") == 0 and c.get("ok_count") == c.get("want_pairs_count"))
        ],
    }
    return ok, summary


def run_suite_stage(label: str, out_dir: Path, clips_keys: str, status_name: str, extra_args: list[str], max_suite_passes: int = 3) -> bool:
    env = dict(__import__("os").environ)
    env["PYTHONIOENCODING"] = "utf-8"
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        env.pop(k, None)
    env["NO_PROXY"] = "*"

    outer_log = out_dir.parent / f"{out_dir.name}_outer.log"
    for pass_idx in range(1, max_suite_passes + 1):
        ok, summ = suite_done(out_dir / status_name)
        if ok:
            print(f"[{label}] ALREADY_DONE pass={pass_idx} summary={json.dumps(summ, ensure_ascii=False)}", flush=True)
            return True
        wait_gpu_quiet(label)
        cmd = [
            sys.executable, "-u", str(RUN_SUITE).replace("\\", "/"),
            "--out-dir", str(out_dir).replace("\\", "/"),
            "--clips-keys", clips_keys,
            "--rewrite-variant", "rich",
            "--max-attempts", "3",
        ] + extra_args
        print(f"[{label}] SUITE_PASS_START pass={pass_idx}/{max_suite_passes} ts={now_iso()} cmd={cmd}", flush=True)
        t0 = time.time()
        with open(outer_log, "a", encoding="utf-8") as lf:
            lf.write(f"\n===== {label} OUTER PASS {pass_idx} start={now_iso()} =====\n")
            lf.flush()
            p = subprocess.run(cmd, cwd=str(LAB), env=env, stdout=lf, stderr=subprocess.STDOUT)
        ok, summ = suite_done(out_dir / status_name)
        print(f"[{label}] SUITE_PASS_END pass={pass_idx} rc={p.returncode} elapsed_s={round(time.time()-t0,1)} ok={ok} summary={json.dumps(summ, ensure_ascii=False)}", flush=True)
        if ok and p.returncode == 0:
            return True
        time.sleep(15)
    ok, summ = suite_done(out_dir / status_name)
    print(f"[{label}] FINAL_DONE_CHECK ok={ok} summary={json.dumps(summ, ensure_ascii=False)}", flush=True)
    return ok


def main() -> int:
    BENCH_ROOT.mkdir(parents=True, exist_ok=True)
    stage_ref = ["precheck_before_ba"]
    t = threading.Thread(target=mon_loop, args=(stage_ref,), daemon=True)
    t.start()
    all_ok = False
    try:
        print(f"FORMAL_ALL_SEQ_START ts={now_iso()} precheck_gpu={json.dumps(gpu_snapshot())}", flush=True)
        stage_ref[0] = "BA"
        ba_ok = run_suite_stage(
            "BA", BA_DIR, "B,A", "suite_status_BA.json",
            ["--clip-c-start", "60.0", "--clip-c-duration", "24.0"],
            max_suite_passes=3,
        )
        stage_ref[0] = "between_BA_C"
        stage_ref[0] = "C"
        c_ok = run_suite_stage(
            "C", C_DIR, "C", "suite_status_C.json",
            ["--clip-c-start", "60.0", "--clip-c-duration", "24.0"],
            max_suite_passes=3,
        )
        all_ok = bool(ba_ok and c_ok)
        stage_ref[0] = "done"
        print(f"FORMAL_ALL_SEQ_DONE ba_done={ba_ok} c_done={c_ok} all_ok={all_ok} ts={now_iso()}", flush=True)
        return 0 if all_ok else 3
    finally:
        STOP_MON.set()
        t.join(timeout=5)


if __name__ == "__main__":
    sys.exit(main())
