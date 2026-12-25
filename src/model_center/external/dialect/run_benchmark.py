#!/usr/bin/env python3
"""Controlled sequential benchmark for dialect routes on model center.

Guarantees:
- All inference goes through model center via built engine dialect-cli (no direct runner calls).
- One global nvidia-smi sampler records a continuous timestamped series across the whole
  matrix; per-run peak and peak-above-clean-idle are computed from the exact time window.
- Cold runs restart the isolated lab center and re-bind/verify so no previous model stays resident.
- Warm runs immediately follow their cold run on the same center to measure session reuse.
- Records worker torch_max_alloc_mib / torch_reserved_mib lines from center stderr log per window.

Output: <out_dir>/benchmark_summary.json and BENCHMARK_TABLE.md (Markdown tables for report).
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import statistics
import subprocess
import sys
import threading
import time

LAB = Path(r"W:\QoderCN\dialect-lab")
SCRIPTS = LAB / "scripts"
sys.path.insert(0, str(SCRIPTS))
import lab_admin  # noqa: E402

FFMPEG_BIN = r"C:\Users\User\AppData\Local\Programs\ApexgodUser\assets\runtime_bins\ffmpeg"
FFPROBE = os.path.join(FFMPEG_BIN, "ffprobe.exe")
FFMPEG = os.path.join(FFMPEG_BIN, "ffmpeg.exe")


class GlobalVramSampler:
    def __init__(self, binary="nvidia-smi", interval_ms=200):
        self.binary = binary
        self.interval_ms = interval_ms
        self.samples: list[tuple[float, int]] = []
        self.lock = threading.Lock()
        self.stop_flag = threading.Event()
        self.proc = None
        self.thread = None

    def start(self):
        self.proc = subprocess.Popen(
            [self.binary, "--query-gpu=memory.used", "--format=csv,noheader,nounits", "-lms", str(self.interval_ms)],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, encoding="ascii", errors="ignore",
        )
        def reader():
            for line in self.proc.stdout:
                if self.stop_flag.is_set():
                    break
                try:
                    v = int(line.strip())
                except Exception:
                    continue
                with self.lock:
                    self.samples.append((time.time(), v))
        self.thread = threading.Thread(target=reader, daemon=True)
        self.thread.start()

    def stop(self):
        self.stop_flag.set()
        if self.proc:
            try:
                self.proc.terminate()
                self.proc.wait(timeout=5)
            except Exception:
                try:
                    self.proc.kill()
                except Exception:
                    pass
        if self.thread:
            self.thread.join(timeout=5)

    def median_recent(self, since_sec=2.0) -> int:
        now = time.time()
        with self.lock:
            vals = [v for (t, v) in self.samples if now - since_sec <= t <= now]
        return int(statistics.median(vals)) if vals else 0

    def window_stats(self, t0: float, t1: float, baseline_mib: int) -> dict:
        with self.lock:
            vals = [v for (t, v) in self.samples if t0 <= t <= t1]
        if not vals:
            return {"samples": 0, "peak_total_mib": 0, "peak_above_baseline_mib": 0, "baseline_mib": baseline_mib}
        pk = max(vals)
        return {
            "samples": len(vals),
            "peak_total_mib": pk,
            "peak_above_baseline_mib": pk - baseline_mib,
            "baseline_mib": baseline_mib,
        }


DEFAULT_CLIP_C_SRC = (
    r"C:\Users\User\Downloads\笨蛋野野\2026-09-25_体育系糙汉变成漂亮女生的野野，迎来了比她还笨蛋的妹妹后 事情迎来了新的退展。"
    r"#AI创作浪潮计划#即_7689008235184999689\2026-09-25_体育系糙汉变成漂亮女生的野野，迎来了比她还笨蛋的妹妹后 事情迎来了新的退展。"
    r"#AI创作浪潮计划#即_7689008235184999689.mp4"
)
ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2")


def prep_input_clip(src: str, dst: Path, duration_sec: float, start_sec: float = 0.0) -> dict:
    dst.parent.mkdir(parents=True, exist_ok=True)
    cmd = [FFMPEG, "-y", "-v", "error"]
    if start_sec > 0:
        cmd += ["-ss", f"{start_sec:.3f}"]
    cmd += [
        "-i", src, "-t", f"{duration_sec:.3f}",
        "-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p",
        "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", str(dst),
    ]
    subprocess.run(cmd, check=True)
    return {
        "path": str(dst), "source": src, "start_sec": float(start_sec),
        "cut_duration_sec": duration_sec, "sha256": sha256_file(dst),
    }


def sha256_file(p: Path) -> str:
    import hashlib
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(4 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def ffprobe_info(path: Path) -> dict:
    raw = subprocess.check_output([
        FFPROBE, "-v", "error", "-show_entries", "format=duration:stream=codec_type,codec_name,width,height,sample_rate,channels",
        "-of", "json", str(path),
    ])
    return json.loads(raw.decode("utf-8"))


def read_new_center_stats(log_path: Path, offset: int) -> list[dict]:
    if not log_path.is_file():
        return []
    data = log_path.read_bytes()[offset:]
    text = data.decode("utf-8", errors="replace")
    out = []
    pat = re.compile(r"scene=(\S+) engine=(\S+) segments=(\d+) wall_ms=(\d+) seg_synth_ms=([\d.]+)(?: stretch_dsp_ms=([\d.]+) stretched_segments=([\d.]+))? torch_alloc_mib=([\d.]+) torch_reserved_mib=([\d.]+)")
    for m in pat.finditer(text):
        out.append({
            "scene": m.group(1), "engine": m.group(2), "segments": int(m.group(3)),
            "center_job_wall_ms": int(m.group(4)), "worker_seg_synth_ms": float(m.group(5)),
            "stretch_dsp_ms": float(m.group(6)) if m.group(6) is not None else 0.0,
            "stretched_segments": int(float(m.group(7))) if m.group(7) is not None else 0,
            "torch_alloc_mib": float(m.group(8)), "torch_reserved_mib": float(m.group(9)),
        })
    # Also catch llama errors if any
    if "方言台词改写失败" in text:
        for line in text.splitlines():
            if "方言台词改写失败" in line:
                out.append({"llama_rewrite_error": line[-240:]})
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out-dir", default=str(LAB / "benchmarks" / "formal"))
    ap.add_argument("--center", default="http://127.0.0.1:19531")
    ap.add_argument("--only-group", default="", help="optional comma filter of group names")
    ap.add_argument("--profile", default="default", choices=["default", "sichuan-sc"], help="matrix profile: default=all dialects; sichuan-sc=Sichuan baselines + Sichuan timbre-preserving routes on A and B")
    ap.add_argument("--routes", default="", help="optional comma filter of route keys (e.g. ming3,scclone)")
    ap.add_argument("--skip-completed", action="store_true", help="skip groups whose cold (and warm when mode=both) already have rc==0 in summary")
    ap.add_argument("--group-suffix", default="", help="suffix appended to group names (for A/B rounds without overwriting baseline)")
    ap.add_argument("--clips-keys", default="", help="comma subset of A,B,C; default for sichuan-sc is B,A")
    ap.add_argument("--clip-c-src", default=DEFAULT_CLIP_C_SRC)
    ap.add_argument("--clip-c-start", type=float, default=60.0)
    ap.add_argument("--clip-c-duration", type=float, default=24.0)
    args = ap.parse_args()

    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    clips_dir = out_dir / "inputs"
    clips_dir.mkdir(exist_ok=True)

    clip_a = prep_input_clip(
        r"C:\isolated\apexgod\samples\highlight-real\重生刚分家，带龙凤胎深山暴富-3-001.mp4",
        clips_dir / "clipA_rebirth_highlight.mp4", 10.03,
    )
    clip_b = prep_input_clip(
        r"C:\Users\User\Downloads\yuye-改嫁屠夫后我把日子过红火了#改嫁屠夫后我把日子过红火了_xWT111.mp4",
        clips_dir / "clipB_butcher_24s.mp4", 24.0,
    )
    clips = {"A": clip_a, "B": clip_b}
    inputs_meta = {"A": clip_a, "B": clip_b}

    refs = json.loads((LAB / "references" / "reference_summary.json").read_text(encoding="utf-8"))
    ref_notes = {
        "sichuan": "MagicData Sichuanese TTS Lite 真人四川话切片 (12.7s, 非商业研究)",
        "cantonese": "Cantonese_daily 真人粤语切片 (15.3s, CC BY-NC-ND 4.0, 非商业研究)",
    }

    cli = str(LAB / "bin" / "dialect-cli.exe")
    center_log = LAB / "logs" / "lab-center.err.log"

    route_filter = {r.strip() for r in args.routes.split(",") if r.strip()}
    suffix = args.group_suffix or ""

    def filter_matrix(mat, all_recs, modes_by_group):
        group_filter = {g.strip() for g in args.only_group.split(",") if g.strip()}
        out = []
        for item in mat:
            group, _ck, route, _d, mode = item
            if group_filter and group not in group_filter:
                continue
            if route_filter and route not in route_filter:
                continue
            if args.skip_completed:
                ok_by_pass = {}
                for rec in all_recs:
                    if rec.get("group") == group:
                        ok_by_pass[rec.get("pass")] = rec.get("rc") == 0
                want = ("cold", "warm") if modes_by_group.get(group, mode) == "both" else ("cold",)
                if all(ok_by_pass.get(w) for w in want):
                    print(f"SKIP completed group {group}", flush=True)
                    continue
            out.append(item)
        return out

    # Matrix definition:
    # Each entry: (group, clip_key, route, dialect, pass_mode) pass_mode: cold+warm or cold
    matrix = []
    if args.profile == "sichuan-sc":
        clip_keys = tuple(k.strip() for k in (args.clips_keys or "B,A").split(",") if k.strip())
        for ck in clip_keys:
            if ck not in ("A", "B", "C"):
                raise SystemExit(f"unsupported clip key for sichuan-sc: {ck}")
        if "C" in clip_keys:
            clip_c = prep_input_clip(
                args.clip_c_src,
                clips_dir / f"clipC_holdout_{int(args.clip_c_start)}s_{int(args.clip_c_duration)}s.mp4",
                args.clip_c_duration, args.clip_c_start,
            )
            clips["C"] = clip_c
            inputs_meta["C"] = clip_c
        for clip_key in clip_keys:
            for route in ALL_SC_ROUTES:
                matrix.append((f"sc_{clip_key.lower()}_sichuan_{route}{suffix}", clip_key, route, "sichuan", "both"))
        summary_path = out_dir / "benchmark_summary.json"
        all_records = []
        if summary_path.is_file():
            try:
                all_records = json.loads(summary_path.read_text(encoding="utf-8")).get("runs", [])
            except Exception:
                all_records = []
        matrix = filter_matrix(matrix, all_records, {})
        sampler = GlobalVramSampler(interval_ms=200)
        sampler.start()
        cli_env = dict(os.environ)
        for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
            cli_env.pop(k, None)
        cli_env["PYTHONIOENCODING"] = "utf-8"
        try:
            _run_matrix_loop(matrix, set(), out_dir, clips, inputs_meta, refs, ref_notes, cli, center_log, args.center, cli_env, sampler, all_records, summary_path)
        finally:
            sampler.stop()
            try:
                write_markdown_tables(summary_path, out_dir / "BENCHMARK_TABLE.md")
            except Exception as e:
                print("markdown table write warning:", e, flush=True)
        return
    # Group 1: primary cross-route comparison on Clip B (24s) Sichuan, cold+warm pairs
    for route in ("s2s", "cosy3", "qwen3tts"):
        matrix.append((f"main_b_sichuan_{route}", "B", route, "sichuan", "both"))
    # Group 2: cross-clip check on Clip A (10s) Sichuan, cold (and warm for steady-state comparison)
    for route in ("s2s", "cosy3", "qwen3tts"):
        matrix.append((f"cross_a_sichuan_{route}", "A", route, "sichuan", "both"))
    # Group 3: dialect breadth on Clip B: Cantonese on s2s & cosy3, Beijing on qwen3tts
    matrix.append(("dialect_b_cantonese_s2s", "B", "s2s", "cantonese", "both"))
    matrix.append(("dialect_b_cantonese_cosy3", "B", "cosy3", "cantonese", "both"))
    matrix.append(("dialect_b_beijing_qwen3tts", "B", "qwen3tts", "beijing", "both"))

    group_filter = {g.strip() for g in args.only_group.split(",") if g.strip()}

    sampler = GlobalVramSampler(interval_ms=200)
    sampler.start()
    all_records = []
    summary_path = out_dir / "benchmark_summary.json"
    if summary_path.is_file():
        try:
            all_records = json.loads(summary_path.read_text(encoding="utf-8")).get("runs", [])
        except Exception:
            all_records = []

    matrix = [(g + suffix, ck, rt, d, m) for (g, ck, rt, d, m) in matrix]
    if route_filter:
        matrix = [m for m in matrix if m[2] in route_filter]
    matrix = filter_matrix(matrix, all_records, {})

    cli_env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        cli_env.pop(k, None)
    cli_env["PYTHONIOENCODING"] = "utf-8"

    try:
        _run_matrix_loop(matrix, group_filter, out_dir, clips, inputs_meta, refs, ref_notes, cli, center_log, args.center, cli_env, sampler, all_records, summary_path)
    finally:
        sampler.stop()
        try:
            write_markdown_tables(summary_path, out_dir / "BENCHMARK_TABLE.md")
        except Exception as e:
            print("markdown table write warning:", e, flush=True)


def _run_matrix_loop(matrix, group_filter, out_dir, clips, inputs_meta, refs, ref_notes, cli, center_log, center_url, cli_env, sampler, all_records, summary_path):
    for group, clip_key, route, dialect_name, mode in matrix:
        if group_filter and group not in group_filter:
            continue
        clip = clips[clip_key]
        # Cold start: restart lab center to release every model and clear sessions.
        print(f"\n================ GROUP {group} (restart center for clean cold baseline) ================", flush=True)
        lab_admin.stop_lab_processes()
        time.sleep(3)
        lab_admin.start_center()
        lab_admin.bind_all()
        time.sleep(3)

        for pass_kind in ("cold", "warm"):
            if mode == "cold" and pass_kind == "warm":
                continue
            run_name = f"{group}_{pass_kind}"
            run_dir = out_dir / "runs" / run_name
            run_dir.mkdir(parents=True, exist_ok=True)
            out_mp4 = run_dir / "output_dialect.mp4"
            report_json = run_dir / "report.json"
            log_path = run_dir / "cli.log"
            ref_arg = ""
            ref_note = ""
            if route == "s2s":
                ref_arg = refs[dialect_name]["path"] if dialect_name in refs else refs["sichuan"]["path"]
                ref_note = ref_notes.get(dialect_name, ref_notes["sichuan"])

            # Clean idle baseline measured before this pass (cold = unloaded models; warm = previous pass idle resident)
            time.sleep(2.5)
            pre_baseline = sampler.median_recent(3.0)
            clean_idle_baseline = pre_baseline
            if pass_kind == "warm":
                # Find the cold record baseline for this group (true unloaded idle baseline)
                for r in reversed(all_records):
                    if r["group"] == group and r["pass"] == "cold" and r.get("clean_idle_baseline_mib"):
                        clean_idle_baseline = r["clean_idle_baseline_mib"]
                        break

            offset = center_log.stat().st_size if center_log.exists() else 0
            cmd = [
                cli, "--center", center_url, "--input", clip["path"], "--out", str(out_mp4),
                "--work-dir", str(run_dir / "work"), "--ffmpeg-bin", FFMPEG_BIN,
                "--route", route, "--dialect", dialect_name, "--report", str(report_json),
            ]
            if route == "s2s":
                cmd += ["--ref", ref_arg, "--ref-note", ref_note]
            t0 = time.time()
            with open(log_path, "wb") as lf:
                p = subprocess.run(cmd, env=cli_env, stdout=lf, stderr=subprocess.STDOUT)
            t1 = time.time()
            time.sleep(0.5)
            vs = sampler.window_stats(t0, t1, clean_idle_baseline)
            worker_stats = read_new_center_stats(center_log, offset)

            rec = {
                "run_name": run_name, "group": group, "pass": pass_kind,
                "clip_key": clip_key, "clip_path": clip["path"], "clip_source": clip["source"], "clip_sha256": clip["sha256"],
                "route": route, "dialect": dialect_name, "ref_wav": ref_arg, "ref_note": ref_note,
                "rc": p.returncode, "wall_s_external": round(t1 - t0, 3),
                "pre_pass_resident_baseline_mib": pre_baseline,
                "clean_idle_baseline_mib": clean_idle_baseline,
                "orchestrator_vram": vs,
                "worker_center_stats": worker_stats,
                "cli_log": str(log_path), "report_path": str(report_json), "output_mp4": str(out_mp4),
            }
            if report_json.is_file():
                try:
                    rec["report"] = json.loads(report_json.read_text(encoding="utf-8"))
                except Exception as e:
                    rec["report_error"] = str(e)
            if out_mp4.is_file():
                try:
                    rec["output_ffprobe"] = ffprobe_info(out_mp4)
                except Exception as e:
                    rec["ffprobe_error"] = str(e)
            all_records = [r for r in all_records if r["run_name"] != run_name] + [rec]
            summary_path.write_text(json.dumps({"inputs": inputs_meta, "runs": all_records}, ensure_ascii=False, indent=2), encoding="utf-8")
            print(f"RUN {run_name} rc={p.returncode} wall_s={rec['wall_s_external']} vram_above_idle_mib={vs['peak_above_baseline_mib']}", flush=True)

def write_markdown_tables(summary_path: Path, md_path: Path):
    data = json.loads(summary_path.read_text(encoding="utf-8"))
    runs = [r for r in data["runs"] if r.get("rc") == 0 and r.get("report")]
    by_name = {r["run_name"]: r for r in runs}

    def row(label, rec):
        if not rec:
            return f"| {label} | 未跑/失败 | - | - | - | - | - | - | - | - |"
        rep = rec["report"]
        t = rep["timings"]
        dur = rep["input_duration_sec"]
        net_ms = t.get("rewrite_ms", 0) + t.get("convert_ms", 0) + t.get("mix_mux_ms", 0)
        allocs = [ws for ws in rec.get("worker_center_stats", []) if "torch_alloc_mib" in ws]
        worker_alloc = " / ".join(f"{ws['torch_alloc_mib']:.0f}" for ws in allocs) if allocs else "-"
        stretch_s = " / ".join(f"{ws.get('stretch_dsp_ms', 0.0)/1000:.2f}s({ws.get('stretched_segments', 0)}句)" for ws in allocs) if allocs else "0.0s"
        steps = rep.get("step_timings") or []
        step_txt = " → ".join(f"{st['scene'].split('.')[-1]}:{st['wall_ms']/1000:.1f}s" for st in steps)
        vram_pk = rec.get("orchestrator_vram", {}).get("peak_total_mib", "-")
        vram_delta = rec.get("orchestrator_vram", {}).get("peak_above_baseline_mib", "-")
        dur_diff_ms = rep.get("duration_diff_ms", 0)
        return (f"| {label} | {rep['dialect']} | {rep['segment_count']} | {dur:.1f}s | "
                f"{t['separate_ms']/1000:.1f}s / {t['asr_ms']/1000:.1f}s | {t.get('rewrite_ms',0)/1000:.1f}s | "
                f"{t['convert_ms']/1000:.1f}s (RTF {rep['rtf_convert']:.2f}" + (f"；{step_txt}" if step_txt else "") + f") | {net_ms/1000:.1f}s | {t['total_ms']/1000:.1f}s | "
                f"{vram_delta} MiB (峰值 {vram_pk} MiB；torch alloc {worker_alloc} MiB) | {stretch_s} | 时长差 {dur_diff_ms:.0f}ms |")

    lines = ["# 方言转化实测对比表（自动生成）", "",
             "说明：`公共前处理` 列为 `Demucs分离 / Whisper ASR` 耗时（三路线共用但各次运行均真实执行）；`路线净耗时` = `改写 + 方言转换 + 混音封装`；`峰值增量显存` = 该 run 时间窗内整机 `nvidia-smi` 峰值减去该组 cold 运行前的干净空闲基线（含 CUDA context/运行时开销），括号附各转换步骤的 PyTorch 张量峰值分配（多级联步骤按顺序以 `/` 分隔）（`dialect.rewrite` 在 CPU 上运行 llama，不占 GPU 显存）。冷=重启中心首次加载模型；暖=同中心紧接着第二次连续运行（单音频阶段路线的方言 worker 在 5 分钟空闲保活内常驻不重载；级联路线因中心单配音会话槽在阶段间切换即卸载，两段音频模型在暖轮仍会重载，暖轮主要省分离/ASR/改写的常驻收益）。", "",
             "| 组别 | 方言 | 句段数 | 素材时长 | 公共前处理(分/转) | LLM改写 | 核心方言转换 | 路线净耗时 | 端到端总耗时 | 显存 | 变速补偿DSP | 成片时长差 |",
             "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|"]
    groups = []
    for r in data["runs"]:
        if r["group"] not in groups:
            groups.append(r["group"])
    for g in groups:
        c = by_name.get(g + "_cold")
        w = by_name.get(g + "_warm")
        if c:
            lines.append(row(f"{g} · 冷", c))
        if w:
            lines.append(row(f"{g} · 暖", w))
    md_path.write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")


if __name__ == "__main__":
    main()
