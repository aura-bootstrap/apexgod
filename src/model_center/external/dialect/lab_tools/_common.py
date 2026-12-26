"""Shared helpers for dialect reproduction lab_tools. Compatible with python -I -B."""
from __future__ import annotations

import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

BUNDLE_DIR = Path(__file__).resolve().parent
DATA_DIR = BUNDLE_DIR / "data"

SEALED_LAB = Path("W:/QoderCN/dialect-lab")
QODERCN_ROOT = Path("W:/QoderCN")
FORBIDDEN_PORTS = {18120, 18121, 18122, 18220, 18221, 18222}
DEFAULT_PORT = 19531
DEFAULT_PROXY = "http://127.0.0.1:7897"

EXPECTED_ROUTE_KEYS = [
    "s2s", "cosy3", "qwen3tts", "scclone", "scseedvc",
    "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2",
]
EXTRA_DIR_KEYS = {
    "hubert", "whisper_tok", "astral", "campplus", "s3tok",
    "fm", "cs", "pr", "voc", "whisper", "sc_style",
}
PY_RUNTIME_IDS = [
    "py-runtime-cosy3", "py-runtime-ming3", "py-runtime-qwen3", "py-runtime-s2s",
    "py-runtime-sccosy-src", "py-runtime-sccosy-vc", "py-runtime-scseed-src",
    "py-runtime-scseed-vc", "py-runtime-soulx", "py-runtime-vevo2", "py-runtime-voxcpm",
]
DIALECT_COMPONENT_IDS = [
    "dialect-s2s-runner", "dialect-cosy3-runner", "dialect-qwen3-runner",
    "dialect-scseed-src-runner", "dialect-scseed-vc-runner",
    "dialect-sccosy-src-runner", "dialect-sccosy-vc-runner",
    "dialect-ming3-runner", "dialect-soulx-runner",
    "dialect-voxcpm-runner", "dialect-vevo2-runner",
]
LAB_SCRIPT_NAMES = [
    "lab_admin.py", "run_formal_suite.py", "run_formal_chunk.py", "run_formal_all_seq.py",
    "post_formal_pipeline.py", "post_effect_check.py", "summarize_formal_all.py",
    "run_mixed_gender_eval.py", "mg_effect_check.py", "mg_fixed_gt_eval.py",
    "mg_full_dub_asr.py", "rebuild_center_shim.py",
]


def ensure_utf8_stdout() -> None:
    for stream in (sys.stdout, sys.stderr):
        if hasattr(stream, "reconfigure"):
            try:
                stream.reconfigure(encoding="utf-8", errors="replace")
            except Exception:
                pass


def norm_fwd(p) -> str:
    return str(Path(p).resolve()).replace("\\", "/")


def win_path(p) -> str:
    return str(Path(p).resolve())


def utc_now_iso() -> str:
    return dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(p) -> str:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(4 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def file_matches(p, size: int | None = None, sha256: str | None = None) -> bool:
    p = Path(p)
    if not p.is_file():
        return False
    if size is not None and p.stat().st_size != size:
        return False
    if sha256 is not None and sha256_file(p) != sha256.lower():
        return False
    return True


def read_json(p):
    return json.loads(Path(p).read_text(encoding="utf-8"))


def write_json(p, obj) -> Path:
    p = Path(p)
    p.parent.mkdir(parents=True, exist_ok=True)
    txt = json.dumps(obj, ensure_ascii=False, indent=2) + "\n"
    assert "\ufffd" not in txt
    p.write_text(txt, encoding="utf-8", newline="\n")
    return p


def write_text(p, txt: str) -> Path:
    p = Path(p)
    p.parent.mkdir(parents=True, exist_ok=True)
    assert "\ufffd" not in txt
    p.write_text(txt, encoding="utf-8", newline="\n")
    return p


def load_data(name: str):
    return read_json(DATA_DIR / name)


def find_repo_root() -> Path:
    for p in [BUNDLE_DIR] + list(BUNDLE_DIR.parents):
        if (p / "src" / "model_center").is_dir():
            return p.resolve()
    raise RuntimeError("cannot locate repository root containing src/model_center")


def base_env(proxy: str | None = None) -> dict:
    env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"):
        env.pop(k, None)
    env["NO_PROXY"] = "127.0.0.1,localhost"
    env["no_proxy"] = "127.0.0.1,localhost"
    env["PYTHONIOENCODING"] = "utf-8"
    env["GOTOOLCHAIN"] = "go1.25.5"
    env["GOPROXY"] = "https://goproxy.cn,direct"
    env["GOFLAGS"] = "-mod=readonly"
    if proxy:
        env["HTTPS_PROXY"] = proxy
        env["HTTP_PROXY"] = proxy
    return env


def run_cmd(cmd: list, cwd=None, env: dict | None = None, timeout: int | None = None, check: bool = True, log_path=None):
    argv = [norm_fwd(a) if isinstance(a, Path) else str(a) for a in cmd]
    print("+", " ".join(argv), flush=True)
    if log_path is not None:
        log_path = Path(log_path)
        log_path.parent.mkdir(parents=True, exist_ok=True)
        with open(log_path, "w", encoding="utf-8", newline="\n") as lf:
            lf.write("argv=" + json.dumps(argv, ensure_ascii=False) + " cwd=" + str(cwd) + "\n")
            lf.flush()
            p = subprocess.run(
                argv, cwd=str(cwd) if cwd is not None else None, env=env,
                stdout=lf, stderr=subprocess.STDOUT, timeout=timeout,
            )
            txt = log_path.read_text(encoding="utf-8", errors="replace")
            cp = subprocess.CompletedProcess(argv, p.returncode, txt, "")
    else:
        p = subprocess.run(
            argv, cwd=str(cwd) if cwd is not None else None, env=env,
            capture_output=True, timeout=timeout,
        )
        out = (p.stdout or b"").decode("utf-8", errors="replace")
        err = (p.stderr or b"").decode("utf-8", errors="replace")
        cp = subprocess.CompletedProcess(argv, p.returncode, out, err)
    if check and cp.returncode != 0:
        tail_out = (cp.stdout or "")[-3000:]
        tail_err = (cp.stderr or "")[-3000:]
        raise RuntimeError(f"command failed rc={cp.returncode}: {argv}\n--- stdout tail ---\n{tail_out}\n--- stderr tail ---\n{tail_err}")
    return cp


def _opener_for(proxy: str | None):
    if proxy:
        return urllib.request.build_opener(urllib.request.ProxyHandler({"http": proxy, "https": proxy}))
    return urllib.request.build_opener(urllib.request.ProxyHandler({}))


def download_file(
    url: str,
    dst,
    expected_size: int | None = None,
    expected_sha256: str | None = None,
    proxy: str | None = None,
    no_proxy: bool = False,
    timeout: int = 60,
    retries_per_mode: int = 2,
) -> Path:
    """Download with .part resume, size+sha256 verification, direct then proxy fallback."""
    dst = Path(dst)
    if file_matches(dst, expected_size, expected_sha256):
        return dst
    dst.parent.mkdir(parents=True, exist_ok=True)
    part = dst.with_name(dst.name + ".part")

    if no_proxy:
        modes = [None]
    elif proxy:
        modes = [proxy, None]
    else:
        modes = [None, DEFAULT_PROXY]

    last_err = None
    for mode in modes:
        label = mode or "direct"
        for attempt in range(1, retries_per_mode + 1):
            try:
                pos = part.stat().st_size if part.exists() else 0
                if expected_size is not None and pos > expected_size:
                    part.unlink()
                    pos = 0
                headers = {"User-Agent": "apexgod-dialect-repro/1.0"}
                if pos > 0:
                    headers["Range"] = f"bytes={pos}-"
                req = urllib.request.Request(url, headers=headers)
                opener = _opener_for(mode)
                with opener.open(req, timeout=timeout) as resp:
                    code = getattr(resp, "status", None) or resp.getcode()
                    append = (pos > 0 and code == 206)
                    wmode = "ab" if append else "wb"
                    with open(part, wmode) as f:
                        while True:
                            chunk = resp.read(1 << 20)
                            if not chunk:
                                break
                            f.write(chunk)
                if not file_matches(part, expected_size, expected_sha256):
                    raise RuntimeError(
                        f"digest/size mismatch after download ({label}): size={part.stat().st_size} "
                        f"expected_size={expected_size} sha256={sha256_file(part)} expected_sha={expected_sha256}"
                    )
                os.replace(part, dst)
                print(f"[download ok] {url} -> {dst} ({label})", flush=True)
                return dst
            except Exception as e:  # noqa: BLE001
                last_err = e
                print(f"[download retry] {url} via {label} attempt={attempt} err={e}", flush=True)
                time.sleep(2.0)
    raise RuntimeError(f"failed to download {url} -> {dst}: {last_err}")


def http_json(method: str, url: str, body=None, timeout: int = 120):
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(url, data=data, method=method, headers={"Content-Type": "application/json"})
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(req, timeout=timeout) as r:
        raw = r.read()
        return json.loads(raw.decode("utf-8")) if raw else {}


def find_uv() -> Path:
    w = shutil.which("uv")
    if w and Path(w).is_file():
        return Path(w)
    cands = [
        Path.home() / ".local" / "bin" / "uv.exe",
        Path.home() / ".cargo" / "bin" / "uv.exe",
        Path.home() / ".pyenv" / "pyenv-win" / "shims" / "uv.exe",
    ]
    for c in cands:
        if c.is_file():
            return c
    raise RuntimeError("uv not found in PATH or ~/.local/bin; install uv first (https://docs.astral.sh/uv/)")


def find_go() -> Path:
    p = Path(r"C:\Program Files\Go\bin\go.exe")
    if p.is_file():
        return p
    w = shutil.which("go")
    if w:
        return Path(w)
    raise RuntimeError("go.exe not found; install Go (GOTOOLCHAIN=go1.25.5)")


def find_python312() -> Path:
    try:
        cp = subprocess.run(
            [norm_fwd(find_uv()), "python", "find", "3.12"],
            capture_output=True, env=base_env(), timeout=60,
        )
        if cp.returncode == 0:
            s = (cp.stdout or b"").decode("utf-8", errors="replace").strip().splitlines()
            if s and Path(s[-1].strip()).is_file():
                return Path(s[-1].strip())
    except Exception:
        pass
    pyenv_versions = Path.home() / ".pyenv" / "pyenv-win" / "versions"
    if pyenv_versions.is_dir():
        for d in sorted(pyenv_versions.glob("3.12*"), reverse=True):
            py = d / "python.exe"
            if py.is_file():
                return py
    w = shutil.which("python")
    if w:
        cp = subprocess.run([w, "-c", "import sys; print(sys.version_info[:2])"], capture_output=True)
        if b"(3, 12)" in (cp.stdout or b""):
            return Path(w)
    raise RuntimeError("Python 3.12 not found; run `uv python install 3.12` first")


def find_system_python(explicit: str | None = None) -> Path:
    if explicit:
        p = Path(explicit)
        if p.is_file():
            return p.resolve()
        raise RuntimeError(f"--system-python not found: {explicit}")
    for c in (Path(r"C:\Python314\python.exe"), Path(r"C:\Python313\python.exe"), Path(r"C:\Python312\python.exe")):
        if c.is_file():
            return c
    w = shutil.which("python")
    return Path(w).resolve() if w else Path(sys.executable).resolve()


def detect_ffmpeg_dir(explicit: str | None = None) -> Path:
    cands = []
    if explicit:
        cands.append(Path(explicit))
    env_fb = os.environ.get("FFMPEG_BIN")
    if env_fb:
        cands.append(Path(env_fb))
    lad = os.environ.get("LOCALAPPDATA")
    if lad:
        cands.append(Path(lad) / "Programs" / "ApexgodUser" / "assets" / "runtime_bins" / "ffmpeg")
    w = shutil.which("ffmpeg")
    if w:
        cands.append(Path(w).resolve().parent)
    for c in cands:
        if (c / "ffmpeg.exe").is_file() and (c / "ffprobe.exe").is_file():
            return c.resolve()
    raise RuntimeError(f"ffmpeg.exe + ffprobe.exe directory not found (tried {cands}); pass --ffmpeg-bin")


def port_listener_pid(port: int) -> int | None:
    p = subprocess.run(["netstat", "-ano", "-p", "tcp"], capture_output=True, timeout=30)
    txt = (p.stdout or b"").decode("ascii", errors="ignore")
    suffix = f":{int(port)}"
    for line in txt.splitlines():
        parts = line.split()
        if len(parts) >= 5 and parts[3].upper() == "LISTENING" and parts[1].endswith(suffix):
            try:
                return int(parts[4])
            except ValueError:
                continue
    return None


def pid_exe(pid: int) -> str:
    ps = f"(Get-CimInstance Win32_Process -Filter 'ProcessId={int(pid)}').ExecutablePath"
    r = subprocess.run(
        ["powershell", "-NoProfile", "-Command", ps], capture_output=True, timeout=30,
    )
    return (r.stdout or b"").decode("utf-8", errors="replace").strip()


def validate_port(port: int) -> int:
    port = int(port)
    if port in FORBIDDEN_PORTS:
        raise RuntimeError(f"port {port} is forbidden (formal 18120-18122 / isolated 18220-18222)")
    if not (1024 <= port <= 65535):
        raise RuntimeError(f"port {port} out of allowed range 1024..65535")
    return port


def validate_new_lab_root(lab_root, repo=None, sealed_lab=SEALED_LAB) -> Path:
    p = Path(lab_root).resolve()
    q = QODERCN_ROOT.resolve()
    if p == q or q not in p.parents:
        raise RuntimeError(f"--lab-root must be a NEW subdirectory under {q} (got {p})")
    tools = (q / "tools").resolve()
    if p == tools or tools in p.parents:
        raise RuntimeError(f"--lab-root must not be inside {tools}")
    sp = Path(sealed_lab).resolve()
    if p == sp or sp in p.parents:
        raise RuntimeError(f"--lab-root must not be the sealed lab or inside it ({sp}); sealed lab is READ-ONLY")
    if repo is not None:
        rp = Path(repo).resolve()
        if p == rp or rp in p.parents or p in rp.parents:
            raise RuntimeError(f"--lab-root {p} overlaps repository {rp}")
    return p


def ensure_writable_lab_root(lab_root) -> Path:
    """Reject writes into the sealed lab or its subdirectories, and inside the git repo."""
    p = Path(lab_root).resolve()
    sp = SEALED_LAB.resolve()
    if p == sp or sp in p.parents:
        raise RuntimeError(f"refusing to write into sealed READ-ONLY lab: {p} (sealed={sp})")
    try:
        rp = find_repo_root()
        if p == rp or rp in p.parents:
            raise RuntimeError(f"refusing to use a directory inside the git repo as lab root: {p}")
    except RuntimeError as e:
        if "refusing to use" in str(e):
            raise
    return p


def link_or_copy(src, dst, mode: str = "hardlink", force_copy: bool = False) -> Path:
    src = Path(src)
    dst = Path(dst)
    if not src.is_file():
        raise FileNotFoundError(f"source file missing: {src}")
    dst.parent.mkdir(parents=True, exist_ok=True)
    if dst.exists():
        try:
            if os.path.samefile(src, dst):
                return dst
        except OSError:
            pass
        dst.unlink()
    use_link = (mode == "hardlink") and not force_copy
    if use_link:
        try:
            os.link(src, dst)
            return dst
        except OSError:
            pass
    shutil.copy2(src, dst)
    return dst


def ledger_routes(repo) -> list[str]:
    led = read_json(Path(repo) / "src" / "model_center" / "external" / "dialect" / "dialect_experiment_ledger.json")
    routes = led.get("routes") or {}
    return sorted(routes.keys())


def load_install_info(lab_root) -> dict:
    lab = Path(lab_root).resolve()
    p = lab / "state" / "install_info.json"
    if p.is_file():
        return read_json(p)
    p2 = lab / "repro_config.json"
    if p2.is_file():
        return read_json(p2)
    raise RuntimeError(f"install_info.json / repro_config.json missing under {lab}; run init_lab.py first")


def assert_forward_argv(argv: list[str]) -> None:
    bad = [a for a in argv if "\\" in a]
    if bad:
        raise RuntimeError(f"backslash found in command-line arguments (must use forward slashes): {bad}")
