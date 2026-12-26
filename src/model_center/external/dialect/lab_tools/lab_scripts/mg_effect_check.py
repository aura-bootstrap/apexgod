"""Per-line male/female effect verification for the mixed-gender Sichuan dialect clip.

Run AFTER conversions with COSY3_PY (needs numpy, soundfile, librosa, pyworld, onnxruntime, torch).
Uses the exact same CAM++ onnx model, kaldi fbank, pyworld harvest, norm_chars/lev and
center-asr.exe protocol as post_effect_check.py, but scores per-segment ASR and ground-truth
male/female labels instead of A/B/C hardcoded clean_refs.

Outputs:
  - mg_effect_summary.json (per-run aggregates overall / male / female + per-segment details)
  - MG_PER_LINE_REPORT.md (human-readable Chinese tables for direct review)
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import sys

import numpy as np
import soundfile as sf

sys.path.insert(0, "W:/QoderCN/dialect-lab/scripts")
import post_effect_check as pec

LAB = pec.LAB


def assign_gender(seg, gt_list):
    s, e = float(seg["start_ms"]), float(seg["end_ms"])
    dur = max(1.0, e - s)
    ov_m = 0.0
    ov_f = 0.0
    hints = []
    for g in gt_list:
        gs, ge = float(g["s"]) * 1000.0, float(g["e"]) * 1000.0
        ov = max(0.0, min(e, ge) - max(s, gs))
        if ov <= 0:
            continue
        if g["gender"] == "M":
            ov_m += ov
        elif g["gender"] == "F":
            ov_f += ov
        if g.get("text_hint") and ov >= 0.35 * min(dur, ge - gs):
            hints.append(g["text_hint"])
    tot = ov_m + ov_f
    if tot <= 0 or max(ov_m, ov_f) / dur < 0.35:
        return "_", round(max(ov_m, ov_f) / dur, 3), ""
    gender = "M" if ov_m >= ov_f else "F"
    return gender, round(max(ov_m, ov_f) / dur, 3), " / ".join(hints[:2])


def rms_db_ratio_stats(om, dm, sr, s_ms, e_ms, next_start_ms, total_dur_ms):
    s = max(0, int(s_ms * sr / 1000))
    e = min(len(om), max(s + 1, int(e_ms * sr / 1000)))
    es = max(0, int(s_ms * sr / 1000))
    ee = min(len(dm), max(es + 1, int(e_ms * sr / 1000)))
    o_seg = om[s:e]
    d_seg = dm[es:ee]
    orig_rms = float(np.sqrt(np.mean(o_seg ** 2))) if len(o_seg) else 0.0
    dub_rms = float(np.sqrt(np.mean(d_seg ** 2))) if len(d_seg) else 0.0
    dub_pk = float(np.max(np.abs(d_seg))) if len(d_seg) else 0.0
    ratio = dub_rms / max(orig_rms, 1e-6)

    # spillover voiced tail after end_ms until min(next_start_ms, end_ms + 2000)
    spill_end_ms = min(total_dur_ms, max(float(e_ms), float(next_start_ms)), float(e_ms) + 2000.0)
    tail_spill_ms = 0.0
    if spill_end_ms - e_ms >= 60:
        ts, te = int(e_ms * sr / 1000), int(spill_end_ms * sr / 1000)
        tail = dm[ts:te]
        hop = int(0.02 * sr)
        n = len(tail) // hop
        if n > 0:
            fr = tail[:n * hop].reshape(n, hop)
            r = np.sqrt(np.mean(fr ** 2, axis=1))
            thr = max(0.018, 0.22 * dub_rms)
            # only count contiguous voiced tail starting within 120ms of slot end (true spillover, not next cue)
            run = 0
            gap = 0
            started = False
            for v in r:
                if v >= thr:
                    run += 1
                    gap = 0
                    started = True
                else:
                    gap += 1
                    if started and gap >= 4:  # 80ms silence ends spillover run
                        break
                    if not started and gap >= 6:  # 120ms leading gap -> tail is separate event/next cue
                        run = 0
                        break
            tail_spill_ms = float(run * 20)
    return orig_rms, dub_rms, dub_pk, ratio, tail_spill_ms


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--formal", required=True)
    ap.add_argument("--gt", default="", help="ground truth JSON; defaults to <formal>/mg_ground_truth.json")
    ap.add_argument("--pass-filter", default="")
    ap.add_argument("--runs", default="")
    ap.add_argument("--routes", default="")
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--out", default="")
    ap.add_argument("--item-timeout", default="300s")
    ap.add_argument("--asr-timeout", type=int, default=1800)
    ap.add_argument("--skip-asr", action="store_true", help="skip center-asr subprocess and read existing asr_out.json (offline testing only)")
    args = ap.parse_args()

    import librosa
    import onnxruntime
    import pyworld
    import torch
    import torchaudio.compliance.kaldi as kaldi

    formal_dir = Path(args.formal)
    gt_path = Path(args.gt) if args.gt else formal_dir / "mg_ground_truth.json"
    gt_obj = json.loads(gt_path.read_text(encoding="utf-8"))
    gt_list = gt_obj["segments_gt"]

    out_path = Path(args.out) if args.out else formal_dir / "mg_effect_summary.json"
    work_dir = out_path.parent / "mg_per_line_asr_work"
    work_dir.mkdir(parents=True, exist_ok=True)

    opts = onnxruntime.SessionOptions()
    opts.intra_op_num_threads = 2
    opts.inter_op_num_threads = 1
    camp_sess = onnxruntime.InferenceSession(
        str(LAB / "assets" / "models" / "cosyvoice3" / "campplus.onnx"),
        sess_options=opts, providers=["CPUExecutionProvider"],
    )
    camp_in = camp_sess.get_inputs()[0].name

    def spk_vec(y, sr):
        yt = pec.active_trim(y, sr)
        y16 = librosa.resample(yt, orig_sr=sr, target_sr=16000) if sr != 16000 else yt
        if len(y16) < 1600:
            y16 = np.pad(y16, (0, 1600 - len(y16)))
        speech = torch.from_numpy(np.asarray(y16, dtype=np.float32)).unsqueeze(0)
        feat = kaldi.fbank(speech, num_mel_bins=80, dither=0, sample_frequency=16000)
        feat = feat - feat.mean(dim=0, keepdim=True)
        emb = camp_sess.run(None, {camp_in: feat.unsqueeze(0).numpy()})[0].flatten()
        return emb / (np.linalg.norm(emb) + 1e-9)

    data = json.loads((formal_dir / "benchmark_summary.json").read_text(encoding="utf-8"))
    run_filter = {x.strip() for x in args.runs.split(",") if x.strip()}
    route_filter = {x.strip() for x in args.routes.split(",") if x.strip()}

    selected = {}
    for r in data.get("runs", []):
        if r.get("rc") != 0 or not r.get("report"):
            continue
        if r.get("clip_key") != "MG":
            continue
        if args.pass_filter and r.get("pass") != args.pass_filter:
            continue
        if run_filter and r["run_name"] not in run_filter:
            continue
        if route_filter and r.get("route") not in route_filter:
            continue
        selected[r["run_name"]] = r
    runs = [selected[k] for k in sorted(selected.keys())]
    if not runs:
        raise SystemExit("no matching MG runs found")

    # Load audio per run, compute segment embeddings & per-seg ASR wav slices
    per_run_cache = {}
    asr_ins = []
    for r in runs:
        rn = r["run_name"]
        dub, orig = pec.find_work_files(r)
        if dub is None:
            print("missing work files for", rn, flush=True)
            continue
        of_full, sr_of = sf.read(str(orig), dtype="float32", always_2d=True)
        df_full, sr_df = sf.read(str(dub), dtype="float32", always_2d=True)
        of_m, df_m = of_full.mean(axis=1), df_full.mean(axis=1)
        om, osr = pec.read_mono16k(orig)
        dm, dsr = pec.read_mono16k(dub)
        segs = sorted(r["report"]["segments"], key=lambda s: (s["start_ms"], str(s["id"])))
        total_dur_ms = int(len(dm) * 1000 / dsr)
        seg_items = []
        for idx, s in enumerate(segs):
            s_ms, e_ms = int(s["start_ms"]), int(s["end_ms"])
            next_ms = int(segs[idx + 1]["start_ms"]) if idx + 1 < len(segs) else total_dur_ms
            g, purity, hint = assign_gender(s, gt_list)
            oi0, oi1 = max(0, int(s_ms * sr_of / 1000)), min(len(of_m), max(int(s_ms * sr_of / 1000) + 1600, int(e_ms * sr_of / 1000)))
            di0, di1 = max(0, int(s_ms * sr_df / 1000)), min(len(df_m), max(int(s_ms * sr_df / 1000) + 1600, int(e_ms * sr_df / 1000)))
            ov = spk_vec(of_m[oi0:oi1], sr_of)
            dv = spk_vec(df_m[di0:di1], sr_df)
            of0 = pec.median_f0(pyworld, om, osr, s_ms, e_ms)
            df0 = pec.median_f0(pyworld, dm, dsr, s_ms, e_ms)
            o_rms, d_rms, d_pk, ratio, spill_ms = rms_db_ratio_stats(om, dm, osr, s_ms, e_ms, next_ms, total_dur_ms)

            asr_id = f"{rn}__{idx:02d}"
            asr_wav = work_dir / f"{asr_id}.wav"
            a0 = max(0, int(s_ms * dsr / 1000))
            a1 = min(len(dm), max(a0 + int(0.25 * dsr), int(e_ms * dsr / 1000)))
            sf.write(str(asr_wav), np.asarray(dm[a0:a1], dtype=np.float32), int(dsr), subtype="PCM_16")
            asr_ins.append({"id": asr_id, "wav": str(asr_wav).replace("\\", "/")})

            seg_items.append({
                "idx": idx, "id": s["id"], "asr_id": asr_id,
                "start_ms": s_ms, "end_ms": e_ms,
                "gender": g, "gender_purity": purity, "gt_hint": hint,
                "original_text": s.get("original_text", ""),
                "final_text": s.get("final_text", ""),
                "orig_f0": of0, "dub_f0": df0,
                "orig_rms": round(o_rms, 4), "dub_rms": round(d_rms, 4), "dub_peak": round(d_pk, 4),
                "energy_ratio": round(ratio, 4), "tail_spill_ms": int(round(spill_ms)),
                "campplus_cos_own_seg": round(float(np.dot(ov, dv)), 4),
                "_ov": ov, "_dv": dv,
            })
        per_run_cache[rn] = (r, seg_items)

    # Run batched per-segment ASR once for all runs (same protocol & output fields as post_effect_check.py)
    asr_map = {}
    asr_err = ""
    list_json = work_dir / "list.json"
    out_json = work_dir / "asr_out.json"
    list_json.write_text(json.dumps(asr_ins, ensure_ascii=False, indent=2), encoding="utf-8")
    env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        env.pop(k, None)
    env["NO_PROXY"] = "*"
    env["no_proxy"] = "*"
    if out_json.exists():
        out_json.unlink()
    import subprocess
    try:
        cp = None if args.skip_asr else subprocess.run(
            [str(LAB / "post-asr" / "center-asr.exe"), "-center", args.center, "-list", str(list_json),
             "-out", str(out_json), "-vad", "-batch", "10", "-item-timeout", args.item_timeout],
            cwd=str(LAB), env=env, check=False, timeout=args.asr_timeout,
        )
        if cp is not None and cp.returncode != 0:
            asr_err = f"center-asr rc={cp.returncode}"
    except subprocess.TimeoutExpired:
        asr_err = f"center-asr timeout={args.asr_timeout}s"
    if out_json.is_file():
        try:
            asr_map = {o["id"]: o for o in json.loads(out_json.read_text(encoding="utf-8")) if "id" in o}
        except Exception as e:
            asr_err += f" read_out_err={e}"

    out_items = []
    for rn, (r, segs) in sorted(per_run_cache.items()):
        # Gender centroids from clean GT original segments (leave-one-out for own)
        clean_M = [s["_ov"] for s in segs if s["gender"] == "M" and s["gender_purity"] >= 0.5 and (s["end_ms"] - s["start_ms"]) >= 500]
        clean_F = [s["_ov"] for s in segs if s["gender"] == "F" and s["gender_purity"] >= 0.5 and (s["end_ms"] - s["start_ms"]) >= 500]
        cent_M_all = np.mean(clean_M, axis=0) if clean_M else None
        cent_F_all = np.mean(clean_F, axis=0) if clean_F else None
        if cent_M_all is not None:
            cent_M_all /= (np.linalg.norm(cent_M_all) + 1e-9)
        if cent_F_all is not None:
            cent_F_all /= (np.linalg.norm(cent_F_all) + 1e-9)

        # speaker clustering on original segments (sanity check: expect ~2 clusters matching M/F)
        ovecs = [s["_ov"] for s in segs]
        sids = [s["id"] for s in segs]
        sdurs = [s["end_ms"] - s["start_ms"] for s in segs]
        sstarts = [s["start_ms"] for s in segs]
        seg_own, spk_labels, spk_cents, cinfo = pec.cluster_speakers(ovecs, sids, sdurs, sstarts, "MG")

        for s in segs:
            nt = pec.norm_chars(s["final_text"])
            no = pec.norm_chars(s["original_text"])
            o_asr = asr_map.get(s["asr_id"], {})
            texts = o_asr.get("texts") or []
            a_txt = " ".join(t.strip() for t in texts if t and t.strip())
            seg_asr_err = (o_asr.get("err") or (asr_err if s["asr_id"] not in asr_map else "")) or ""
            na = pec.norm_chars(a_txt)
            s["asr_text"] = a_txt
            s["asr_err"] = seg_asr_err
            s["asr_cer_vs_final"] = round(pec.lev(nt, na) / max(1, len(nt)), 4) if texts else None
            s["asr_cer_vs_orig"] = round(pec.lev(no, na) / max(1, len(no)), 4) if texts else None
            s["text_change_rate"] = round(pec.lev(no, nt) / max(1, len(no)), 4)
            s["unchanged_text"] = bool(s["text_change_rate"] <= 0.12)
            # acoustic + transcript-length based likely missing / severely truncated line
            short_asr = (not seg_asr_err) and ((len(na) < max(3, int(round(0.32 * len(nt))))) if len(nt) >= 4 else (len(na) == 0)) and (s["asr_id"] in asr_map)
            low_energy = (s["energy_ratio"] < 0.22 and s["orig_rms"] >= 0.02) or (s["dub_peak"] < 0.012 and s["orig_rms"] >= 0.02)
            s["likely_missing"] = bool(short_asr or low_energy)
            s["missing_reason"] = ("low_energy" if low_energy else "") + ("+" if (low_energy and short_asr) else "") + ("short_asr" if short_asr else "")

            # Gender timbre check vs leave-one-out gender centroids
            if s["gender"] == "M" and clean_M:
                own_pool = [s2["_ov"] for s2 in segs if s2["gender"] == "M" and s2["idx"] != s["idx"] and s2["gender_purity"] >= 0.5] or clean_M
                other_pool = clean_F
            elif s["gender"] == "F" and clean_F:
                own_pool = [s2["_ov"] for s2 in segs if s2["gender"] == "F" and s2["idx"] != s["idx"] and s2["gender_purity"] >= 0.5] or clean_F
                other_pool = clean_M
            else:
                own_pool, other_pool = [], []

            if own_pool and other_pool:
                c_own_d = float(np.mean([np.dot(s["_dv"], v) for v in own_pool]))
                c_oth_d = float(np.mean([np.dot(s["_dv"], v) for v in other_pool]))
                c_own_o = float(np.mean([np.dot(s["_ov"], v) for v in own_pool]))
                c_oth_o = float(np.mean([np.dot(s["_ov"], v) for v in other_pool]))
                s["dub_cos_own_gender"] = round(c_own_d, 4)
                s["dub_cos_other_gender"] = round(c_oth_d, 4)
                s["orig_cos_own_gender"] = round(c_own_o, 4)
                s["gender_flip"] = bool(c_own_d < c_oth_d)
                s["orig_gt_self_consistent"] = bool(c_own_o >= c_oth_o)
            else:
                s["dub_cos_own_gender"] = None
                s["dub_cos_other_gender"] = None
                s["gender_flip"] = None
                s["orig_gt_self_consistent"] = None
            s["cluster_label"] = seg_own.get(s["idx"])
            # auto-cluster top1 match on original cluster centroids
            if spk_labels:
                cos_cl = {lb: float(np.dot(s["_dv"], spk_cents[lb])) for lb in spk_labels}
                s["dub_top1_cluster"] = max(cos_cl, key=cos_cl.get)
            else:
                s["dub_top1_cluster"] = None

        def agg(sub):
            n = len(sub)
            if n == 0:
                return {"n": 0}
            flips = [s for s in sub if s.get("gender_flip") is not None]
            f0s_o = [s["orig_f0"] for s in sub if s["orig_f0"]]
            f0s_d = [s["dub_f0"] for s in sub if s["dub_f0"]]
            cer_f = [s["asr_cer_vs_final"] for s in sub if s["asr_cer_vs_final"] is not None]
            cer_o = [s["asr_cer_vs_orig"] for s in sub if s["asr_cer_vs_orig"] is not None]
            er = [s["energy_ratio"] for s in sub]
            co = [s["campplus_cos_own_seg"] for s in sub]
            cgo = [s["dub_cos_own_gender"] for s in sub if s.get("dub_cos_own_gender") is not None]
            spill = [s["tail_spill_ms"] for s in sub]
            return {
                "n": n,
                "unchanged_n": sum(1 for s in sub if s["unchanged_text"]),
                "likely_missing_n": sum(1 for s in sub if s["likely_missing"]),
                "likely_missing_ids": [s["id"] for s in sub if s["likely_missing"]],
                "gender_flip_n": sum(1 for s in flips if s["gender_flip"]),
                "gender_flip_rate": round(sum(1 for s in flips if s["gender_flip"]) / len(flips), 3) if flips else None,
                "orig_gt_self_consistent_rate": round(sum(1 for s in sub if s.get("orig_gt_self_consistent")) / len([s for s in sub if s.get("orig_gt_self_consistent") is not None]), 3) if any(s.get("orig_gt_self_consistent") is not None for s in sub) else None,
                "campplus_cos_own_seg_mean": pec.mean_or_none(co),
                "dub_cos_own_gender_mean": pec.mean_or_none(cgo),
                "orig_f0_med_hz": round(float(np.median(f0s_o)), 1) if f0s_o else None,
                "dub_f0_med_hz": round(float(np.median(f0s_d)), 1) if f0s_d else None,
                "asr_cer_vs_final_mean": pec.mean_or_none(cer_f),
                "asr_cer_vs_orig_mean": pec.mean_or_none(cer_o),
                "energy_ratio_med": round(float(np.median(er)), 3) if er else None,
                "tail_spill_ms_max": max(spill) if spill else 0,
                "tail_spill_gt300ms_n": sum(1 for x in spill if x >= 300),
            }

        all_s = segs
        m_s = [s for s in segs if s["gender"] == "M"]
        f_s = [s for s in segs if s["gender"] == "F"]

        rep = r["report"]
        tm = rep.get("timings") or {}
        wstats = r.get("worker_center_stats") or []
        torch_alloc = [w.get("torch_alloc_mib") for w in wstats if isinstance(w, dict) and w.get("torch_alloc_mib") is not None]
        clean_segs = [s for s in segs if s.get("orig_gt_self_consistent") is not None]
        out_items.append({
            "run_name": rn, "route": r["route"], "pass": r["pass"], "group": r["group"],
            "output_mp4": r.get("output_mp4"),
            "wall_s_external": r.get("wall_s_external"),
            "timings_ms": tm,
            "rtf_total": rep.get("rtf_total"), "rtf_convert": rep.get("rtf_convert"),
            "dropped_tiny_segments": rep.get("dropped_tiny_segments"),
            "segment_count": rep.get("segment_count"),
            "vram_peak_delta_mib": (rep.get("vram") or {}).get("peak_delta_mib"),
            "vram_peak_above_idle_mib": (r.get("orchestrator_vram") or {}).get("peak_above_baseline_mib"),
            "worker_torch_alloc_max_mib": round(max(torch_alloc), 1) if torch_alloc else None,
            "asr_err": asr_err,
            "asr_ok_items": sum(1 for s in segs if s["asr_id"] in asr_map),
            "asr_err_items": sum(1 for s in segs if s.get("asr_err")),
            "orig_cluster_count": cinfo.get("cluster_count"),
            "overall": agg(all_s), "male": agg(m_s), "female": agg(f_s),
            "segments": [{k: v for k, v in s.items() if not k.startswith("_")} for s in segs],
        })

    out_obj = {
        "formal_dir": str(formal_dir).replace("\\", "/"),
        "gt_file": str(gt_path).replace("\\", "/"),
        "gt_meta": {k: v for k, v in gt_obj.items() if k != "segments_gt"},
        "items": out_items,
    }
    out_path.write_text(json.dumps(out_obj, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")

    # Markdown report
    lines = [
        "# 男女对白片段川话转化逐句效果报告",
        "",
        f"- 原片信息：{json.dumps(out_obj['gt_meta'], ensure_ascii=False)}",
        f"- 覆盖运行数：{len(out_items)}（cold/warm 以 run 名后缀区分）",
        "- 指标说明：",
        "  - `未改写`：改写后与原文字符编辑率 ≤12%（近似原样保留普通话）。",
        "  - `疑似漏句/严重吞字`：配音槽内能量比 <0.22（或近无声）或逐句 ASR 字数不足目标 32%。",
        "  - `男女串嗓`：该段配音 CAM++ 声纹与【同性原句均值】的余弦相似度低于与【异性原句均值】（LOO 排除自身）。",
        "  - `原片自检一致率`：同一判据用在【原声】上的准确率（接近 100% 说明男女声纹本身分得很开，指标可信）。",
        "  - `CER_f / CER_o`：逐句配音段 ASR 文本相对改写目标 / 原始文本的字错率（越小越清晰贴合）。",
        "",
        "## 路线汇总（优先看 cold）",
        "",
        "| 路线 | 轮次 | 段数(男/女) | 未改写句数 | 疑似漏句 | 男女串嗓(男/女) | 原片自检 | 男F0 原→配 | 女F0 原→配 | CER_f | 音色cos同段 | 耗时总/改写s | 显存峰值增量MiB |",
        "|---|---|---|---|---|---|---|---|---|---|---|---|---|",
    ]
    for it in out_items:
        ov, m, f = it["overall"], it["male"], it["female"]
        mf_str = f"{m.get('n',0)}/{f.get('n',0)}"
        fl_m = f"{m.get('gender_flip_n',0)}/{m.get('n',0)}"
        fl_f = f"{f.get('gender_flip_n',0)}/{f.get('n',0)}"
        fl_tot = f"{fl_m}+{fl_f}"
        self_rate = ov.get("orig_gt_self_consistent_rate")
        self_s = f"{self_rate:.2f}" if self_rate is not None else "-"
        mf0 = f"{m.get('orig_f0_med_hz') or '-'}→{m.get('dub_f0_med_hz') or '-'}"
        ff0 = f"{f.get('orig_f0_med_hz') or '-'}→{f.get('dub_f0_med_hz') or '-'}"
        tm = it.get("timings_ms") or {}
        t_tot = round((tm.get("total_ms") or 0) / 1000.0, 1)
        t_rw = round((tm.get("rewrite_ms") or 0) / 1000.0, 1)
        lines.append(
            f"| {it['route']} | {it['pass']} | {ov.get('n',0)}({mf_str}) | {ov.get('unchanged_n',0)} | {ov.get('likely_missing_n',0)} "
            f"| {fl_tot} | {self_s} | {mf0} | {ff0} | {ov.get('asr_cer_vs_final_mean') or '-'} | {ov.get('campplus_cos_own_seg_mean') or '-'} "
            f"| {t_tot}/{t_rw} | {it.get('vram_peak_above_idle_mib') or it.get('vram_peak_delta_mib') or '-'} |"
        )

    for it in out_items:
        lines += ["", f"## {it['run_name']}（route={it['route']}, pass={it['pass']}）", "",
                  "| # | 性别 | 时间窗s | 原文 | 川话改写 | 成片逐句ASR | 原F0→配F0 | 能量比 | 同段音色cos | 同性/异性cos | 标记 |",
                  "|---|---|---|---|---|---|---|---|---|---|---|"]
        for s in it["segments"]:
            marks = []
            if s["unchanged_text"]:
                marks.append("未改写")
            if s["likely_missing"]:
                marks.append(f"疑漏({s['missing_reason']})")
            if s["gender_flip"]:
                marks.append("串性别嗓")
            if s["tail_spill_ms"] >= 300:
                marks.append(f"尾溢{s['tail_spill_ms']}ms")
            mk = "、".join(marks) if marks else "正常"
            f0s = f"{s['orig_f0'] or '-'}→{s['dub_f0'] or '-'}"
            cgg = f"{s.get('dub_cos_own_gender')}/{s.get('dub_cos_other_gender')}"
            lines.append(
                f"| {s['idx']+1} | {s['gender']} | {s['start_ms']/1000:.2f}-{s['end_ms']/1000:.2f} | {s['original_text']} | {s['final_text']} "
                f"| {s['asr_text']} | {f0s} | {s['energy_ratio']} | {s['campplus_cos_own_seg']} | {cgg} | {mk} |"
            )

    md_path = out_path.parent / "MG_PER_LINE_REPORT.md"
    md_path.write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    print(f"MG_EFFECT_DONE items={len(out_items)} json={out_path} md={md_path}")


if __name__ == "__main__":
    main()
