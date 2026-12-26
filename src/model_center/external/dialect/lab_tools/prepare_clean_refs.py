"""Prepare the 8 clean speaker reference WAVs (A1..B5) and clean_refs.json under <lab>/probe-sc/clean_refs/."""
import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def find_vocals_for_group(formal_roots: list[Path], meta: dict) -> Path | None:
    group_rel = meta.get("source_vocals_group") or ""
    group_name = Path(group_rel).name
    clip_l = str(meta.get("clip", "")).lower()

    for root in formal_roots:
        if not root.is_dir():
            continue
        # 1) exact group match under runs/ or direct root
        for gdir in (root / "runs" / group_name, root / group_name, root):
            if not gdir.is_dir():
                continue
            if gdir == root and root.name != group_name:
                continue
            cands = sorted(gdir.glob("work/run-*/vocals.wav"), key=lambda p: p.stat().st_mtime, reverse=True)
            cands += sorted(gdir.glob("work/vocals.wav"), key=lambda p: p.stat().st_mtime, reverse=True)
            for c in cands:
                if C.file_matches(c, meta["bytes"], meta["sha256"]):
                    return c
        # 2) fallback: same clip's separated vocals from any run of that clip
        fallback = []
        for gdir in sorted((root / "runs").glob(f"*_{clip_l}_*")) if (root / "runs").is_dir() else []:
            if not gdir.is_dir():
                continue
            vs = sorted(gdir.glob("work/run-*/vocals.wav"), key=lambda p: p.stat().st_mtime, reverse=True)
            fallback.extend(vs)
        if fallback:
            return fallback[0]
    return None


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Prepare clean_refs speaker reference wavs and clean_refs.json")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--import-from-lab", nargs="?", const=str(C.SEALED_LAB), default="")
    ap.add_argument("--from-lab", default="", help="explicit source lab containing probe-sc/clean_refs/<wav_name>")
    ap.add_argument("--link-mode", choices=["hardlink", "copy"], default="copy")
    ap.add_argument("--formal-dir", default="", help="comma-separated benchmark dirs containing runs/<group>/work/run-*/vocals.wav for fallback rebuild")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    out_dir = lab / "probe-sc" / "clean_refs"
    out_dir.mkdir(parents=True, exist_ok=True)

    meta = C.load_data("clean_refs_meta.json")
    sources = []
    if args.from_lab:
        sources.append(Path(args.from_lab).resolve())
    if args.import_from_lab:
        sources.append(Path(args.import_from_lab).resolve())
    sources.append(C.SEALED_LAB)  # read-only fallback source of clean reference wavs (never written)

    formal_roots = []
    for fd in [x.strip() for x in args.formal_dir.split(",") if x.strip()] + [str(lab / "benchmarks" / "formal"), str(lab / "benchmarks" / "sc_all10_rich_v1"), str(lab / "benchmarks" / "sc_all10_rich_v1_clipC")]:
        p = Path(fd).resolve()
        if p not in formal_roots:
            formal_roots.append(p)

    info = {}
    try:
        info = C.load_install_info(lab)
    except Exception:
        pass
    ffmpeg_dir = C.detect_ffmpeg_dir(info.get("ffmpeg_bin") or None)

    rows = []
    report = []
    for m in meta:
        dst = out_dir / m["wav_name"]
        origin = "existing_target"
        exact = False
        if C.file_matches(dst, m["bytes"], m["sha256"]):
            exact = True
        else:
            placed = False
            for s in sources:
                cand = s / "probe-sc" / "clean_refs" / m["wav_name"]
                if C.file_matches(cand, m["bytes"], m["sha256"]):
                    C.link_or_copy(cand, dst, mode="copy", force_copy=True)
                    origin = f"copied_from:{cand}"
                    exact = True
                    placed = True
                    break
            if not placed:
                vp = find_vocals_for_group(formal_roots, m)
                if vp is None:
                    raise RuntimeError(
                        f"cannot obtain clean ref {m['id']} ({m['wav_name']}); tried source labs {sources} and vocals under {formal_roots}"
                    )
                dur_s = (int(m["end_ms"]) - int(m["start_ms"])) / 1000.0
                start_s = int(m["start_ms"]) / 1000.0
                C.run_cmd(
                    [
                        str(ffmpeg_dir / "ffmpeg.exe"), "-y", "-v", "error",
                        "-ss", f"{start_s:.3f}", "-t", f"{dur_s:.3f}",
                        "-i", str(vp), "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", str(dst),
                    ],
                    timeout=120,
                )
                origin = f"ffmpeg_cut_from_vocals:{vp}"
                exact = C.sha256_file(dst) == m["sha256"]

        rows.append({
            "id": m["id"], "clip": m["clip"], "start_ms": int(m["start_ms"]), "end_ms": int(m["end_ms"]),
            "speaker": m["speaker"], "wav": str(dst.resolve()),
            "target_text": m["target_text"], "orig_text": m["orig_text"],
        })
        report.append({"id": m["id"], "sha256": C.sha256_file(dst), "matches_sealed_sha": exact, "origin": origin})

    C.write_json(out_dir / "clean_refs.json", rows)
    C.write_json(lab / "state" / "prepare_clean_refs_report.json", {"generated_at": C.utc_now_iso(), "items": report})
    n_exact = sum(1 for r in report if r["matches_sealed_sha"])
    print(f"PREPARE CLEAN REFS OK: count={len(rows)} sha_exact={n_exact}/{len(rows)} -> {out_dir / 'clean_refs.json'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
