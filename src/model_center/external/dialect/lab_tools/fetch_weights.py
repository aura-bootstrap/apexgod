"""Fetch or import the 99 non-runtime weight files with strict size+sha256 verification."""
import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Fetch 99 non-runtime model weight files (sha256 verified)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro", help="target lab root directory")
    ap.add_argument("--cache-dir", default="", help="download cache dir (default <lab-root>/cache/weights)")
    ap.add_argument("--import-from-lab", nargs="?", const=str(C.SEALED_LAB), default="",
                    help="optional source lab root to link/copy existing weights from before downloading")
    ap.add_argument("--link-mode", choices=["hardlink", "copy"], default="hardlink")
    ap.add_argument("--offline-check", action="store_true",
                    help="read-only check only: verify all target files exist with matching sha256; never writes or downloads")
    ap.add_argument("--proxy", default="", help="override HTTP/HTTPS proxy URL (default: direct, fallback 127.0.0.1:7897)")
    ap.add_argument("--no-proxy", action="store_true", help="disable proxy fallback entirely")
    ap.add_argument("--only-model-ids", default="", help="comma-separated model_id subset filter")
    args = ap.parse_args()

    wm = C.load_data("weight_manifest_110.json")
    expected = wm["expected"]
    bsrc = wm["bundled_file_sources"]
    weights_urls = C.load_data("weights_urls.json")

    only_mids = {m.strip() for m in args.only_model_ids.split(",") if m.strip()}
    rels = sorted(r for r, v in expected.items() if not only_mids or v["model_id"] in only_mids)

    if args.offline_check:
        missing = []
        for rel in rels:
            exp = expected[rel]
            # check both target lab and cache
            lab_root = Path(args.lab_root).resolve()
            dst = lab_root / "assets" / "models" / rel
            cache_dir = Path(args.cache_dir).resolve() if args.cache_dir else (lab_root / "cache" / "weights")
            cp = cache_dir / f"{exp['sha256'][:16]}_{Path(rel).name}"
            ok_dst = C.file_matches(dst, exp["bytes"], exp["sha256"])
            ok_cache = C.file_matches(cp, exp["bytes"], exp["sha256"])
            ok_bundled = rel in bsrc and C.file_matches(C.BUNDLE_DIR / bsrc[rel], exp["bytes"], exp["sha256"])
            if not (ok_dst or ok_cache or ok_bundled):
                missing.append(rel)
        if missing:
            print(f"OFFLINE CHECK FAILED: {len(missing)}/{len(rels)} files missing or sha mismatch:")
            for m in missing:
                print(" -", m)
            return 1
        print(f"OFFLINE CHECK OK: all {len(rels)} non-runtime weight files verified by size+sha256")
        return 0

    lab = C.ensure_writable_lab_root(args.lab_root)
    cache_dir = Path(args.cache_dir).resolve() if args.cache_dir else (lab / "cache" / "weights")
    from_lab = Path(args.import_from_lab).resolve() if args.import_from_lab else None

    stats = {"already": 0, "bundled": 0, "imported": 0, "cache_linked": 0, "downloaded": 0}
    failures = []
    for idx, rel in enumerate(rels, 1):
        exp = expected[rel]
        dst = lab / "assets" / "models" / rel
        try:
            if C.file_matches(dst, exp["bytes"], exp["sha256"]):
                stats["already"] += 1
                continue
            if rel in bsrc:
                # Always copy bundled files from repo working tree so repo files never share inodes with lab files.
                C.link_or_copy(C.BUNDLE_DIR / bsrc[rel], dst, mode="copy", force_copy=True)
                stats["bundled"] += 1
            else:
                placed = False
                if from_lab is not None:
                    src = from_lab / "assets" / "models" / rel
                    if C.file_matches(src, exp["bytes"], exp["sha256"]):
                        C.link_or_copy(src, dst, mode=args.link_mode)
                        placed = True
                        stats["imported"] += 1
                if not placed:
                    cache_p = cache_dir / f"{exp['sha256'][:16]}_{Path(rel).name}"
                    if C.file_matches(cache_p, exp["bytes"], exp["sha256"]):
                        C.link_or_copy(cache_p, dst, mode=args.link_mode)
                        stats["cache_linked"] += 1
                    else:
                        url = weights_urls[rel]["url"]
                        C.download_file(
                            url, cache_p,
                            expected_size=exp["bytes"], expected_sha256=exp["sha256"],
                            proxy=(None if args.no_proxy else (args.proxy or C.DEFAULT_PROXY)), no_proxy=args.no_proxy, timeout=60, retries_per_mode=2,
                        )
                        C.link_or_copy(cache_p, dst, mode=args.link_mode)
                        stats["downloaded"] += 1
            if not C.file_matches(dst, exp["bytes"], exp["sha256"]):
                raise RuntimeError("post-placement sha256/size mismatch")
        except Exception as e:  # noqa: BLE001
            failures.append({"rel": rel, "error": str(e)})
            print(f"[FAIL {idx}/{len(rels)}] {rel}: {e}", flush=True)
            continue
        if idx % 10 == 0 or idx == len(rels):
            print(f"[progress] {idx}/{len(rels)} stats={stats} failures={len(failures)}", flush=True)

    report = {
        "generated_at": C.utc_now_iso(), "lab_root": str(lab), "cache_dir": str(cache_dir),
        "import_from_lab": str(from_lab) if from_lab else "", "link_mode": args.link_mode,
        "requested_count": len(rels), "stats": stats, "failures": failures,
    }
    C.write_json(lab / "state" / "fetch_weights_report.json", report)
    if failures:
        print(f"FETCH WEIGHTS FAILED: {len(failures)}/{len(rels)} failed; see state/fetch_weights_report.json")
        return 1
    print(f"FETCH WEIGHTS OK: {len(rels)}/{len(rels)} verified sha256; stats={stats}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
