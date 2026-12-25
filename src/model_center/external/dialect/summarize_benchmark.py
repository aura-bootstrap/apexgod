#!/usr/bin/env python3
"""Summarize dialect benchmark JSON and optional post-run effect checks into Markdown tables.

Usage:
  python summarize_benchmark.py --summary <benchmark_summary.json> --out <tables.md> [--post-check <post_effect_check.json>] [--metrics-out <metrics.json>]

Pure stdlib; never mutates benchmark inputs.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path

ROUTE_NAMES = {
    "s2s": "方案一 S2S（Seed-VC V2 口音/风格迁移）",
    "cosy3": "方案二 Cosy3（CosyVoice3 instruct2 克隆）",
    "qwen3tts": "方案三 Qwen3TTS（LLM 改写 + 原生方言音色）",
    "scclone": "川话保音色一：LLM川话改写 + Cosy3 原声切片提示克隆",
    "scseedvc": "川话保音色二：Qwen3川话源 + Seed-VC纯音色VC",
    "sccosyvc": "川话保音色三：Qwen3川话源 + CosyFlow音色VC",
    "ming3": "川话保音色四（新模型）：LLM川话改写 + Ming3川渝方言纯音色嵌入克隆",
    "soulx": "川话保音色五（新模型）：LLM川话改写 + SoulX跨方言CoT桥接原声克隆",
    "voxcpm": "川话保音色六（网络突破新模型）：LLM川话改写 + VoxCPM2原生川话指令克隆",
    "vevo2": "川话保音色七（解耦风格音色，CC BY-NC-ND 4.0 研究）：LLM川话改写 + Vevo2川话风格×原声音色解耦",
}
ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2")


GROUP_LABELS = {
    "main_b_sichuan_s2s": "B·四川话·方案一 S2S",
    "main_b_sichuan_cosy3": "B·四川话·方案二 Cosy3",
    "main_b_sichuan_qwen3tts": "B·四川话·方案三 Qwen3TTS",
    "cross_a_sichuan_s2s": "A·四川话·方案一 S2S",
    "cross_a_sichuan_cosy3": "A·四川话·方案二 Cosy3",
    "cross_a_sichuan_qwen3tts": "A·四川话·方案三 Qwen3TTS",
    "dialect_b_cantonese_s2s": "B·粤语·方案一 S2S",
    "dialect_b_cantonese_cosy3": "B·粤语·方案二 Cosy3",
    "dialect_b_beijing_qwen3tts": "B·北京话·方案三 Qwen3TTS",
}
for _ck in ("A", "B", "C"):
    for _rk in ALL_SC_ROUTES:
        GROUP_LABELS[f"sc_{_ck.lower()}_sichuan_{_rk}"] = f"{_ck}·四川话·{ROUTE_NAMES[_rk]}"


def group_label(g: str) -> str:
    if g in GROUP_LABELS:
        return GROUP_LABELS[g]
    if g.startswith("sc_") and "_sichuan_" in g:
        ck_part, rest = g[3:].split("_sichuan_", 1)
        for rk in sorted(ALL_SC_ROUTES, key=len, reverse=True):
            if rest == rk:
                return f"{ck_part.upper()}·四川话·{ROUTE_NAMES[rk]}"
            if rest.startswith(rk + "_") or rest.startswith(rk + "-"):
                suf = rest[len(rk):]
                return f"{ck_part.upper()}·四川话·{ROUTE_NAMES[rk]}（变体{suf}）"
    return g


def find_dub_wav(rec: dict) -> str | None:
    run_dir = Path(rec["report_path"]).parent
    work_root = run_dir / "work"
    if not work_root.is_dir():
        return None
    hits = sorted(work_root.glob("run-*/dubbed_vocals.wav"), key=lambda p: p.stat().st_mtime, reverse=True)
    return str(hits[0]) if hits else None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--summary", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--post-check", default="")
    ap.add_argument("--metrics-out", default="")
    args = ap.parse_args()

    data = json.loads(Path(args.summary).read_text(encoding="utf-8"))
    runs = data.get("runs", [])
    by_name = {r["run_name"]: r for r in runs}
    post = {}
    if args.post_check and Path(args.post_check).is_file():
        pdata = json.loads(Path(args.post_check).read_text(encoding="utf-8"))
        for item in pdata.get("items", []):
            post[item["run_name"]] = item

    lines: list[str] = []
    metrics: dict = {"runs": []}

    lines.append("# 方言转化基准原始数据表\n")
    ref_run = next((r for r in runs if r.get("rc") == 0 and r.get("report")), None)
    if ref_run:
        lines.append("## 0. 实际绑定组件与协议证据（取自运行报告）\n")
        lines.append("| 场景 | 组件 ID | 组件版本 | manifest SHA-256 | 绑定协议 |")
        lines.append("|---|---|---|---|---|")
        for b in ref_run["report"].get("bindings", []):
            c = b.get("component") or {}
            lines.append(f"| {b.get('scene')} | {c.get('id')} | {c.get('version')} | `{c.get('manifest_sha256')}` | {c.get('protocol')} |")
        lines.append("")
    lines.append(f"## 1. 全部 {len(runs)} 次运行耗时明细（秒）\n")
    lines.append("| 运行 | 路线 | 方言 | ASR模式 | 句段(丢/总) | 时长(s) | Demucs分离 | Whisper ASR | LLM改写 | 方言转换(中心wall) | 混音封装 | 路线净耗时 | 端到端总耗时 | CLI外部墙钟 | RTF转换 | RTF总 | 时长差(ms) |")
    lines.append("|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for r in runs:
        label = group_label(r["group"]) + ("·冷" if r["pass"] == "cold" else "·暖")
        if r.get("rc") != 0 or not r.get("report"):
            lines.append(f"| {label} | {r['route']} | {r['dialect']} | - | 失败(rc={r.get('rc')}) | - | - | - | - | - | - | - | - | {r.get('wall_s_external','-')} | - | - | - |")
            metrics["runs"].append({"run_name": r["run_name"], "rc": r.get("rc")})
            continue
        rep = r["report"]
        t = rep["timings"]
        dur = rep["input_duration_sec"]
        net = (t.get("rewrite_ms", 0) + t.get("convert_ms", 0) + t.get("mix_mux_ms", 0)) / 1000
        cwall = None
        stage_walls = [ws["center_job_wall_ms"] for ws in r.get("worker_center_stats", []) if "center_job_wall_ms" in ws]
        if stage_walls:
            cwall = sum(stage_walls) / 1000
        cw_s = f"{cwall:.2f}" if cwall is not None else f"{t['convert_ms']/1000:.2f}"
        lines.append(
            f"| {label} | {r['route']} | {r['dialect']} | {rep.get('asr_mode', '-')} | {rep['dropped_tiny_segments']}/{rep['segment_count']} | {dur:.2f} | "
            f"{t['separate_ms']/1000:.2f} | {t['asr_ms']/1000:.2f} | {t.get('rewrite_ms',0)/1000:.2f} | "
            f"{t['convert_ms']/1000:.2f} ({cw_s}) | {t.get('mix_mux_ms',0)/1000:.2f} | {net:.2f} | "
            f"{t['total_ms']/1000:.2f} | {r.get('wall_s_external',0):.2f} | {rep.get('rtf_convert',0):.2f} | {rep.get('rtf_total',0):.2f} | {rep.get('duration_diff_ms',0):.1f} |"
        )
        ws_dub = [w for w in r.get("worker_center_stats", []) if "torch_alloc_mib" in w]
        w0 = ws_dub[-1] if ws_dub else {}
        ov = r.get("orchestrator_vram", {})
        pre_b = r.get("pre_pass_resident_baseline_mib", ov.get("baseline_mib", 0))
        pk_total = ov.get("peak_total_mib", 0)
        metrics["runs"].append({
            "run_name": r["run_name"], "group": r["group"], "pass": r["pass"],
            "route": r["route"], "dialect": r["dialect"], "rc": r.get("rc"),
            "dur_s": dur, "segment_count": rep["segment_count"], "dropped_tiny": rep["dropped_tiny_segments"],
            "extract_s": t["extract_ms"] / 1000, "separate_s": t["separate_ms"] / 1000, "asr_s": t["asr_ms"] / 1000,
            "rewrite_s": t.get("rewrite_ms", 0) / 1000, "convert_s": t["convert_ms"] / 1000,
            "convert_center_wall_s": cwall, "mix_mux_s": t.get("mix_mux_ms", 0) / 1000,
            "net_s": net, "total_s": t["total_ms"] / 1000, "external_wall_s": r.get("wall_s_external", 0),
            "rtf_convert": rep.get("rtf_convert", 0), "rtf_total": rep.get("rtf_total", 0),
            "duration_diff_ms": rep.get("duration_diff_ms", 0),
            "peak_total_mib": pk_total, "clean_idle_baseline_mib": r.get("clean_idle_baseline_mib", 0),
            "pre_pass_resident_mib": pre_b,
            "peak_above_clean_idle_mib": pk_total - r.get("clean_idle_baseline_mib", 0),
            "peak_above_pre_pass_mib": pk_total - pre_b,
            "torch_alloc_mib": w0.get("torch_alloc_mib"), "torch_reserved_mib": w0.get("torch_reserved_mib"),
            "seg_synth_ms": w0.get("worker_seg_synth_ms"), "stretch_dsp_ms": w0.get("stretch_dsp_ms", 0.0),
            "step_timings": rep.get("step_timings") or [],
            "stages_torch_alloc_mib": [w.get("torch_alloc_mib") for w in ws_dub],
            "stages_seg_synth_ms": [w.get("worker_seg_synth_ms") for w in ws_dub],
            "stretched_segments": w0.get("stretched_segments", 0),
            "dub_wav": find_dub_wav(r), "output_mp4": r.get("output_mp4"), "input_clip": r.get("clip_path"),
            "input_sha256": rep.get("input_sha256"), "output_sha256": rep.get("output_sha256"),
            "output_duration_sec": rep.get("output_duration_sec"),
            "components": [
                {
                    "scene": b.get("scene"),
                    "component_id": (b.get("component") or {}).get("id"),
                    "version": (b.get("component") or {}).get("version"),
                    "manifest_sha256": (b.get("component") or {}).get("manifest_sha256"),
                }
                for b in rep.get("bindings", [])
            ],
        })

    lines.append("\n## 2. 显存与各阶段耗时明细（MiB / 秒；多阶段路线按 stage1 / stage2 顺序列出）\n")
    lines.append("| 运行 | 干净空闲基线 | pass前驻留基线 | 窗口整机峰值 | 峰值-干净空闲 | 峰值-pass前驻留 | 各阶段 torch alloc / reserved | 各阶段纯合成 seg_synth(s) | 各阶段中心wall(s) | stretch补偿(s)/句数(末段) |")
    lines.append("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for r in runs:
        label = group_label(r["group"]) + ("·冷" if r["pass"] == "cold" else "·暖")
        ov = r.get("orchestrator_vram", {})
        pk_total = ov.get("peak_total_mib", 0)
        cb = r.get("clean_idle_baseline_mib", 0)
        pre_b = r.get("pre_pass_resident_baseline_mib", cb)
        ws_dub = [w for w in r.get("worker_center_stats", []) if "torch_alloc_mib" in w]
        if ws_dub:
            tr = " ; ".join(f"{w['torch_alloc_mib']:.0f}/{w['torch_reserved_mib']:.0f}" for w in ws_dub)
            ss = " / ".join(f"{w.get('worker_seg_synth_ms', 0)/1000:.2f}" for w in ws_dub)
            st = f"{ws_dub[-1].get('stretch_dsp_ms', 0.0)/1000:.2f}s / {ws_dub[-1].get('stretched_segments', 0)}"
        else:
            tr, ss, st = "-", "-", "-"
        rep_t = r.get("report") or {}
        sw = " / ".join(f"{x['wall_ms']/1000:.2f}" for x in (rep_t.get("step_timings") or [])) or "-"
        lines.append(f"| {label} | {cb} | {pre_b} | {pk_total} | {pk_total - cb} | {pk_total - pre_b} | {tr} | {ss} | {sw} | {st} |")

    lines.append("\n## 3. 冷会话 → 暖会话加速比（核心配音与端到端）\n")
    lines.append("| 组别 | 冷 convert(s) | 暖 convert(s) | convert加速 | 冷 total(s) | 暖 total(s) | total加速 | 冷 显存峰值增量(干净) | 暖 显存峰值增量(干净) |")
    lines.append("|---|---:|---:|---:|---:|---:|---:|---:|---:|")
    groups = []
    for r in runs:
        if r["group"] not in groups:
            groups.append(r["group"])
    for g in groups:
        c = by_name.get(g + "_cold")
        w = by_name.get(g + "_warm")
        if not c or not w or not c.get("report") or not w.get("report"):
            continue
        cc, wc = c["report"]["timings"]["convert_ms"], w["report"]["timings"]["convert_ms"]
        ct, wt = c["report"]["timings"]["total_ms"], w["report"]["timings"]["total_ms"]
        cb = c.get("clean_idle_baseline_mib", 0)
        cv = c.get("orchestrator_vram", {}).get("peak_total_mib", 0) - cb
        wv = w.get("orchestrator_vram", {}).get("peak_total_mib", 0) - cb
        label = group_label(g)
        lines.append(f"| {label} | {cc/1000:.2f} | {wc/1000:.2f} | {(cc/wc if wc else 0):.2f}x | {ct/1000:.2f} | {wt/1000:.2f} | {(ct/wt if wt else 0):.2f}x | {cv} MiB | {wv} MiB |")

    lines.append("\n## 4. 逐句台词与改写效果对照\n")
    for clip_key in ("B", "A"):
        lines.append(f"\n### 素材 {clip_key} 各路线四川话台词对照\n")
        b_routes = [by_name.get(f"sc_{clip_key.lower()}_sichuan_{rt}_cold") for rt in ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc")]
        if not [r for r in b_routes if r and r.get("report")]:
            b_routes = [by_name.get(f"cross_a_sichuan_{rt}_cold") if clip_key == "A" else by_name.get(f"main_b_sichuan_{rt}_cold") for rt in ("s2s", "cosy3", "qwen3tts")]
        b_routes = [r for r in b_routes if r and r.get("report")]
        if b_routes:
            segs = b_routes[0]["report"]["segments"]
            hdr = "| 时间段(ms) | 原 ASR 台词 | " + " | ".join(f"{r['route']} 最终配音文本" for r in b_routes) + " |"
            sep = "|---|---|" + "---|" * len(b_routes)
            lines.extend([hdr, sep])
            for i, s in enumerate(segs):
                cells = []
                for r in b_routes:
                    rs = r["report"]["segments"]
                    cells.append(rs[i]["final_text"] if i < len(rs) else "-")
                lines.append(f"| {s['start_ms']}–{s['end_ms']} | {s['original_text']} | " + " | ".join(cells) + " |")
    lines.append("\n### 素材 B 其他方言（粤语 / 北京话）逐句对照\n")
    br = [by_name.get(n) for n in ("dialect_b_cantonese_s2s_cold", "dialect_b_cantonese_cosy3_cold", "dialect_b_beijing_qwen3tts_cold")]
    br = [r for r in br if r and r.get("report")]
    if br:
        segs = br[0]["report"]["segments"]
        hdr = "| 时间段(ms) | 原 ASR 台词 | " + " | ".join(f"{r['route']}({r['dialect']})" for r in br) + " |"
        sep = "|---|---|" + "---|" * len(br)
        lines.extend([hdr, sep])
        for i, s in enumerate(segs):
            cells = [r["report"]["segments"][i]["final_text"] if i < len(r["report"]["segments"]) else "-" for r in br]
            lines.append(f"| {s['start_ms']}–{s['end_ms']} | {s['original_text']} | " + " | ".join(cells) + " |")

    if post:
        lines.append("\n## 5. 基准结束后离线复核：输出人声二次 ASR、基频(F0)与干净参考声纹余弦\n")
        lines.append("说明：在全部计时与显存采样结束后，对每条落盘的 `dubbed_vocals.wav`（新人声轨）重新通过模型中心 `highlight.transcribe` 转写，检验实际合成语音的可懂度与川话词汇是否真实说出；`pyworld` 提取各句有声段中位基频 F0（Hz，仅统计浊音帧，不受静音长度影响）；CAM++ 给出原窗口余弦、**按时间重叠匹配的干净演员参考余弦**（`clean_seg_cos`，排除 CueMode 宽窗口/静音污染），以及素材 A 三人说话人余弦 margin（本人说话人向量减其他两人最大值，>0 表示未串人）与本人 Top-1 命中率。CAM++ 官方同说话人参考阈值 0.31（<0.5s 短句偏低，需结合 margin 看）。主链路及二次 ASR 的 ASR 模式见第 1 节 `ASR模式` 列（`silero_vad` = `VAD=true, CueMode=true` 触发 `-ml 0` 自研小窗切句分支：Silero VAD（`threshold=0.35, min_speech=120ms, min_silence=200ms, speech_pad=0`）定真实语音边界，相邻间隔 `<900ms` 且跨度 `<=20s` 的语音段归为连续原声解码块（保留内部真实停顿、不压缩静音，块首末对称外扩 `min(120ms, 外侧静音一半)`），对每块用 `whisper_full`（`vad=false, no_context=true, max_len=0, token_timestamps=false`）连续原声解码得到粗分段文本与时间，再将各粗段首末吸附到重叠的 VAD 真实语音段起止（相邻粗段共享同一 VAD 段时在粗段起点间安全切分并保持单调），最后交由引擎 `GroupSegments` 按 `gap<=300ms`/句末标点/`maxSeg=6s` 归并，兼顾了长上下文听写准确率与真实句边界，避免 `-ml 1` 逐 VAD 小段词级解码丢字、`CueMode -ml 60` 跨静音合并宽窗以及内置 `p.vad` 0.1s 硬编码静音拼接流跨静音混句），CER 已做 OpenCC `t2s` 繁转简与去标点归一（Whisper 听写川话常输出繁体）。\n")
        lines.append("| 运行 | 窗口CAM++(均/最小) | 干净参考余弦(均/最小) | A说话人margin(均/最小)/Top1 | 相对目标CER | 相对原台词CER | 句段 F0 原声→配音(Hz) | 配音目标文本 | 输出人声反向 ASR |")
        lines.append("|---|---|---|---|---:|---:|---|---|---|")
        for r in runs:
            if r.get("rc") != 0 or not r.get("report"):
                continue
            p = post.get(r["run_name"])
            label = group_label(r["group"]) + ("·冷" if r["pass"] == "cold" else "·暖")
            target = " / ".join(s["final_text"] for s in r["report"]["segments"]).replace("|", " ")
            if not p:
                lines.append(f"| {label} | - | - | - | - | - | - | {target} | 未跑 |")
                continue
            asr = (p.get("asr_concat") or ("ERR:" + p.get("asr_err", "") if p.get("asr_err") else "")).replace("|", " ")
            f0s = []
            for seg in p.get("segments", [])[:10]:
                of0, df0 = seg.get("orig_f0_median_hz"), seg.get("dub_f0_median_hz")
                if of0 and df0:
                    f0s.append(f"{of0:.0f}→{df0:.0f}")
            cer_t, cer_o = p.get("asr_cer_vs_target"), p.get("asr_cer_vs_orig")
            cer_ts = f"{cer_t*100:.1f}%" if isinstance(cer_t, (int, float)) else "-"
            cer_os = f"{cer_o*100:.1f}%" if isinstance(cer_o, (int, float)) else "-"
            cm, cmin = p.get("campplus_cos_mean"), p.get("campplus_cos_min")
            camp_txt = f"{cm:.3f} / {cmin:.3f}" if isinstance(cm, float) and isinstance(cmin, float) else "-"
            cc, ccmin = p.get("clean_seg_cos_mean"), p.get("clean_seg_cos_min")
            clean_txt = f"{cc:.3f} / {ccmin:.3f}" if isinstance(cc, float) and isinstance(ccmin, float) else "-"
            mm, mmin, t1 = p.get("A_spk_margin_mean"), p.get("A_spk_margin_min"), p.get("A_top1_ratio")
            marg_txt = f"{mm:.3f}/{mmin:.3f} / {t1*100:.0f}%" if isinstance(mm, float) and isinstance(t1, float) else "-"
            lines.append(f"| {label} | {camp_txt} | {clean_txt} | {marg_txt} | {cer_ts} | {cer_os} | {', '.join(f0s)} | {target} | {asr} |")

        lines.append("\n## 6. 暖会话核心指标速览（音色 · 可懂度 · 耗时 · 显存）\n")
        lines.append("注：单音频阶段路线（s2s/cosy3/qwen3tts/scclone/ming3）的暖轮直接复用 5 分钟空闲保活内的方言 worker；级联路线（scseedvc/sccosyvc）因中心单 `e.dialect` 槽在 stage-1 与 stage-2 之间切换即卸载旧 worker，暖轮的分离/ASR/改写常驻而两段音频模型仍会重载。\n")
        lines.append("| 路线 | 素材 | 干净参考余弦(均) | 窗口CAM++(均) | A margin(均)/Top1 | CER(目标/原词) | 方言转换(s) | 端到端(s) | RTF总 | 整机显存峰值(MiB) | 峰值-干净空闲(MiB) |")
        lines.append("|---|---|---:|---:|---|---|---:|---:|---:|---:|---:|")
        for r in runs:
            if r["pass"] != "warm" or r.get("rc") != 0 or not r.get("report"):
                continue
            p = post.get(r["run_name"], {})
            rep = r["report"]
            ov = r.get("orchestrator_vram", {})
            cb = r.get("clean_idle_baseline_mib", 0)
            pk = ov.get("peak_total_mib", 0)
            label = group_label(r["group"])
            ck = r.get("clip_key") or ("A" if "clipA" in str(rep.get("input_video", "")) else "B")
            def _f(v, d=3):
                return f"{v:.{d}f}" if isinstance(v, (int, float)) else "-"
            def _pct(v):
                return f"{v*100:.1f}%" if isinstance(v, (int, float)) else "-"
            marg_t1 = f"{_f(p.get('A_spk_margin_mean'))} / {_pct(p.get('A_top1_ratio'))}" if p.get("A_spk_margin_mean") is not None else "-"
            cer_pair = f"{_pct(p.get('asr_cer_vs_target'))} / {_pct(p.get('asr_cer_vs_orig'))}"
            lines.append(
                f"| {label} | {ck} | {_f(p.get('clean_seg_cos_mean'))} | {_f(p.get('campplus_cos_mean'))} | {marg_t1} | {cer_pair} | "
                f"{rep['timings']['convert_ms']/1000:.2f} | {rep['timings']['total_ms']/1000:.2f} | {rep.get('rtf_total', 0):.2f} | {pk} | {pk - cb} |"
            )

    out_text = "\n".join(lines) + "\n"
    Path(args.out).parent.mkdir(parents=True, exist_ok=True)
    Path(args.out).write_text(out_text, encoding="utf-8", newline="\n")
    if args.metrics_out:
        Path(args.metrics_out).write_text(json.dumps(metrics, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")
    print("wrote", args.out, "runs:", len(runs))


if __name__ == "__main__":
    main()
