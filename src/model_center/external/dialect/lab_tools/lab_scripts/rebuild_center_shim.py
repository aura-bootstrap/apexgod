"""Run Go unit tests (no -race) then rebuild + atomically replace lab apexgod-model-center.exe and apexgod-shim.exe.

Run ONLY after the 60-run formal benchmark has fully exited.
Outer invocation must use forward slashes only (never backslash W:\\QoderCN\\dialect-lab in argv) and never -X utf8.
"""
from __future__ import annotations

import argparse
import datetime as dt
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

if any("\\" in a for a in sys.argv):
    raise SystemExit("FATAL: all command-line arguments must use forward slashes")

sys.path.insert(0, "W:/QoderCN/dialect-lab/scripts")
import lab_admin  # noqa: E402

LAB = Path("W:/QoderCN/dialect-lab")
REPO = Path("W:/github.com/aura-bootstrap/apexgod")
MC = REPO / "src/model_center"
ENG = REPO / "src/engine"
GO = Path("C:/Program Files/Go/bin/go.exe")
if not GO.is_file():
    GO = Path("go")


def formal_procs_alive() -> list[str]:
    ps = (
        "Get-CimInstance Win32_Process -Filter \"Name like 'python%'\" | "
        "Where-Object { $_.CommandLine -match 'run_formal_all_seq|run_formal_suite|run_formal_chunk|run_benchmark' } | "
        "ForEach-Object { \"$($_.ProcessId):$($_.CommandLine)\" }"
    )
    r = subprocess.run(["powershell", "-NoProfile", "-Command", ps], capture_output=True, text=True, timeout=30, check=False)
    return [ln.strip() for ln in (r.stdout or "").splitlines() if ln.strip() and "rebuild_center_shim.py" not in ln]


def go_env() -> dict:
    env = dict(os.environ)
    env["GOTOOLCHAIN"] = "go1.25.5"
    env["GOPROXY"] = "https://goproxy.cn,direct"
    env.pop("GOFLAGS", None)
    env["GOFLAGS"] = "-mod=readonly"
    return env


def run_go(args: list[str], cwd: Path, timeout: int = 1200) -> None:
    print("+", " ".join(args), f"(cwd={cwd})", flush=True)
    p = subprocess.run(args, cwd=str(cwd), env=go_env(), timeout=timeout)
    if p.returncode != 0:
        raise SystemExit(f"GO COMMAND FAILED rc={p.returncode}: {args}")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--skip-tests", action="store_true")
    ap.add_argument("--full-tests", action="store_true", help="also run full runtimeadapter and integration packages")
    ap.add_argument("--no-restart-center", action="store_true", help="only stop+rebuild binaries, do not start/bind center")
    args = ap.parse_args()

    alive = formal_procs_alive()
    if alive:
        print("REFUSING_TO_REBUILD_DURING_FORMAL_BENCHMARK:", alive, flush=True)
        return 3

    if not args.skip_tests:
        run_go([str(GO), "test", "-count=1", "./internal/shim/..."], MC)
        run_go([str(GO), "test", "-count=1", "./internal/runtimejobs/..."], MC)
        if args.full_tests:
            run_go([str(GO), "test", "-count=1", "-timeout", "15m", "./internal/runtimeadapter/..."], MC)
            run_go([str(GO), "test", "-count=1", "-timeout", "15m", "./internal/integration/..."], MC)
        else:
            run_go([str(GO), "test", "-count=1", "-timeout", "10m", "./internal/runtimeadapter", "-run", "Dialect|Llama|Rewrite"], MC)
        run_go([str(GO), "test", "-count=1", "-timeout", "10m", "./internal/dialect/..."], ENG)
        print("GO_TESTS_ALL_GREEN", flush=True)

    lab_admin.stop_lab_processes()
    time.sleep(2)

    new_center = LAB / "bin/apexgod-model-center.new.exe"
    new_shim = LAB / "bin/apexgod-shim.new.exe"
    for p in (new_center, new_shim):
        if p.exists():
            p.unlink()

    run_go([str(GO), "build", "-trimpath", "-o", str(new_center).replace("\\", "/"), "./cmd/apexgod-model-center"], MC)
    run_go([str(GO), "build", "-trimpath", "-o", str(new_shim).replace("\\", "/"), "./cmd/apexgod-shim"], MC)

    bak_dir = LAB / "bin/backups" / ("pre_llm_speedup_" + dt.datetime.now().strftime("%Y%m%d_%H%M%S"))
    bak_dir.mkdir(parents=True, exist_ok=True)
    for real_name in ("apexgod-model-center.exe", "apexgod-shim.exe"):
        src = LAB / "bin" / real_name
        if src.is_file():
            shutil.copy2(src, bak_dir / real_name)

    os.replace(new_center, LAB / "bin/apexgod-model-center.exe")
    os.replace(new_shim, LAB / "bin/apexgod-shim.exe")
    print(f"BINARIES_REPLACED backups={bak_dir}", flush=True)

    if not args.no_restart_center:
        pid = lab_admin.start_center()
        states = lab_admin.bind_all()
        not_ready = {k: v for k, v in states.items() if not (isinstance(v, tuple) and v[0] == "available") and v != "available"}
        if not_ready:
            raise RuntimeError(f"scenes not available after bind_all: {not_ready}")
        print(f"REBUILD_CENTER_SHIM_DONE center_pid={pid} scenes_available={len(states)}", flush=True)
    else:
        print("REBUILD_CENTER_SHIM_DONE (binaries replaced, center not started)", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
