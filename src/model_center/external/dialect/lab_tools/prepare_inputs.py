"""Rebuild reference prompt WAVs (byte-exact sha256) and cut/prepare benchmark input clips. CPU-only (ffmpeg + wave)."""
import argparse
import copy
import json
import os
from pathlib import Path
import re
import sys
import urllib.request
import wave

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import _common as C  # noqa: E402


def cut_clip(ffmpeg_dir: Path, src: str, dst: Path, start_sec: float, duration_sec: float) -> None:
    dst.parent.mkdir(parents=True, exist_ok=True)
    ff = ffmpeg_dir / "ffmpeg.exe"
    cmd = [str(ff), "-y", "-v", "error"]
    if start_sec > 0:
        cmd += ["-ss", f"{start_sec:.3f}"]
    cmd += [
        "-i", str(src), "-t", f"{duration_sec:.3f}",
        "-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p",
        "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", str(dst),
    ]
    C.run_cmd(cmd, timeout=600)


def resample_to_pcm_44100(ffmpeg_dir: Path, src: Path, tmp_dir: Path) -> bytes:
    tmp_dir.mkdir(parents=True, exist_ok=True)
    tmp_wav = tmp_dir / (src.stem + "_44100_mono_s16.wav")
    C.run_cmd(
        [str(ffmpeg_dir / "ffmpeg.exe"), "-y", "-v", "error", "-i", str(src), "-ac", "1", "-ar", "44100", "-c:a", "pcm_s16le", str(tmp_wav)],
        timeout=300,
    )
    with wave.open(str(tmp_wav), "rb") as wf:
        assert wf.getframerate() == 44100 and wf.getnchannels() == 1 and wf.getsampwidth() == 2
        return wf.readframes(wf.getnframes())


def write_wav_44100(dst: Path, pcm: bytes) -> None:
    dst.parent.mkdir(parents=True, exist_ok=True)
    with wave.open(str(dst), "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(44100)
        wf.writeframes(pcm)


def resolve_hf_signed_url(fallback_url: str, proxy: str | None, no_proxy: bool) -> str:
    """HF datasets-server unsigned /assets/ URLs return CloudFront 403; fetch a freshly signed URL from /first-rows."""
    m = re.search(r"/assets/([^/]+/[^/]+)/--/[^/]+/--/([^/]+)/([^/]+)/(\d+)/audio", fallback_url)
    if not m:
        return fallback_url
    ds, cfg, split, row_idx_s = m.group(1), m.group(2), m.group(3), m.group(4)
    row_idx = int(row_idx_s)
    api = f"https://datasets-server.huggingface.co/first-rows?dataset={ds}&config={cfg}&split={split}"

    proxies = [None] if no_proxy else [proxy or C.DEFAULT_PROXY, None]
    for px in proxies:
        try:
            handlers = [urllib.request.ProxyHandler({"http": px, "https": px} if px else {})]
            opener = urllib.request.build_opener(*handlers)
            req = urllib.request.Request(api, headers={"User-Agent": "apexgod-dialect-repro/1.0"})
            with opener.open(req, timeout=25) as resp:
                data = json.loads(resp.read().decode("utf-8"))
            for item in data.get("rows", []):
                if int(item.get("row_idx", -1)) != row_idx:
                    continue
                aud = (item.get("row") or {}).get("audio")
                if isinstance(aud, list) and aud and isinstance(aud[0], dict) and aud[0].get("src"):
                    return str(aud[0]["src"])
                if isinstance(aud, dict) and aud.get("src"):
                    return str(aud["src"])
        except Exception as e:  # noqa: BLE001
            print(f"[ref] /first-rows via {px or 'direct'} failed: {e}", flush=True)
    return fallback_url


def build_references(lab: Path, from_lab: Path | None, link_mode: str, proxy: str | None, no_proxy: bool, ffmpeg_dir: Path | None = None) -> dict:
    recipe = C.load_data("ref_recipe.json")
    ffmpeg_dir = ffmpeg_dir or C.detect_ffmpeg_dir(None)
    cache_src = lab / "cache" / "ref_src"
    tmp_pcm = lab / "tmp_ref_pcm"

    src_paths: dict[str, Path] = {}
    for s in recipe["source_wavs"]:
        name = s["name"]
        placed = None
        cands = [cache_src / name]
        if from_lab is not None:
            cands.append(from_lab / "references" / name)
            cands.append(from_lab / "cache" / "ref_src" / name)
        for cand in cands:
            if C.file_matches(cand, s["bytes"], s["sha256"]):
                C.link_or_copy(cand, cache_src / name, mode="copy", force_copy=True)
                placed = cache_src / name
                break
        if placed is None:
            url = resolve_hf_signed_url(s["url"], proxy, no_proxy)
            C.download_file(
                url, cache_src / name,
                expected_size=s["bytes"], expected_sha256=s["sha256"],
                proxy=(None if no_proxy else (proxy or C.DEFAULT_PROXY)), no_proxy=no_proxy, timeout=60, retries_per_mode=2,
            )
            placed = cache_src / name
        src_paths[name] = placed

    pcm_map = {name: resample_to_pcm_44100(ffmpeg_dir, p, tmp_pcm) for name, p in src_paths.items()}
    ref_dir = lab / "references"
    summary = copy.deepcopy(recipe["reference_summary_template"])
    prov_dir = ref_dir / "provenance"
    prov_dir.mkdir(parents=True, exist_ok=True)

    for dialect, spec in recipe["targets"].items():
        sr = int(spec["sample_rate"])
        gap_frames = int(round(float(spec.get("silence_gap_sec", 0.0)) * sr))
        parts = []
        for idx, name in enumerate(spec["order"]):
            parts.append(pcm_map[name])
            if idx < len(spec["order"]) - 1 and gap_frames > 0:
                parts.append(b"\x00\x00" * gap_frames)
        pcm = b"".join(parts)
        out_wav = ref_dir / f"{dialect}_ref.wav"
        write_wav_44100(out_wav, pcm)
        got_sha = C.sha256_file(out_wav)
        if got_sha != spec["sha256"] or out_wav.stat().st_size != spec["bytes"]:
            raise RuntimeError(f"{dialect} reference rebuild mismatch: got sha={got_sha} bytes={out_wav.stat().st_size}, want sha={spec['sha256']} bytes={spec['bytes']}")
        summary[dialect]["path"] = str(out_wav.resolve())
        summary[dialect]["sha256"] = got_sha

        for prov_name, tpl in recipe["provenance_templates"].items():
            if tpl.get("dialect") == dialect:
                prov = copy.deepcopy(tpl)
                prov["ref_wav"] = str(out_wav.resolve())
                C.write_json(ref_dir / prov_name, prov)
                C.write_json(prov_dir / prov_name, prov)

    C.write_json(ref_dir / "reference_summary.json", summary)
    import shutil
    shutil.rmtree(tmp_pcm, ignore_errors=True)
    print(f"[references] rebuilt byte-exact: sichuan sha={summary['sichuan']['sha256'][:16]}... cantonese sha={summary['cantonese']['sha256'][:16]}...")
    return summary


def main() -> int:
    C.ensure_utf8_stdout()
    ap = argparse.ArgumentParser(description="Rebuild byte-exact reference WAVs and prepare benchmark input clips A/B/C/MG")
    ap.add_argument("--lab-root", default="W:/QoderCN/dialect-repro")
    ap.add_argument("--source-a", default="")
    ap.add_argument("--source-b", default="")
    ap.add_argument("--source-c", default="")
    ap.add_argument("--source-mg", default="")
    ap.add_argument("--import-from-lab", nargs="?", const=str(C.SEALED_LAB), default="")
    ap.add_argument("--link-mode", choices=["hardlink", "copy"], default="hardlink")
    ap.add_argument("--cache-dir", default="")
    ap.add_argument("--skip-clips", action="store_true", help="only rebuild reference WAVs; skip MP4 clips and MG ground truth")
    ap.add_argument("--skip-refs", action="store_true", help="skip reference WAV rebuild")
    ap.add_argument("--strict-clip-sha", action="store_true", help="require cut clips to match sealed sha256 (cross-x264-version cuts may legitimately differ)")
    ap.add_argument("--proxy", default="")
    ap.add_argument("--no-proxy", action="store_true")
    args = ap.parse_args()

    lab = C.ensure_writable_lab_root(args.lab_root)
    lab.mkdir(parents=True, exist_ok=True)
    from_lab = Path(args.import_from_lab).resolve() if args.import_from_lab else None

    info = {}
    try:
        info = C.load_install_info(lab)
    except Exception:
        pass

    if not args.skip_refs:
        ff_dir_refs = C.detect_ffmpeg_dir(info.get("ffmpeg_bin") or None)
        build_references(lab, from_lab, args.link_mode, args.proxy or None, args.no_proxy, ff_dir_refs)

    if args.skip_clips:
        print("PREPARE INPUTS (refs only) OK")
        return 0

    recipe = C.load_data("clips_recipe.json")["clips"]
    ffmpeg_dir = C.detect_ffmpeg_dir(info.get("ffmpeg_bin") or None)
    sources_cli = {"A": args.source_a, "B": args.source_b, "C": args.source_c, "MG": args.source_mg}
    sources_info = (info.get("sources") or {})

    results = {}
    warnings = []
    missing_required = []

    for ck in ("A", "B", "C", "MG"):
        spec = recipe[ck]
        out_name = spec["out_name"]
        dst = lab / "inputs" / out_name
        exp_sha = spec["expected_sha256"]
        exp_bytes = spec["expected_bytes"]
        start_sec = float(spec["start_sec"])
        dur_sec = float(spec["duration_sec"])

        src_cands = []
        if sources_cli[ck]:
            src_cands.append(("cli_source", sources_cli[ck]))
        if sources_info.get(ck):
            src_cands.append(("install_info_source", sources_info[ck]))
        if spec.get("default_source"):
            src_cands.append(("default_source", spec["default_source"]))

        done = False
        # 1) Already present in <lab>/inputs with expected sha
        if C.file_matches(dst, exp_bytes, exp_sha):
            results[ck] = {"path": str(dst.resolve()), "sha256": exp_sha, "bytes": exp_bytes, "origin": "already_in_lab_inputs", "matches_sealed_sha": True}
            done = True
        # 2) Explicit CLI source -> cut fresh (user's own video)
        elif sources_cli[ck]:
            sp = Path(sources_cli[ck])
            if not sp.is_file():
                raise RuntimeError(f"--source-{ck.lower()} file not found: {sp}")
            cut_clip(ffmpeg_dir, str(sp.resolve()), dst, start_sec, dur_sec)
            got_sha = C.sha256_file(dst)
            match = got_sha == exp_sha
            if not match and args.strict_clip_sha:
                raise RuntimeError(f"clip {ck} strict sha mismatch: got {got_sha} expected {exp_sha}")
            results[ck] = {"path": str(dst.resolve()), "sha256": got_sha, "bytes": dst.stat().st_size, "origin": f"cut_from_cli:{sp}", "matches_sealed_sha": match}
            done = True
        # 3) Pre-cut cache in inputs_dir sibling of source or import_from_lab
        else:
            # try import_from_lab pre-cut files (search known benchmark input locations, verify sha)
            if from_lab is not None:
                search_dirs = [
                    from_lab / "inputs",
                    from_lab / "benchmarks" / "sc_all10_rich_v1" / "inputs",
                    from_lab / "benchmarks" / "sc_all10_rich_v1_clipC" / "inputs",
                    from_lab / "benchmarks" / "sc_timbre" / "inputs",
                    from_lab / "benchmarks" / "mixed_gender",
                    from_lab / "benchmarks" / "mixed_gender_base" / "inputs",
                ]
                for sd in search_dirs:
                    cand = sd / out_name
                    if C.file_matches(cand, exp_bytes, exp_sha):
                        C.link_or_copy(cand, dst, mode=args.link_mode)
                        results[ck] = {"path": str(dst.resolve()), "sha256": exp_sha, "bytes": exp_bytes, "origin": f"imported_precut:{sd}", "matches_sealed_sha": True}
                        done = True
                        break
            # 4) Source files from install_info / default_source -> cut
            if not done:
                for origin_tag, sp_str in src_cands:
                    if origin_tag == "default_source" and from_lab is not None and dst.is_file():
                        continue
                    sp = Path(sp_str)
                    if sp.is_file():
                        cut_clip(ffmpeg_dir, str(sp.resolve()), dst, start_sec, dur_sec)
                        got_sha = C.sha256_file(dst)
                        match = got_sha == exp_sha
                        if not match and args.strict_clip_sha:
                            raise RuntimeError(f"clip {ck} strict sha mismatch: got {got_sha} expected {exp_sha}")
                        results[ck] = {"path": str(dst.resolve()), "sha256": got_sha, "bytes": dst.stat().st_size, "origin": f"{origin_tag}:{sp}", "matches_sealed_sha": match}
                        done = True
                        break

        if not done:
            results[ck] = {"path": "", "sha256": "", "bytes": 0, "origin": "MISSING", "matches_sealed_sha": False}
            missing_required.append(ck)
            warnings.append(f"clip {ck} ({out_name}) not available: no pre-cut cache and no source MP4 found")

    C.write_json(lab / "inputs" / "clip_inputs_actual.json", {"generated_at": C.utc_now_iso(), "clips": results, "warnings": warnings})

    # MG ground truth (in <lab>/inputs and canonical copy location)
    gt = copy.deepcopy(C.load_data("mg_ground_truth.json"))
    mg_rec = results.get("MG") or {}
    mg_clip_path = mg_rec.get("path") or ""
    if mg_clip_path:
        gt["cut_clip_path"] = mg_clip_path
        gt["clip_sha256"] = mg_rec["sha256"]
    mg_src = sources_cli.get("MG") or sources_info.get("MG") or recipe["MG"].get("default_source") or ""
    gt["source_video"] = str(Path(mg_src).resolve()) if mg_src and Path(mg_src).is_file() else ""
    gt["contact_sheet"] = ""

    C.write_json(lab / "inputs" / "mg_ground_truth.json", gt)
    if mg_clip_path:
        mg_gt_dir = lab / "benchmarks" / "mixed_gender_base_gt"
        C.write_json(mg_gt_dir / "mg_ground_truth.json", gt)

    print(f"[clips] status: " + ", ".join(f"{k}={'OK' if v['path'] else 'MISSING'}(sealed_sha={v['matches_sealed_sha']})" for k, v in results.items()))
    if missing_required:
        print("PREPARE INPUTS INCOMPLETE: missing clips " + ",".join(missing_required) + " (pass --source-a/--source-b/--source-c/--source-mg or --import-from-lab)")
        return 2
    print("PREPARE INPUTS OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
