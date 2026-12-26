"""Fixed human-GT 10-line evaluation on MG outputs (immune to per-run ASR segmentation drift).

For every route cold run, evaluates the SAME 10 human-verified GT intervals (F=4 lines, M=6 lines)
on pure vocals (`vocals.wav` original vs `dubbed_vocals.wav` dub):
  - CAM++ on silence-bounded window [lo, hi] that never touches adjacent GT speech
  - pyworld median F0 inside exact [s, e]
  - RMS energy inside exact [s, e] + dub onset offset relative to first GT speech in the containing ASR cue
  - per-GT-window ASR (center-asr.exe) CER vs human subtitle text_hint (and orig-audio ASR floor)
Also computes cross-gender speech coverage: at male GT lines, how often CAM++/F0 is male vs female.

Run with COSY3_PY after conversions. Writes mg_fixed_gt_summary.json + MG_FIXED_GT_REPORT.md.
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

sys.path.insert(0, "W:/QoderCN/dialect-lab/scripts")
import post_effect_check as pec

LAB = pec.LAB
ORDER = ["s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2"]


def clean_hint(h: str) -> str:
    return (h or "").replace(" / ", "").replace("/", "").strip()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--formal", required=True)
    ap.add_argument("--gt", default="")
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--out", default="")
    ap.add_argument("--reuse-asr", action="store_true")
    args = ap.parse_args()

    import onnxruntime
    import pyworld
    import torch
    import torchaudio.compliance.kaldi as kaldi

    formal_dir = Path(args.formal)
    gt_path = Path(args.gt) if args.gt else formal_dir / "mg_ground_truth.json"
    gt_obj = json.loads(gt_path.read_text(encoding="utf-8"))
    gts = sorted(gt_obj["segments_gt"], key=lambda g: float(g["s"]))
    N = len(gts)
    for i, g in enumerate(gts):
        g["_gtid"] = f"GT{i+1:02d}"

    out_path = Path(args.out) if args.out else formal_dir / "mg_fixed_gt_summary.json"
    work_dir = out_path.parent / "mg_fixed_gt_asr_work"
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
        if len(yt) < int(0.05 * sr):
            yt = y
        y16 = y
        import librosa
        if sr != 16000:
            y16 = librosa.resample(yt, orig_sr=sr, target_sr=16000)
        else:
            y16 = yt
        if len(y16) < 1600:
            y16 = np.pad(y16, (0, 1600 - len(y16)))
        speech = torch.from_numpy(np.asarray(y16, dtype=np.float32)).unsqueeze(0)
        feat = kaldi.fbank(speech, num_mel_bins=80, dither=0, sample_frequency=16000)
        feat = feat - feat.mean(dim=0, keepdim=True)
        emb = camp_sess.run(None, {camp_in: feat.unsqueeze(0).numpy()})[0].flatten()
        return emb / (np.linalg.norm(emb) + 1e-9)

    # Silence-bounded windows: never cross prev GT end or next GT start
    wins = []
    for i, g in enumerate(gts):
        s, e = float(g["s"]), float(g["e"])
        prev_e = float(gts[i - 1]["e"]) if i > 0 else 0.0
        next_s = float(gts[i + 1]["s"]) if i + 1 < N else float(gt_obj.get("clip_duration_sec") or 999.0)
        lo = max(prev_e, s - min(0.25, max(0.0, (s - prev_e) / 2.0)))
        hi = min(next_s, e + min(0.25, max(0.0, (next_s - e) / 2.0)))
        wins.append((lo, hi))

    bench = json.loads((formal_dir / "benchmark_summary.json").read_text(encoding="utf-8"))
    recs = [r for r in bench.get("runs", []) if r.get("rc") == 0 and r.get("pass") == "cold" and r.get("report")]
    recs.sort(key=lambda r: ORDER.index(r["route"]) if r["route"] in ORDER else 99)

    per_run = []
    asr_ins = []
    orig_ref_done = False

    def add_asr(item_id, mono16k, lo, hi, wav_dir):
        p = wav_dir / f"{item_id}.wav"
        sf.write(str(p), mono16k[int(lo * 16000):int(hi * 16000)], 16000, subtype="PCM_16")
        asr_ins.append({"id": item_id, "wav": str(p).replace("\\", "/")})

    for r in recs:
        dub_p, orig_p = pec.find_work_files(r)
        if dub_p is None:
            continue
        of_m, sr_o = pec.read_mono16k(orig_p)
        df_m, sr_d = pec.read_mono16k(dub_p)
        segs = sorted(r["report"]["segments"], key=lambda s: (s["start_ms"], str(s["id"])))
        rn = r["run_name"]
        wav_dir = work_dir / rn
        wav_dir.mkdir(parents=True, exist_ok=True)

        if not orig_ref_done:
            for gi, (lo, hi) in enumerate(wins):
                add_asr(f"ORIG__{gi}", of_m, lo, hi, work_dir)
            orig_ref_done = True

        seg_rows = []
        for gi, g in enumerate(gts):
            s_ms, e_ms = int(round(float(g["s"]) * 1000)), int(round(float(g["e"]) * 1000))
            lo, hi = wins[gi]
            oi0, oi1 = int(lo * sr_o), int(hi * sr_o)
            di0, di1 = int(lo * sr_d), int(hi * sr_d)
            ov = spk_vec(of_m[oi0:oi1], sr_o)
            dv = spk_vec(df_m[di0:di1], sr_d)

            of0 = pec.median_f0(pyworld, of_m, sr_o, s_ms, e_ms)
            df0 = pec.median_f0(pyworld, df_m, sr_d, s_ms, e_ms)
            df0_win = pec.median_f0(pyworld, df_m, sr_d, int(lo * 1000), int(hi * 1000))

            o_seg = of_m[int(s_ms * sr_o / 1000):int(e_ms * sr_o / 1000)]
            d_seg = df_m[int(s_ms * sr_d / 1000):int(e_ms * sr_d / 1000)]
            o_rms = float(np.sqrt(np.mean(o_seg ** 2))) if len(o_seg) else 0.0
            d_rms = float(np.sqrt(np.mean(d_seg ** 2))) if len(d_seg) else 0.0

            # Which ASR cue covers this GT line, and when does dub voice actually start in that cue?
            covering = None
            for sg in segs:
                cs, ce = sg["start_ms"] / 1000.0, sg["end_ms"] / 1000.0
                if min(e_ms / 1000.0, ce) - max(s_ms / 1000.0, cs) > 0.25 * (e_ms - s_ms) / 1000.0:
                    covering = sg
                    break
            cue_id = covering["id"] if covering else None
            cue_shared_genders = []
            onset_off_ms = None
            if covering is not None:
                cs_ms, ce_ms = covering["start_ms"], covering["end_ms"]
                for g2 in gts:
                    if min(g2["e"], ce_ms / 1000.0) - max(g2["s"], cs_ms / 1000.0) > 0.2:
                        if g2["gender"] not in cue_shared_genders:
                            cue_shared_genders.append(g2["gender"])
                # find first voiced 20ms frame inside cue in dub
                cs_i, ce_i = int(cs_ms * sr_d / 1000), min(len(df_m), int(ce_ms * sr_d / 1000))
                cue_audio = df_m[cs_i:ce_i]
                hop = int(0.02 * sr_d)
                nf = len(cue_audio) // hop
                if nf > 0:
                    fr = cue_audio[:nf * hop].reshape(nf, hop)
                    rms = np.sqrt(np.mean(fr ** 2, axis=1))
                    pk = float(rms.max()) if len(rms) else 0.0
                    voiced = np.where(rms >= max(0.012, 0.2 * pk))[0]
                    if len(voiced):
                        dub_first_voiced_ms = cs_ms + int(voiced[0]) * 20
                        onset_off_ms = dub_first_voiced_ms - s_ms

            add_asr(f"{rn}__{gi}", df_m, lo, hi, wav_dir)
            seg_rows.append({
                "gtid": g["_gtid"], "idx": gi, "gender": g["gender"],
                "s_ms": s_ms, "e_ms": e_ms, "win_lo_s": round(lo, 3), "win_hi_s": round(hi, 3),
                "gt_text": clean_hint(g.get("text_hint")),
                "orig_f0": of0, "dub_f0": df0, "dub_f0_win": df0_win,
                "orig_rms": round(o_rms, 4), "dub_rms": round(d_rms, 4),
                "energy_ratio": round(d_rms / max(o_rms, 1e-6), 3),
                "campplus_cos_same_gt": round(float(np.dot(ov, dv)), 4),
                "_ov": ov, "_dv": dv,
                "cue_id": cue_id, "cue_genders": "".join(cue_shared_genders),
                "cue_mixed_gender": len(cue_shared_genders) > 1,
                "onset_offset_ms": onset_off_ms,
            })
        per_run.append((r, seg_rows))

    # Run ASR once
    list_json = work_dir / "list.json"
    out_json = work_dir / "asr_out.json"
    list_json.write_text(json.dumps(asr_ins, ensure_ascii=False, indent=2), encoding="utf-8")
    env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        env.pop(k, None)
    env["NO_PROXY"] = "*"
    env["no_proxy"] = "*"
    asr_map = {}
    asr_err = ""
    if not (args.reuse_asr and out_json.is_file()):
        if out_json.exists():
            out_json.unlink()
        cp = subprocess.run(
            [str(LAB / "post-asr" / "center-asr.exe"), "-center", args.center, "-list", str(list_json),
             "-out", str(out_json), "-vad", "-batch", "10", "-item-timeout", "300s"],
            cwd=str(LAB), env=env, check=False, timeout=2400,
        )
        asr_err = "" if cp.returncode == 0 else f"center-asr rc={cp.returncode}"
    if out_json.is_file():
        for o in json.loads(out_json.read_text(encoding="utf-8")):
            if "id" in o:
                asr_map[o["id"]] = o

    def asr_text(key):
        o = asr_map.get(key) or {}
        return " ".join(t.strip() for t in (o.get("texts") or []) if t and t.strip())

    orig_cers = []
    orig_rows = []
    for gi, g in enumerate(gts):
        t = clean_hint(g.get("text_hint"))
        a = asr_text(f"ORIG__{gi}")
        nc_t, nc_a = pec.norm_chars(t), pec.norm_chars(a)
        cer = pec.lev(nc_t, nc_a) / max(1, len(nc_t))
        orig_cers.append(cer)
        orig_rows.append({"gtid": g["_gtid"], "gender": g["gender"], "gt_text": t, "orig_asr": a, "orig_asr_cer_vs_gt": round(cer, 4)})

    out_items = []
    for r, segs in per_run:
        rn = r["run_name"]
        # original centroids per gender (all GTs of that gender, pure)
        M_ov = [s["_ov"] for s in segs if s["gender"] == "M"]
        F_ov = [s["_ov"] for s in segs if s["gender"] == "F"]
        for s in segs:
            gi = s["idx"]
            ov = s["_ov"]
            dv = s["_dv"]
            own_o = [x["_ov"] for x in segs if x["gender"] == s["gender"] and x["idx"] != gi]
            oth_o = F_ov if s["gender"] == "M" else M_ov
            own_d = [x["_dv"] for x in segs if x["gender"] == s["gender"] and x["idx"] != gi]
            o_c_own = float(np.mean([np.dot(ov, v) for v in own_o]))
            o_c_oth = float(np.mean([np.dot(ov, v) for v in oth_o]))
            d_c_own = float(np.mean([np.dot(dv, v) for v in own_o]))
            d_c_oth = float(np.mean([np.dot(dv, v) for v in oth_o]))
            s["orig_self_ok"] = bool(o_c_own > o_c_oth)
            s["dub_cos_own_gender"] = round(d_c_own, 4)
            s["dub_cos_other_gender"] = round(d_c_oth, 4)
            s["gender_flip"] = bool(d_c_oth > d_c_own)
            s["f0_gender_match"] = (s["dub_f0"] is not None and ((s["dub_f0"] >= 165) if s["gender"] == "F" else (s["dub_f0"] <= 170)))
            t = s["gt_text"]
            a = asr_text(f"{rn}__{gi}")
            nc_t, nc_a = pec.norm_chars(t), pec.norm_chars(a)
            s["asr_text"] = a
            s["asr_cer_vs_gt"] = round(pec.lev(nc_t, nc_a) / max(1, len(nc_t)), 4)
            s["low_energy_gt"] = bool(s["energy_ratio"] < 0.35)
        for s in segs:
            s.pop("_ov", None)
            s.pop("_dv", None)

        def agg(sub):
            n = len(sub)
            if not n:
                return {}
            f0o = [x["orig_f0"] for x in sub if x["orig_f0"]]
            f0d = [x["dub_f0"] for x in sub if x["dub_f0"]]
            return {
                "n": n,
                "gender_flip_n": sum(1 for x in sub if x["gender_flip"]),
                "f0_gender_match_n": sum(1 for x in sub if x["f0_gender_match"]),
                "low_energy_n": sum(1 for x in sub if x["low_energy_gt"]),
                "orig_self_ok_n": sum(1 for x in sub if x["orig_self_ok"]),
                "mixed_cue_n": sum(1 for x in sub if x["cue_mixed_gender"]),
                "cer_gt_mean": round(float(np.mean([x["asr_cer_vs_gt"] for x in sub])), 4),
                "cos_same_gt_mean": round(float(np.mean([x["campplus_cos_same_gt"] for x in sub])), 4),
                "cos_own_gender_mean": round(float(np.mean([x["dub_cos_own_gender"] for x in sub])), 4),
                "energy_ratio_med": round(float(np.median([x["energy_ratio"] for x in sub])), 3),
                "orig_f0_med": round(float(np.median(f0o)), 1) if f0o else None,
                "dub_f0_med": round(float(np.median(f0d)), 1) if f0d else None,
                "onset_offset_med_ms": round(float(np.median([x["onset_offset_ms"] for x in sub if x["onset_offset_ms"] is not None])), 0) if any(x["onset_offset_ms"] is not None for x in sub) else None,
            }

        tm = r["report"].get("timings") or {}
        vr = r["report"].get("vram") or {}
        ovram = r.get("orchestrator_vram") or {}
        out_items.append({
            "route": r["route"], "run_name": rn, "pass": r["pass"],
            "asr_segment_count": len(r["report"]["segments"]),
            "output_mp4": r["output_mp4"],
            "timings_ms": tm, "wall_s_external": r.get("wall_s_external"),
            "rtf_total": r["report"].get("rtf_total"),
            "vram_report_delta_mib": vr.get("peak_delta_mib"),
            "vram_above_idle_mib": ovram.get("peak_above_baseline_mib"),
            "vram_peak_total_mib": ovram.get("peak_total_mib") or vr.get("peak_used_mib"),
            "overall": agg(segs),
            "male": agg([s for s in segs if s["gender"] == "M"]),
            "female": agg([s for s in segs if s["gender"] == "F"]),
            "segments": segs,
        })

    summary = {
        "formal_dir": str(formal_dir), "gt_file": str(gt_path),
        "orig_asr_floor_mean_cer_vs_gt": round(float(np.mean(orig_cers)), 4),
        "orig_asr_rows": orig_rows,
        "asr_err": asr_err,
        "items": out_items,
    }
    out_path.write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")

    # Markdown report
    lines = [
        "# 男女对白固定真值（GT）10 句独立评测报告",
        "",
        "- 为什么另做这份报告：各路线 Whisper ASR 分段不稳定（5/8/4 段不等），`GroupSegments` 还会把停顿≤0.3s 且无句末标点的相邻男女句合并成一条 TTS cue，导致按 ASR 段归属性别时把「男+女混合段」整体记成男段（掩盖女声被男声念）。本报告固定用人工核实的 10 句 GT 时间窗（女 4 句 GT1/2/3/8，男 6 句 GT4/5/6/7/9/10），所有路线在完全相同的纯净人声窗口上比较。",
        "- 音频源：Demucs 分离原人声 `vocals.wav` vs 配音纯人声 `dubbed_vocals.wav`（不含 BGM 干扰）。",
        "- CAM++ 窗：GT 前后各扩展最多 0.25s，但绝不越过上一句 GT 结束点或下一句 GT 起点（`active_trim` 后再提嵌入）。",
        "- `串嗓`：配音 CAM++ 与异性 GT 原声均值余弦 > 与同性 GT 原声均值余弦（LOO）。`F0达标`：女声配音中位 F0≥165Hz、男声≤170Hz（在精确 [s,e] 内统计，因此也反映抢拍/提前说完导致的错配）。",
        "- `原片自检`：原声 CAM++ 同判据一致性；`低能量`：精确 [s,e] 内配音 RMS/原声 RMS < 0.35（演员张嘴时配音近无声/已提前说完）。",
        "- `CER_gt`：在 [lo,hi] 窗内对配音纯人声跑中心 ASR，与烧录字幕人工文本的字错率；原声同一协议 ASR 的自身 CER 见下（评测底噪基线）。",
        f"- 原声 ASR 对人工 GT 字幕的平均 CER 基线 = **{summary['orig_asr_floor_mean_cer_vs_gt']:.4f}**（asr_err={asr_err or '无'}）。",
        "",
        "| GT | 性别 | 时间窗s | 字幕真值 | 原声ASR | 原声CER |",
        "|---|---|---|---|---|---|",
    ]
    for rr, g in zip(orig_rows, gts):
        lines.append(f"| {rr['gtid']} | {rr['gender']} | {g['s']:.2f}-{g['e']:.2f} | {rr['gt_text']} | {rr['orig_asr']} | {rr['orig_asr_cer_vs_gt']} |")

    lines += [
        "",
        "## 路线汇总（cold，固定 GT 10 句口径）",
        "",
        "| 路线 | ASR段数 | 混合性别cue覆盖GT句数 | 串嗓(男/女) | F0达标(男/女) | 低能量(男/女) | 原片自检 | CER_gt(总/男/女) | 同GT句音色cos(男/女) | 男F0原→配 | 女F0原→配 | 改写s/转换s/总s | 增量显存MiB(整机峰值MiB) |",
        "|---|---|---|---|---|---|---|---|---|---|---|---|---|",
    ]
    for it in out_items:
        m, f, o = it["male"], it["female"], it["overall"]
        tm = it["timings_ms"]
        lines.append(
            f"| {it['route']} | {it['asr_segment_count']} | {o.get('mixed_cue_n')} | "
            f"{m.get('gender_flip_n')}/{f.get('gender_flip_n')} | "
            f"{m.get('f0_gender_match_n')}/{m.get('n')} : {f.get('f0_gender_match_n')}/{f.get('n')} | "
            f"{m.get('low_energy_n')}/{m.get('n')} : {f.get('low_energy_n')}/{f.get('n')} | "
            f"{o.get('orig_self_ok_n')}/{o.get('n')} | "
            f"{o.get('cer_gt_mean')}/{m.get('cer_gt_mean')}/{f.get('cer_gt_mean')} | "
            f"{m.get('cos_same_gt_mean')}/{f.get('cos_same_gt_mean')} | "
            f"{m.get('orig_f0_med')}→{m.get('dub_f0_med')} | {f.get('orig_f0_med')}→{f.get('dub_f0_med')} | "
            f"{round(tm.get('rewrite_ms',0)/1000,1)}/{round(tm.get('convert_ms',0)/1000,1)}/{round(tm.get('total_ms',0)/1000,1)} | "
            f"{it['vram_above_idle_mib']}({it['vram_peak_total_mib']}) |"
        )

    for it in out_items:
        lines += [
            "",
            f"## {it['route']}（ASR 段数 {it['asr_segment_count']}）",
            "",
            "| GT | 性别 | 真值句 | 窗内ASR | CER_gt | 原F0→配F0 | 窗内配F0 | 能量比 | 同句cos | 同性/异性cos | cue | 开口偏移ms | 标记 |",
            "|---|---|---|---|---|---|---|---|---|---|---|---|---|",
        ]
        for s in it["segments"]:
            marks = []
            if s["gender_flip"]:
                marks.append("串嗓")
            if not s["f0_gender_match"]:
                marks.append("F0反性")
            if s["low_energy_gt"]:
                marks.append("低能量")
            if s["cue_mixed_gender"]:
                marks.append(f"混男女cue({s['cue_genders']})")
            mk = "、".join(marks) if marks else "正常"
            lines.append(
                f"| {s['gtid']} | {s['gender']} | {s['gt_text']} | {s['asr_text']} | {s['asr_cer_vs_gt']} | "
                f"{s['orig_f0']}→{s['dub_f0']} | {s['dub_f0_win']} | {s['energy_ratio']} | {s['campplus_cos_same_gt']} | "
                f"{s['dub_cos_own_gender']}/{s['dub_cos_other_gender']} | {s['cue_id']} | {s['onset_offset_ms']} | {mk} |"
            )

    md_path = out_path.parent / "MG_FIXED_GT_REPORT.md"
    md_path.write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    print(f"MG_FIXED_GT_DONE json={out_path} md={md_path} asr_err={asr_err or 'none'}", flush=True)


if __name__ == "__main__":
    main()
