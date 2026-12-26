"""Aggregate formal BA + held-out C benchmark timings, VRAM and post_effect_check metrics.

Pure stdlib, CPU-only, never imports lab_admin, never starts/stops processes.
All command-line paths must use forward slashes.
"""
import argparse
import json
import math
from pathlib import Path
import statistics
import sys

if any("\\" in a for a in sys.argv):
    raise SystemExit("FATAL: all command-line arguments must use forward slashes")

ROUTES = (
    "s2s", "cosy3", "qwen3tts", "scclone", "scseedvc",
    "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2",
)

ROUTE_META = {
    "s2s": ("基线1 直接S2S风格迁移", "Seed-VC V2 convert_style（外部川话参考音带音色，串人，22.05kHz）", "GPL-3.0（Seed-VC V2 主模型/代码）"),
    "cosy3": ("基线2 原词+川话instruct克隆", "CosyVoice3 instruct2（请用四川话表达）+ 原声切片", "Apache-2.0"),
    "qwen3tts": ("基线3 改词+预设Eric音色", "LLM改写 + Qwen3-TTS Eric 固定预设音色（不保原演员）", "Apache-2.0"),
    "scclone": ("保音色1 单阶段改词+自然克隆", "LLM改写 + CosyVoice3 instruct2（请自然口语表达）+ 邻居保护切片", "Apache-2.0"),
    "scseedvc": ("保音色2 级联Qwen源+Seed-VC", "LLM改写 → Qwen3 uncle_ins 源 → Seed-VC V2 纯音色 VC（VC 段 22.05kHz）", "源 Apache-2.0 + VC 段 GPL-3.0（Seed-VC V2）"),
    "sccosyvc": ("保音色3 级联Qwen源+CosyFlow VC", "LLM改写 → Qwen3 uncle_ins 源 → CosyVoice3 Flow 纯音色 VC", "Apache-2.0"),
    "ming3": ("保音色4 Ming3 DIALECT+CAM++", "LLM改写 + Ming-3.0-tts-0.5B DIALECT chuanyu + CAM++ 音色嵌入", "MIT（Ming3 模型）"),
    "soulx": ("保音色5 SoulX-Podcast跨方言CoT", "LLM改写 + SoulX-Podcast-1.7B-dialect <|Sichuan|> 克隆原声", "Apache-2.0"),
    "voxcpm": ("保音色6 VoxCPM2原生(四川话)", "LLM改写 + VoxCPM2 (四川话) 指令可控克隆 + 48kHz 原声参考", "Apache-2.0"),
    "vevo2": ("保音色7 Vevo2四通道解耦", "LLM改写 + Vevo2 原声韵律/音色窗 + Qwen3-TTS 川话风格参考 chroma 解耦", "代码 MIT；权重 CC BY-NC-ND 4.0（非商业研究专用，禁商用）"),
}


def mean(vals):
    vals = [v for v in vals if v is not None and isinstance(v, (int, float)) and not math.isnan(v)]
    return round(statistics.fmean(vals), 4) if vals else None


def fmt(v, digits=2, suffix=""):
    if v is None:
        return "—"
    return f"{v:.{digits}f}{suffix}"


def sum_stretch_s(rec: dict) -> float:
    ws = rec.get("worker_center_stats") or []
    return sum(float(w.get("stretch_dsp_ms", 0.0)) for w in ws if isinstance(w, dict)) / 1000.0


def max_worker_stat(rec: dict, key: str):
    vals = [float(w[key]) for w in (rec.get("worker_center_stats") or []) if isinstance(w, dict) and key in w]
    return max(vals) if vals else None


def run_row_metrics(rec: dict) -> dict:
    rep = rec.get("report") or {}
    t = rep.get("timings") or {}
    vs = rec.get("orchestrator_vram") or {}
    net_ms = float(t.get("rewrite_ms", 0) or 0) + float(t.get("convert_ms", 0) or 0) + float(t.get("mix_mux_ms", 0) or 0)
    out = {
        "run_name": rec["run_name"], "group": rec["group"], "pass": rec["pass"],
        "route": rec["route"], "input_duration_s": rep.get("input_duration_sec"),
        "segment_count": rep.get("segment_count"),
        "wall_s_external": rec.get("wall_s_external"),
        "separate_s": (t.get("separate_ms") or 0) / 1000.0,
        "asr_s": (t.get("asr_ms") or 0) / 1000.0,
        "rewrite_s": (t.get("rewrite_ms") or 0) / 1000.0,
        "convert_s": (t.get("convert_ms") or 0) / 1000.0,
        "mix_mux_s": (t.get("mix_mux_ms") or 0) / 1000.0,
        "net_s": net_ms / 1000.0,
        "total_s": (t.get("total_ms") or 0) / 1000.0,
        "rtf_convert": rep.get("rtf_convert"),
        "duration_diff_ms": rep.get("duration_diff_ms"),
        "stretch_s": round(sum_stretch_s(rec), 3),
        "torch_alloc_max_mib": max_worker_stat(rec, "torch_alloc_mib"),
        "torch_reserved_max_mib": max_worker_stat(rec, "torch_reserved_mib"),
        "vram_above_idle_mib": vs.get("peak_above_baseline_mib"),
        "vram_peak_total_mib": vs.get("peak_total_mib"),
        "vram_samples": vs.get("samples"),
    }
    return out


def aggregate(rows: list[dict]) -> dict:
    keys = [
        "separate_s", "asr_s", "rewrite_s", "convert_s", "mix_mux_s", "net_s", "total_s",
        "rtf_convert", "duration_diff_ms", "stretch_s", "torch_alloc_max_mib",
        "torch_reserved_max_mib", "vram_above_idle_mib", "vram_peak_total_mib", "wall_s_external",
        "asr_cer_vs_target", "asr_cer_vs_orig", "spk_cos_mean", "spk_top1_ratio",
        "spk_margin_mean", "same_speaker_cross_seg_cos_mean", "campplus_cos_mean",
    ]
    out = {k: mean([r.get(k) for r in rows]) for k in keys}
    out["n"] = len(rows)
    for k in ("total_s", "vram_above_idle_mib", "asr_cer_vs_target", "asr_cer_vs_orig", "spk_cos_mean", "spk_top1_ratio"):
        vals = [r.get(k) for r in rows if r.get(k) is not None]
        out[k + "_min"] = round(min(vals), 4) if vals else None
        out[k + "_max"] = round(max(vals), 4) if vals else None
    return out


def attach_effect(m: dict, eff: dict | None) -> dict:
    if not eff:
        return m
    m = dict(m)
    for k in (
        "asr_cer_vs_target", "asr_cer_vs_orig", "campplus_cos_mean", "clean_seg_cos_mean",
        "spk_cos_mean", "spk_margin_mean", "spk_margin_min", "spk_top1_ratio",
        "orig_spk_cos_mean", "same_speaker_cross_seg_cos_mean", "A_spk_cos_mean", "A_top1_ratio",
        "spk_cluster_count", "asr_err",
    ):
        m[k] = eff.get(k)
    ratios = []
    for s in eff.get("segments") or []:
        of0, df0 = s.get("orig_f0_median_hz"), s.get("dub_f0_median_hz")
        if of0 and df0 and of0 > 0:
            ratios.append(float(df0) / float(of0))
    m["f0_ratio_seg_median_mean"] = round(statistics.fmean(ratios), 4) if ratios else None
    return m


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--ba-dir", default="W:/QoderCN/dialect-lab/benchmarks/sc_all10_rich_v1")
    ap.add_argument("--c-dir", default="W:/QoderCN/dialect-lab/benchmarks/sc_all10_rich_v1_clipC")
    ap.add_argument("--effect-warm", default="", help="post_effect_check JSON path with pass=warm items")
    ap.add_argument("--effect-cold", default="", help="post_effect_check JSON path with pass=cold items")
    ap.add_argument("--out-prefix", default="W:/QoderCN/dialect-lab/benchmarks/formal_all10_summary")
    args = ap.parse_args()

    def load_runs(d: str) -> list[dict]:
        p = Path(d) / "benchmark_summary.json"
        if not p.is_file():
            return []
        return json.loads(p.read_text(encoding="utf-8")).get("runs", [])

    all_runs = load_runs(args.ba_dir) + load_runs(args.c_dir)
    eff_warm = {}
    eff_cold = {}
    if args.effect_warm and Path(args.effect_warm).is_file():
        for it in json.loads(Path(args.effect_warm).read_text(encoding="utf-8")).get("items", []):
            eff_warm[it["run_name"]] = it
    if args.effect_cold and Path(args.effect_cold).is_file():
        for it in json.loads(Path(args.effect_cold).read_text(encoding="utf-8")).get("items", []):
            eff_cold[it["run_name"]] = it

    metrics = {}
    for r in all_runs:
        if r.get("rc") == 0 and r.get("report"):
            m = run_row_metrics(r)
            if r["pass"] == "warm":
                m = attach_effect(m, eff_warm.get(r["run_name"]))
            else:
                m = attach_effect(m, eff_cold.get(r["run_name"]))
            metrics[r["run_name"]] = m

    # Completeness audit
    expected = []
    for ck in ("b", "a", "c"):
        for rt in ROUTES:
            for pk in ("cold", "warm"):
                expected.append(f"sc_{ck}_sichuan_{rt}_{pk}")
    present = set(metrics.keys())
    missing = [n for n in expected if n not in present]

    summary = {"missing_runs": missing, "expected_count": len(expected), "present_count": len(present), "routes": {}}
    md = []
    md.append("# 十条川话路线正式实测汇总（模型中心隔离端口 19531，rewrite_variant=rich）")
    md.append("")
    md.append(f"- 覆盖度：应有 `{len(expected)}` 组（10 路线 × 3 切片 B/A/C × 冷/暖），实到 `{len(present)}` 组；缺失 `{len(missing)}` 个。")
    if missing:
        md.append(f"- 缺失清单：`{missing}`")
    md.append("- 素材：Clip B = `yuye-改嫁屠夫后我把日子过红火了…mp4` 前 24.0s（720×1280，经 ASR 核准为**关于该剧的单人口播旁白**、非多人剧情对白，语速较快，检验长段吞吐、男声旁白声纹一致性与 LLM 长句改写）；Clip A = 《重生刚分家，带龙凤胎深山暴富》第 3 集高光片段 10.03s（1012×1812，含三名发声角色 A1/A2/A3，检验多角色保音色与防串人）；Clip C = 留出视频《体育系糙汉变成漂亮女生的野野…》60.0–84.0s 共 24.0s（参数调优与提示词选型全程未使用）。")
    md.append("- 耗时口径：`total_s` = `dialect-cli` 报告端到端总耗时（分离 + ASR + 改写 + 核心方言转换 + 混音封装，不含进程冷启动前的中心重启/绑定）；`net_s` = 改写 + 核心转换 + 混音封装（扣除各路线完全一致的 Demucs 分离与 Whisper ASR 公共前处理）；`warm` = 同中心连续第二次运行（单音频模型在 5 分钟保活内常驻，级联两段模型因单音频会话槽互斥仍重载）。")
    md.append("- 显存口径：`vram_above_idle` = 该运行时间窗内整机 `nvidia-smi` 峰值减去本轮 cold 前干净空闲基线（含 CUDA context 与运行时开销）；`torch_alloc_max` = 各转换场景 worker 报告的单场景 PyTorch 最大张量分配峰值中的最大值（不含 CUDA context/cuDNN handle 等非张量占用）。")
    md.append("- 效果口径（`warm` 轮配音音轨）：`CER_t` = 模型中心 `highlight.transcribe`（Whisper + Silero VAD）识别配音相对「LLM 改写后川话目标台词 `final_text`」的繁简归一 CER；`CER_o` = 相对「原 ASR 台词 `original_text`」的 CER（含川话正字映射偏差，看相对排序而非绝对地板）；`spk_cos` = 每句配音 CAM++ 嵌入与「原声说话人聚类质心」的余弦相似度均值；`top1` = 配音片段最近邻说话人聚类命中其原说话人比例；`margin` = 对原说话人质心相似度减去对其他说话人质心最大相似度；`cross` = 同一原说话人下各句配音之间的跨句音色一致性；`F0比` = 配音句中位基频/原句中位基频比值的中位数。")
    md.append("")

    # Table 0: Route positioning & license boundaries
    md.append("## 表 0：路线定位与许可证边界（商用分发前必核）")
    md.append("")
    md.append("| 路线 key | 定位 | 链路说明 | 许可证与商用边界 |")
    md.append("|---|---|---|---|")
    for rt in ROUTES:
        label, desc, lic = ROUTE_META[rt]
        md.append(f"| `{rt}` | {label} | {desc} | {lic} |")
    md.append("")
    md.append("注：所有含 LLM 改写的路线，其改写模型 `Qwen2.5-7B-Instruct`（`local-text`）许可证为 Apache-2.0；Vevo2 路线风格参考已换为 Qwen3-TTS（Apache-2.0）合成的 8 段干净参考（`curated_low8`），零演员克隆泄漏，但整条 `vevo2` 仍受 Vevo2 权重 CC BY-NC-ND 4.0 约束，严禁商用部署或进入商用安装包。`s2s` 整路线与 `scseedvc` 的 VC 段使用 Seed-VC V2（GPL-3.0），原生采样率上限 22.05kHz。")
    md.append("")

    # Table 1: Per-route mean across all 3 clips (warm pass)
    md.append("## 表 1：暖轮（模型常驻/稳态）三切片平均核心对比（B/A/C 等权均值，效果取 warm 配音）")
    md.append("")
    md.append("| 路线 key | 定位 | 端到端总耗时 s (min–max) | 路线净耗时 s | 核心转换 s | 转换 RTF | 峰值增量显存 MiB (min–max) | torch alloc max MiB | 时长差 ms | CER_t ↓ | CER_o ↓ | spk_cos ↑ | top1 ↑ | margin ↑ | cross ↑ |")
    md.append("|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for rt in ROUTES:
        rows = [metrics.get(f"sc_{ck}_sichuan_{rt}_warm") for ck in ("b", "a", "c")]
        rows = [r for r in rows if r]
        a = aggregate(rows)
        label, _desc, _lic = ROUTE_META[rt]
        md.append(
            f"| `{rt}` | {label} | {fmt(a['total_s'])} ({fmt(a['total_s_min'])}–{fmt(a['total_s_max'])}) | "
            f"{fmt(a['net_s'])} | {fmt(a['convert_s'])} | {fmt(a['rtf_convert'])} | "
            f"{fmt(a['vram_above_idle_mib'], 0)} ({fmt(a['vram_above_idle_mib_min'], 0)}–{fmt(a['vram_above_idle_mib_max'], 0)}) | "
            f"{fmt(a['torch_alloc_max_mib'], 0)} | {fmt(a['duration_diff_ms'], 0)} | "
            f"{fmt(a['asr_cer_vs_target'], 3)} | {fmt(a['asr_cer_vs_orig'], 3)} | {fmt(a['spk_cos_mean'], 3)} | "
            f"{fmt(a['spk_top1_ratio'], 3)} | {fmt(a['spk_margin_mean'], 3)} | {fmt(a['same_speaker_cross_seg_cos_mean'], 3)} |"
        )
        summary["routes"].setdefault(rt, {})["warm_abc_mean"] = a
    md.append("")

    # Table 2: Cold pass mean across 3 clips
    md.append("## 表 2：冷启动轮（每轮重启中心首次加载模型）三切片平均耗时与显存（B/A/C 等权均值）")
    md.append("")
    md.append("| 路线 key | 端到端总耗时 s (min–max) | 公共前处理 分离+ASR s | LLM 改写 s | 核心转换 s | 混音封装 s | 路线净耗时 s | 峰值增量显存 MiB (min–max) | 整机峰值 MiB | torch alloc/reserved max MiB | 变速 DSP s | 时长差 ms |")
    md.append("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for rt in ROUTES:
        rows = [metrics.get(f"sc_{ck}_sichuan_{rt}_cold") for ck in ("b", "a", "c")]
        rows = [r for r in rows if r]
        a = aggregate(rows)
        md.append(
            f"| `{rt}` | {fmt(a['total_s'])} ({fmt(a['total_s_min'])}–{fmt(a['total_s_max'])}) | "
            f"{fmt(a['separate_s'] + a['asr_s'])} | {fmt(a['rewrite_s'])} | {fmt(a['convert_s'])} | {fmt(a['mix_mux_s'])} | "
            f"{fmt(a['net_s'])} | {fmt(a['vram_above_idle_mib'], 0)} ({fmt(a['vram_above_idle_mib_min'], 0)}–{fmt(a['vram_above_idle_mib_max'], 0)}) | "
            f"{fmt(a['vram_peak_total_mib'], 0)} | {fmt(a['torch_alloc_max_mib'], 0)}/{fmt(a['torch_reserved_max_mib'], 0)} | "
            f"{fmt(a['stretch_s'])} | {fmt(a['duration_diff_ms'], 0)} |"
        )
        summary["routes"][rt]["cold_abc_mean"] = a
    md.append("")

    # Table 3: Warm per clip breakdown (total_s / net_s / vram / CER_t / spk_cos)
    md.append("## 表 3：暖轮逐切片明细（每格：端到端s / 净耗时s / 增量显存MiB / CER_t / spk_cos）")
    md.append("")
    md.append("| 路线 key | Clip B（24.0s） | Clip A（10.03s） | Clip C 留出集（24.0s） |")
    md.append("|---|---|---|---|")
    for rt in ROUTES:
        cells = []
        for ck in ("b", "a", "c"):
            m = metrics.get(f"sc_{ck}_sichuan_{rt}_warm")
            if not m:
                cells.append("—")
            else:
                cells.append(
                    f"{fmt(m['total_s'])} / {fmt(m['net_s'])} / {fmt(m['vram_above_idle_mib'], 0)} / "
                    f"{fmt(m.get('asr_cer_vs_target'), 3)} / {fmt(m.get('spk_cos_mean'), 3)}"
                )
            summary["routes"][rt][f"warm_{ck}"] = m
        md.append(f"| `{rt}` | " + " | ".join(cells) + " |")
    md.append("")

    # Table 4: Cold per clip breakdown
    md.append("## 表 4：冷轮逐切片明细（每格：端到端s / 净耗时s / 增量显存MiB）")
    md.append("")
    md.append("| 路线 key | Clip B（24.0s） | Clip A（10.03s） | Clip C 留出集（24.0s） |")
    md.append("|---|---|---|---|")
    for rt in ROUTES:
        cells = []
        for ck in ("b", "a", "c"):
            m = metrics.get(f"sc_{ck}_sichuan_{rt}_cold")
            if not m:
                cells.append("—")
            else:
                cells.append(
                    f"{fmt(m['total_s'])} / {fmt(m['net_s'])} / {fmt(m['vram_above_idle_mib'], 0)}"
                )
            summary["routes"][rt][f"cold_{ck}"] = m
        md.append(f"| `{rt}` | " + " | ".join(cells) + " |")
    md.append("")

    # Table 5: Clip A multi-role speaker preservation (clean refs A1/A2/A3) + per-role F0
    md.append("## 表 5：Clip A（10.03s，3 角色）干净声纹参考防串人与分角色基频 F0 对照（warm 轮）")
    md.append("")
    by_id_mode = False
    if args.effect_warm and Path(args.effect_warm).is_file():
        by_id_mode = bool(json.loads(Path(args.effect_warm).read_text(encoding="utf-8")).get("clean_ref_by_id"))
    md.append(
        "说明：`A_spk_cos` / `A_margin` / `A_top1` 用干净声纹参考向量计算，当前分组模式 = "
        + ("`clean_ref_by_id`（按 `A1`/`A2`/`A3` 三个参考各自成类，3 分类 top1）" if by_id_mode else "`speaker` 字段（`S1_A1` 与 `S2_A2A3` 两类）")
        + "。干净参考实测：`A1` F0≈417Hz（1.87s）、`A2` F0≈301Hz（1.26s）、`A3` F0≈289Hz（0.43s），CAM++ 互余弦 `cos(A1,A2)=0.107`、`cos(A1,A3)=0.164`、`cos(A2,A3)=0.402`——`A1` 与其余两段差异大，`A2`/`A3` 基频接近且 `A3` 仅 0.43s（「聋了」两字），二者可能为不同角色近音色或同一演员两句，故另需结合表 1/表 3 无监督聚类 `top1`/`margin` 交叉判读。F0 列按每句匹配重叠最大的干净参考 id（`A1`/`A2`/`A3`）分组，格式为 `原声均值Hz → 配音均值Hz`（若女声原声 ~290–420Hz 变成 ~120–150Hz，说明被男声载体压成男声）。"
    )
    md.append("")
    md.append("| 路线 key | A_spk_cos ↑ | A_top1 ↑ | A_margin ↑ | A_margin_min ↑ | CER_t (A) ↓ | F0: 各角色 原声→配音 (Hz) |")
    md.append("|---|---:|---:|---:|---:|---:|---|")
    for rt in ROUTES:
        eff = eff_warm.get(f"sc_a_sichuan_{rt}_warm")
        m = metrics.get(f"sc_a_sichuan_{rt}_warm") or {}
        by_ref = {}
        if eff:
            for s in eff.get("segments") or []:
                cr = s.get("matched_clean_ref") or "?"
                by_ref.setdefault(cr, []).append(s)
        f0_parts = []
        for cr in sorted(by_ref.keys()):
            of0s = [s["orig_f0_median_hz"] for s in by_ref[cr] if s.get("orig_f0_median_hz")]
            df0s = [s["dub_f0_median_hz"] for s in by_ref[cr] if s.get("dub_f0_median_hz")]
            o_s = f"{mean(of0s):.0f}" if of0s else "—"
            d_s = f"{mean(df0s):.0f}" if df0s else "—"
            f0_parts.append(f"{cr}: {o_s}→{d_s}")
        md.append(
            f"| `{rt}` | {fmt(eff.get('A_spk_cos_mean') if eff else None, 3)} | "
            f"{fmt(eff.get('A_top1_ratio') if eff else None, 3)} | "
            f"{fmt(eff.get('A_spk_margin_mean') if eff else None, 3)} | "
            f"{fmt(eff.get('A_spk_margin_min') if eff else None, 3)} | "
            f"{fmt(m.get('asr_cer_vs_target'), 3)} | {'；'.join(f0_parts) or '—'} |"
        )
        summary["routes"][rt]["clipA_role_f0_and_clean_spk"] = {
            "A_spk_cos_mean": eff.get("A_spk_cos_mean") if eff else None,
            "A_top1_ratio": eff.get("A_top1_ratio") if eff else None,
            "A_spk_margin_mean": eff.get("A_spk_margin_mean") if eff else None,
            "A_spk_margin_min": eff.get("A_spk_margin_min") if eff else None,
            "f0_by_clean_ref": {cr: {"orig_hz": mean([s["orig_f0_median_hz"] for s in by_ref[cr] if s.get("orig_f0_median_hz")]),
                                    "dub_hz": mean([s["dub_f0_median_hz"] for s in by_ref[cr] if s.get("dub_f0_median_hz")])}
                               for cr in by_ref},
        }
    md.append("")

    out_json = Path(args.out_prefix + ".json")
    out_md = Path(args.out_prefix + ".md")
    out_json.write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    out_md.write_text("\n".join(md), encoding="utf-8", newline="\n")
    print(f"SUMMARY_WRITTEN present={len(present)}/{len(expected)} missing={len(missing)} json={out_json} md={out_md}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
