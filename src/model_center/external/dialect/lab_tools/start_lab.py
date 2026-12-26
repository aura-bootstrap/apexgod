"""Manage isolated dialect lab center lifecycle via staged lab_admin.py, with strict port ownership guard."""
import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def port_in_use(port: int) -> int | None:
    return C.port_listener_pid(port)


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Start/restart/bind/status isolated dialect lab center (refuses to kill processes outside lab_root)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--cmd", default="restart", choices=["restart", "start", "bind", "status", "stop"])
    ap.add_argument("--also-bind", action="store_true", help="with --cmd start, run bind right after start (otherwise start does NOT bind scenes)")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    info = C.load_install_info(lab)
    port = C.validate_port(int(info["port"]))
    sys_py = str(Path(info["system_python"]).resolve()) if Path(info["system_python"]).is_file() else str(C.find_system_python())

    staged_admin = lab / "scripts" / "lab_admin.py"
    if not staged_admin.is_file():
        raise RuntimeError(f"staged lab_admin.py missing: {staged_admin}; run init_lab.py first")

    lab_win = str(lab.resolve())

    if args.cmd == "stop":
        # Only kill PIDs whose ExecutablePath is inside lab_win.
        pids = []
        cp = C.run_cmd(
            [
                "powershell", "-NoProfile", "-Command",
                "Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith('"
                + lab_win + "', [StringComparison]::OrdinalIgnoreCase) } | ForEach-Object { Write-Output $_.ProcessId }",
            ],
            timeout=60,
        )
        for ln in (cp.stdout or "").splitlines():
            if ln.strip().isdigit():
                pids.append(int(ln.strip()))
        for pid in pids:
            C.run_cmd(["taskkill", "/PID", str(pid), "/T", "/F"], check=False, timeout=60)
        print(f"STOP LAB DONE: killed {len(pids)} processes under {lab_win}")
        return 0

    # Port ownership pre-check (protects formal 18120-18122 and isolated 18220-18222 centers)
    lid = port_in_use(port)
    if lid is not None:
        exe = C.pid_exe(lid)
        lab_parts = Path(lab_win).resolve().parts
        in_lab = bool(exe) and tuple(p.lower() for p in Path(exe).resolve().parts[: len(lab_parts)]) == tuple(p.lower() for p in lab_parts)
        if not in_lab:
            raise RuntimeError(
                f"port {port} is ALREADY owned by PID {lid} exe={exe!r} which is NOT inside {lab_win}. "
                "Refusing to touch it. Choose a different port via init_lab.py --port."
            )

    if args.cmd in ("restart", "start"):
        manifest = lab / "state" / "assets_manifest.json"
        if not manifest.is_file():
            raise RuntimeError(f"assets_manifest.json missing: {manifest}; run setup_venvs.py and fetch_weights.py first")

    env = C.base_env()
    argv = [sys_py, "-B", C.norm_fwd(staged_admin), args.cmd]
    C.assert_forward_argv(argv)
    cp = C.run_cmd(argv, cwd=C.norm_fwd(lab), env=env, timeout=900, check=False)
    if cp.returncode != 0:
        print(cp.stdout[-2000:])
        print(f"START LAB FAILED: lab_admin {args.cmd} rc={cp.returncode}; check {lab / 'logs' / 'lab-center.err.log'}")
        return cp.returncode

    if args.cmd == "start" and args.also_bind:
        argv_b = [sys_py, "-B", C.norm_fwd(staged_admin), "bind"]
        C.assert_forward_argv(argv_b)
        C.run_cmd(argv_b, cwd=C.norm_fwd(lab), env=env, timeout=900)

    if args.cmd in ("status", "restart", "start", "bind"):
        try:
            caps = C.http_json("GET", f"http://127.0.0.1:{port}/api/integration/runtime-capabilities", timeout=30)
        except Exception as e:  # noqa: BLE001
            print(f"runtime-capabilities query failed: {e}")
            if args.cmd == "status":
                return 1
            raise
        cap_map = {c.get("scene"): c for c in caps.get("capabilities", [])}
        b14 = C.load_data("bindings_14.json")
        required = sorted(set(b14.keys()) | {"dialect.rewrite", "highlight.transcribe", "timbre.separate"})
        states = {sc: (cap_map.get(sc) or {}).get("state", "missing") for sc in required}
        unavailable = {k: v for k, v in states.items() if v != "available"}
        out = {"port": port, "cmd": args.cmd, "states": states, "unavailable": unavailable, "checked_at": C.utc_now_iso()}
        C.write_json(lab / "state" / "start_verify.json", out)
        print("SCENE STATES:", states)
        if unavailable and (args.cmd in ("restart", "bind") or (args.cmd == "start" and args.also_bind)):
            print("START LAB NOT ALL AVAILABLE:", unavailable)
            return 1
        if args.cmd == "start" and not args.also_bind:
            print("NOTE: --cmd start started center WITHOUT binding scenes (run --cmd bind or --cmd restart).")

    print("START LAB OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
