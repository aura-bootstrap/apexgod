"""Manage isolated dialect lab center lifecycle and deterministic scene bindings.

Safety: only stops processes whose executable path or command line belongs to
W:\\QoderCN\\dialect-lab. Never touches formal or other isolated centers.
"""
from pathlib import Path
import hashlib
import json
import os
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request

LAB = Path(r"W:\QoderCN\dialect-lab")
STATE = LAB / "state"
LOGS = LAB / "logs"
PORT = 19531
BASE = f"http://127.0.0.1:{PORT}"
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def http_json(method, path, body=None, timeout=120):
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(BASE + path, data=data, method=method, headers={"Content-Type": "application/json"})
    with OPENER.open(req, timeout=timeout) as r:
        raw = r.read()
        return json.loads(raw.decode("utf-8")) if raw else {}


def _port_listener_pid(port=PORT):
    r = subprocess.run(["netstat", "-ano", "-p", "tcp"], capture_output=True, text=True)
    for line in (r.stdout or "").splitlines():
        parts = line.split()
        if len(parts) >= 5 and parts[3].upper() == "LISTENING" and parts[1].endswith(f":{port}"):
            try:
                return int(parts[4])
            except ValueError:
                continue
    return None


def _pid_exe(pid):
    r = subprocess.run(
        ["powershell", "-NoProfile", "-Command", f"(Get-CimInstance Win32_Process -Filter 'ProcessId={int(pid)}').ExecutablePath"],
        capture_output=True, text=True,
    )
    return (r.stdout or "").strip()


def _is_lab_exe(path):
    return bool(path) and path.replace("/", "\\").lower().startswith("w:\\qodercn\\dialect-lab")


def stop_lab_processes():
    ps = (
        "$roots = @('W:\\QoderCN\\dialect-lab'); "
        "Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and ("
        "($_.ExecutablePath -and $_.ExecutablePath.StartsWith('W:\\QoderCN\\dialect-lab', [StringComparison]::OrdinalIgnoreCase)) -or "
        "($_.CommandLine -and $_.CommandLine.Contains('W:\\QoderCN\\dialect-lab') -and ($_.Name -match 'apexgod|dialect|python'))) } | "
        "ForEach-Object { Write-Output $_.ProcessId }"
    )
    r = subprocess.run(["powershell", "-NoProfile", "-Command", ps], capture_output=True, text=True)
    pids = []
    for line in r.stdout.splitlines():
        line = line.strip()
        if line.isdigit():
            pid = int(line)
            if pid != os.getpid():
                pids.append(pid)
    for pid in pids:
        subprocess.run(["taskkill", "/PID", str(pid), "/T", "/F"], capture_output=True)
    deadline = time.time() + 30
    while time.time() < deadline:
        lid = _port_listener_pid()
        if lid is None:
            return
        exe = _pid_exe(lid)
        if _is_lab_exe(exe):
            subprocess.run(["taskkill", "/PID", str(lid), "/T", "/F"], capture_output=True)
            time.sleep(1.5)
        else:
            raise RuntimeError(f"port {PORT} held by non-lab pid={lid} exe={exe!r}; refusing to kill")
    raise RuntimeError(f"port {PORT} still occupied after stop_lab_processes")


def start_center():
    STATE.mkdir(parents=True, exist_ok=True)
    LOGS.mkdir(parents=True, exist_ok=True)
    lid = _port_listener_pid()
    if lid is not None:
        exe0 = _pid_exe(lid)
        if not _is_lab_exe(exe0):
            raise RuntimeError(f"port {PORT} held by non-lab pid={lid} exe={exe0!r}")
        try:
            http_json("GET", "/api/state", timeout=5)
        except Exception as e:
            raise RuntimeError(f"lab center pid={lid} listening on {PORT} but /api/state failed: {e}; stop first")
        (STATE / "center.pid").write_text(str(lid), encoding="utf-8")
        print(f"center already up pid={lid} (adopted existing lab listener)", flush=True)
        return lid
    idir = STATE / "integration"
    idir.mkdir(exist_ok=True)
    exe = str(LAB / "bin" / "apexgod-model-center.exe")
    args = [
        exe,
        "--listen", f"127.0.0.1:{PORT}",
        "--root", str((LAB / "assets").resolve()),
        "--root-kind", "installed",
        "--state-dir", str(STATE.resolve()),
        "--data", str((STATE / "model-center").resolve()),
        "--install-root", str((LAB / "assets").resolve()),
        "--component-root", str((LAB / "components").resolve()),
        "--integration-data", str(idir.resolve()),
    ]
    out_log = open(LOGS / "lab-center.out.log", "a", encoding="utf-8")
    err_log = open(LOGS / "lab-center.err.log", "a", encoding="utf-8")
    env = dict(os.environ)
    env["APEXGOD_ASSETS_MANIFEST"] = str((STATE / "assets_manifest.json").resolve())
    env["HF_HUB_OFFLINE"] = "1"
    env["TRANSFORMERS_OFFLINE"] = "1"
    proc = subprocess.Popen(args, cwd=str(LAB / "bin"), stdout=out_log, stderr=err_log, env=env, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
    try:
        for _ in range(120):
            if proc.poll() is not None:
                raise RuntimeError(f"lab center child pid={proc.pid} exited early rc={proc.returncode}; check logs/lab-center.err.log")
            try:
                http_json("GET", "/api/state", timeout=3)
                real_lid = _port_listener_pid()
                if real_lid == proc.pid:
                    (STATE / "center.pid").write_text(str(proc.pid), encoding="utf-8")
                    print(f"center up pid={proc.pid}", flush=True)
                    return proc.pid
                if real_lid is not None and real_lid != proc.pid:
                    raise RuntimeError(f"port {PORT} listener pid={real_lid} != spawned pid={proc.pid}; stop stale listener first")
            except RuntimeError:
                raise
            except Exception:
                pass
            time.sleep(0.5)
    finally:
        if proc.poll() is not None:
            out_log.close()
            err_log.close()
    raise RuntimeError("lab center did not become healthy; check logs/lab-center.err.log")


def wait_inventory_ready(timeout_s=300):
    t0 = time.time()
    while time.time() - t0 < timeout_s:
        st = http_json("GET", "/api/state")
        inv_id = st.get("last_complete_inventory") or ""
        reg = st.get("registry") or {}
        storage_err = st.get("storage_error") or ""
        if inv_id and not storage_err and not reg.get("error"):
            # Ensure an inventory scan has finished for this registry revision
            try:
                inv = http_json("GET", f"/api/inventories/{inv_id}")
                if inv.get("complete") and not inv.get("stale"):
                    return inv_id
            except urllib.error.HTTPError:
                pass
        time.sleep(3)
    raise RuntimeError("inventory not ready within timeout")


def component_ref(cid, protocol):
    mpath = LAB / "components" / cid / "manifest.json"
    raw = mpath.read_bytes()
    m = json.loads(raw.decode("utf-8"))
    assert protocol in m["protocols"], f"{cid} manifest lacks {protocol}: {m['protocols']}"
    return {
        "id": cid,
        "version": m["version"],
        "manifest_sha256": hashlib.sha256(raw).hexdigest(),
        "protocol": protocol,
    }


def files_for(inv_id, model_id, pred):
    out = []
    cursor = ""
    while True:
        q = f"?limit=200" + (f"&cursor={cursor}" if cursor else "")
        page = http_json("GET", f"/api/inventories/{inv_id}/models/{model_id}/files{q}")
        for f in page.get("files") or []:
            if pred(f):
                out.append({"model_id": model_id, "file_id": f["id"]})
        cursor = page.get("next_cursor") or ""
        if not cursor:
            break
    return out


def put_binding(scene, comp_ref, files, device, inv_id):
    b = http_json("GET", "/api/bindings")
    req = {
        "expected_revision": b["revision"],
        "inventory_id": inv_id,
        "files": files,
        "component": comp_ref,
        "device": device,
    }
    return http_json("PUT", f"/api/bindings/{scene}", req)



def verify_component(cid):
    ref = component_ref(cid, "apexgod.whispercpp.batch/v1") if cid == "whisper-batch" else None
    mpath = LAB / "components" / cid / "manifest.json"
    ver = json.loads(mpath.read_text(encoding="utf-8"))["version"]
    op = http_json("POST", "/api/operations/verify-component", {"component_id": cid, "version": ver})
    oid = op["id"]
    for _ in range(300):
        cur = http_json("GET", f"/api/operations/{oid}")
        if cur.get("status") in ("completed", "failed", "cancelled"):
            print(f"verify-component {cid}: {cur.get('status')}", flush=True)
            return cur.get("status") == "completed"
        time.sleep(1)
    raise RuntimeError(f"verify-component {cid} timeout")

def bind_all():
    inv_id = wait_inventory_ready()
    print("inventory ready:", inv_id, flush=True)
    # Let startup autoBind perform its one-time Verify caching first (avoids duplicate full component hashing).
    for _ in range(30):
        caps0 = http_json("GET", "/api/integration/runtime-capabilities")
        states0 = {c["scene"]: c["state"] for c in caps0.get("capabilities", [])}
        if states0.get("timbre.separate") != "missing_binding":
            break
        time.sleep(2)
    time.sleep(3)

    # timbre.separate -> demucs-runner on cuda
    f_demucs = files_for(inv_id, "demucs", lambda f: f["path"].lower().endswith("955717e8.safetensors"))
    assert len(f_demucs) == 1, f_demucs
    put_binding("timbre.separate", component_ref("demucs-runner", "apexgod.demucs.cli/v1"), f_demucs, "cuda", inv_id)

    # highlight.transcribe -> whisper-batch v4 vulkan
    f_asr = files_for(inv_id, "whisper-asr", lambda f: f["path"].endswith("ggml-large-v3-turbo.bin"))
    assert len(f_asr) == 1, f_asr
    f_vad = files_for(inv_id, "whisper-vad", lambda f: f["path"].endswith("ggml-silero-v5.1.2.bin"))
    if len(f_vad) == 1:
        f_asr = f_asr + f_vad
        print("highlight.transcribe binding includes whisper-vad", flush=True)
    put_binding("highlight.transcribe", component_ref("whisper-batch", "apexgod.whispercpp.batch/v1"), f_asr, "vulkan", inv_id)

    # dialect.rewrite -> llama-runtime avx2 with local-text 7B 2-shard
    f_txt = files_for(inv_id, "local-text", lambda f: "qwen2.5-7b-instruct-q4_k_m" in f["path"])
    assert len(f_txt) == 2, f_txt
    put_binding("dialect.rewrite", component_ref("llama-runtime", "subtitle_rewrite/v1"), f_txt, "cpu", inv_id)

    # Explicitly bind dialect audio/rewrite scenes to current verified manifests.
    dialect_bindings = [
        ("dialect.s2s", "dialect-s2s-runner", "dialect_s2s/v1",
         ["seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus", "py-runtime-s2s"], "cuda"),
        ("dialect.tts-clone", "dialect-cosy3-runner", "dialect_tts_clone/v1",
         ["cosyvoice3", "cosyvoice3-blanken", "py-runtime-cosy3"], "cuda"),
        ("dialect.tts-native", "dialect-qwen3-runner", "dialect_tts_native/v1",
         ["qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-qwen3"], "cuda"),
        ("dialect.tts-scseed-src", "dialect-scseed-src-runner", "dialect_scseed_src/v1",
         ["qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-scseed-src"], "cuda"),
        ("dialect.vc-scseed", "dialect-scseed-vc-runner", "dialect_scseed_vc/v1",
         ["seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "campplus", "py-runtime-scseed-vc"], "cuda"),
        ("dialect.tts-sccosy-src", "dialect-sccosy-src-runner", "dialect_sccosy_src/v1",
         ["qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-sccosy-src"], "cuda"),
        ("dialect.vc-sccosy", "dialect-sccosy-vc-runner", "dialect_sccosy_vc/v1",
         ["cosyvoice3", "cosyvoice3-blanken", "py-runtime-sccosy-vc"], "cuda"),
    ]
    dialect_bindings = [
        b for b in dialect_bindings
        if (LAB / "components" / b[1] / "manifest.json").is_file()
        and all((LAB / "assets" / "models" / mid).is_dir() for mid in b[3] if mid.startswith("py-runtime-"))
    ]
    _extra_candidates = [
        ("dialect.tts-ming3", "dialect-ming3-runner", "dialect_tts_ming3/v1", ["ming3-tts-05b", "py-runtime-ming3"], "cuda"),
        ("dialect.tts-soulx", "dialect-soulx-runner", "dialect_tts_soulx/v1", ["soulx-podcast-dialect", "s3speech-codec", "py-runtime-soulx"], "cuda"),
        ("dialect.tts-voxcpm", "dialect-voxcpm-runner", "dialect_tts_voxcpm/v1", ["voxcpm2", "py-runtime-voxcpm"], "cuda"),
        ("dialect.tts-vevo2", "dialect-vevo2-runner", "dialect_tts_vevo2/v1", ["vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok", "vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style", "py-runtime-vevo2"], "cuda"),
    ]
    for _b in _extra_candidates:
        _scene, _cid, _proto, _mids, _dev = _b
        if any(_eb[0] == _scene for _eb in dialect_bindings):
            continue
        if not (LAB / "components" / _cid / "manifest.json").is_file():
            continue
        if not all((LAB / "assets" / "models" / mid).is_dir() for mid in _mids):
            continue
        if not all(files_for(inv_id, mid, lambda f: f.get("evidence") == "recognized_by_rule") for mid in _mids):
            print(f"skip incomplete binding candidate {_scene}", flush=True)
            continue
        dialect_bindings.append(_b)
    for scene, cid, proto, mids, dev in dialect_bindings:
        flist = []
        for mid in mids:
            got = files_for(inv_id, mid, lambda f: f.get("evidence") == "recognized_by_rule")
            if not got:
                raise RuntimeError(f"no recognized files for model {mid}")
            flist.extend(got)
        put_binding(scene, component_ref(cid, proto), flist, dev, inv_id)

    # Verify capabilities; run explicit verify-component only for components not yet verified/cached.
    scene_comp = {
        "timbre.separate": "demucs-runner",
        "highlight.transcribe": "whisper-batch",
        "dialect.rewrite": "llama-runtime",
    }
    for scene, cid, _proto, _mids, _dev in dialect_bindings:
        scene_comp[scene] = cid
    verified_once = set()
    for i in range(60):
        caps = http_json("GET", "/api/integration/runtime-capabilities")
        cdict = {c["scene"]: c for c in caps.get("capabilities", [])}
        want = list(scene_comp.keys())
        states = {s: (cdict.get(s, {}).get("state"), cdict.get(s, {}).get("reason")) for s in want}
        print("cap states:", json.dumps(states, ensure_ascii=False), flush=True)
        if all(states[s][0] == "available" for s in want):
            (STATE / "verified-capabilities.json").write_text(json.dumps(caps, ensure_ascii=False, indent=2), encoding="utf-8")
            print("highlight.transcribe vad_enabled=", cdict.get("highlight.transcribe", {}).get("vad_enabled"), flush=True)
            return states
        if i >= 15 and i % 10 == 5:
            for s in want:
                cid = scene_comp[s]
                if states[s][0] != "available" and cid not in verified_once:
                    verified_once.add(cid)
                    verify_component(cid)
        time.sleep(4)
    (STATE / "unready-capabilities.json").write_text(json.dumps(caps, ensure_ascii=False, indent=2), encoding="utf-8")
    raise RuntimeError("not all required dialect scenes became available")


def main():
    cmd = sys.argv[1] if len(sys.argv) > 1 else "restart"
    if cmd in ("restart", "start"):
        stop_lab_processes()
        start_center()
    if cmd in ("restart", "bind"):
        states = bind_all()
        print("ALL_REQUIRED_SCENES_AVAILABLE", json.dumps(states, ensure_ascii=False), flush=True)
    if cmd == "status":
        caps = http_json("GET", "/api/integration/runtime-capabilities")
        print(json.dumps({c["scene"]: (c["state"], c.get("reason", "")) for c in caps.get("capabilities", [])}, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
