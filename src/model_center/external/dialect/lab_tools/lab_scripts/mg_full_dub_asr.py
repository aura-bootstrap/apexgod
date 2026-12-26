"""Whole-clip ASR CER on dubbed_vocals.wav (and original vocals.wav) vs GT subtitle text."""
from __future__ import annotations

import json
import os
from pathlib import Path
import subprocess
import sys

sys.path.insert(0, "W:/QoderCN/dialect-lab/scripts")
import post_effect_check as pec

LAB = pec.LAB
ORDER = ["s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2"]


def main():
    formal = Path(sys.argv[1])
    out_dir = formal / "mg_full_dub_asr_work"
    out_dir.mkdir(parents=True, exist_ok=True)
    gt = json.loads((formal / "mg_ground_truth.json").read_text(encoding="utf-8"))
    gts = sorted(gt["segments_gt"], key=lambda g: float(g["s"]))
    gt_full = "".join((g.get("text_hint") or "").replace(" / ", "").replace("/", "") for g in gts)

    bench = json.loads((formal / "benchmark_summary.json").read_text(encoding="utf-8"))
    recs = [r for r in bench.get("runs", []) if r.get("rc") == 0 and r.get("pass") == "cold" and r.get("report")]
    recs.sort(key=lambda r: ORDER.index(r["route"]) if r["route"] in ORDER else 99)

    asr_ins = []
    items = []
    orig_done = False
    for r in recs:
        dub_p, orig_p = pec.find_work_files(r)
        if dub_p is None:
            continue
        rn = r["run_name"]
        d16 = out_dir / f"{rn}__dub16k.wav"
        pec.to16k_mono(dub_p, d16)
        asr_ins.append({"id": f"{rn}__dub", "wav": str(d16).replace("\\", "/")})
        if not orig_done:
            o16 = out_dir / "ORIG__orig16k.wav"
            pec.to16k_mono(orig_p, o16)
            asr_ins.append({"id": "ORIG__orig", "wav": str(o16).replace("\\", "/")})
            orig_done = True
        items.append((r, dub_p))

    list_json = out_dir / "list.json"
    out_json = out_dir / "asr_out.json"
    list_json.write_text(json.dumps(asr_ins, ensure_ascii=False, indent=2), encoding="utf-8")
    env = dict(os.environ)
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
        env.pop(k, None)
    env["NO_PROXY"] = "*"
    env["no_proxy"] = "*"
    if out_json.exists():
        out_json.unlink()
    cp = subprocess.run(
        [str(LAB / "post-asr" / "center-asr.exe"), "-center", "http://127.0.0.1:19531",
         "-list", str(list_json), "-out", str(out_json), "-vad", "-batch", "11", "-item-timeout", "300s"],
        cwd=str(LAB), env=env, check=False, timeout=1200,
    )
    amap = {}
    if out_json.is_file():
        for o in json.loads(out_json.read_text(encoding="utf-8")):
            amap[o.get("id")] = " ".join(t.strip() for t in (o.get("texts") or []) if t and t.strip())

    def cer(ref, hyp):
        a, b = pec.norm_chars(ref), pec.norm_chars(hyp)
        return round(pec.lev(a, b) / max(1, len(a)), 4)

    orig_hyp = amap.get("ORIG__orig", "")
    rows = []
    for r, _ in items:
        rn = r["run_name"]
        dh = amap.get(f"{rn}__dub", "")
        fin_cat = "".join(s.get("final_text") or "" for s in sorted(r["report"]["segments"], key=lambda s: s["start_ms"]))
        rows.append({
            "route": r["route"], "run_name": rn,
            "asr_text": dh,
            "cer_vs_gt_subtitle": cer(gt_full, dh),
            "cer_vs_final_concat": cer(fin_cat, dh),
            "gt_subtitle": gt_full,
        })
    res = {
        "gt_full_text": gt_full,
        "orig_vocals_asr": orig_hyp,
        "orig_vocals_cer_vs_gt": cer(gt_full, orig_hyp),
        "center_asr_rc": cp.returncode,
        "rows": rows,
    }
    (formal / "mg_full_dub_asr.json").write_text(json.dumps(res, ensure_ascii=False, indent=2), encoding="utf-8")
    print("MG_FULL_DUB_ASR_DONE rc=", cp.returncode, "orig_cer=", res["orig_vocals_cer_vs_gt"])
    for row in rows:
        print(f"{row['route']:10s} CER_gt={row['cer_vs_gt_subtitle']:.4f} CER_fin={row['cer_vs_final_concat']:.4f} | {row['asr_text']}")


if __name__ == "__main__":
    main()
