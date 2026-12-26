"""Offline bundle self-check. Pure CPU, no network, no GPU, never touches any lab or port."""
import argparse
import ast
import json
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

FORBIDDEN_SUFFIXES = {
    ".go", ".exe", ".dll", ".pyc", ".pyo", ".mp4", ".mp3", ".zip", ".7z", ".tar", ".gz",
    ".bin", ".safetensors", ".pth", ".onnx", ".gguf", ".pt", ".ckpt",
}
ALLOWED_WAV_DIR = Path("bundled_models") / "vevo2-sc-style"


def check(cond: bool, msg: str, errors: list[str]) -> None:
    if not cond:
        errors.append(msg)


def main() -> int:
    ap = argparse.ArgumentParser(description="Offline self-check for dialect lab_tools bundle")
    ap.add_argument("--require-guide", action="store_true", help="also require TEN_SCHEMES_TECHNICAL_GUIDE.md in docs/dialect")
    args = ap.parse_args()

    errors: list[str] = []
    LT = C.BUNDLE_DIR
    repo = C.find_repo_root()
    ed = repo / "src" / "model_center" / "external" / "dialect"

    # 1. Python syntax + JSON validity + encoding/BOM/suffix hygiene
    json_cache = {}
    for p in sorted(LT.rglob("*")):
        rel = p.relative_to(LT)
        if p.is_dir():
            check(p.name not in ("__pycache__", "bin"), f"forbidden directory in bundle: {rel}", errors)
            continue
        check(p.suffix.lower() not in FORBIDDEN_SUFFIXES, f"forbidden suffix in bundle: {rel}", errors)
        if p.suffix.lower() == ".wav":
            check(rel.parent == ALLOWED_WAV_DIR, f"wav outside allowed bundled dir: {rel}", errors)
        raw = p.read_bytes()
        if p.suffix.lower() in (".py", ".json", ".md", ".txt", ".yaml", ".mit"):
            check(not raw.startswith(b"\xef\xbb\xbf"), f"UTF-8 BOM present: {rel}", errors)
            try:
                txt = raw.decode("utf-8")
            except UnicodeDecodeError as e:
                errors.append(f"not valid UTF-8: {rel}: {e}")
                continue
            check("\ufffd" not in txt, f"U+FFFD replacement char in {rel}", errors)
            if p.suffix.lower() == ".py":
                try:
                    ast.parse(txt, filename=str(rel))
                except SyntaxError as e:
                    errors.append(f"SyntaxError in {rel}: {e}")
            if p.suffix.lower() == ".json":
                try:
                    json_cache[str(rel).replace("\\", "/")] = json.loads(txt)
                except Exception as e:  # noqa: BLE001
                    errors.append(f"invalid JSON {rel}: {e}")

    def J(name: str):
        key = f"data/{name}"
        if key not in json_cache:
            json_cache[key] = C.load_data(name)
        return json_cache[key]

    # 2. Weight manifest closure (99 non-runtime = 90 URL + 9 bundled, 11 py-runtime, total 110)
    wm = J("weight_manifest_110.json")
    expected = wm["expected"]
    r2m = wm["rel_to_model_id"]
    url_files = wm["url_weight_files"]
    b_files = wm["bundled_weight_files"]
    py_ids = wm["py_runtime_ids"]
    bsrc = wm["bundled_file_sources"]
    check(wm["total_entries"] == 110, "wm.total_entries != 110", errors)
    check(len(expected) == 99 and len(r2m) == 99, "expected / rel_to_model_id count != 99", errors)
    check(len(url_files) == 90, f"url_weight_files count != 90: {len(url_files)}", errors)
    check(len(b_files) == 9, f"bundled_weight_files count != 9: {len(b_files)}", errors)
    check(set(b_files) | {"seed-vc-v2/vc_wrapper.yaml"} == set(bsrc.keys()), "bundled_file_sources keys mismatch", errors)
    check(len(bsrc) == 10, "bundled_file_sources != 10 entries", errors)
    check(len(py_ids) == 11, "py_runtime_ids != 11", errors)
    check(set(url_files) - set(bsrc.keys()) | set(bsrc.keys()) == set(expected.keys()), "url+bundled != 99 expected", errors)
    check(len(set(url_files) | set(bsrc.keys())) == 99, "url and bundled weight rel sets overlap unexpectedly", errors)

    weights_urls = J("weights_urls.json")
    check(set(url_files) == set(weights_urls.keys()), "weights_urls keys != url_weight_files", errors)
    for rel, u in weights_urls.items():
        exp = expected.get(rel) or {}
        check(u.get("sha256") == exp.get("sha256"), f"weights_urls sha mismatch for {rel}", errors)
        sz = u.get("size", u.get("bytes"))
        check(sz == exp.get("bytes"), f"weights_urls size mismatch for {rel}", errors)
        check(str(u.get("url", "")).startswith("https://"), f"weights_urls non-https url for {rel}", errors)

    for rel, brel in bsrc.items():
        bp = LT / brel
        check(bp.is_file(), f"bundled file missing on disk: {brel}", errors)
        if bp.is_file():
            exp = expected.get(rel) or {}
            check(C.sha256_file(bp) == exp.get("sha256"), f"bundled sha256 mismatch for {rel}", errors)
            check(bp.stat().st_size == exp.get("bytes"), f"bundled size mismatch for {rel}", errors)

    # 3. py-runtime -> venv mapping and venv locks
    p2v = J("py_runtime_to_venv.json")
    vl = J("venvs_lock.json")
    check(len(p2v) == 11 and set(p2v.keys()) == set(py_ids), "py_runtime_to_venv keys != 11 py_runtime_ids", errors)
    check(len(vl) == 7 and set(p2v.values()) == set(vl.keys()), "py_runtime_to_venv values do not map onto 7 venv locks", errors)
    for vname, v in vl.items():
        pkgs = v.get("packages") or {}
        check(v.get("torch_version") in pkgs.values() or pkgs.get("torch") == v.get("torch_version"), f"{vname} torch_version mismatch", errors)
        check(str(v.get("cu_tag", "")).startswith("cu"), f"{vname} cu_tag unexpected: {v.get('cu_tag')}", errors)

    # 4. Vendor sources lock
    vsl = J("vendor_sources_lock.json")
    vsrcs = {s["key"]: s for s in vsl["sources"]}
    check(len(vsrcs) == 10, f"vendor sources count != 10: {len(vsrcs)}", errors)
    for k, s in vsrcs.items():
        nfiles = len(s.get("files") or {})
        check(nfiles > 0, f"vendor {k} has zero files", errors)
        if s.get("alias_of"):
            check(s["alias_of"] in vsrcs, f"vendor {k} alias_of unknown {s['alias_of']}", errors)
            base = vsrcs[s["alias_of"]]
            for rel, rec in s["files"].items():
                check(rel in base["files"] and base["files"][rel]["sha256"] == rec["sha256"],
                      f"alias {k} file {rel} sha mismatch vs base", errors)
        elif s.get("kind") == "github_zip_with_local_patches":
            stubs = s.get("local_stubs") or {}
            check(len(stubs) == 7, f"amphion local_stubs != 7 ({len(stubs)})", errors)
            check(set(stubs).issubset(set(s["files"].keys())), "amphion local_stubs keys not subset of files", errors)
            for sk, sv in stubs.items():
                check(C.sha256_bytes(sv["content_utf8"].encode("utf-8")) == s["files"][sk]["sha256"],
                      f"amphion stub sha mismatch for {sk}", errors)
    check(len(vsrcs["amphion"]["files"]) == 22, "amphion files != 22", errors)
    check(len(vsrcs["s3tokenizer_wheel"]["files"]) == 15, "s3tokenizer files != 15", errors)
    check(len(vsrcs["whisper_pkg_alias"]["files"]) == 18, "whisper_pkg_alias files != 18", errors)

    # 5. Native sources bundled files
    ns = J("native_sources.json")["sources"]
    check(len(ns) == 6, "native_sources != 6 entries", errors)
    for item in ns:
        if item.get("bundled_path"):
            bp = LT / item["bundled_path"]
            check(bp.is_file(), f"native bundled file missing: {item['bundled_path']}", errors)
            if bp.is_file():
                check(C.sha256_file(bp) == item["sha256"] and bp.stat().st_size == item["bytes"],
                      f"native bundled sha/size mismatch: {item['name']}", errors)
        else:
            check(item["sha256"] and item["bytes"] > 0 and item["url"].startswith("https://"),
                  f"native url item incomplete: {item['name']}", errors)

    # 6. Adapter specs vs Go allowlists and py-runtime mapping
    ad = J("adapter_specs_exact.json")
    check(len(ad) == 11, "adapter_specs_exact != 11 scenes", errors)
    engines = set()
    rt_go_text = ""
    rt_dir = repo / "src" / "model_center" / "internal" / "runtimeadapter"
    if rt_dir.is_dir():
        for gp in rt_dir.glob("dialect*.go"):
            rt_go_text += gp.read_text(encoding="utf-8", errors="replace")
    for scene, a in ad.items():
        check(a.get("interpreterModel") in p2v, f"adapter {scene} interpreterModel not in py_runtime_to_venv", errors)
        edirs = a.get("extraDirs") or {}
        check(len(edirs) <= 8, f"adapter {scene} extraDirs > 8 ({len(edirs)})", errors)
        check(set(edirs.keys()).issubset(C.EXTRA_DIR_KEYS), f"adapter {scene} extraDirs keys outside allowlist: {set(edirs) - C.EXTRA_DIR_KEYS}", errors)
        engines.add(a.get("engine"))
        if rt_go_text:
            check(f'"{a.get("engine")}"' in rt_go_text, f"engine {a.get('engine')} not found in repo runtimeadapter dialect*.go", errors)
            for ek in edirs:
                check(f'"{ek}"' in rt_go_text, f"extraDir key {ek} not found in repo runtimeadapter dialect*.go", errors)
    check(len(engines) == 7, f"dialect engines count != 7: {sorted(engines)}", errors)

    # 7. Bindings, clean refs, MG GT, cues, main.go, lab scripts
    b14 = J("bindings_14.json")
    check(len(b14) == 14, f"bindings_14 != 14 scenes: {len(b14)}", errors)

    crm = J("clean_refs_meta.json")
    check(len(crm) == 8, "clean_refs_meta != 8", errors)
    for c in crm:
        check("wav" not in c and ":\\" not in json.dumps(c), f"clean_refs_meta contains absolute path or wav key: {c.get('id')}", errors)

    gt = J("mg_ground_truth.json")
    check(len(gt.get("segments_gt") or []) == 10, "mg_ground_truth segments_gt != 10", errors)
    for k in ("source_video", "cut_clip_path", "contact_sheet"):
        check(gt.get(k) == "", f"mg_ground_truth template field {k} not empty", errors)

    cues_txt = json.dumps(J("cues_fixture.json"), ensure_ascii=False)
    check("W:\\\\" not in cues_txt and "W:/QoderCN/dialect-lab" not in cues_txt, "cues_fixture contains sealed lab absolute paths", errors)

    main_go = LT / "post_asr" / "main.go.txt"
    check(main_go.is_file() and C.sha256_file(main_go) == "d881b5edcaddfa14ec85636a3e9c757df1f6c0b7201806e8a6a32fc7dcf1e82d",
          "post_asr/main.go.txt sha256 mismatch", errors)

    ls_sha = J("lab_scripts_sha256.json")
    for name in C.LAB_SCRIPT_NAMES:
        p = LT / "lab_scripts" / name
        check(p.is_file() and C.sha256_file(p) == ls_sha.get(name), f"lab_scripts/{name} sha mismatch vs lock", errors)

    # 8. Repo-side inputs exist
    for rel in ("run_benchmark.py", "build_components.py", "summarize_benchmark.py", "worker_common.py", "patchset.py", "remove_dialect_routes.py"):
        p = ed / rel
        check(p.is_file(), f"repo dialect file missing: {p}", errors)

    for cid, src_w in {
        "dialect-s2s-runner": "s2s/worker.py",
        "dialect-cosy3-runner": "cosy3/worker.py",
        "dialect-qwen3-runner": "qwen3tts/worker.py",
        "dialect-scseed-src-runner": "qwen3tts/worker_sc_source.py",
        "dialect-scseed-vc-runner": "scseedvc/worker_vc.py",
        "dialect-sccosy-src-runner": "qwen3tts/worker_sc_source.py",
        "dialect-sccosy-vc-runner": "sccosyvc/worker_vc.py",
        "dialect-ming3-runner": "ming3/worker.py",
        "dialect-soulx-runner": "soulx/worker.py",
        "dialect-voxcpm-runner": "voxcpm/worker.py",
        "dialect-vevo2-runner": "vevo2/worker.py",
    }.items():
        check((ed / src_w).is_file(), f"repo worker source missing for {cid}: {src_w}", errors)

    active = set(C.ledger_routes(repo))
    missing_routes = sorted(set(C.EXPECTED_ROUTE_KEYS) - active)
    check(not missing_routes, f"dialect_experiment_ledger active routes missing (run init_lab.py --apply-patchset on a branch with patchset): {missing_routes}", errors)

    if args.require_guide:
        guide = repo / "src" / "model_center" / "docs" / "dialect" / "TEN_SCHEMES_TECHNICAL_GUIDE.md"
        check(guide.is_file(), f"TEN_SCHEMES_TECHNICAL_GUIDE.md missing: {guide}", errors)

    if errors:
        print("BUNDLE VERIFY FAILED:", len(errors), "error(s)")
        for e in errors:
            print(" -", e)
        return 1
    print(f"BUNDLE VERIFY OK (offline, CPU-only): files={sum(1 for p in LT.rglob('*') if p.is_file())}, "
          f"weights=99({len(url_files)} url+{len(b_files)} bundled)+11 runtime=110, scenes=11 adapters/14 bindings, routes={len(active)} active")
    return 0


if __name__ == "__main__":
    sys.exit(main())
