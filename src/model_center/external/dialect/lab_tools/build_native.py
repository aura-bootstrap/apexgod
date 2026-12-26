"""Build native components (Vulkan Loader, Whisper Vulkan, llama avx2, demucs PyInstaller) or import prebuilt ones."""
import argparse
import datetime as dt
import os
from pathlib import Path
import shutil
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

DEFAULT_VULKAN_SDK = "W:/QoderCN/tools/VulkanSDK-1.4.363.0"


def new_build_dir(lab: Path, step: str) -> Path:
    """Official build.ps1 scripts refuse pre-existing BuildDirectory and require W:/QoderCN/... or <repo>/build."""
    stamp = dt.datetime.now().strftime("%Y%m%d_%H%M%S")
    for i in range(50):
        suffix = f"_{i}" if i else ""
        cand = Path("W:/QoderCN") / f"{lab.name}_native_build" / f"{step}_{stamp}{suffix}"
        if not cand.exists():
            return cand  # MUST NOT mkdir here; build.ps1 creates it itself
    raise RuntimeError("could not allocate unique non-existing build directory under W:/QoderCN")


def copy_tree_replace(src: Path, dst: Path, allow_overwrite: bool) -> None:
    if not src.is_dir():
        raise RuntimeError(f"expected artifact directory missing: {src}")
    if dst.exists():
        if not allow_overwrite:
            raise RuntimeError(f"destination component directory already exists: {dst} (pass --overwrite to replace)")
        # dst is always inside our isolated lab components root; verify before rmtree.
        C.ensure_writable_lab_root(dst.parent.parent)
        shutil.rmtree(dst)
    dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copytree(src, dst)


def place_native_inputs(lab: Path, cache_dir: Path, proxy: str | None, no_proxy: bool) -> dict:
    ns = {s["name"]: s for s in C.load_data("native_sources.json")["sources"]}
    dl = lab / "downloads" / "native"
    dl.mkdir(parents=True, exist_ok=True)

    def fetch(name: str) -> Path:
        it = ns[name]
        dst = dl / name
        if C.file_matches(dst, it["bytes"], it["sha256"]):
            return dst
        if it.get("bundled_path"):
            src = C.BUNDLE_DIR / it["bundled_path"]
            C.link_or_copy(src, dst, mode="copy", force_copy=True)
            return dst
        C.download_file(it["url"], dst, expected_size=it["bytes"], expected_sha256=it["sha256"], proxy=proxy, no_proxy=no_proxy, timeout=120)
        return dst

    paths = {n: fetch(n) for n in ("vulkan-loader.tar.gz", "vulkan-headers.tar.gz", "whisper.tar.gz", "llama-fd27b20.tar.gz", "json.hpp", "json-LICENSE.MIT")}

    # DependencyRoot directories with exact file names expected by official build.ps1
    vl_deps = dl / "vl_deps"
    vl_deps.mkdir(parents=True, exist_ok=True)
    for k in ("vulkan-loader.tar.gz", "vulkan-headers.tar.gz"):
        C.link_or_copy(paths[k], vl_deps / k, mode="copy", force_copy=True)

    wh_deps = dl / "whisper_deps"
    wh_deps.mkdir(parents=True, exist_ok=True)
    for k in ("whisper.tar.gz", "json.hpp", "json-LICENSE.MIT"):
        C.link_or_copy(paths[k], wh_deps / k, mode="copy", force_copy=True)

    return {
        "vl_deps": vl_deps,
        "wh_deps": wh_deps,
        "llama_archive": paths["llama-fd27b20.tar.gz"],
    }


def run_ps1(ps1: Path, params: list[str], cwd: Path, log_path: Path) -> None:
    argv = ["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", C.norm_fwd(ps1)] + [C.norm_fwd(p) if isinstance(p, Path) else str(p).replace("\\", "/") for p in params]
    C.run_cmd(argv, cwd=cwd, env=C.base_env(), timeout=7200, log_path=log_path)


def build_demucs(lab: Path, repo: Path, overwrite: bool) -> None:
    venv_py = lab / "freeze-venv" / "Scripts" / "python.exe"
    if not venv_py.is_file():
        raise RuntimeError(f"freeze-venv python not found: {venv_py}; run setup_venvs.py (without --skip-freeze-venv) first")

    stage = lab / "demucs-freeze-stage"
    dist = lab / "demucs-freeze-dist"
    if stage.exists():
        shutil.rmtree(stage)
    stage.mkdir(parents=True)
    src_runner = repo / "src" / "model_center" / "external" / "timbre" / "model_center_frozen_runner.py"
    if not src_runner.is_file():
        raise RuntimeError(f"repo frozen runner source missing: {src_runner}")
    shutil.copy2(src_runner, stage / "model_center_frozen_runner.py")

    res_dir = stage / "resources" / "demucs"
    res_dir.mkdir(parents=True)
    for y in ("htdemucs.yaml", "htdemucs_ft.yaml"):
        shutil.copy2(C.BUNDLE_DIR / "assets" / "demucs" / y, res_dir / y)

    args = [
        str(venv_py), "-I", "-m", "PyInstaller", "--noconfirm", "--clean", "--onedir",
        "--name", "demucs-runner", "--distpath", C.norm_fwd(dist), "--workpath", C.norm_fwd(stage / "work"),
        "--specpath", C.norm_fwd(stage),
        "--collect-all", "demucs", "--collect-all", "torch", "--collect-all", "torchaudio",
        C.norm_fwd(stage / "model_center_frozen_runner.py"),
    ]
    C.run_cmd(args, cwd=stage, env=C.base_env(), timeout=3600, log_path=lab / "logs" / "demucs-pyinstaller.log")

    comp_dst = lab / "components" / "demucs-runner"
    copy_tree_replace(dist / "demucs-runner", comp_dst, allow_overwrite=overwrite)
    shutil.copytree(stage / "resources", comp_dst / "resources", dirs_exist_ok=True)

    staged_build = lab / "scripts" / "build_components_staged.py"
    C.run_cmd(
        [
            sys.executable, "-I", "-B", C.norm_fwd(staged_build),
            "--out-components", C.norm_fwd(lab / "components"),
            "--src-root", C.norm_fwd(lab / "downloads" / "src"),
            "--work", C.norm_fwd(lab / "component-build-work"),
            "--finalize-demucs", "--only", "__demucs_only__",
        ],
        cwd=lab, env=C.base_env(), timeout=1800, log_path=lab / "logs" / "demucs_finalize.log",
    )


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Build native components (vl, whisper Vulkan, llama avx2, demucs PyInstaller)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--repo", default="", help="repo root (default: install_info.json or auto-detect)")
    ap.add_argument("--only", default="vl,whisper,llama,demucs", help="comma-separated subset of vl,whisper,llama,demucs")
    ap.add_argument("--vulkan-sdk", default=DEFAULT_VULKAN_SDK)
    ap.add_argument("--llama-profile", default="avx2", choices=["baseline", "avx2"], help="sealed formal baseline uses avx2 (CPU llama); vulkan profile requires SPIRV-Headers and is not part of baseline")
    ap.add_argument("--import-from-lab", nargs="?", const=str(C.SEALED_LAB), default="",
                    help="copy prebuilt native component dirs from this lab instead of compiling (fast CPU-only alternative)")
    ap.add_argument("--overwrite", action="store_true", help="allow replacing existing component dirs inside this lab")
    ap.add_argument("--proxy", default="")
    ap.add_argument("--no-proxy", action="store_true")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    lab.mkdir(parents=True, exist_ok=True)
    repo = Path(args.repo).resolve() if args.repo else None
    if repo is None and (lab / "state" / "install_info.json").is_file():
        repo = Path(C.read_json(lab / "state" / "install_info.json")["repo"]).resolve()
    if repo is None:
        repo = C.find_repo_root()

    only = {s.strip() for s in args.only.split(",") if s.strip()}
    valid_only = {"vl", "whisper", "llama", "demucs"}
    if only - valid_only:
        raise RuntimeError(f"unknown --only values {only - valid_only}")

    ext_mc = repo / "src" / "model_center" / "external"
    ps_vl = ext_mc / "vulkan-loader" / "build.ps1"
    ps_wh = ext_mc / "whisper" / "batch" / "build.ps1"
    ps_ll = ext_mc / "llama" / "runtime" / "build.ps1"
    for p in (ps_vl, ps_wh, ps_ll):
        if not p.is_file():
            raise RuntimeError(f"official native build.ps1 not found: {p}")

    from_lab = Path(args.import_from_lab).resolve() if args.import_from_lab else None
    if from_lab is not None:
        mapping = {"whisper": "whisper-batch", "llama": "llama-runtime", "demucs": "demucs-runner"}
        for step, cid in mapping.items():
            if step not in only:
                continue
            src = from_lab / "components" / cid
            dst = lab / "components" / cid
            copy_tree_replace(src, dst, allow_overwrite=args.overwrite)
            print(f"[native import] {cid} copied from {from_lab} -> {dst}")
        return 0

    inputs = place_native_inputs(lab, lab / "downloads" / "native", args.proxy or None, args.no_proxy)
    vl_runtime = lab / "native-artifacts" / "vulkan-loader"

    if "vl" in only:
        bd = new_build_dir(lab, "vl")
        print(f"[vl] building Vulkan Loader via official build.ps1 BuildDirectory={bd} (not pre-created)", flush=True)
        run_ps1(ps_vl, ["-DependencyRoot", inputs["vl_deps"], "-BuildDirectory", bd], cwd=repo, log_path=lab / "logs" / "native_vl_build.log")
        copy_tree_replace(bd / "runtime", vl_runtime, allow_overwrite=True)
        print(f"[vl] runtime artifacts placed at {vl_runtime}")

    if "whisper" in only:
        if not (vl_runtime / "build-evidence.json").is_file():
            raise RuntimeError(
                f"Vulkan Loader runtime missing at {vl_runtime}; build it first with: "
                "build_native.py --lab-root <lab> --only vl"
            )
        bd = new_build_dir(lab, "whisper")
        print(f"[whisper] building Vulkan batch via official build.ps1 BuildDirectory={bd}", flush=True)
        params = [
            "-DependencyRoot", inputs["wh_deps"], "-BuildDirectory", bd,
            "-VulkanSdk", args.vulkan_sdk, "-VulkanLoader", vl_runtime,
        ]
        run_ps1(ps_wh, params, cwd=repo, log_path=lab / "logs" / "native_whisper_build.log")
        copy_tree_replace(bd / "components" / "whisper-batch", lab / "components" / "whisper-batch", allow_overwrite=args.overwrite)
        print(f"[whisper] installed into {lab / 'components' / 'whisper-batch'}")

    if "llama" in only:
        if args.llama_profile == "avx2":
            bd = new_build_dir(lab, "llama")
            print(f"[llama] building profile={args.llama_profile} via official build.ps1 BuildDirectory={bd}", flush=True)
            params = ["-SourceArchive", inputs["llama_archive"], "-BuildDirectory", bd, "-Profile", args.llama_profile]
            run_ps1(ps_ll, params, cwd=repo, log_path=lab / "logs" / "native_llama_build.log")
            copy_tree_replace(bd / "components" / "llama-runtime", lab / "components" / "llama-runtime", allow_overwrite=args.overwrite)
            print(f"[llama] installed into {lab / 'components' / 'llama-runtime'}")
        else:
            raise RuntimeError("baseline profile version string differs from sealed avx2 binding; use --llama-profile avx2 or rebind")

    if "demucs" in only:
        build_demucs(lab, repo, args.overwrite)
        print(f"[demucs] frozen and finalized at {lab / 'components' / 'demucs-runner'}")

    print("BUILD NATIVE OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
