"""Import assets from an existing (e.g. sealed) dialect lab into a new lab. Source is strictly read-only."""
import argparse
import os
from pathlib import Path
import shutil
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

THREE_REUSED_COMPONENTS = ["whisper-batch", "llama-runtime", "demucs-runner"]


def import_weights(from_lab: Path, lab: Path, mode: str) -> dict:
    wm = C.load_data("weight_manifest_110.json")
    expected = wm["expected"]
    ok, missing, bad = 0, [], []
    for rel in sorted(expected):
        exp = expected[rel]
        src = from_lab / "assets" / "models" / rel
        dst = lab / "assets" / "models" / rel
        if C.file_matches(dst, exp["bytes"], exp["sha256"]):
            ok += 1
            continue
        if not src.is_file():
            missing.append(rel)
            continue
        C.link_or_copy(src, dst, mode=mode, force_copy=(rel.endswith(".json")))
        if C.file_matches(dst, exp["bytes"], exp["sha256"]):
            ok += 1
        else:
            bad.append(rel)
    return {"kind": "weights", "ok": ok, "want": len(expected), "missing_in_source": missing, "bad_after_copy": bad}


def import_clean_refs(from_lab: Path, lab: Path, mode: str) -> dict:
    crm = C.load_data("clean_refs_meta.json")
    out_list = []
    ok, missing = 0, []
    for c in crm:
        src = from_lab / "probe-sc" / "clean_refs" / c["wav_name"]
        dst = lab / "probe-sc" / "clean_refs" / c["wav_name"]
        if not C.file_matches(dst, c["bytes"], c["sha256"]):
            if not src.is_file():
                missing.append(c["wav_name"])
                continue
            C.link_or_copy(src, dst, mode=mode)
        if C.file_matches(dst, c["bytes"], c["sha256"]):
            ok += 1
        out_list.append({
            "id": c["id"], "clip": c["clip"], "start_ms": c["start_ms"], "end_ms": c["end_ms"],
            "speaker": c["speaker"], "wav": str(dst.resolve()),
            "target_text": c["target_text"], "orig_text": c["orig_text"],
        })
    cr_json = lab / "probe-sc" / "clean_refs" / "clean_refs.json"
    C.write_json(cr_json, out_list)
    return {"kind": "clean_refs", "ok": ok, "want": len(crm), "missing_in_source": missing, "clean_refs_json": str(cr_json)}


def import_inputs(from_lab: Path, lab: Path, mode: str) -> dict:
    cr = C.load_data("clips_recipe.json")["clips"]
    res = {}
    for ck, spec in cr.items():
        name = spec["out_name"]
        exp_sha, exp_bytes = spec["expected_sha256"], spec["expected_bytes"]
        dst = lab / "inputs" / name
        if C.file_matches(dst, exp_bytes, exp_sha):
            res[ck] = {"ok": True, "path": str(dst), "already": True}
            continue
        src = None
        p = Path(spec.get("pre_cut_source_on_sealed_lab") or "")
        if str(p) != "." and p.is_file() and C.file_matches(p, exp_bytes, exp_sha):
            try:
                p.resolve().relative_to(from_lab.resolve())
                src = p.resolve()
            except ValueError:
                src = None
        if src is None and (from_lab / "benchmarks").is_dir():
            for cand in (from_lab / "benchmarks").rglob(name):
                if C.file_matches(cand, exp_bytes, exp_sha):
                    src = cand.resolve()
                    break
        if src is None:
            res[ck] = {"ok": False, "error": f"pre-cut clip {name} not found in {from_lab}"}
            continue
        C.link_or_copy(src, dst, mode=mode)
        res[ck] = {"ok": C.file_matches(dst, exp_bytes, exp_sha), "path": str(dst), "from": str(src)}
    return {"kind": "inputs", "clips": res, "all_ok": all(v.get("ok") for v in res.values())}


def import_sources(from_lab: Path, lab: Path, mode: str) -> dict:
    rr = C.load_data("ref_recipe.json")
    ok, missing = 0, []
    for s in rr["source_wavs"]:
        src = from_lab / "references" / s["name"]
        dst = lab / "references" / s["name"]
        if not C.file_matches(dst, s["bytes"], s["sha256"]):
            if not src.is_file():
                missing.append(s["name"])
                continue
            C.link_or_copy(src, dst, mode=mode)
        if C.file_matches(dst, s["bytes"], s["sha256"]):
            ok += 1
    for key, t in rr["targets"].items():
        fname = f"{key}_ref.wav"
        src = from_lab / "references" / fname
        dst = lab / "references" / fname
        if src.is_file() and C.file_matches(src, t["bytes"], t["sha256"]):
            if not C.file_matches(dst, t["bytes"], t["sha256"]):
                C.link_or_copy(src, dst, mode=mode)
    return {"kind": "sources", "ok": ok, "want": len(rr["source_wavs"]), "missing_in_source": missing}


def import_components(from_lab: Path, lab: Path, mode: str) -> dict:
    cids = list(C.DIALECT_COMPONENT_IDS) + THREE_REUSED_COMPONENTS
    done, missing = [], []
    for cid in cids:
        src_dir = from_lab / "components" / cid
        dst_dir = lab / "components" / cid
        if not src_dir.is_dir():
            missing.append(cid)
            continue
        for root, dirs, files in os.walk(src_dir):
            dirs[:] = [d for d in dirs if d != "__pycache__"]
            rel_root = Path(root).relative_to(src_dir)
            out_root = dst_dir / rel_root
            out_root.mkdir(parents=True, exist_ok=True)
            for fn in files:
                if fn.endswith((".pyc", ".pyo")):
                    continue
                s = Path(root) / fn
                d = out_root / fn
                # Metadata JSON files must always be independent copies (never hardlinked across labs).
                force_copy = (d.suffix.lower() == ".json") or (mode == "copy")
                if d.exists():
                    try:
                        if os.path.samefile(s, d):
                            continue
                    except OSError:
                        pass
                C.link_or_copy(s, d, mode=mode, force_copy=force_copy)
        done.append(cid)
    return {
        "kind": "components", "imported": done, "missing_in_source": missing,
        "note": "JSON files were copied as independent files. Imported components still need build_components.py (dialect components) / build_native.py to refresh exe mtime and manifest for precheck() and center Verify.",
    }


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Import assets from an existing dialect lab (read-only source)")
    ap.add_argument("--from-lab", default=str(C.SEALED_LAB), help="source lab root (READ-ONLY)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro", help="target new lab root (must NOT be sealed lab)")
    ap.add_argument("--what", default="all",
                    choices=["weights", "clean_refs", "inputs", "sources", "components", "refs_all", "all"],
                    help="what to import; refs_all and all both mean weights+clean_refs+inputs+sources+components")
    ap.add_argument("--link-mode", choices=["hardlink", "copy"], default="hardlink")
    args = ap.parse_args()

    from_lab = Path(args.from_lab).resolve()
    if not from_lab.is_dir():
        raise RuntimeError(f"--from-lab not found: {from_lab}")
    lab = C.ensure_writable_lab_root(args.lab_root)
    if from_lab == lab:
        raise RuntimeError("--from-lab and --lab-root must differ")

    mapping = {
        "weights": import_weights,
        "clean_refs": import_clean_refs,
        "inputs": import_inputs,
        "sources": import_sources,
        "components": import_components,
    }
    if args.what in ("all", "refs_all"):
        keys = ["weights", "clean_refs", "inputs", "sources", "components"]
    else:
        keys = [args.what]

    results = {}
    for k in keys:
        r = mapping[k](from_lab, lab, args.link_mode)
        results[k] = r
        print(f"[import] {k} done (target={lab})")

    C.write_json(lab / "state" / f"import_from_lab_{args.what}.json", {
        "generated_at": C.utc_now_iso(), "from_lab": str(from_lab), "lab_root": str(lab),
        "what": args.what, "link_mode": args.link_mode, "results": results,
    })
    # Hard success criteria for deterministic import groups
    ok = True
    if "weights" in results and results["weights"]["ok"] != results["weights"]["want"]:
        ok = False
    if "clean_refs" in results and results["clean_refs"]["ok"] != results["clean_refs"]["want"]:
        ok = False
    if "sources" in results and results["sources"]["ok"] != results["sources"]["want"]:
        ok = False
    if "inputs" in results and not results["inputs"]["all_ok"]:
        ok = False
    print("IMPORT FROM LAB", "OK" if ok else "PARTIAL/FAILED", f"report={lab / 'state' / f'import_from_lab_{args.what}.json'}")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
