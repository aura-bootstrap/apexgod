"""Build Go binaries (center, shim, dialect-cli, center-asr) and refresh dialect components so precheck() passes."""
import argparse
import importlib.util
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

POST_ASR_SHA = "d881b5edcaddfa14ec85636a3e9c757df1f6c0b7201806e8a6a32fc7dcf1e82d"


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Build Go binaries for isolated dialect lab and refresh component exes/manifests")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--repo", default="", help="repository root (default: auto-detect from lab_tools location or install_info)")
    ap.add_argument("--apply-patchset", action="store_true",
                    help="opt-in: run patchset.py apply on --repo when ledger does NOT already contain all 10 dialect routes (modifies tracked files!)")
    ap.add_argument("--skip-component-relink", action="store_true", help="only build Go executables; do not rebuild dialect component exes/manifests")
    ap.add_argument("--skip-tests", action="store_true", help="skip CPU Go unit tests before building")
    ap.add_argument("--skip-precheck-verify", action="store_true", help="skip calling staged run_formal_suite.precheck() at the end")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    repo = Path(args.repo).resolve() if args.repo else None
    if repo is None and (lab / "state" / "install_info.json").is_file():
        repo = Path(C.read_json(lab / "state" / "install_info.json")["repo"]).resolve()
    if repo is None:
        repo = C.find_repo_root()

    expected_routes = set(C.EXPECTED_ROUTE_KEYS)
    active = set(C.ledger_routes(repo))
    if not expected_routes.issubset(active):
        if not args.apply_patchset:
            raise RuntimeError(
                f"repo {repo} ledger active routes ({sorted(active)}) missing {sorted(expected_routes - active)}. "
                "Dialect Go adapters/engine files are NOT applied on r4 baseline. "
                "Pass --apply-patchset (or run patchset.py apply on your working branch) to apply them."
            )
        ps = repo / "src" / "model_center" / "external" / "dialect" / "patchset.py"
        C.run_cmd([sys.executable, "-I", "-B", C.norm_fwd(ps), "apply"], cwd=repo, env=C.base_env(), timeout=1800)
        active = set(C.ledger_routes(repo))
        if not expected_routes.issubset(active):
            raise RuntimeError("patchset.py apply finished but ledger still lacks routes")

    go = str(C.find_go())
    mc = repo / "src" / "model_center"
    eng = repo / "src" / "engine"
    bin_dir = lab / "bin"
    bin_dir.mkdir(parents=True, exist_ok=True)
    env = C.base_env()

    if not args.skip_tests:
        print("[go test] running CPU unit tests (no -race, gcc unavailable on host)", flush=True)
        C.run_cmd([go, "test", "-count=1", "./internal/shim", "./internal/runtimejobs", "./internal/componentprotocol"], cwd=mc, env=env, timeout=1800)
        C.run_cmd([go, "test", "-count=1", "-timeout", "10m", "./internal/runtimeadapter", "-run", "Dialect|Llama|Rewrite"], cwd=mc, env=env, timeout=1800)
        C.run_cmd([go, "test", "-count=1", "./internal/dialect/..."], cwd=eng, env=env, timeout=1800)

    print("[go build] center, shim, dialect-cli, center-asr", flush=True)
    C.run_cmd([go, "build", "-trimpath", "-o", C.norm_fwd(bin_dir / "apexgod-model-center.exe"), "./cmd/apexgod-model-center"], cwd=mc, env=env, timeout=1800)
    C.run_cmd([go, "build", "-trimpath", "-o", C.norm_fwd(bin_dir / "apexgod-shim.exe"), "./cmd/apexgod-shim"], cwd=mc, env=env, timeout=1800)
    C.run_cmd([go, "build", "-trimpath", "-o", C.norm_fwd(bin_dir / "dialect-cli.exe"), "./cmd/dialect-cli"], cwd=eng, env=env, timeout=1800)

    post_asr_dir = lab / "post-asr"
    post_asr_dir.mkdir(parents=True, exist_ok=True)
    main_go = post_asr_dir / "main.go"
    if not main_go.is_file() or C.sha256_file(main_go) != POST_ASR_SHA:
        import shutil
        shutil.copy2(C.BUNDLE_DIR / "post_asr" / "main.go.txt", main_go)
    C.run_cmd(
        [go, "build", "-trimpath", "-o", C.norm_fwd(post_asr_dir / "center-asr.exe"), C.norm_fwd(main_go)],
        cwd=eng, env=env, timeout=1800,
    )

    if not args.skip_component_relink:
        staged_build = lab / "scripts" / "build_components_staged.py"
        if not staged_build.is_file():
            raise RuntimeError(f"{staged_build} missing; run init_lab.py first")
        C.run_cmd(
            [
                sys.executable, "-I", "-B", C.norm_fwd(staged_build),
                "--out-components", C.norm_fwd(lab / "components"),
                "--src-root", C.norm_fwd(lab / "downloads" / "src"),
                "--work", C.norm_fwd(lab / "component-build-work"),
                "--only", ",".join(C.DIALECT_COMPONENT_IDS),
            ],
            cwd=lab, env=env, timeout=7200, log_path=lab / "logs" / "build_go_components_relink.log",
        )

    if not args.skip_precheck_verify:
        suite_p = lab / "scripts" / "run_formal_suite.py"
        spec = importlib.util.spec_from_file_location("staged_run_formal_suite", str(suite_p))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        errs = mod.precheck()
        print("staged precheck() ->", errs)
        if errs:
            print("BUILD GO FAILED: precheck() reported issues (run build_components.py / build_go.py again after resolving)")
            return 1

    print(f"BUILD GO OK: binaries in {bin_dir} and {post_asr_dir}; precheck verified")
    return 0


if __name__ == "__main__":
    sys.exit(main())
