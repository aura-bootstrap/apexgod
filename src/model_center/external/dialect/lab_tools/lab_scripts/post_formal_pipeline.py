"""Post-formal-benchmark pipeline (run ONLY after PID 100324 / run_formal_all_seq.py has exited).

Steps:
1) Guard: refuse if any formal benchmark python process is still alive.
2) Audit expected 60 run_names in BA + ClipC benchmark_summary.json (rc==0, report, dubbed_vocals.wav & vocals.wav).
3) Backfill Clip C cues into cues_fixture.json for later LLM speedup A/B.
4) Restart isolated lab center on 19531 via lab_admin.py restart (subprocess, forward-slash argv only).
5) Run post_effect_check.py sequentially for warm and cold (with --clean-ref-by-id for A1/A2/A3 3-class metrics).
6) Run summarize_formal_all.py and verify present_count == 60 and missing_runs == [].

All command-line args must use forward slashes. Never invoke python with -X utf8.
"""
from __future__ import annotations

import datetime as dt
import json
import os
from pathlib import Path
import subprocess
import sys

if any("\\" in a for a in sys.argv):
    raise SystemExit("FATAL: all command-line arguments must use forward slashes")

LAB = Path("W:/QoderCN/dialect-lab")
BENCH = LAB / "benchmarks"
BA_DIR = BENCH / "sc_all10_rich_v1"
C_DIR = BENCH / "sc_all10_rich_v1_clipC"
SCRIPTS = LAB / "scripts"
COSY3_PY = LAB / "venvs/cosy3/Scripts/python.exe"
SYS_PY = Path("C:/Python314/python.exe")

ROUTES = (
    "s2s", "cosy3", "qwen3tts", "scclone", "scseedvc",
    "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2",
)

LOG_DIR = BENCH / "post_formal_pipeline_logs"


def log(msg: str):
    print(f"[{dt.datetime.now().strftime('%H:%M:%S')}] {msg}", flush=True)


def formal_procs_alive() -> list[str]:
    cmd = [
        "powershell", "-NoProfile", "-Command",
        "Get-CimInstance Win32_Process -Filter \"Name like 'python%'\" | "
        "Where-Object { $_.CommandLine -match 'run_formal_all_seq|run_formal_suite|run_formal_chunk|run_benchmark\\.py' } | "
        "ForEach-Object { \"$($_.ProcessId):$($_.CommandLine.Substring(0, [Math]::Min(140, $_.CommandLine.Length)))\" }",
    ]
    r = subprocess.run(cmd, capture_output=True, text=True, timeout=30, check=False)
    lines = [ln.strip() for ln in (r.stdout or "").splitlines() if ln.strip()]
    # Exclude this script itself if name matched (it shouldn't match the regex).
    return [ln for ln in lines if "post_formal_pipeline" not in ln]


def run_logged(argv: list[str], log_path: Path, cwd: str, env_extra: dict | None = None) -> int:
    if any("\\" in a for a in argv):
        raise RuntimeError(f"backslash in argv: {argv}")
    env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        env.pop(k, None)
    env["PYTHONIOENCODING"] = "utf-8"
    env["NO_PROXY"] = "127.0.0.1,localhost"
    if env_extra:
        env.update(env_extra)
    log_path.parent.mkdir(parents=True, exist_ok=True)
    log(f"RUN {argv} -> {log_path}")
    with open(log_path, "w", encoding="utf-8", newline="\n") as lf:
        lf.write(f"argv={argv} started={dt.datetime.now().isoformat()}\n")
        lf.flush()
        p = subprocess.Popen(argv, cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        assert p.stdout is not None
        for raw in p.stdout:
            line = raw.decode("utf-8", errors="replace")
            lf.write(line)
            lf.flush()
            if any(k in line for k in ("WROTE", "post ASR done", "ALL_REQUIRED_SCENES_AVAILABLE", "Traceback", "Error", "missing work files")):
                print(line.rstrip(), flush=True)
        rc = p.wait()
        lf.write(f"\nreturncode={rc} finished={dt.datetime.now().isoformat()}\n")
    log(f"DONE rc={rc} {log_path.name}")
    return rc


def audit_runs() -> tuple[list[str], dict]:
    expected = []
    for ck in ("b", "a", "c"):
        for rt in ROUTES:
            for pk in ("cold", "warm"):
                expected.append(f"sc_{ck}_sichuan_{rt}_{pk}")
    found = {}
    for d in (BA_DIR, C_DIR):
        s = json.loads((d / "benchmark_summary.json").read_text(encoding="utf-8"))
        for r in s.get("runs", []):
            rn = r.get("run_name")
            if rn not in expected:
                continue
            ok = r.get("rc") == 0 and bool(r.get("report"))
            wav_ok = False
            rp = r.get("report_path")
            if ok and rp:
                work = Path(rp).parent / "work"
                if work.is_dir():
                    for h in sorted(work.glob("run-*"), key=lambda p: p.stat().st_mtime, reverse=True):
                        if (h / "dubbed_vocals.wav").is_file() and (h / "vocals.wav").is_file():
                            wav_ok = True
                            break
            prev = found.get(rn)
            if prev is None or (ok and wav_ok and not prev["ok"]):
                found[rn] = {"ok": bool(ok and wav_ok), "rc": r.get("rc"), "report": bool(r.get("report")), "wav_ok": wav_ok, "dir": str(d)}
    missing = [n for n in expected if n not in found or not found[n]["ok"]]
    detail = {"expected": expected, "missing": missing, "runs": found, "audited_at": dt.datetime.now().isoformat()}
    (BENCH / "formal_60_audit.json").write_text(json.dumps(detail, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return missing, detail


def backfill_clip_c_fixture() -> str:
    fx_path = LAB / "llm_speedup_prep/cues_fixture.json"
    fx = json.loads(fx_path.read_text(encoding="utf-8"))
    s = json.loads((C_DIR / "benchmark_summary.json").read_text(encoding="utf-8"))
    c_runs = [r for r in s.get("runs", []) if str(r.get("run_name", "")).startswith("sc_c_") and r.get("rc") == 0 and r.get("report")]
    if not c_runs:
        return "no_c_runs"
    base_r = next((r for r in c_runs if r.get("route") == "vevo2" and r.get("pass") == "warm"), c_runs[0])
    segs = sorted(base_r["report"]["segments"], key=lambda x: (x["start_ms"], str(x["id"])))
    fx["C"] = [{"id": str(x["id"]), "text": str(x["original_text"])} for x in segs]
    fx["C_baseline_rich_text"] = [str(x["final_text"]) for x in segs]
    fx_path.write_text(json.dumps(fx, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")
    return f"backfilled C ({len(fx['C'])} cues) from {base_r['run_name']}"


def main() -> int:
    LOG_DIR.mkdir(parents=True, exist_ok=True)

    alive = formal_procs_alive()
    if alive:
        log(f"REFUSING: formal benchmark still running: {alive}")
        return 3

    seq_log = BENCH / "formal_all_seq_stdout.log"
    seq_txt = seq_log.read_text(encoding="utf-8", errors="replace") if seq_log.is_file() else ""
    done_lines = [ln for ln in seq_txt.splitlines() if "FORMAL_ALL_SEQ_DONE" in ln]
    log(f"SEQ done lines: {done_lines[-2:] if done_lines else '(none found)'}")

    missing, _detail = audit_runs()
    log(f"60-run audit missing={len(missing)} {missing}")
    if missing:
        return 2

    fx_msg = backfill_clip_c_fixture()
    log(f"fixture update: {fx_msg}")

    if "--skip-center-restart" not in sys.argv:
        rc = run_logged(
            [str(SYS_PY).replace("\\", "/"), "-B", "W:/QoderCN/dialect-lab/scripts/lab_admin.py", "restart"],
            LOG_DIR / "center_restart.log",
            cwd="W:/QoderCN/dialect-lab",
        )
        if rc != 0:
            log("FATAL: lab_admin restart failed")
            return 4

    eff_dir = BENCH / "post_effect_by_id"
    eff_dir.mkdir(parents=True, exist_ok=True)
    formal_arg = f"{str(BA_DIR).replace(chr(92), '/')},{str(C_DIR).replace(chr(92), '/')}"
    warm_json = eff_dir / "post_effect_warm.json"
    cold_json = eff_dir / "post_effect_cold.json"

    for pk, out_j in (("warm", warm_json), ("cold", cold_json)):
        rc = run_logged(
            [
                str(COSY3_PY).replace("\\", "/"), "-u", "-B",
                "W:/QoderCN/dialect-lab/scripts/post_effect_check.py",
                "--formal", formal_arg,
                "--pass-filter", pk,
                "--clean-ref-by-id",
                "--no-merge",
                "--item-timeout", "300s",
                "--out", str(out_j).replace("\\", "/"),
            ],
            LOG_DIR / f"effect_{pk}.log",
            cwd="W:/QoderCN/dialect-lab",
        )
        if rc != 0:
            log(f"FATAL: post_effect_check {pk} failed rc={rc}")
            return 5

    cer_ok = {}
    for pk, out_j in (("warm", warm_json), ("cold", cold_json)):
        obj = json.loads(out_j.read_text(encoding="utf-8"))
        items = obj.get("items", [])
        ok_items = [it for it in items if it.get("asr_cer_vs_target") is not None and not it.get("asr_err")]
        cer_ok[pk] = (len(ok_items), len(items))
        bad = [it["run_name"] for it in items if it not in ok_items]
        log(f"effect {pk}: items={len(items)} cer_ok={len(ok_items)} bad={bad}")
        if len(items) != 30:
            log(f"WARNING: expected 30 {pk} items, got {len(items)}")

    out_prefix = BENCH / "formal_all10_summary"
    rc = run_logged(
        [
            str(SYS_PY).replace("\\", "/"), "-I", "-B",
            "W:/QoderCN/dialect-lab/scripts/summarize_formal_all.py",
            "--effect-warm", str(warm_json).replace("\\", "/"),
            "--effect-cold", str(cold_json).replace("\\", "/"),
            "--out-prefix", str(out_prefix).replace("\\", "/"),
        ],
        LOG_DIR / "summarize.log",
        cwd="W:/QoderCN/dialect-lab",
    )
    if rc != 0:
        log("FATAL: summarize_formal_all failed")
        return 6

    summary = json.loads(Path(str(out_prefix) + ".json").read_text(encoding="utf-8"))
    log(
        f"POST_FORMAL_PIPELINE_DONE present={summary.get('present_count')}/{summary.get('expected_count')} "
        f"missing={summary.get('missing_runs')} cer_warm_ok={cer_ok['warm'][0]}/30 cer_cold_ok={cer_ok['cold'][0]}/30 "
        f"out={str(out_prefix).replace(chr(92), '/')}.md"
    )
    return 0 if summary.get("present_count") == 60 and not summary.get("missing_runs") else 7


if __name__ == "__main__":
    sys.exit(main())
