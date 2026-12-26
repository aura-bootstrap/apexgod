"""Download and materialize the 10 pinned vendor source trees with per-file sha256 verification."""
import argparse
import io
import os
from pathlib import Path
import sys
import zipfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402

ORDER = [
    "seed-vc", "cosyvoice", "matcha", "whisper_20240930", "ming3", "soulx_podcast", "voxcpm",
    "amphion", "s3tokenizer_wheel", "whisper_pkg_alias",
]

WHISPER_PKG_TARGET_REL = Path("vendor_src") / "whisper_pkg"


def _target_root(lab: Path, s: dict) -> Path:
    if s["key"] == "amphion":
        return lab / s["target_root_under_lab"]
    if s["key"] == "whisper_pkg_alias":
        return lab / WHISPER_PKG_TARGET_REL
    return lab / "downloads" / "src" / s["local_dir_name"]


def _lic_override(lab: Path, s: dict) -> Path | None:
    if s["key"] == "amphion" and s.get("license_target_under_lab"):
        return lab / s["license_target_under_lab"]
    return None


def _rel_path(root: Path, lic_override: Path | None, rel: str) -> Path:
    if rel == "LICENSE" and lic_override is not None:
        return lic_override
    return root / rel


def _check_tree(root: Path, files: dict, lic_override: Path | None = None) -> list[str]:
    bad = []
    for rel, rec in files.items():
        p = _rel_path(root, lic_override, rel)
        if not C.file_matches(p, rec.get("bytes"), rec.get("sha256")):
            bad.append(rel)
    return bad


def _write_verified_bytes(dst: Path, data: bytes, rec: dict) -> None:
    if len(data) != rec["bytes"] or C.sha256_bytes(data) != rec["sha256"]:
        raise RuntimeError(f"in-memory sha256/size mismatch for {dst.name}: got bytes={len(data)} expected={rec['bytes']}")
    dst.parent.mkdir(parents=True, exist_ok=True)
    tmp = dst.with_name(dst.name + ".part")
    tmp.write_bytes(data)
    os.replace(tmp, dst)
    if C.sha256_file(dst) != rec["sha256"]:
        raise RuntimeError(f"on-disk sha256 mismatch after write: {dst}")


def _import_tree_from(from_root: Path, to_root: Path, files: dict, link_mode: str, lic_src: Path | None = None, lic_dst: Path | None = None) -> bool:
    if _check_tree(from_root, files, lic_src):
        return False
    for rel in files:
        src = _rel_path(from_root, lic_src, rel)
        dst = _rel_path(to_root, lic_dst, rel)
        C.link_or_copy(src, dst, mode=link_mode, force_copy=(rel.endswith(".json")))
    return not _check_tree(to_root, files, lic_dst)


def _extract_zip_member(zf: zipfile.ZipFile, member_name: str, alt_names: list[str] | None = None) -> bytes:
    names = set(zf.namelist())
    if member_name in names:
        return zf.read(member_name)
    for a in alt_names or []:
        if a in names:
            return zf.read(a)
    raise RuntimeError(f"zip member not found: {member_name}")


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Materialize pinned vendor source closures (10 sources)")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--cache-dir", default="", help="vendor zip/wheel cache dir (default <lab-root>/cache/vendor)")
    ap.add_argument("--import-from-lab", nargs="?", const=str(C.SEALED_LAB), default="",
                    help="reuse already-extracted vendor trees from an existing lab (verified per file before link/copy)")
    ap.add_argument("--link-mode", choices=["hardlink", "copy"], default="hardlink")
    ap.add_argument("--only", default="", help="comma-separated vendor source keys subset")
    ap.add_argument("--offline-check", action="store_true", help="read-only verification of target vendor trees only")
    ap.add_argument("--proxy", default="")
    ap.add_argument("--no-proxy", action="store_true")
    args = ap.parse_args()

    vsl = C.load_data("vendor_sources_lock.json")
    by_key = {s["key"]: s for s in vsl["sources"]}
    only = {k.strip() for k in args.only.split(",") if k.strip()}
    keys = [k for k in ORDER if k in by_key and (not only or k in only)]

    if args.offline_check:
        bad_all = {}
        for k in keys:
            s = by_key[k]
            bad = _check_tree(_target_root(Path(args.lab_root).resolve(), s), s["files"], _lic_override(Path(args.lab_root).resolve(), s))
            if bad:
                bad_all[k] = bad
        if bad_all:
            print("VENDOR OFFLINE CHECK FAILED:", {k: len(v) for k, v in bad_all.items()})
            for k, rels in bad_all.items():
                for r in rels[:5]:
                    print(f" - {k}: {r}")
            return 1
        print(f"VENDOR OFFLINE CHECK OK: {len(keys)} vendor source trees verified")
        return 0

    lab = C.ensure_writable_lab_root(args.lab_root)
    cache_dir = Path(args.cache_dir).resolve() if args.cache_dir else (lab / "cache" / "vendor")
    from_lab = Path(args.import_from_lab).resolve() if args.import_from_lab else None

    summary = {}

    for k in keys:
        s = by_key[k]
        troot = _target_root(lab, s)
        files = s["files"]
        lic_dst = _lic_override(lab, s)
        if not _check_tree(troot, files, lic_dst):
            summary[k] = {"mode": "already_present", "files": len(files), "ok": True}
            print(f"[vendor ok] {k}: already present ({len(files)} files)", flush=True)
            continue

        # 1. optional import from an existing lab
        if from_lab is not None:
            cand_roots = []
            if k == "whisper_pkg_alias":
                cand_roots.append(from_lab / WHISPER_PKG_TARGET_REL)
            else:
                cand_roots.append(_target_root(from_lab, s))
            done_imp = False
            for cr in cand_roots:
                lic_src = None
                if k == "amphion":
                    cand_lic = (from_lab / s["license_target_under_lab"]) if s.get("license_target_under_lab") else None
                    lic_src = cand_lic if (cand_lic is not None and cand_lic.is_file()) else None
                if _import_tree_from(cr, troot, files, args.link_mode, lic_src=lic_src, lic_dst=lic_dst):
                    done_imp = True
                    break
            if done_imp:
                bad = _check_tree(troot, files, lic_dst)
                summary[k] = {"mode": "imported_from_lab", "files": len(files), "ok": not bad}
                print(f"[vendor ok] {k}: imported from {from_lab} ({len(files)} files)", flush=True)
                continue

        kind = s.get("kind")
        if kind == "github_zip":
            zpath = cache_dir / f"{k}.zip"
            if not zpath.is_file():
                C.download_file(s["zip_url"], zpath, proxy=(None if args.no_proxy else (args.proxy or C.DEFAULT_PROXY)), no_proxy=args.no_proxy, timeout=60, retries_per_mode=2)
            with zipfile.ZipFile(zpath, "r") as zf:
                bad_member = zf.testzip()
                if bad_member:
                    raise RuntimeError(f"zip CRC test failed in {zpath}: first bad member {bad_member}")
                top = s["zip_top_dir"].rstrip("/")
                for rel, rec in files.items():
                    data = _extract_zip_member(zf, f"{top}/{rel}")
                    _write_verified_bytes(_rel_path(troot, lic_dst, rel), data, rec)
            bad = _check_tree(troot, files, lic_dst)
            summary[k] = {"mode": "github_zip", "files": len(files), "ok": not bad}
            print(f"[vendor ok] {k}: extracted {len(files)} files from {s['zip_url']}", flush=True)

        elif kind == "github_zip_with_local_patches":
            zpath = cache_dir / f"{k}.zip"
            if not zpath.is_file():
                C.download_file(s["zip_url"], zpath, proxy=(None if args.no_proxy else (args.proxy or C.DEFAULT_PROXY)), no_proxy=args.no_proxy, timeout=60, retries_per_mode=2)
            stubs = s.get("local_stubs") or {}
            transforms = s.get("transforms") or {}
            with zipfile.ZipFile(zpath, "r") as zf:
                bad_member = zf.testzip()
                if bad_member:
                    raise RuntimeError(f"zip CRC test failed in {zpath}: {bad_member}")
                top = s["zip_top_dir"].rstrip("/")
                for rel, rec in files.items():
                    if rel in stubs:
                        data = stubs[rel]["content_utf8"].encode("utf-8")
                    else:
                        data = _extract_zip_member(zf, f"{top}/{rel}")
                    tr = transforms.get(rel)
                    if tr and rel not in stubs:
                        old_b = tr["replace_old_utf8"].encode("utf-8")
                        new_b = tr["replace_new_utf8"].encode("utf-8")
                        if old_b not in data:
                            raise RuntimeError(f"amphion transform anchor missing for {rel}")
                        data = data.replace(old_b, new_b)
                    _write_verified_bytes(_rel_path(troot, lic_dst, rel), data, rec)
            lic_rec = files["LICENSE"]
            if not C.file_matches(lic_dst, lic_rec["bytes"], lic_rec["sha256"]):
                raise RuntimeError(f"amphion license target verification failed: {lic_dst}")
            bad = _check_tree(troot, files, lic_dst)
            summary[k] = {"mode": "github_zip_with_local_patches", "files": len(files), "ok": not bad, "license_target": str(lic_dst)}
            print(f"[vendor ok] {k}: materialized {len(files)} patched/stubbed files + Amphion-LICENSE.txt", flush=True)

        elif k == "s3tokenizer_wheel":
            wname = s.get("wheel_filename") or "s3tokenizer.whl"
            wpath = cache_dir / wname
            C.download_file(
                s["wheel_url"], wpath,
                expected_size=s.get("wheel_size"), expected_sha256=s.get("wheel_sha256"),
                proxy=(None if args.no_proxy else (args.proxy or C.DEFAULT_PROXY)), no_proxy=args.no_proxy, timeout=60, retries_per_mode=2,
            )
            with zipfile.ZipFile(wpath, "r") as zf:
                for rel, rec in files.items():
                    data = _extract_zip_member(zf, rel)
                    _write_verified_bytes(troot / rel, data, rec)
            bad = _check_tree(troot, files)
            summary[k] = {"mode": "pypi_wheel", "files": len(files), "ok": not bad}
            print(f"[vendor ok] {k}: extracted {len(files)} wheel files into {troot}", flush=True)

        elif k == "whisper_pkg_alias":
            base_s = by_key[s["alias_of"]]
            base_root = _target_root(lab, base_s)
            # Ensure base whisper_20240930 is available on disk or in zip cache.
            if _check_tree(base_root, {r: base_s["files"][r] for r in files}):
                zpath = cache_dir / f"{s['alias_of']}.zip"
                if not zpath.is_file():
                    C.download_file(base_s["zip_url"], zpath, proxy=args.proxy or None, no_proxy=args.no_proxy, timeout=120, retries_per_mode=3)
                with zipfile.ZipFile(zpath, "r") as zf:
                    top = base_s["zip_top_dir"].rstrip("/")
                    for rel, rec in files.items():
                        data = _extract_zip_member(zf, f"{top}/{rel}")
                        _write_verified_bytes(troot / rel, data, rec)
            else:
                for rel, rec in files.items():
                    src = base_root / rel
                    dst = troot / rel
                    C.link_or_copy(src, dst, mode=args.link_mode)
                    if C.sha256_file(dst) != rec["sha256"]:
                        raise RuntimeError(f"whisper_pkg_alias copy sha mismatch: {rel}")
            bad = _check_tree(troot, files)
            summary[k] = {"mode": "alias_from_whisper_20240930", "files": len(files), "ok": not bad}
            print(f"[vendor ok] {k}: materialized {len(files)} files into {troot}", flush=True)

        else:
            raise RuntimeError(f"unknown vendor source kind/key: {k} {kind}")

    C.write_json(lab / "state" / "fetch_vendor_sources_report.json", {
        "generated_at": C.utc_now_iso(), "lab_root": str(lab), "sources": summary,
    })
    all_ok = all(v.get("ok") for v in summary.values()) and len(summary) == len(keys)
    print("FETCH VENDOR SOURCES", "OK" if all_ok else "FAILED", f"count={len(summary)}/{len(keys)}")
    return 0 if all_ok else 1


if __name__ == "__main__":
    sys.exit(main())
