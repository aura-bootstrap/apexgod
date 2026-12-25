"""Shared offline guard, audio placement, canonical WAV encoding and loopback HTTP harness.

Bundled read-only into each dialect model-center component directory.
"""
import base64
import io
import json
import math
import os
import socket
import sys
import threading
import tempfile
import time
import traceback
import wave
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def configure_local_home(work_dir):
    home = os.path.join(os.path.abspath(work_dir), "home")
    hf = os.path.join(os.path.abspath(work_dir), "hf_cache")
    ms = os.path.join(os.path.abspath(work_dir), "modelscope_cache")
    for d in (home, hf, ms):
        os.makedirs(d, exist_ok=True)
    os.environ["HOME"] = home
    os.environ["USERPROFILE"] = home
    os.environ["HOMEDRIVE"] = os.path.splitdrive(home)[0]
    os.environ["HOMEPATH"] = os.path.splitdrive(home)[1]
    os.environ["HF_HOME"] = hf
    os.environ["HUGGINGFACE_HUB_CACHE"] = os.path.join(hf, "hub")
    os.environ["TRANSFORMERS_CACHE"] = os.path.join(hf, "transformers")
    os.environ["MODELSCOPE_CACHE"] = ms


# Fallback home for import-time code paths when USERPROFILE was stripped by the center.
if not os.environ.get("USERPROFILE") and not os.environ.get("HOME"):
    _fallback = os.path.join(tempfile.gettempdir(), "dialect-worker-home")
    os.makedirs(_fallback, exist_ok=True)
    os.environ["HOME"] = _fallback
    os.environ["USERPROFILE"] = _fallback


for _k in ("HF_HUB_OFFLINE", "TRANSFORMERS_OFFLINE", "HF_DATASETS_OFFLINE", "HF_HUB_DISABLE_TELEMETRY"):
    os.environ[_k] = "1"
os.environ["TQDM_DISABLE"] = "1"
sys.stdout = sys.stderr  # keep stdout strictly for protocol cleanliness if ever read


def install_offline_socket_guard():
    _orig_connect = socket.socket.connect
    _orig_connect_ex = socket.socket.connect_ex
    _orig_sendto = socket.socket.sendto

    def _is_loopback_target(address):
        if not isinstance(address, tuple) or len(address) < 1:
            return False
        host = address[0]
        if host in ("127.0.0.1", "localhost", "::1", ""):
            return True
        try:
            infos = socket.getaddrinfo(host, address[1] if len(address) > 1 else None, proto=socket.IPPROTO_TCP)
            import ipaddress
            return all(ipaddress.ip_address(i[4][0]).is_loopback for i in infos if i[4])
        except Exception:
            return False

    def guard_connect(self, address):
        if not _is_loopback_target(address):
            raise OSError("dialect component offline: non-loopback connect blocked")
        return _orig_connect(self, address)

    def guard_connect_ex(self, address):
        if not _is_loopback_target(address):
            raise OSError("dialect component offline: non-loopback connect blocked")
        return _orig_connect_ex(self, address)

    def guard_sendto(self, data, *args):
        if args and not _is_loopback_target(args[-1]):
            raise OSError("dialect component offline: non-loopback sendto blocked")
        return _orig_sendto(self, data, *args)

    socket.socket.connect = guard_connect
    socket.socket.connect_ex = guard_connect_ex
    socket.socket.sendto = guard_sendto


install_offline_socket_guard()

import numpy as np
import soundfile as sf
from scipy.signal import resample_poly

OUT_SR = 44100


def resample_1d(y, sr_in, sr_out=OUT_SR):
    if sr_in == sr_out:
        return y.astype(np.float32, copy=False)
    g = math.gcd(int(sr_in), int(sr_out))
    up, down = int(sr_out) // g, int(sr_in) // g
    return resample_poly(y.astype(np.float32, copy=False), up, down).astype(np.float32)


def canonical_wav_b64(track_stereo_f32, sr=OUT_SR):
    arr = np.asarray(track_stereo_f32, dtype=np.float32)
    if arr.ndim != 2 or arr.shape[1] != 2 or arr.shape[0] == 0:
        raise ValueError("expected non-empty (N, 2) stereo float32 track")
    pcm = np.clip(np.round(np.clip(arr, -1.0, 1.0) * 32767.0), -32768, 32767).astype("<i2")
    buf = io.BytesIO()
    with wave.open(buf, "wb") as w:
        w.setnchannels(2)
        w.setsampwidth(2)
        w.setframerate(int(sr))
        w.writeframes(pcm.tobytes())
    return base64.b64encode(buf.getvalue()).decode("ascii")


def write_temp_wav(path, mono_f32, sr):
    arr = np.asarray(mono_f32, dtype=np.float32).reshape(-1)
    sf.write(path, arr, int(sr), subtype="PCM_16", format="WAV")


def slice_reference_window(src_mono, sr_src, start_ms, end_ms, target_sec=6.0, min_sec=2.0, max_sec=12.0):
    total_s = len(src_mono) / float(sr_src)
    if total_s <= 0.05:
        raise ValueError("source audio too short")
    s = max(0.0, start_ms / 1000.0)
    e = min(total_s, end_ms / 1000.0)
    mid = (s + e) / 2.0
    target_len = max(min_sec, min(max_sec, max(target_sec, e - s)))
    target_len = min(target_len, total_s)
    half = target_len / 2.0
    w0 = max(0.0, min(mid - half, total_s - target_len))
    w1 = min(total_s, w0 + target_len)
    i0, i1 = int(round(w0 * sr_src)), max(int(round(w0 * sr_src)) + 1, int(round(w1 * sr_src)))
    i0 = max(0, min(i0, len(src_mono) - 1))
    i1 = min(len(src_mono), max(i0 + 1, i1))
    return src_mono[i0:i1]


def slice_segment_prompt(src_mono, sr_src, start_ms, end_ms, prev_end_ms=None, next_start_ms=None, min_prompt_sec=1.2, max_sec=8.0):
    """Slice a clean per-segment speaker prompt that never swallows adjacent utterances.

    Non-overlap bounds are midpoints of the silence gaps to the previous/next segment.
    Active speech inside [start_ms, end_ms] is energy-trimmed then expanded only within those bounds.
    """
    total_s = len(src_mono) / float(sr_src)
    if total_s <= 0.05:
        raise ValueError("source audio too short")
    s = max(0.0, min(total_s, start_ms / 1000.0))
    e = max(s, min(total_s, end_ms / 1000.0))
    if prev_end_ms is not None and prev_end_ms / 1000.0 < s:
        lo_lim = max(0.0, (prev_end_ms / 1000.0 + s) / 2.0)
    else:
        lo_lim = max(0.0, s - 1.0)
    if next_start_ms is not None and next_start_ms / 1000.0 > e:
        hi_lim = min(total_s, (e + next_start_ms / 1000.0) / 2.0)
    else:
        hi_lim = min(total_s, e + 1.0)
    if hi_lim - lo_lim < 0.05:
        lo_lim, hi_lim = max(0.0, s - 0.05), min(total_s, e + 0.05)

    seg = src_mono[int(round(s * sr_src)):int(round(e * sr_src))]
    a_s, b_s = s, e
    if len(seg) >= int(0.04 * sr_src):
        hop = max(1, int(0.02 * sr_src))
        n = max(1, len(seg) // hop)
        rms = np.array([np.sqrt(np.mean(seg[k * hop:(k + 1) * hop] ** 2) + 1e-12) for k in range(n)])
        pk = float(rms.max()) if len(rms) else 0.0
        if pk >= 1e-4:
            idx = np.where(rms >= 0.25 * pk)[0]
            a_s = max(s, s + idx[0] * hop / float(sr_src) - 0.04)
            b_s = min(e, s + (int(idx[-1]) + 1) * hop / float(sr_src) + 0.04)

    a_s = max(lo_lim, min(a_s, e))
    b_s = min(hi_lim, max(b_s, a_s))
    target_len = min(max_sec, hi_lim - lo_lim, max(min_prompt_sec, b_s - a_s))
    cur = b_s - a_s
    if cur < target_len and target_len > 0:
        need = target_len - cur
        left_room = max(0.0, a_s - lo_lim)
        right_room = max(0.0, hi_lim - b_s)
        tot_room = left_room + right_room
        if tot_room > 0:
            add_l = min(left_room, need * (left_room / tot_room))
            add_r = min(right_room, need - add_l)
            add_l = min(left_room, need - add_r)
            a_s -= add_l
            b_s += add_r
    i0 = max(0, min(len(src_mono) - 1, int(round(a_s * sr_src))))
    i1 = min(len(src_mono), max(i0 + 1, int(round(b_s * sr_src))))
    return src_mono[i0:i1]


def _fit_segment_clip(y, limit_len, sr_out):
    import librosa

    y = np.asarray(y, dtype=np.float32).reshape(-1)
    stretch_ms_val = None
    stretch_ratio = None
    if len(y) > limit_len:
        rate = float(len(y)) / float(max(1, limit_len))
        rate_capped = max(1.05, min(2.5, rate))
        try:
            ts0 = time.perf_counter()
            y2 = librosa.effects.time_stretch(y, rate=rate_capped)
            stretch_ms_val = round((time.perf_counter() - ts0) * 1000.0, 2)
        except Exception:
            y2 = y
        if len(y2) > limit_len:
            fade_n = min(int(0.02 * sr_out), limit_len // 4)
            if fade_n > 0:
                y2[limit_len - fade_n:limit_len] *= np.linspace(1.0, 0.0, fade_n, dtype=np.float32)
            y2 = y2[:limit_len]
        y = y2
        stretch_ratio = round(rate, 4)
    return y, stretch_ms_val, stretch_ratio


def build_timeline(source_wav, segments, synth_fn, sr_out=OUT_SR):
    import librosa

    src, sr_src = sf.read(source_wav, dtype="float32", always_2d=True)
    dur = src.shape[0] / float(sr_src)
    n_total = max(1, int(round(dur * sr_out)))
    src_mono = src.mean(axis=1)
    src_mono_out = resample_1d(src_mono, sr_src, sr_out)
    if len(src_mono_out) < n_total:
        src_mono_out = np.pad(src_mono_out, (0, n_total - len(src_mono_out)))
    track = np.zeros((n_total, 2), dtype=np.float32)

    segs = sorted(segments, key=lambda s: (int(s["start_ms"]), str(s["id"])))
    bounds = []
    for s in segs:
        i0 = max(0, min(n_total - 1, int(round(int(s["start_ms"]) / 1000.0 * sr_out))))
        i1 = max(i0 + 1, min(n_total, int(round(int(s["end_ms"]) / 1000.0 * sr_out))))
        bounds.append((i0, i1))

    seg_ms = []
    stretch_ms = []
    stretch_ratios = []
    for idx, (s, (i0, i1)) in enumerate(zip(segs, bounds)):
        next_i0 = bounds[idx + 1][0] if idx + 1 < len(bounds) else n_total
        avail = max(1, min(n_total, next_i0) - i0)
        t0 = time.perf_counter()
        y, sr_y = synth_fn(s)
        synth_ms = (time.perf_counter() - t0) * 1000.0
        y = np.asarray(y, dtype=np.float32).reshape(-1)
        y = np.nan_to_num(y, nan=0.0, posinf=0.0, neginf=0.0)
        y = resample_1d(y, int(sr_y), sr_out)
        if len(y) == 0:
            continue

        slot = max(1, i1 - i0)
        limit_len = min(max(slot, int(slot * 1.2)), avail)
        if len(y) > limit_len:
            rate = float(len(y)) / float(max(1, limit_len))
            rate_capped = max(1.05, min(2.5, rate))
            try:
                ts0 = time.perf_counter()
                y2 = librosa.effects.time_stretch(y, rate=rate_capped)
                stretch_ms.append(round((time.perf_counter() - ts0) * 1000.0, 2))
            except Exception:
                y2 = y
            if len(y2) > limit_len:
                fade_n = min(int(0.02 * sr_out), limit_len // 4)
                if fade_n > 0:
                    y2[limit_len - fade_n:limit_len] *= np.linspace(1.0, 0.0, fade_n, dtype=np.float32)
                y2 = y2[:limit_len]
            y = y2
            stretch_ratios.append(round(rate, 4))

        place_len = min(len(y), limit_len, n_total - i0)
        if place_len <= 0:
            continue
        yp = y[:place_len].copy()
        ref_rms = float(np.sqrt(np.mean(src_mono_out[i0:i0 + max(1, min(slot, place_len))] ** 2) + 1e-12))
        out_rms = float(np.sqrt(np.mean(yp ** 2) + 1e-12))
        gain = min(2.5, max(0.5, ref_rms / max(out_rms, 1e-5)))
        yp *= gain
        pk = float(np.max(np.abs(yp))) if place_len else 0.0
        if pk > 0.96:
            yp *= 0.96 / pk
        fade = min(int(0.006 * sr_out), place_len // 4)
        if fade > 0:
            env = np.ones(place_len, dtype=np.float32)
            ramp = 0.5 - 0.5 * np.cos(np.linspace(0.0, math.pi, fade, dtype=np.float32))
            env[:fade] = ramp
            env[-fade:] = ramp[::-1]
            yp *= env
        track[i0:i0 + place_len, 0] += yp
        track[i0:i0 + place_len, 1] += yp
        seg_ms.append(round(synth_ms, 2))

    pk_all = float(np.max(np.abs(track)))
    if pk_all > 0.98:
        track *= 0.98 / pk_all
    stats = {
        "segments": len(segs),
        "placed_segments": len(seg_ms),
        "seg_synth_ms_total": round(sum(seg_ms), 2),
        "seg_synth_ms_min": min(seg_ms) if seg_ms else 0.0,
        "seg_synth_ms_max": max(seg_ms) if seg_ms else 0.0,
        "seg_synth_ms_values": seg_ms,
        "stretched_segments": len(stretch_ratios),
        "stretch_dsp_ms_total": round(sum(stretch_ms), 2),
        "stretch_ratios_mean": round(sum(stretch_ratios) / len(stretch_ratios), 4) if stretch_ratios else 1.0,
        "duration_ms": int(round(dur * 1000.0)),
    }
    return canonical_wav_b64(track, sr_out), stats


def build_vc_timeline(source_wav, reference_wav, segments, convert_one_fn, sr_out=OUT_SR, work_dir=None):
    """Voice-conversion timeline: convert each segment's source slice using its original-voice prompt.

    convert_one_fn(seg, src_clip_path, prompt_wav_path) -> (mono_float32, sample_rate)
    Loudness reference is the original segment in reference_wav (original actor loudness).
    """
    src, sr_src = sf.read(source_wav, dtype="float32", always_2d=True)
    ref, sr_ref = sf.read(reference_wav if reference_wav else source_wav, dtype="float32", always_2d=True)
    dur = src.shape[0] / float(sr_src)
    n_total = max(1, int(round(dur * sr_out)))
    src_mono = src.mean(axis=1)
    ref_mono = ref.mean(axis=1)
    ref_at_sr = ref_mono if sr_ref == sr_out else resample_1d(ref_mono, sr_ref, sr_out)
    ref_16k = ref_mono if sr_ref == 16000 else resample_1d(ref_mono, sr_ref, 16000)
    if len(ref_at_sr) < n_total:
        ref_at_sr = np.pad(ref_at_sr, (0, n_total - len(ref_at_sr)))
    src_mono_out = src_mono if sr_src == sr_out else resample_1d(src_mono, sr_src, sr_out)
    if len(src_mono_out) < n_total:
        src_mono_out = np.pad(src_mono_out, (0, n_total - len(src_mono_out)))

    track = np.zeros((n_total, 2), dtype=np.float32)
    segs = sorted(segments, key=lambda s: (int(s["start_ms"]), str(s["id"])))
    bounds = []
    for s in segs:
        i0 = max(0, min(n_total - 1, int(round(int(s["start_ms"]) / 1000.0 * sr_out))))
        i1 = max(i0 + 1, min(n_total, int(round(int(s["end_ms"]) / 1000.0 * sr_out))))
        bounds.append((i0, i1))

    tmpdir = tempfile.mkdtemp(prefix="vc-job-", dir=work_dir)
    seg_ms = []
    stretch_ms = []
    stretch_ratios = []
    for idx, (s, (i0, i1)) in enumerate(zip(segs, bounds)):
        prev_end_ms = int(segs[idx - 1]["end_ms"]) if idx > 0 else None
        next_i0 = bounds[idx + 1][0] if idx + 1 < len(bounds) else n_total
        next_start_ms = int(segs[idx + 1]["start_ms"]) if idx + 1 < len(segs) else None
        avail = max(1, min(n_total, next_i0) - i0)
        slot = max(1, i1 - i0)
        limit_len = min(max(slot, int(slot * 1.2)), avail)

        # Stage-1 build_timeline places segment idx exclusively within [i0, i0+limit_len) on sr_out grid.
        j0 = max(0, min(len(src_mono_out) - 1, i0))
        j1 = min(len(src_mono_out), max(j0 + 1, i0 + limit_len))
        src_clip_path = os.path.join(tmpdir, f"src-{s['id']}.wav")
        write_temp_wav(src_clip_path, src_mono_out[j0:j1], sr_out)

        prompt_clip = slice_segment_prompt(
            ref_16k, 16000, int(s["start_ms"]), int(s["end_ms"]),
            prev_end_ms=prev_end_ms, next_start_ms=next_start_ms,
            min_prompt_sec=1.5, max_sec=8.0,
        )
        prompt_wav_path = os.path.join(tmpdir, f"prompt-{s['id']}.wav")
        write_temp_wav(prompt_wav_path, prompt_clip, 16000)

        t0 = time.perf_counter()
        y, sr_y = convert_one_fn(s, src_clip_path, prompt_wav_path, tmpdir)
        synth_ms = (time.perf_counter() - t0) * 1000.0
        y = np.asarray(y, dtype=np.float32).reshape(-1)
        y = np.nan_to_num(y, nan=0.0, posinf=0.0, neginf=0.0)
        y = resample_1d(y, int(sr_y), sr_out)
        if len(y) == 0:
            continue

        y, s_ms, s_ratio = _fit_segment_clip(y, limit_len, sr_out)
        if s_ms is not None:
            stretch_ms.append(s_ms)
            stretch_ratios.append(s_ratio)

        place_len = min(len(y), limit_len, n_total - i0)
        if place_len <= 0:
            continue
        yp = y[:place_len].copy()
        # Gain matches original actor's segment loudness (ref_at_sr), not source TTS loudness.
        ref_rms = float(np.sqrt(np.mean(ref_at_sr[i0:i0 + max(1, min(slot, place_len))] ** 2) + 1e-12))
        out_rms = float(np.sqrt(np.mean(yp ** 2) + 1e-12))
        gain = min(2.5, max(0.5, ref_rms / max(out_rms, 1e-5)))
        yp *= gain
        pk = float(np.max(np.abs(yp))) if place_len else 0.0
        if pk > 0.96:
            yp *= 0.96 / pk
        fade = min(int(0.006 * sr_out), place_len // 4)
        if fade > 0:
            env = np.ones(place_len, dtype=np.float32)
            ramp = 0.5 - 0.5 * np.cos(np.linspace(0.0, math.pi, fade, dtype=np.float32))
            env[:fade] = ramp
            env[-fade:] = ramp[::-1]
            yp *= env
        track[i0:i0 + place_len, 0] += yp
        track[i0:i0 + place_len, 1] += yp
        seg_ms.append(round(synth_ms, 2))

    pk_all = float(np.max(np.abs(track)))
    if pk_all > 0.98:
        track *= 0.98 / pk_all
    stats = {
        "segments": len(segs),
        "placed_segments": len(seg_ms),
        "seg_synth_ms_total": round(sum(seg_ms), 2),
        "seg_synth_ms_min": min(seg_ms) if seg_ms else 0.0,
        "seg_synth_ms_max": max(seg_ms) if seg_ms else 0.0,
        "seg_synth_ms_values": seg_ms,
        "stretched_segments": len(stretch_ratios),
        "stretch_dsp_ms_total": round(sum(stretch_ms), 2),
        "stretch_ratios_mean": round(sum(stretch_ratios) / len(stretch_ratios), 4) if stretch_ratios else 1.0,
        "duration_ms": int(round(dur * 1000.0)),
    }
    return canonical_wav_b64(track, sr_out), stats


class _State:
    def __init__(self):
        self.ready = False
        self.load_ms = 0.0
        self.lock = threading.Lock()
        self.convert = None


def run_worker_server(args, load_model, make_convert):
    state = _State()
    t0 = time.perf_counter()
    bundle = load_model(args)
    # Pre-compile numba phase-vocoder JIT once during model load stage so convert_ms measures pure synthesis.
    try:
        import librosa
        _noise = (np.random.default_rng(0).standard_normal(16000) * 0.01).astype(np.float32)
        _ = librosa.effects.time_stretch(_noise, rate=1.25)
    except Exception as exc:
        print(f"[worker] stretch prewarm warning: {exc}", file=sys.stderr)
    state.load_ms = round((time.perf_counter() - t0) * 1000.0, 2)
    convert_fn = make_convert(bundle, args, state.load_ms)
    state.convert = convert_fn
    state.ready = True

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt, *a):
            sys.stderr.write("[worker-http] " + (fmt % a) + "\n")

        def _send_json(self, status, obj):
            body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            if self.path == "/health":
                if state.ready:
                    self._send_json(200, {"status": "ok", "load_ms": state.load_ms})
                else:
                    self._send_json(503, {"status": "loading"})
                return
            self._send_json(404, {"error": "not_found"})

        def do_POST(self):
            if self.path != "/v1/convert":
                self._send_json(404, {"error": "not_found"})
                return
            try:
                n = int(self.headers.get("Content-Length") or "0")
            except ValueError:
                n = -1
            if n <= 0 or n > 4 << 20:
                self._send_json(413, {"error": "invalid_length"})
                return
            raw = self.rfile.read(n)
            try:
                payload = json.loads(raw.decode("utf-8"))
                if not isinstance(payload, dict):
                    raise ValueError("payload must be object")
            except Exception:
                self._send_json(400, {"error": "invalid_json"})
                return
            try:
                with state.lock:
                    import torch
                    if torch.cuda.is_available():
                        torch.cuda.reset_peak_memory_stats()
                    wav_b64, stats = state.convert(payload)
                    if torch.cuda.is_available():
                        stats["torch_max_alloc_mib"] = round(torch.cuda.max_memory_allocated() / (1024 * 1024), 2)
                        stats["torch_max_reserved_mib"] = round(torch.cuda.max_memory_reserved() / (1024 * 1024), 2)
                    stats["model_load_ms"] = state.load_ms
                self._send_json(200, {"protocol": "apexgod.dialect.http/v1", "wav_b64": wav_b64, "stats": stats})
            except Exception as exc:
                traceback.print_exc(file=sys.stderr)
                sys.stderr.flush()
                self._send_json(500, {"error": type(exc).__name__})

    httpd = ThreadingHTTPServer(("127.0.0.1", int(args.port)), Handler)
    httpd.daemon_threads = True
    sys.stderr.write(f"[worker] model loaded in {state.load_ms:.0f} ms, serving on 127.0.0.1:{args.port}\n")
    sys.stderr.flush()
    try:
        httpd.serve_forever(poll_interval=0.25)
    except KeyboardInterrupt:
        pass
    finally:
        httpd.server_close()


def parse_extra(extra_list):
    out = {}
    for kv in extra_list or []:
        if "=" in kv:
            k, v = kv.split("=", 1)
            out[k] = v
    return out
