"""Run serial formal benchmark chunks (via run_formal_chunk.py) for a suite of routes.

Pure stdlib; never imports lab_admin; never calls stop_lab_processes directly.
Outer invocation MUST use forward slashes for all paths (stop_lab_processes matches backslash paths
against CommandLine and would kill a parent whose command line contains backslash lab paths).

Default chunk plan: 5 chunks x 2 routes covering all 10 sichuan-sc routes serially.
Writes suite_status.json after every chunk; continues on chunk failure so one bad route cannot
block results for the remaining 9 routes.
"""
import argparse
import datetime as dt
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import time

LAB = Path(r"W:\QoderCN\dialect-lab")
REPO = Path(r"W:\github.com\aura-bootstrap\apexgod")
MC = REPO / "src" / "model_center"
ENG = REPO / "src" / "engine"
DIALECT_EXT = MC / "external" / "dialect"
RUN_FORMAL_CHUNK = LAB / "scripts" / "run_formal_chunk.py"

DEFAULT_CHUNK_PLAN = "vevo2,scclone;sccosyvc,voxcpm;ming3,soulx;cosy3,qwen3tts;s2s,scseedvc"

CID_WORKER_SRC = {
    "dialect-s2s-runner": DIALECT_EXT / "s2s" / "worker.py",
    "dialect-cosy3-runner": DIALECT_EXT / "cosy3" / "worker.py",
    "dialect-qwen3-runner": DIALECT_EXT / "qwen3tts" / "worker.py",
    "dialect-scseed-src-runner": DIALECT_EXT / "qwen3tts" / "worker_sc_source.py",
    "dialect-scseed-vc-runner": DIALECT_EXT / "scseedvc" / "worker_vc.py",
    "dialect-sccosy-src-runner": DIALECT_EXT / "qwen3tts" / "worker_sc_source.py",
    "dialect-sccosy-vc-runner": DIALECT_EXT / "sccosyvc" / "worker_vc.py",
    "dialect-ming3-runner": DIALECT_EXT / "ming3" / "worker.py",
    "dialect-soulx-runner": DIALECT_EXT / "soulx" / "worker.py",
    "dialect-voxcpm-runner": DIALECT_EXT / "voxcpm" / "worker.py",
    "dialect-vevo2-runner": DIALECT_EXT / "vevo2" / "worker.py",
}


def sha256_file(p: Path) -> str:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def max_go_mtime(d: Path) -> float:
    mt = [p.stat().st_mtime for p in d.glob("*.go") if not p.name.endswith("_test.go")]
    return max(mt) if mt else 0.0


def precheck() -> list[str]:
    errs = []
    comps_root = LAB / "components"
    for cid, src_w in CID_WORKER_SRC.items():
        cdir = comps_root / cid
        cw = cdir / "worker.py"
        cwc = cdir / "worker_common.py"
        cexe = cdir / f"{cid}.exe"
        if not src_w.is_file():
            errs.append(f"missing repo worker source: {src_w}")
            continue
        if not cw.is_file() or sha256_file(cw) != sha256_file(src_w):
            errs.append(f"component worker.py stale or missing: {cid}")
        if not cwc.is_file() or sha256_file(cwc) != sha256_file(DIALECT_EXT / "worker_common.py"):
            errs.append(f"component worker_common.py stale or missing: {cid}")
        if not cexe.is_file():
            errs.append(f"component exe missing: {cid}")
        elif cexe.stat().st_mtime < max_go_mtime(MC / "cmd" / "dialect-runtime"):
            errs.append(f"component exe older than dialect-runtime Go sources: {cid}")
    cli = LAB / "bin" / "dialect-cli.exe"
    if not cli.is_file():
        errs.append("missing lab/bin/dialect-cli.exe")
    else:
        eng_mt = max(max_go_mtime(ENG / "cmd" / "dialect-cli"), max_go_mtime(ENG / "internal" / "dialect"))
        if cli.stat().st_mtime < eng_mt:
            errs.append("dialect-cli.exe older than engine dialect Go sources")
    center = LAB / "bin" / "apexgod-model-center.exe"
    if not center.is_file():
        errs.append("missing lab/bin/apexgod-model-center.exe")
    else:
        center_mt = max(
            max_go_mtime(MC / "cmd" / "apexgod-model-center"),
            max_go_mtime(MC / "internal" / "runtimeadapter"),
            max_go_mtime(MC / "internal" / "shim"),
        )
        if center.stat().st_mtime < center_mt:
            errs.append("apexgod-model-center.exe older than Go sources (catalog/runtimeadapter/shim)")
    return errs


def gpu_mem_mib() -> str:
    try:
        r = subprocess.run(
            ["nvidia-smi", "--query-gpu=memory.used", "--format=csv,noheader"],
            capture_output=True, text=True, timeout=15,
        )
        return (r.stdout or "").strip().splitlines()[0]
    except Exception as e:
        return f"err:{e}"


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", required=True)
    ap.add_argument("--clips-keys", default="B,A")
    ap.add_argument("--rewrite-variant", default="rich")
    ap.add_argument("--group-suffix", default="")
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--max-attempts", type=int, default=2)
    ap.add_argument("--chunk-plan", default=DEFAULT_CHUNK_PLAN)
    ap.add_argument("--clip-c-start", default="60.0")
    ap.add_argument("--clip-c-duration", default="24.0")
    ap.add_argument("--skip-precheck", action="store_true")
    args = ap.parse_args()

    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    out_dir_fwd = str(out_dir).replace("\\", "/")
    suite_log = out_dir / f"suite_{args.clips_keys.replace(',', '')}{args.group_suffix}.log"
    status_path = out_dir / f"suite_status{args.group_suffix}_{args.clips_keys.replace(',', '')}.json"

    if not args.skip_precheck:
        errs = precheck()
        if errs:
            status_path.write_text(json.dumps({
                "done": False, "precheck_failed": True, "precheck_errors": errs,
                "finished_at": dt.datetime.now().isoformat(),
            }, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
            print(f"SUITE_PRECHECK_FAILED errors={errs}", flush=True)
            return 4
        print("SUITE_PRECHECK_OK", flush=True)

    chunks = [[r.strip() for r in ch.split(",") if r.strip()] for ch in args.chunk_plan.split(";") if ch.strip()]
    chunks_rec = []
    t_all0 = time.time()
    status_path.write_text(json.dumps({
        "done": False, "started_at": dt.datetime.now().isoformat(), "clips_keys": args.clips_keys,
        "group_suffix": args.group_suffix, "rewrite_variant": args.rewrite_variant,
        "chunks_planned": chunks, "chunks_done": [], "chunks": [],
    }, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    for idx, routes in enumerate(chunks):
        routes_csv = ",".join(routes)
        cmd = [
            sys.executable, "-u", str(RUN_FORMAL_CHUNK).replace("\\", "/"),
            "--out-dir", out_dir_fwd, "--routes", routes_csv,
            "--clips-keys", args.clips_keys, "--center", args.center,
            "--rewrite-variant", args.rewrite_variant,
            "--group-suffix", args.group_suffix,
            "--max-attempts", str(args.max_attempts),
            "--clip-c-start", str(args.clip_c_start),
            "--clip-c-duration", str(args.clip_c_duration),
        ]
        rec = {
            "idx": idx, "routes": routes, "started_at": dt.datetime.now().isoformat(),
            "gpu_before": gpu_mem_mib(), "cmd": cmd,
        }
        with open(suite_log, "a", encoding="utf-8") as lf:
            lf.write(f"\n===== SUITE CHUNK {idx} start={rec['started_at']} routes={routes_csv} clips={args.clips_keys} gpu={rec['gpu_before']} =====\n")
            lf.flush()
            t0 = time.time()
            p = subprocess.run(cmd, cwd=str(LAB), stdout=lf, stderr=subprocess.STDOUT)
        rec["returncode"] = p.returncode
        rec["elapsed_s"] = round(time.time() - t0, 2)
        rec["finished_at"] = dt.datetime.now().isoformat()
        rec["gpu_after"] = gpu_mem_mib()
        st_files = sorted(out_dir.glob(f"chunk_status_{'_'.join(routes)}{args.group_suffix}_{args.clips_keys.replace(',', '')}.json"))
        if st_files:
            try:
                st = json.loads(st_files[-1].read_text(encoding="utf-8"))
                rec["chunk_done"] = bool(st.get("done"))
                rec["ok_count"] = st.get("ok_count")
                rec["want_pairs_count"] = st.get("want_pairs_count")
                rec["missing"] = st.get("missing")
            except Exception as e:
                rec["status_parse_err"] = str(e)
        chunks_rec.append(rec)
        all_done = all(bool(c.get("chunk_done")) and c.get("returncode") == 0 for c in chunks_rec)
        status_path.write_text(json.dumps({
            "done": all_done and len(chunks_rec) == len(chunks),
            "started_at": chunks_rec[0]["started_at"], "finished_at": rec["finished_at"],
            "elapsed_total_s": round(time.time() - t_all0, 2),
            "clips_keys": args.clips_keys, "group_suffix": args.group_suffix,
            "rewrite_variant": args.rewrite_variant,
            "chunks_planned": chunks, "chunks_finished_count": len(chunks_rec), "chunks": chunks_rec,
        }, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(f"SUITE_CHUNK_DONE idx={idx} routes={routes_csv} rc={p.returncode} chunk_done={rec.get('chunk_done')} elapsed_s={rec['elapsed_s']}", flush=True)

    failed = [c["routes"] for c in chunks_rec if c.get("returncode") != 0 or not c.get("chunk_done")]
    print(f"SUITE_ALL_DONE total_s={round(time.time() - t_all0, 2)} failed_chunks={len(failed)} failed={failed}", flush=True)
    return 0 if not failed else 3


if __name__ == "__main__":
    sys.exit(main())
