"""Post-benchmark effect verification (run AFTER timing benchmark window or in an isolated ASR window).

For every selected successful run in benchmark_summary.json:
1) Convert dubbed_vocals.wav to 16k mono wav via ffmpeg, transcribe via model-center
   highlight.transcribe (whisper-batch + Silero VAD) -> intelligibility CER vs target & vs original.
2) Per-segment median F0 (pyworld harvest) on original separated vocals vs dubbed vocals.
3) CAM++ timbre similarity per segment + general original-voice speaker clustering per clip
   (A/B/C all supported, no dependence on hand-labeled clean_refs):
   - average-linkage cosine clustering on original segment embeddings (threshold 0.65)
   - clusters with >=0.5s speech become speaker centroids (ordered by first appearance)
   - for each segment compare dubbed embedding against its ORIGINAL speaker cluster vs other clusters
     -> spk_cos_mean, spk_margin_mean, spk_margin_min, spk_top1_ratio
   - cross-segment consistency of dubbed embeddings within the same original speaker cluster
     -> same_speaker_cross_seg_cos_mean

Never stops or restarts lab processes. Merges results into existing output JSON by run_name by default.
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

import numpy as np
import soundfile as sf

sys.path.insert(0, r"W:\QoderCN\dialect-lab\pylibs")
from opencc import OpenCC  # noqa: E402

_T2S = OpenCC("t2s")

LAB = Path(r"W:\QoderCN\dialect-lab")
FORMAL = LAB / "benchmarks" / "formal"
FFMPEG_BIN = Path(r"C:\Users\User\AppData\Local\Programs\ApexgodUser\assets\runtime_bins\ffmpeg")
FFMPEG = str(FFMPEG_BIN / "ffmpeg.exe")


def norm_chars(s: str) -> str:
    return "".join(ch.lower() for ch in _T2S.convert(s or "") if ch.isalnum())


def lev(a: str, b: str) -> int:
    if a == b:
        return 0
    if len(a) < len(b):
        a, b = b, a
    prev = list(range(len(b) + 1))
    for i, ca in enumerate(a, 1):
        cur = [i]
        for j, cb in enumerate(b, 1):
            cur.append(min(cur[-1] + 1, prev[j] + 1, prev[j - 1] + (ca != cb)))
        prev = cur
    return prev[-1]


def to16k_mono(src: Path, dst: Path):
    dst.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run([FFMPEG, "-y", "-v", "error", "-i", str(src), "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", str(dst)], check=True)


def read_mono16k(p: Path) -> tuple[np.ndarray, int]:
    raw = subprocess.check_output([FFMPEG, "-v", "error", "-i", str(p), "-ac", "1", "-ar", "16000", "-f", "s16le", "-"])
    arr = np.frombuffer(raw, dtype=np.int16).astype(np.float64) / 32768.0
    return arr, 16000


def median_f0(pyworld, x: np.ndarray, sr: int, s_ms: int, e_ms: int) -> float | None:
    i0 = max(0, int(s_ms * sr / 1000))
    i1 = min(len(x), int(e_ms * sr / 1000))
    if i1 - i0 < int(0.08 * sr):
        return None
    seg = np.ascontiguousarray(x[i0:i1], dtype=np.float64)
    if float(np.max(np.abs(seg))) < 1e-3:
        return None
    seg = seg / max(1e-6, float(np.max(np.abs(seg))))
    f0, _t = pyworld.harvest(seg, sr, f0_floor=60.0, f0_ceil=600.0, frame_period=10.0)
    voiced = f0[f0 > 60]
    if len(voiced) < 5:
        return None
    return round(float(np.median(voiced)), 1)


def find_work_files(rec: dict) -> tuple[Path | None, Path | None]:
    if not rec.get("report_path"):
        return None, None
    run_dir = Path(rec["report_path"]).parent
    work_root = run_dir / "work"
    if not work_root.is_dir():
        return None, None
    hits = sorted(work_root.glob("run-*"), key=lambda p: p.stat().st_mtime, reverse=True)
    for h in hits:
        dub = h / "dubbed_vocals.wav"
        orig = h / "vocals.wav"
        if dub.is_file() and orig.is_file():
            return dub, orig
    return None, None


def active_trim(y: np.ndarray, sr: int) -> np.ndarray:
    y = np.asarray(y, dtype=np.float32).reshape(-1)
    hop = max(1, int(0.02 * sr))
    n = max(1, len(y) // hop)
    rms = np.array([np.sqrt(np.mean(y[k * hop:(k + 1) * hop] ** 2) + 1e-12) for k in range(n)])
    pk = float(rms.max()) if len(rms) else 0.0
    if pk < 1e-4:
        return y
    idx = np.where(rms >= 0.25 * pk)[0]
    a = max(0, int(idx[0]) * hop - int(0.02 * sr))
    b = min(len(y), int((idx[-1] + 1) * hop) + int(0.02 * sr))
    return y[a:b]


def infer_clip_key(r: dict) -> str:
    ck = r.get("clip_key")
    if ck:
        return str(ck).strip().upper()
    rep = r.get("report") or {}
    s = f"{r.get('clip_path', '')} {r.get('group', '')} {rep.get('input_video', '')}".lower()
    for k in ("a", "b", "c"):
        if f"clip{k}" in s or f"_{k}_" in s:
            return k.upper()
    return "?"


def cluster_speakers(seg_vecs: list[np.ndarray], seg_ids: list, seg_durs_ms: list[int], seg_starts_ms: list[int], clip_key: str, thr: float = 0.65):
    n = len(seg_vecs)
    if n == 0:
        return {}, [], {}
    V = np.stack(seg_vecs, axis=0)
    clusters = [[i] for i in range(n)]
    while len(clusters) > 1:
        best_sim, best_pair = -1.0, None
        for a in range(len(clusters)):
            for b in range(a + 1, len(clusters)):
                sub = V[clusters[a]] @ V[clusters[b]].T
                s = float(sub.mean())
                if s > best_sim:
                    best_sim, best_pair = s, (a, b)
        if best_pair is None or best_sim < thr:
            break
        a, b = best_pair
        clusters[a] = clusters[a] + clusters[b]
        del clusters[b]

    def centroid(idxs):
        m = V[idxs].mean(axis=0)
        return m / (np.linalg.norm(m) + 1e-9)

    cands = []
    for idxs in clusters:
        dur_s = sum(seg_durs_ms[i] for i in idxs) / 1000.0
        first_start = min(seg_starts_ms[i] for i in idxs)
        cands.append({"idxs": sorted(idxs), "dur_s": dur_s, "first_start": first_start, "centroid": centroid(idxs)})
    kept = [c for c in cands if c["dur_s"] >= 0.5]
    if not kept:
        kept = [max(cands, key=lambda c: c["dur_s"])]
    kept.sort(key=lambda c: (c["first_start"], c["idxs"][0]))
    for i, c in enumerate(kept):
        c["label"] = f"{clip_key}_SPK{i + 1}"

    labels = [c["label"] for c in kept]
    cents = {c["label"]: c["centroid"] for c in kept}
    seg_own = {}
    seg_own_sim = {}
    for i in range(n):
        owner = next((c for c in kept if i in c["idxs"]), None)
        if owner is None:
            sims = {lb: float(np.dot(V[i], cents[lb])) for lb in labels}
            lb = max(labels, key=lambda k: sims[k])
            seg_own[i] = lb
            seg_own_sim[i] = sims[lb]
        else:
            lb = owner["label"]
            seg_own[i] = lb
            seg_own_sim[i] = float(np.dot(V[i], cents[lb]))

    summary = {
        "threshold": thr,
        "cluster_count": len(labels),
        "clusters": [
            {
                "label": c["label"],
                "n_segments": len(c["idxs"]),
                "speech_duration_s": round(c["dur_s"], 2),
                "seg_ids": [seg_ids[i] for i in c["idxs"]],
            }
            for c in kept
        ],
        "orig_seg_to_cluster_cos_mean": round(float(np.mean(list(seg_own_sim.values()))), 4),
    }
    return seg_own, labels, cents, summary


def mean_or_none(vals):
    return round(float(np.mean(vals)), 4) if vals else None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--formal", default=str(FORMAL), help="comma-separated benchmark dirs containing benchmark_summary.json")
    ap.add_argument("--runs", default="", help="comma-separated exact run_name filter")
    ap.add_argument("--routes", default="", help="comma-separated route filter")
    ap.add_argument("--pass-filter", dest="pass_filter", default="", help="cold or warm")
    ap.add_argument("--group-contains", default="")
    ap.add_argument("--item-timeout", default="120s")
    ap.add_argument("--asr-timeout", type=int, default=1800)
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--out", default="", help="default <first_formal>/post_effect_check.json")
    ap.add_argument("--no-merge", action="store_true")
    ap.add_argument("--no-asr", action="store_true")
    ap.add_argument("--extra-clean-refs", default="", help="comma-separated extra clean_refs JSON files")
    ap.add_argument("--clean-ref-by-id", action="store_true", help="group A_spk_* clean refs by cr['id'] (A1/A2/A3 per-role) instead of cr['speaker']")
    args = ap.parse_args()

    import librosa
    import onnxruntime
    import pyworld
    import torch
    import torchaudio.compliance.kaldi as kaldi

    formals = [Path(p.strip()) for p in args.formal.split(",") if p.strip()]
    out_path = Path(args.out) if args.out else (formals[0] / "post_effect_check.json")
    work_dir = out_path.parent / "post_asr_work"
    work_dir.mkdir(parents=True, exist_ok=True)

    opts = onnxruntime.SessionOptions()
    opts.intra_op_num_threads = 2
    opts.inter_op_num_threads = 1
    camp_sess = onnxruntime.InferenceSession(
        str(LAB / "assets" / "models" / "cosyvoice3" / "campplus.onnx"),
        sess_options=opts,
        providers=["CPUExecutionProvider"],
    )
    camp_in = camp_sess.get_inputs()[0].name

    def spk_vec(y, sr):
        yt = active_trim(y, sr)
        y16 = librosa.resample(yt, orig_sr=sr, target_sr=16000) if sr != 16000 else yt
        if len(y16) < 1600:
            y16 = np.pad(y16, (0, 1600 - len(y16)))
        speech = torch.from_numpy(np.asarray(y16, dtype=np.float32)).unsqueeze(0)
        feat = kaldi.fbank(speech, num_mel_bins=80, dither=0, sample_frequency=16000)
        feat = feat - feat.mean(dim=0, keepdim=True)
        emb = camp_sess.run(None, {camp_in: feat.unsqueeze(0).numpy()})[0].flatten()
        return emb / (np.linalg.norm(emb) + 1e-9)

    def read_mono_f32(p: Path):
        y, sr = sf.read(str(p), dtype="float32", always_2d=True)
        return y.mean(axis=1), sr

    run_filter = {x.strip() for x in args.runs.split(",") if x.strip()}
    route_filter = {x.strip() for x in args.routes.split(",") if x.strip()}

    all_runs = {}
    for fdir in formals:
        data = json.loads((fdir / "benchmark_summary.json").read_text(encoding="utf-8"))
        for r in data.get("runs", []):
            if r.get("rc") != 0 or not r.get("report"):
                continue
            rn = r["run_name"]
            if run_filter and rn not in run_filter:
                continue
            if route_filter and r.get("route") not in route_filter:
                continue
            if args.pass_filter and r.get("pass") != args.pass_filter:
                continue
            if args.group_contains and args.group_contains not in r.get("group", ""):
                continue
            all_runs[rn] = r
    runs = [all_runs[k] for k in sorted(all_runs.keys())]

    meta = {}
    ins = []
    for r in runs:
        dub, orig = find_work_files(r)
        if dub is None:
            print("missing work files for", r["run_name"], flush=True)
            continue
        wav16 = work_dir / f"{r['run_name']}.wav"
        to16k_mono(dub, wav16)
        ins.append({"id": r["run_name"], "wav": str(wav16)})
        meta[r["run_name"]] = (r, orig, dub)

    asr_map = {}
    asr_proc_err = ""
    if not args.no_asr and ins:
        list_json = work_dir / "list.json"
        out_json = work_dir / ("asr_out.json" if len(ins) > 1 else f"{ins[0]['id']}_asr_out.json")
        list_json.write_text(json.dumps(ins, ensure_ascii=False, indent=2), encoding="utf-8")
        env = dict(os.environ)
        for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
            env.pop(k, None)
        if out_json.exists():
            out_json.unlink()
        try:
            cp = subprocess.run(
                [str(LAB / "post-asr" / "center-asr.exe"), "-center", args.center, "-list", str(list_json), "-out", str(out_json), "-vad", "-batch", "10", "-item-timeout", args.item_timeout],
                cwd=str(LAB), env=env, check=False, timeout=args.asr_timeout,
            )
            if cp.returncode != 0:
                asr_proc_err = f"center-asr rc={cp.returncode}"
        except subprocess.TimeoutExpired:
            asr_proc_err = f"center-asr timeout={args.asr_timeout}s"
        if out_json.is_file():
            try:
                asr_map = {o["id"]: o for o in json.loads(out_json.read_text(encoding="utf-8"))}
            except Exception as e:
                asr_proc_err += f" read_out_err={e}"
        print("post ASR done:", len(asr_map), "items; proc_err=", asr_proc_err, flush=True)

    clean_refs_meta = json.loads(Path(r"W:\QoderCN\dialect-lab\probe-sc\clean_refs\clean_refs.json").read_text(encoding="utf-8"))
    for extra_p in [p.strip() for p in args.extra_clean_refs.split(",") if p.strip()]:
        clean_refs_meta.extend(json.loads(Path(extra_p).read_text(encoding="utf-8")))
    clean_vecs = {}
    for cr in clean_refs_meta:
        yc, src = read_mono_f32(Path(cr["wav"]))
        clean_vecs[cr["id"]] = spk_vec(yc, src)
    def cr_group(cr):
        return cr["id"] if args.clean_ref_by_id else cr["speaker"]

    spk_refs = {}
    for spk in {cr_group(cr) for cr in clean_refs_meta}:
        vecs = [clean_vecs[cr["id"]] for cr in clean_refs_meta if cr_group(cr) == spk]
        m = np.mean(vecs, axis=0)
        spk_refs[spk] = m / (np.linalg.norm(m) + 1e-9)

    # Precompute original segment embeddings once per clip_key from a deterministic reference run
    orig_cluster_cache = {}
    for rn in sorted(meta.keys()):
        r, orig, _dub = meta[rn]
        ck = infer_clip_key(r)
        if ck in orig_cluster_cache:
            continue
        of_full, sr_of = read_mono_f32(orig)
        segs = sorted(r["report"]["segments"], key=lambda s: (s["start_ms"], str(s["id"])))
        ovecs = []
        sids = []
        sdurs = []
        sstarts = []
        for s in segs:
            oi0 = max(0, int(s["start_ms"] * sr_of / 1000))
            oi1 = min(len(of_full), max(oi0 + 1600, int(s["end_ms"] * sr_of / 1000)))
            ovecs.append(spk_vec(of_full[oi0:oi1], sr_of))
            sids.append(s["id"])
            sdurs.append(max(0, int(s["end_ms"]) - int(s["start_ms"])))
            sstarts.append(int(s["start_ms"]))
        orig_cluster_cache[ck] = cluster_speakers(ovecs, sids, sdurs, sstarts, ck)
        print(f"clip {ck} speaker clusters:", orig_cluster_cache[ck][3]["cluster_count"], flush=True)

    new_items = []
    for rn in sorted(meta.keys()):
        r, orig, dub = meta[rn]
        rep = r["report"]
        o = asr_map.get(rn, {})
        texts = o.get("texts") or []
        asr_concat = " ".join(t.strip() for t in texts if t and t.strip())
        target_concat = "".join(s["final_text"] for s in rep["segments"])
        orig_concat = "".join(s["original_text"] for s in rep["segments"])
        nt, na = norm_chars(target_concat), norm_chars(asr_concat)
        no = norm_chars(orig_concat)
        cer_vs_target = round(lev(nt, na) / max(1, len(nt)), 4) if texts else None
        cer_vs_orig = round(lev(no, na) / max(1, len(no)), 4) if texts else None

        om, osr = read_mono16k(orig)
        dm, dsr = read_mono16k(dub)
        of_full, sr_of = read_mono_f32(orig)
        df_full, sr_df = read_mono_f32(dub)
        clip_key = infer_clip_key(r)
        clip_crs = [cr for cr in clean_refs_meta if str(cr.get("clip", "")).upper() == clip_key]
        seg_own, spk_labels, spk_cents, _cinfo = orig_cluster_cache[clip_key]

        sorted_segs = sorted(rep["segments"], key=lambda s: (s["start_ms"], str(s["id"])))
        seg_index_by_id = {s["id"]: i for i, s in enumerate(sorted_segs)}

        segs_out = []
        cos_vals = []
        clean_cos_vals = []
        a_spk_cos_vals, a_margins, a_top1 = [], [], []
        g_cos_own, g_margins, g_top1, g_orig_own_cos = [], [], [], []
        dvec_by_cluster = {}
        for s in rep["segments"]:
            of0 = median_f0(pyworld, om, osr, s["start_ms"], s["end_ms"])
            df0 = median_f0(pyworld, dm, dsr, s["start_ms"], s["end_ms"])
            oi0 = max(0, int(s["start_ms"] * sr_of / 1000))
            oi1 = min(len(of_full), max(oi0 + 1600, int(s["end_ms"] * sr_of / 1000)))
            di0 = max(0, int(s["start_ms"] * sr_df / 1000))
            di1 = min(len(df_full), max(di0 + 1600, int(s["end_ms"] * sr_df / 1000)))
            ov = spk_vec(of_full[oi0:oi1], sr_of)
            dv = spk_vec(df_full[di0:di1], sr_df)
            cs = round(float(np.dot(ov, dv)), 4)
            cos_vals.append(cs)

            oi = seg_index_by_id.get(s["id"])
            own_cl = seg_own.get(oi, spk_labels[0])
            dvec_by_cluster.setdefault(own_cl, []).append(dv)
            if spk_labels:
                c_own = float(np.dot(dv, spk_cents[own_cl]))
                g_cos_own.append(c_own)
                g_orig_own_cos.append(float(np.dot(ov, spk_cents[own_cl])))
                if len(spk_labels) >= 2:
                    max_other = max(float(np.dot(dv, spk_cents[lb])) for lb in spk_labels if lb != own_cl)
                    marg = c_own - max_other
                    g_margins.append(marg)
                    g_top1.append(1.0 if c_own >= max_other else 0.0)

            best_cr, best_ov_ms = None, -1
            for cr in clip_crs:
                ov_ms = max(0, min(int(s["end_ms"]), cr["end_ms"]) - max(int(s["start_ms"]), cr["start_ms"]))
                if ov_ms > best_ov_ms:
                    best_ov_ms, best_cr = ov_ms, cr
            extra_seg = {"orig_cluster": own_cl}
            if best_cr is not None and best_ov_ms > 0:
                cc = round(float(np.dot(dv, clean_vecs[best_cr["id"]])), 4)
                clean_cos_vals.append(cc)
                extra_seg["matched_clean_ref"] = best_cr["id"]
                extra_seg["clean_seg_cos"] = cc
                if clip_key == "A" and cr_group(best_cr) in spk_refs:
                    own_spk = cr_group(best_cr)
                    a_own = float(np.dot(dv, spk_refs[own_spk]))
                    a_others = [float(np.dot(dv, spk_refs[k])) for k in spk_refs if k != own_spk]
                    marg = a_own - max(a_others)
                    a_spk_cos_vals.append(a_own)
                    a_margins.append(marg)
                    a_top1.append(1.0 if a_own >= max(a_others) else 0.0)
                    extra_seg["spk_margin"] = round(marg, 4)
            segs_out.append({
                "id": s["id"], "start_ms": s["start_ms"], "end_ms": s["end_ms"],
                "final_text": s["final_text"], "original_text": s["original_text"],
                "orig_f0_median_hz": of0, "dub_f0_median_hz": df0,
                "campplus_cos": cs,
                **extra_seg,
            })

        # Same-speaker cross-segment dubbed timbre consistency (pair-weighted mean cosine)
        cross_sims = []
        cross_cluster_means = []
        for cl, vecs in dvec_by_cluster.items():
            if len(vecs) < 2:
                continue
            V = np.stack(vecs, axis=0)
            sim_mat = V @ V.T
            k = len(vecs)
            iu = np.triu_indices(k, k=1)
            pair_vals = sim_mat[iu].tolist()
            cross_sims.extend(pair_vals)
            cross_cluster_means.append(float(np.mean(pair_vals)))

        new_items.append({
            "run_name": rn, "group": r["group"], "pass": r["pass"], "route": r["route"], "dialect": r["dialect"],
            "clip": clip_key, "clip_key": clip_key,
            "asr_err": (o.get("err") or asr_proc_err) if not texts else "",
            "target_concat": target_concat, "orig_concat": orig_concat,
            "asr_concat": asr_concat, "asr_cer_vs_target": cer_vs_target, "asr_cer_vs_orig": cer_vs_orig,
            "campplus_cos_mean": mean_or_none(cos_vals),
            "campplus_cos_min": round(float(min(cos_vals)), 4) if cos_vals else None,
            "clean_seg_cos_mean": mean_or_none(clean_cos_vals),
            "clean_seg_cos_min": round(float(min(clean_cos_vals)), 4) if clean_cos_vals else None,
            "spk_cluster_count": len(spk_labels),
            "spk_cos_mean": mean_or_none(g_cos_own),
            "spk_margin_mean": mean_or_none(g_margins),
            "spk_margin_min": round(float(min(g_margins)), 4) if g_margins else None,
            "spk_top1_ratio": mean_or_none(g_top1),
            "orig_spk_cos_mean": mean_or_none(g_orig_own_cos),
            "same_speaker_cross_seg_cos_mean": mean_or_none(cross_sims),
            "same_speaker_cross_seg_cluster_mean": mean_or_none(cross_cluster_means),
            "A_spk_cos_mean": mean_or_none(a_spk_cos_vals),
            "A_spk_margin_mean": mean_or_none(a_margins),
            "A_spk_margin_min": round(float(min(a_margins)), 4) if a_margins else None,
            "A_top1_ratio": mean_or_none(a_top1),
            "segments": segs_out,
        })

    merged_items = {}
    merged_clusters = {}
    if not args.no_merge and out_path.is_file():
        try:
            prev = json.loads(out_path.read_text(encoding="utf-8"))
            for it in prev.get("items", []):
                merged_items[it["run_name"]] = it
            merged_clusters = prev.get("speaker_clusters", {}) or {}
        except Exception as e:
            print("warn: could not read existing out for merge:", e, flush=True)
    for it in new_items:
        merged_items[it["run_name"]] = it
    for ck, val in orig_cluster_cache.items():
        merged_clusters[ck] = val[3]

    out_obj = {
        "formals": [str(f) for f in formals],
        "clean_ref_by_id": bool(args.clean_ref_by_id),
        "items": [merged_items[k] for k in sorted(merged_items.keys())],
        "speaker_clusters": merged_clusters,
    }
    tmp = out_path.with_suffix(".json.tmp")
    tmp.write_text(json.dumps(out_obj, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")
    os.replace(tmp, out_path)
    print("WROTE", out_path, "new_items:", len(new_items), "total_items:", len(out_obj["items"]))


if __name__ == "__main__":
    main()
