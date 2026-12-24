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
}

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
    lines.append("## 1. 全部 18 次运行耗时明细（秒）\n")
    lines.append("| 运行 | 路线 | 方言 | 句段(丢/总) | 时长(s) | Demucs分离 | Whisper ASR | LLM改写 | 方言转换(中心wall) | 混音封装 | 路线净耗时 | 端到端总耗时 | CLI外部墙钟 | RTF转换 | RTF总 | 时长差(ms) |")
    lines.append("|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for r in runs:
        label = GROUP_LABELS.get(r["group"], r["group"]) + ("·冷" if r["pass"] == "cold" else "·暖")
        if r.get("rc") != 0 or not r.get("report"):
            lines.append(f"| {label} | {r['route']} | {r['dialect']} | 失败(rc={r.get('rc')}) | - | - | - | - | - | - | - | - | {r.get('wall_s_external','-')} | - | - | - |")
            metrics["runs"].append({"run_name": r["run_name"], "rc": r.get("rc")})
            continue
        rep = r["report"]
        t = rep["timings"]
        dur = rep["input_duration_sec"]
        net = (t.get("rewrite_ms", 0) + t.get("convert_ms", 0) + t.get("mix_mux_ms", 0)) / 1000
        cwall = None
        for ws in r.get("worker_center_stats", []):
            if "center_job_wall_ms" in ws:
                cwall = ws["center_job_wall_ms"] / 1000
        cw_s = f"{cwall:.2f}" if cwall is not None else f"{t['convert_ms']/1000:.2f}"
        lines.append(
            f"| {label} | {r['route']} | {r['dialect']} | {rep['dropped_tiny_segments']}/{rep['segment_count']} | {dur:.2f} | "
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

    lines.append("\n## 2. 显存占用明细（MiB）\n")
    lines.append("| 运行 | 干净空闲基线 | pass前驻留基线 | 窗口整机峰值 | 峰值-干净空闲 | 峰值-pass前驻留 | torch alloc / reserved | 纯合成seg_synth(s) | stretch补偿(s)/句数 |")
    lines.append("|---|---:|---:|---:|---:|---:|---:|---:|---:|")
    for r in runs:
        label = GROUP_LABELS.get(r["group"], r["group"]) + ("·冷" if r["pass"] == "cold" else "·暖")
        ov = r.get("orchestrator_vram", {})
        pk_total = ov.get("peak_total_mib", 0)
        cb = r.get("clean_idle_baseline_mib", 0)
        pre_b = r.get("pre_pass_resident_baseline_mib", cb)
        ws_dub = [w for w in r.get("worker_center_stats", []) if "torch_alloc_mib" in w]
        if ws_dub:
            w0 = ws_dub[-1]
            tr = f"{w0['torch_alloc_mib']:.0f} / {w0['torch_reserved_mib']:.0f}"
            ss = f"{w0.get('worker_seg_synth_ms', 0)/1000:.2f}"
            st = f"{w0.get('stretch_dsp_ms', 0.0)/1000:.2f}s / {w0.get('stretched_segments', 0)}"
        else:
            tr, ss, st = "-", "-", "-"
        lines.append(f"| {label} | {cb} | {pre_b} | {pk_total} | {pk_total - cb} | {pk_total - pre_b} | {tr} | {ss} | {st} |")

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
        label = GROUP_LABELS.get(g, g)
        lines.append(f"| {label} | {cc/1000:.2f} | {wc/1000:.2f} | {(cc/wc if wc else 0):.2f}x | {ct/1000:.2f} | {wt/1000:.2f} | {(ct/wt if wt else 0):.2f}x | {cv} MiB | {wv} MiB |")

    lines.append("\n## 4. 逐句台词与改写效果对照\n")
    for clip_key in ("B", "A"):
        lines.append(f"\n### 素材 {clip_key} 各路线四川话台词对照\n")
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
        lines.append("\n## 5. 基准结束后离线复核：输出人声二次 ASR 与基频(F0)对比\n")
        lines.append("说明：在全部计时与显存采样结束后，对每条暖会话路线落盘的 `dubbed_vocals.wav`（新人声轨）重新通过模型中心 `highlight.transcribe`（Vulkan `cue_mode`）转写，检验实际合成语音的可懂度与方言词汇是否真实说出；并用 `pyworld` 提取各句有声段中位基频 F0（Hz），客观衡量固定男声 Eric/Dylan 对原演员音高/性别的偏移。\n")
        lines.append("| 运行 | 配音目标文本（final_text 拼接） | 输出人声反向 ASR | 相对目标文本 CER | 相对原台词 CER | 句段 F0 原声→配音中位数(Hz) |")
        lines.append("|---|---|---|---:|---:|---|")
        for r in runs:
            if r["pass"] != "warm" or r.get("rc") != 0:
                continue
            p = post.get(r["run_name"])
            label = GROUP_LABELS.get(r["group"], r["group"])
            target = " / ".join(s["final_text"] for s in r["report"]["segments"])
            if not p:
                lines.append(f"| {label} | {target} | 未跑 | - | - | - |")
                continue
            asr = p.get("asr_concat", "").replace("|", "\\|")
            f0s = []
            for seg in p.get("segments", [])[:12]:
                of0, df0 = seg.get("orig_f0_median_hz"), seg.get("dub_f0_median_hz")
                if of0 and df0:
                    f0s.append(f"{of0:.0f}→{df0:.0f}")
            cer_t = p.get("asr_cer_vs_target", "-")
            cer_o = p.get("asr_cer_vs_orig", "-")
            cer_ts = f"{cer_t*100:.1f}%" if isinstance(cer_t, float) else str(cer_t)
            cer_os = f"{cer_o*100:.1f}%" if isinstance(cer_o, float) else str(cer_o)
            lines.append(f"| {label} | {target} | {asr} | {cer_ts} | {cer_os} | {', '.join(f0s)} |")

    out_text = "\n".join(lines) + "\n"
    Path(args.out).parent.mkdir(parents=True, exist_ok=True)
    Path(args.out).write_text(out_text, encoding="utf-8", newline="\n")
    if args.metrics_out:
        Path(args.metrics_out).write_text(json.dumps(metrics, ensure_ascii=False, indent=2), encoding="utf-8", newline="\n")
    print("wrote", args.out, "runs:", len(runs))


if __name__ == "__main__":
    main()
