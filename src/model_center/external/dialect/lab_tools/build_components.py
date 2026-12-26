"""Build the 11 dialect model-center components via the staged build_components_staged.py."""
import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Build dialect model-center components (Go supervisor + worker + vendor closure + manifest evidence)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--only", default=",".join(C.DIALECT_COMPONENT_IDS), help="comma-separated component IDs (default: all 11 dialect components)")
    ap.add_argument("--finalize-demucs", action="store_true", help="also run --finalize-demucs on the staged script")
    ap.add_argument("--src-root", default="", help="override --src-root passed to staged script (default <lab>/downloads/src)")
    ap.add_argument("--work", default="", help="override scratch build dir (default <lab>/component-build-work)")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    staged = lab / "scripts" / "build_components_staged.py"
    if not staged.is_file():
        raise RuntimeError(f"{staged} missing; run init_lab.py first")

    src_root = Path(args.src_root).resolve() if args.src_root else (lab / "downloads" / "src")
    work = Path(args.work).resolve() if args.work else (lab / "component-build-work")
    argv = [
        sys.executable, "-I", "-B", C.norm_fwd(staged),
        "--out-components", C.norm_fwd(lab / "components"),
        "--src-root", C.norm_fwd(src_root),
        "--work", C.norm_fwd(work),
    ]
    if args.only:
        argv += ["--only", args.only]
    if args.finalize_demucs:
        argv.append("--finalize-demucs")

    C.run_cmd(argv, cwd=lab, env=C.base_env(), timeout=7200, log_path=lab / "logs" / "build_components_staged.log")
    print(f"BUILD COMPONENTS DONE: out={lab / 'components'} log={lab / 'logs' / 'build_components_staged.log'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
