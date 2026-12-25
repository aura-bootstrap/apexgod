"""VoxCPM2 (OpenBMB, Apache-2.0) Sichuan dialect voice-cloning worker.

Clones each segment's original actor timbre from a clean local slice of the separated
vocals and speaks the LLM-rewritten Sichuan text. Supports native VoxCPM2 modes:
- reference: isolated reference prefix + target text, honors `(instruction)` style prefix
- hifi: reference + prompt continuation (highest official speaker similarity)
- continuation: pure prompt continuation with exact prompt transcript

Optional timbre/accent mechanisms (default off, preserving base behavior):
- guidance_mode = cdrg_mu | cdrg_vel: CDRG closed-loop dual-reference guidance
  (two independent prompt KV caches: FR = original actor reference, EN = Sichuan anchor;
  shared emitted acoustic-patch encoding E(Z_k) advances both LM branches; mu-space or
  CFG-Zero* velocity mixing). Ref: arXiv:2610.29351 (Zheng et al.).
- chain_prompt = true: official build_prompt_cache / merge_prompt_cache cross-segment
  continuation chain (keeps actor ref_audio_feat, appends generated text/audio history).
"""
import argparse
import json
import os
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
VENDOR = os.path.join(HERE, "vendor")
for p in (VENDOR, HERE):
    if p not in sys.path:
        sys.path.insert(0, p)

from worker_common import (  # noqa: E402
    build_timeline, configure_local_home, parse_extra, resample_1d, run_worker_server,
    slice_segment_prompt, write_temp_wav,
)

DEFAULT_ANCHOR_TEXT = "要得要得！今天天气硬是巴适得很，我们出去摆哈龙门阵，安逸得很！"

DEFAULT_PARAMS = {
    "prompt_mode": "reference",
    "dialect_style_prefix": "(四川话)",
    "style_prefix_in_reference": True,
    "style_prefix_in_hifi": False,
    "style_prefix_in_continuation": False,
    "use_orig_prompt_text": True,
    "min_prompt_sec": 4.0,
    "max_prompt_sec": 14.0,
    "cfg_value": 2.0,
    "inference_timesteps": 10,
    "min_len": 2,
    "max_len": 2000,
    "retry_badcase": True,
    "retry_badcase_max_times": 3,
    "retry_badcase_ratio_threshold": 6.0,
    "seed": 2026,
    "seed_step": 1,
    "trim_output_silence": True,
    "trim_top_db": 35.0,
    "guidance_mode": "base",
    "cdrg_lambda": 0.33,
    "cdrg_text_prefix": "",
    "text_mode": "target",
    "cdrg_anchor_mode": "self_sc",
    "cdrg_anchor_wav": "",
    "cdrg_anchor_text": DEFAULT_ANCHOR_TEXT,
    "cdrg_anchor_prefix": "(四川话)",
    "cdrg_anchor_scope": "global",
    "cdrg_kv_max_len": 3072,
    "cdrg_sway": 1.0,
    "cdrg_use_cfg_zero_star": True,
    "cdrg_stop_mode": "fr",
    "chain_prompt": False,
    "chain_max_sec": 20.0,
    "chain_gap_reset_ms": 1500,
    "chain_prefix_mode": "ref_continuation",
    "chain_streaming_prefix_len": 4,
}

_FLOAT_KEYS = (
    "min_prompt_sec", "max_prompt_sec", "cfg_value",
    "retry_badcase_ratio_threshold", "trim_top_db",
    "cdrg_lambda", "cdrg_sway", "chain_max_sec",
)
_INT_KEYS = (
    "inference_timesteps", "min_len", "max_len", "retry_badcase_max_times", "seed", "seed_step",
    "cdrg_kv_max_len", "chain_gap_reset_ms", "chain_streaming_prefix_len",
)
_BOOL_KEYS = (
    "style_prefix_in_reference", "style_prefix_in_hifi", "style_prefix_in_continuation",
    "use_orig_prompt_text", "retry_badcase", "trim_output_silence",
    "chain_prompt", "cdrg_use_cfg_zero_star",
)


def parse_args():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--engine", default="voxcpm2")
    ap.add_argument("--device", choices=("cuda", "cpu"), required=True)
    ap.add_argument("--model-dir", required=True)
    ap.add_argument("--work-dir", required=True)
    ap.add_argument("--config", default="")
    ap.add_argument("--extra", action="append", default=[])
    return ap.parse_args()


def normalize_params(params):
    params = dict(params)
    params["prompt_mode"] = str(params["prompt_mode"]).strip()
    if params["prompt_mode"] not in ("reference", "hifi", "continuation"):
        raise ValueError(f"invalid prompt_mode {params['prompt_mode']!r}")
    params["dialect_style_prefix"] = str(params["dialect_style_prefix"] or "")
    params["guidance_mode"] = str(params["guidance_mode"]).strip().lower()
    if params["guidance_mode"] not in ("base", "cdrg_mu", "cdrg_vel"):
        raise ValueError(f"invalid guidance_mode {params['guidance_mode']!r}")
    params["cdrg_text_prefix"] = str(params["cdrg_text_prefix"] or "")
    params["text_mode"] = str(params.get("text_mode") or "target").strip().lower()
    if params["text_mode"] not in ("target", "orig"):
        raise ValueError(f"invalid text_mode {params['text_mode']!r}")
    params["cdrg_anchor_mode"] = str(params["cdrg_anchor_mode"]).strip().lower()
    if params["cdrg_anchor_mode"] not in ("self_sc", "wav_file"):
        raise ValueError(f"invalid cdrg_anchor_mode {params['cdrg_anchor_mode']!r}")
    params["cdrg_anchor_wav"] = str(params["cdrg_anchor_wav"] or "").strip()
    params["cdrg_anchor_text"] = str(params["cdrg_anchor_text"] or DEFAULT_ANCHOR_TEXT).strip()
    params["cdrg_anchor_prefix"] = str(params["cdrg_anchor_prefix"] or "")
    params["cdrg_anchor_scope"] = str(params["cdrg_anchor_scope"]).strip().lower()
    if params["cdrg_anchor_scope"] not in ("global", "segment"):
        raise ValueError(f"invalid cdrg_anchor_scope {params['cdrg_anchor_scope']!r}")
    params["cdrg_stop_mode"] = str(params["cdrg_stop_mode"]).strip().lower()
    if params["cdrg_stop_mode"] not in ("fr", "en", "mean"):
        raise ValueError(f"invalid cdrg_stop_mode {params['cdrg_stop_mode']!r}")
    params["chain_prefix_mode"] = str(params["chain_prefix_mode"]).strip()
    if params["chain_prefix_mode"] not in ("ref_continuation", "continuation_only"):
        raise ValueError(f"invalid chain_prefix_mode {params['chain_prefix_mode']!r}")
    for k in _FLOAT_KEYS:
        params[k] = float(params[k])
    for k in _INT_KEYS:
        params[k] = int(params[k])
    for k in _BOOL_KEYS:
        v = params[k]
        params[k] = v if isinstance(v, bool) else str(v).strip().lower() in ("1", "true", "yes")
    if params["min_prompt_sec"] < 1.0 or params["max_prompt_sec"] < params["min_prompt_sec"]:
        raise ValueError("invalid min_prompt_sec / max_prompt_sec")
    if not (0.0 <= params["cdrg_lambda"] <= 1.0):
        raise ValueError("cdrg_lambda must be in [0, 1]")
    if params["cdrg_kv_max_len"] < 256:
        raise ValueError("cdrg_kv_max_len too small")
    return params


def load_params(args):
    params = dict(DEFAULT_PARAMS)
    for path in (args.config, os.path.join(HERE, "params_override.json")):
        if path and os.path.isfile(path):
            with open(path, "r", encoding="utf-8") as f:
                override = json.load(f)
            if isinstance(override, dict):
                for k in params:
                    if k in override:
                        params[k] = override[k]
    return normalize_params(params)


def _clean_text(s):
    return " ".join(str(s or "").replace("\r", " ").replace("\n", " ").split()).strip()


def target_text_for(seg, mode, params):
    target = _clean_text(seg.get("text"))
    if params.get("text_mode") == "orig":
        ot = _clean_text(seg.get("orig_text"))
        if ot:
            target = ot
    if not target:
        raise ValueError(f"empty target text for segment {seg.get('id')}")
    prefix = params["dialect_style_prefix"]
    if mode == "reference":
        if params["style_prefix_in_reference"] and prefix and not target.startswith(prefix):
            target = prefix + target
    elif mode == "hifi":
        if params["style_prefix_in_hifi"] and prefix and not target.startswith(prefix):
            target = prefix + target
    else:
        if params["style_prefix_in_continuation"] and prefix and not target.startswith(prefix):
            target = prefix + target
    return target


def build_base_cache(tts_model, mode, ref_path, prompt_text):
    if mode == "reference":
        return tts_model.build_prompt_cache(prompt_text=None, prompt_wav_path=None, reference_wav_path=ref_path)
    if mode == "hifi":
        return tts_model.build_prompt_cache(
            prompt_text=prompt_text, prompt_wav_path=ref_path, reference_wav_path=ref_path,
        )
    return tts_model.build_prompt_cache(prompt_text=prompt_text, prompt_wav_path=ref_path, reference_wav_path=None)


def _merge_chain(tts_model, cache, new_text, new_audio_feat, params):
    merged = tts_model.merge_prompt_cache(cache, new_text, new_audio_feat)
    if params["chain_prefix_mode"] == "continuation_only" and "ref_audio_feat" in merged:
        merged = {"prompt_text": merged.get("prompt_text", ""), "audio_feat": merged["audio_feat"], "mode": "continuation"}
    return merged


def _chain_exceeded(tts_model, cache, params):
    af = cache.get("audio_feat") if cache else None
    if af is None or af.shape[0] == 0:
        return False
    sec = float(af.shape[0]) * float(tts_model.patch_size) * float(tts_model.chunk_size) / float(tts_model._encode_sample_rate)
    return sec > float(params["chain_max_sec"])


def _alloc_static_kv(lm, max_length, device, dtype):
    from voxcpm.modules.minicpm4.cache import StaticKVCache

    cfg = lm.config
    kv_channels = cfg.kv_channels if getattr(cfg, "kv_channels", None) is not None else (cfg.hidden_size // cfg.num_attention_heads)
    return StaticKVCache(
        num_layers=cfg.num_hidden_layers,
        num_kv_heads=cfg.num_key_value_heads,
        dim_kv_head=kv_channels,
        batch_size=1,
        device=device,
        dtype=dtype,
        max_length=int(max_length),
    )


def _prefill_layout(tts_model, target_text, prompt_cache, streaming_prefix_len):
    """Replicates voxcpm2._generate_with_prompt_cache input packing + _inference context_len."""
    import torch
    from voxcpm.model.utils import get_dtype

    device = tts_model.device
    if prompt_cache is None:
        mode = "zero_shot"
        text = target_text
    else:
        mode = prompt_cache.get("mode", "continuation")
        text = (prompt_cache.get("prompt_text", "") + target_text) if mode in ("continuation", "ref_continuation") else target_text

    text_token = torch.LongTensor(tts_model.text_tokenizer(text))
    text_token = torch.cat(
        [text_token, torch.tensor([tts_model.audio_start_token], dtype=torch.int32, device=text_token.device)], dim=-1,
    )
    text_length = text_token.shape[0]
    z3 = (tts_model.patch_size, tts_model.audio_vae.latent_dim)

    if mode in ("zero_shot", "continuation"):
        prompt_audio_feat = (
            prompt_cache["audio_feat"] if prompt_cache
            else torch.empty((0, *z3), dtype=torch.float32)
        )
        audio_length = prompt_audio_feat.size(0)
        text_pad_token = torch.zeros(audio_length, dtype=torch.int32)
        text_pad_feat = torch.zeros((text_length, *z3), dtype=torch.float32)
        text_token = torch.cat([text_token, text_pad_token])
        audio_feat = torch.cat([text_pad_feat, prompt_audio_feat], dim=0)
        text_mask = torch.cat([torch.ones(text_length, dtype=torch.int32), torch.zeros(audio_length, dtype=torch.int32)])
        audio_mask = torch.cat([torch.zeros(text_length, dtype=torch.int32), torch.ones(audio_length, dtype=torch.int32)])
    elif mode == "reference":
        ref_audio_feat = prompt_cache["ref_audio_feat"]
        ref_tokens, ref_feats, ref_t_mask, ref_a_mask = tts_model._make_ref_prefix(ref_audio_feat, text_token.device)
        text_pad_feat = torch.zeros((text_length, *z3), dtype=torch.float32, device=text_token.device)
        text_token = torch.cat([ref_tokens, text_token])
        audio_feat = torch.cat([ref_feats, text_pad_feat], dim=0)
        text_mask = torch.cat([ref_t_mask, torch.ones(text_length, dtype=torch.int32).to(text_token.device)])
        audio_mask = torch.cat([ref_a_mask, torch.zeros(text_length, dtype=torch.int32).to(text_token.device)])
    else:
        ref_audio_feat = prompt_cache["ref_audio_feat"]
        prompt_audio_feat = prompt_cache["audio_feat"]
        prompt_audio_length = prompt_audio_feat.size(0)
        ref_tokens, ref_feats, ref_t_mask, ref_a_mask = tts_model._make_ref_prefix(ref_audio_feat, text_token.device)
        prompt_pad_token = torch.zeros(prompt_audio_length, dtype=torch.int32)
        text_pad_feat = torch.zeros((text_length, *z3), dtype=torch.float32)
        text_token = torch.cat([ref_tokens, text_token, prompt_pad_token])
        audio_feat = torch.cat([ref_feats, text_pad_feat, prompt_audio_feat], dim=0)
        text_mask = torch.cat([ref_t_mask, torch.ones(text_length, dtype=torch.int32), torch.zeros(prompt_audio_length, dtype=torch.int32)])
        audio_mask = torch.cat([ref_a_mask, torch.zeros(text_length, dtype=torch.int32), torch.ones(prompt_audio_length, dtype=torch.int32)])

    text_token = text_token.unsqueeze(0).to(device)
    text_mask = text_mask.unsqueeze(0).to(device)
    audio_feat = audio_feat.unsqueeze(0).to(device).to(get_dtype(tts_model.config.dtype))
    audio_mask = audio_mask.unsqueeze(0).to(device)

    context_len = 0
    ctx_patches = []
    if int(audio_mask[0, -1].item()) == 1:
        audio_indices = audio_mask.squeeze(0).nonzero(as_tuple=True)[0]
        context_len = min(int(streaming_prefix_len) - 1, int(len(audio_indices)))
        if context_len > 0:
            last_audio_indices = audio_indices[-context_len:]
            ctx_patches = list(audio_feat[:, last_audio_indices, :, :].split(1, dim=1))
    return text_token, text_mask, audio_feat, audio_mask, context_len, ctx_patches


def _prefill_branch(tts_model, text_token, text_mask, audio_feat, audio_mask, kv_base, kv_res):
    import torch  # noqa: F401

    tts_model.base_lm.kv_cache = kv_base
    tts_model.residual_lm.kv_cache = kv_res
    prefill_encoder = getattr(tts_model, "_feat_encoder_raw", tts_model.feat_encoder)
    feat_embed = prefill_encoder(audio_feat)
    feat_embed = tts_model.enc_to_lm_proj(feat_embed)
    scale_emb = tts_model.config.lm_config.scale_emb if tts_model.config.lm_config.use_mup else 1.0
    text_embed = tts_model.base_lm.embed_tokens(text_token) * scale_emb
    combined_embed = text_mask.unsqueeze(-1) * text_embed + audio_mask.unsqueeze(-1) * feat_embed

    enc_outputs, kv_cache_tuple = tts_model.base_lm(inputs_embeds=combined_embed, is_causal=True)
    kv_base.fill_caches(kv_cache_tuple)

    enc_outputs = tts_model.fsq_layer(enc_outputs) * audio_mask.unsqueeze(-1) + enc_outputs * text_mask.unsqueeze(-1)
    lm_hidden = enc_outputs[:, -1, :]

    residual_enc_inputs = tts_model.fusion_concat_proj(
        torch.cat((enc_outputs, audio_mask.unsqueeze(-1) * feat_embed), dim=-1)
    )
    residual_enc_outputs, residual_kv_cache_tuple = tts_model.residual_lm(inputs_embeds=residual_enc_inputs, is_causal=True)
    kv_res.fill_caches(residual_kv_cache_tuple)
    residual_hidden = residual_enc_outputs[:, -1, :]
    return lm_hidden, residual_hidden


def cdrg_generate(tts_model, target_text, fr_cache, en_cache, params, seed):
    """Closed-loop dual-reference decoding on frozen VoxCPM2. Returns (wav_1d_np, generated_feat_cpu, info).

    Replicates upstream _generate_with_prompt_cache seeding, dynamic max_len cap and
    retry_badcase loop so guidance_mode=cdrg_mu with cdrg_lambda=0 is bit-identical to native generate.
    """
    import torch
    from einops import rearrange
    from voxcpm.model.utils import apply_generation_seed, get_dtype, materialize_generation_seed

    device = tts_model.device
    dtype = get_dtype(tts_model.config.dtype)
    kv_max = int(params["cdrg_kv_max_len"])
    guidance = params["guidance_mode"]
    lam = float(params["cdrg_lambda"])
    cfg_val = float(params["cfg_value"])
    n_steps = int(params["inference_timesteps"])
    min_len = int(params["min_len"])
    max_len_cfg = int(params["max_len"])
    sp_len = int(params["chain_streaming_prefix_len"]) if params["chain_prompt"] else 4
    stop_mode = params["cdrg_stop_mode"]
    sway = float(params["cdrg_sway"])
    use_cfg0 = bool(params["cdrg_use_cfg_zero_star"])
    retry_badcase = bool(params["retry_badcase"])
    retry_max = int(params["retry_badcase_max_times"]) if retry_badcase else 1
    retry_max = max(1, retry_max)
    retry_ratio = float(params["retry_badcase_ratio_threshold"])

    target_text_length = max(1, len(tts_model.text_tokenizer(target_text)))
    max_len_eff = min(int(target_text_length * retry_ratio + 10), max_len_cfg)

    orig_base_kv = tts_model.base_lm.kv_cache
    orig_res_kv = tts_model.residual_lm.kv_cache
    last_attempt_seed = int(seed)
    retry_count = 0

    try:
        with torch.inference_mode():
            kv_base_fr = _alloc_static_kv(tts_model.base_lm, kv_max, device, dtype)
            kv_res_fr = _alloc_static_kv(tts_model.residual_lm, kv_max, device, dtype)
            kv_base_en = _alloc_static_kv(tts_model.base_lm, kv_max, device, dtype)
            kv_res_en = _alloc_static_kv(tts_model.residual_lm, kv_max, device, dtype)

            tt_fr, tm_fr, af_fr, am_fr, ctx_fr, ctx_patches_fr = _prefill_layout(tts_model, target_text, fr_cache, sp_len)
            tt_en, tm_en, af_en, am_en, ctx_en, _ctx_en_p = _prefill_layout(tts_model, target_text, en_cache, sp_len)
            context_len = min(ctx_fr, ctx_en)

            cfm = tts_model.feat_decoder
            est = cfm.estimator
            prefill_encoder = getattr(tts_model, "_feat_encoder_raw", tts_model.feat_encoder)
            patch_size = int(tts_model.patch_size)

            current_seed = materialize_generation_seed(seed)
            attempt = 0
            while attempt < retry_max:
                last_attempt_seed = current_seed
                apply_generation_seed(int(last_attempt_seed))

                lm_h_fr, res_h_fr = _prefill_branch(tts_model, tt_fr, tm_fr, af_fr, am_fr, kv_base_fr, kv_res_fr)
                lm_h_en, res_h_en = _prefill_branch(tts_model, tt_en, tm_en, af_en, am_en, kv_base_en, kv_res_en)

                patches_out = []
                if ctx_patches_fr and context_len > 0:
                    patches_out.extend(ctx_patches_fr[:context_len])

                cond_fr = af_fr[:, -1, ...]
                cond_en = af_en[:, -1, ...]

                for i in range(max_len_eff):
                    dit_fr = torch.cat((tts_model.lm_to_dit_proj(lm_h_fr), tts_model.res_to_dit_proj(res_h_fr)), dim=-1)
                    dit_en = torch.cat((tts_model.lm_to_dit_proj(lm_h_en), tts_model.res_to_dit_proj(res_h_en)), dim=-1)

                    if guidance == "cdrg_mu":
                        mu_mix = dit_fr if lam == 0.0 else ((1.0 - lam) * dit_fr + lam * dit_en)
                        cond_mix = cond_fr if lam == 0.0 else ((1.0 - lam) * cond_fr + lam * cond_en)
                        pred_feat = cfm(
                            mu=mu_mix, patch_size=patch_size, cond=cond_mix.transpose(1, 2).contiguous(),
                            n_timesteps=n_steps, cfg_value=cfg_val, sway_sampling_coef=sway,
                            use_cfg_zero_star=use_cfg0,
                        ).transpose(1, 2)
                    else:
                        z = torch.randn((1, cfm.in_channels, patch_size), device=device, dtype=dit_fr.dtype)
                        x = z.clone()
                        t_span = torch.linspace(1, 0, n_steps + 1, device=device, dtype=x.dtype)
                        t_span = t_span + sway * (torch.cos(torch.pi / 2 * t_span) - 1 + t_span)
                        t_cur = t_span[0]
                        dt = t_span[0] - t_span[1]
                        zero_init_steps = max(1, int(len(t_span) * 0.04)) if use_cfg0 else 0
                        cond_fr_t = cond_fr.transpose(1, 2).contiguous()
                        cond_en_t = cond_en.transpose(1, 2).contiguous()
                        for step in range(1, len(t_span)):
                            if use_cfg0 and step <= zero_init_steps:
                                dphi_dt = torch.zeros_like(x)
                            else:
                                x_in = torch.cat([x, x, x, x], dim=0)
                                z_mu = torch.zeros_like(dit_fr)
                                mu_in = torch.cat([dit_fr, dit_en, z_mu, z_mu], dim=0)
                                cond_in = torch.cat([cond_fr_t, cond_en_t, cond_fr_t, cond_en_t], dim=0)
                                t_in = torch.zeros([4], device=x.device, dtype=x.dtype)
                                t_in[:] = t_cur
                                dt_in = torch.zeros_like(t_in)
                                if cfm.mean_mode:
                                    dt_in[:] = dt
                                est_out = est(x_in, mu_in, t_in, cond_in, dt_in)
                                u_fr, u_en, u0_fr, u0_en = torch.split(est_out, 1, dim=0)
                                if use_cfg0:
                                    a_fr = cfm.optimized_scale(u_fr.view(1, -1), u0_fr.view(1, -1)).view(1, 1, 1)
                                    a_en = cfm.optimized_scale(u_en.view(1, -1), u0_en.view(1, -1)).view(1, 1, 1)
                                else:
                                    a_fr = a_en = 1.0
                                v_fr = a_fr * u0_fr + cfg_val * (u_fr - a_fr * u0_fr)
                                v_en = a_en * u0_en + cfg_val * (u_en - a_en * u0_en)
                                dphi_dt = v_fr if lam == 0.0 else ((1.0 - lam) * v_fr + lam * v_en)
                            x = x - dt * dphi_dt
                            t_cur = t_cur - dt
                            if step < len(t_span) - 1:
                                dt = t_cur - t_span[step + 1]
                        pred_feat = x.transpose(1, 2)

                    curr_embed = tts_model.feat_encoder(pred_feat.unsqueeze(1))
                    curr_embed = tts_model.enc_to_lm_proj(curr_embed)
                    patches_out.append(pred_feat.unsqueeze(1))

                    if stop_mode == "fr":
                        lg = tts_model.stop_head(tts_model.stop_actn(tts_model.stop_proj(lm_h_fr)))
                    elif stop_mode == "en":
                        lg = tts_model.stop_head(tts_model.stop_actn(tts_model.stop_proj(lm_h_en)))
                    else:
                        lg_fr = tts_model.stop_head(tts_model.stop_actn(tts_model.stop_proj(lm_h_fr)))
                        lg_en = tts_model.stop_head(tts_model.stop_actn(tts_model.stop_proj(lm_h_en)))
                        lg = 0.5 * (lg_fr + lg_en)
                    stop_flag = int(lg.argmax(dim=-1)[0].cpu().item())
                    if i > min_len and stop_flag == 1:
                        break

                    if kv_base_fr.current_length + 2 >= kv_max or kv_base_en.current_length + 2 >= kv_max:
                        break

                    tts_model.base_lm.kv_cache = kv_base_fr
                    lm_next_fr = tts_model.base_lm.forward_step(
                        curr_embed[:, 0, :], torch.tensor([kv_base_fr.step()], device=device)
                    ).clone()
                    lm_next_fr = tts_model.fsq_layer(lm_next_fr)
                    tts_model.residual_lm.kv_cache = kv_res_fr
                    res_in_fr = tts_model.fusion_concat_proj(torch.cat((lm_next_fr, curr_embed[:, 0, :]), dim=-1))
                    res_next_fr = tts_model.residual_lm.forward_step(
                        res_in_fr, torch.tensor([kv_res_fr.step()], device=device)
                    ).clone()

                    tts_model.base_lm.kv_cache = kv_base_en
                    lm_next_en = tts_model.base_lm.forward_step(
                        curr_embed[:, 0, :], torch.tensor([kv_base_en.step()], device=device)
                    ).clone()
                    lm_next_en = tts_model.fsq_layer(lm_next_en)
                    tts_model.residual_lm.kv_cache = kv_res_en
                    res_in_en = tts_model.fusion_concat_proj(torch.cat((lm_next_en, curr_embed[:, 0, :]), dim=-1))
                    res_next_en = tts_model.residual_lm.forward_step(
                        res_in_en, torch.tensor([kv_res_en.step()], device=device)
                    ).clone()

                    lm_h_fr, res_h_fr = lm_next_fr, res_next_fr
                    lm_h_en, res_h_en = lm_next_en, res_next_en
                    cond_fr = pred_feat
                    cond_en = pred_feat

                pred_feat_seq = torch.cat(patches_out, dim=1)
                latent_pred = rearrange(pred_feat_seq, "b t p d -> b d (t p)", b=1, p=patch_size)
                generated_feat = pred_feat_seq[:, context_len:, :, :].squeeze(0).cpu()

                if retry_badcase and generated_feat.shape[0] >= target_text_length * retry_ratio and attempt + 1 < retry_max:
                    retry_count += 1
                    attempt += 1
                    current_seed += 1
                    continue

                decode_audio = tts_model.audio_vae.decode(latent_pred.to(torch.float32))
                decode_patch_len = patch_size * tts_model._decode_chunk_size
                if context_len > 0:
                    decode_audio = decode_audio[..., decode_patch_len * context_len:].squeeze(1).cpu()
                else:
                    decode_audio = decode_audio.squeeze(1).cpu()
                tts_model.last_successful_seed = last_attempt_seed
                wav_np = decode_audio.squeeze(0).numpy().astype("float32").reshape(-1)
                info = {
                    "cdrg_patches": int(generated_feat.shape[0]),
                    "cdrg_context_len": int(context_len),
                    "cdrg_retry_count": int(retry_count),
                    "cdrg_last_seed": int(last_attempt_seed),
                }
                return wav_np, generated_feat, info
            raise RuntimeError("cdrg_generate exhausted attempts without result")
    finally:
        tts_model.base_lm.kv_cache = orig_base_kv
        tts_model.residual_lm.kv_cache = orig_res_kv


def make_job_state():
    return {
        "anchor_wav_by_key": {},
        "anchor_build_ms_sum": 0.0,
        "chain_cache": None,
        "chain_fr": None,
        "chain_en": None,
        "chain_last_end_ms": None,
        "chain_resets": 0,
        "per_seg_extra": {},
    }


def _get_cdrg_anchor_wav(model, ref_path, params, job_state):
    if params["cdrg_anchor_mode"] == "wav_file":
        aw = params["cdrg_anchor_wav"]
        if not aw or not os.path.isfile(aw):
            raise FileNotFoundError(f"cdrg_anchor_wav missing: {aw!r}")
        return aw
    scope_key = "__global__" if params["cdrg_anchor_scope"] == "global" else ref_path
    if scope_key in job_state["anchor_wav_by_key"]:
        return job_state["anchor_wav_by_key"][scope_key]
    import numpy as np

    t0 = time.perf_counter()
    prefix = params["cdrg_anchor_prefix"] or ""
    raw_anchor = params["cdrg_anchor_text"]
    text = raw_anchor if (not prefix or raw_anchor.startswith(prefix)) else (prefix + raw_anchor)
    wav = model.generate(
        text=text,
        prompt_wav_path=None,
        prompt_text=None,
        reference_wav_path=ref_path,
        cfg_value=float(params["cfg_value"]),
        inference_timesteps=int(params["inference_timesteps"]),
        min_len=int(params["min_len"]),
        max_len=512,
        normalize=False,
        denoise=False,
        retry_badcase=False,
        seed=int(params["seed"]) + 777,
    )
    dt_ms = (time.perf_counter() - t0) * 1000.0
    arr = np.asarray(wav, dtype=np.float32).reshape(-1)
    tmpdir = os.path.join(os.path.dirname(ref_path), "_anchors")
    os.makedirs(tmpdir, exist_ok=True)
    key_safe = "global" if scope_key == "__global__" else f"{abs(hash(scope_key)) % 100000000}"
    out_p = os.path.join(tmpdir, f"anchor_{key_safe}.wav")
    import soundfile as sf
    sf.write(out_p, arr, int(model.tts_model.sample_rate), subtype="FLOAT")
    job_state["anchor_wav_by_key"][scope_key] = out_p
    job_state["anchor_build_ms_sum"] += dt_ms
    return out_p


def voxcpm_synth_segment(model, seg, ref_path, prompt_text, params, seed, job_state=None):
    """Shared segment synthesis used by model-center worker and inner sweep.

    Returns (y_float32_1d, sr_out, info_dict). anchor_build_ms is reported separately in info
    (0 on amortized hits) so callers can account for both per-segment and amortized costs.
    """
    import numpy as np

    if job_state is None:
        job_state = make_job_state()
    sr_model = int(model.tts_model.sample_rate)
    tts_model = model.tts_model
    mode = params["prompt_mode"]
    guidance = params["guidance_mode"]
    target = target_text_for(seg, mode, params)

    # Chain continuity check by chronological gap
    s_start = int(seg.get("start_ms", 0) or 0)
    s_end = int(seg.get("end_ms", 0) or 0)
    prev_end = job_state.get("chain_last_end_ms")
    chain_break = (
        prev_end is None
        or (s_start - int(prev_end)) > int(params["chain_gap_reset_ms"])
        or s_start < int(prev_end) - 50
    )
    job_state["chain_last_end_ms"] = s_end

    info = {"anchor_build_ms": 0.0, "chain_active": False}

    if guidance == "base" and not params["chain_prompt"]:
        gen_kwargs = dict(
            cfg_value=params["cfg_value"],
            inference_timesteps=params["inference_timesteps"],
            min_len=params["min_len"],
            max_len=params["max_len"],
            normalize=False,
            denoise=False,
            retry_badcase=params["retry_badcase"],
            retry_badcase_max_times=params["retry_badcase_max_times"],
            retry_badcase_ratio_threshold=params["retry_badcase_ratio_threshold"],
            seed=int(seed),
        )
        if mode == "reference":
            arr = model.generate(
                text=target, prompt_wav_path=None, prompt_text=None, reference_wav_path=ref_path, **gen_kwargs,
            )
        elif mode == "hifi":
            arr = model.generate(
                text=target, prompt_wav_path=ref_path, prompt_text=prompt_text, reference_wav_path=ref_path, **gen_kwargs,
            )
        else:
            arr = model.generate(
                text=target, prompt_wav_path=ref_path, prompt_text=prompt_text, reference_wav_path=None, **gen_kwargs,
            )
        y = np.asarray(arr, dtype=np.float32).reshape(-1)
        y = np.nan_to_num(y, nan=0.0, posinf=0.0, neginf=0.0)
        return y, sr_model, info

    if guidance == "base" and params["chain_prompt"]:
        if params["chain_prompt"] and (chain_break or job_state["chain_cache"] is None):
            cache = build_base_cache(tts_model, mode, ref_path, prompt_text)
            job_state["chain_cache"] = cache
            if prev_end is not None and not chain_break:
                job_state["chain_resets"] += 1
        else:
            cache = job_state["chain_cache"]
            if cache is None or _chain_exceeded(tts_model, cache, params):
                cache = build_base_cache(tts_model, mode, ref_path, prompt_text)
                job_state["chain_cache"] = cache
                job_state["chain_resets"] += 1
        info["chain_active"] = True
        wav_t, _tt, new_feat = tts_model.generate_with_prompt_cache(
            target_text=target,
            prompt_cache=cache,
            min_len=int(params["min_len"]),
            max_len=int(params["max_len"]),
            inference_timesteps=int(params["inference_timesteps"]),
            cfg_value=float(params["cfg_value"]),
            retry_badcase=bool(params["retry_badcase"]),
            retry_badcase_max_times=int(params["retry_badcase_max_times"]),
            retry_badcase_ratio_threshold=float(params["retry_badcase_ratio_threshold"]),
            seed=int(seed),
        )
        new_cache = _merge_chain(tts_model, cache, target, new_feat, params)
        if _chain_exceeded(tts_model, new_cache, params):
            job_state["chain_cache"] = build_base_cache(tts_model, mode, ref_path, prompt_text)
            job_state["chain_resets"] += 1
        else:
            job_state["chain_cache"] = new_cache
        y = np.asarray(wav_t.detach().float().cpu().numpy(), dtype=np.float32).reshape(-1)
        y = np.nan_to_num(y, nan=0.0, posinf=0.0, neginf=0.0)
        return y, sr_model, info

    # CDRG modes
    raw_target = _clean_text(seg.get("text"))
    if params.get("text_mode") == "orig" and _clean_text(seg.get("orig_text")):
        raw_target = _clean_text(seg.get("orig_text"))
    shared_prefix = params["cdrg_text_prefix"] or ""
    cdrg_target = raw_target if (not shared_prefix or raw_target.startswith(shared_prefix)) else (shared_prefix + raw_target)
    fr_mode = "reference"
    anchor_wav = _get_cdrg_anchor_wav(model, ref_path, params, job_state)
    info["anchor_build_ms"] = 0.0

    def _base_caches():
        return (
            build_base_cache(tts_model, fr_mode, ref_path, prompt_text),
            build_base_cache(tts_model, "reference", anchor_wav, None),
        )

    if params["chain_prompt"]:
        if chain_break or job_state["chain_fr"] is None or job_state["chain_en"] is None:
            if prev_end is not None and not chain_break:
                job_state["chain_resets"] += 1
            fr_c, en_c = _base_caches()
        else:
            fr_c, en_c = job_state["chain_fr"], job_state["chain_en"]
            if _chain_exceeded(tts_model, fr_c, params) or _chain_exceeded(tts_model, en_c, params):
                fr_c, en_c = _base_caches()
                job_state["chain_resets"] += 1
        info["chain_active"] = True
    else:
        fr_c, en_c = _base_caches()

    wav_np, generated_feat, cinfo = cdrg_generate(
        tts_model, cdrg_target, fr_c, en_c, params, int(seed),
    )
    info.update(cinfo)

    if params["chain_prompt"]:
        fr_new = _merge_chain(tts_model, fr_c, cdrg_target, generated_feat, params)
        en_new = _merge_chain(tts_model, en_c, cdrg_target, generated_feat, params)
        if _chain_exceeded(tts_model, fr_new, params) or _chain_exceeded(tts_model, en_new, params):
            job_state["chain_fr"], job_state["chain_en"] = _base_caches()
            job_state["chain_resets"] += 1
        else:
            job_state["chain_fr"], job_state["chain_en"] = fr_new, en_new

    y = np.asarray(wav_np, dtype=np.float32).reshape(-1)
    y = np.nan_to_num(y, nan=0.0, posinf=0.0, neginf=0.0)
    return y, sr_model, info


def main():
    args = parse_args()
    configure_local_home(args.work_dir)
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"

    import torch

    if args.engine != "voxcpm2":
        raise SystemExit(f"unexpected engine for voxcpm worker: {args.engine}")
    if args.device != "cuda" or not torch.cuda.is_available():
        raise SystemExit("voxcpm route requires CUDA device")

    import librosa
    import soundfile as sf
    from voxcpm import VoxCPM

    params = load_params(args)
    parse_extra(args.extra)

    def load_model(_args):
        model = VoxCPM.from_pretrained(
            _args.model_dir,
            load_denoiser=False,
            local_files_only=True,
            optimize=False,
            device="cuda:0",
        )
        sr_model = int(model.tts_model.sample_rate)
        enc_sr = int(getattr(model.tts_model, "_encode_sample_rate", 16000))
        sys.stderr.write(f"[voxcpm] model loaded: out_sr={sr_model} encode_sr={enc_sr} denoiser={model.denoiser is not None}\n")
        sys.stderr.flush()
        return {"model": model, "sr_model": sr_model, "enc_sr": enc_sr}

    def make_convert(bundle, _args, _load_ms):
        model = bundle["model"]
        sr_model = bundle["sr_model"]
        enc_sr = bundle["enc_sr"]

        def synth_and_clear(payload):
            dialect = payload.get("dialect") or "sichuan"
            if dialect != "sichuan":
                raise ValueError(f"voxcpm route only supports sichuan, got {dialect}")
            source = payload.get("source_path")
            segs = payload.get("segments") or []
            if not source or not os.path.isfile(source) or not segs:
                raise ValueError("source and segments required")

            import numpy as np
            import tempfile
            src, sr_src = sf.read(source, dtype="float32", always_2d=True)
            src_mono = src.mean(axis=1)
            tmpdir = tempfile.mkdtemp(prefix="voxcpm-job-", dir=args.work_dir)
            ref_cache = {}
            ordered = sorted(segs, key=lambda s: (int(s["start_ms"]), str(s["id"])))
            idx_of = {str(s["id"]): i for i, s in enumerate(ordered)}
            job_state = make_job_state()

            def get_ref(seg):
                key = str(seg["id"])
                if key not in ref_cache:
                    pos = idx_of[key]
                    prev_end = int(ordered[pos - 1]["end_ms"]) if pos > 0 else None
                    next_start = int(ordered[pos + 1]["start_ms"]) if pos + 1 < len(ordered) else None
                    clip = slice_segment_prompt(
                        src_mono, int(sr_src), int(seg["start_ms"]), int(seg["end_ms"]),
                        prev_end_ms=prev_end, next_start_ms=next_start,
                        min_prompt_sec=params["min_prompt_sec"],
                        max_sec=params["max_prompt_sec"],
                    )
                    clip_enc = clip if int(sr_src) == enc_sr else resample_1d(clip, int(sr_src), enc_sr)
                    ref_path = os.path.join(tmpdir, f"ref-{key}.wav")
                    write_temp_wav(ref_path, clip_enc, enc_sr)
                    if params["use_orig_prompt_text"] and seg.get("orig_text"):
                        prompt_text = _clean_text(seg.get("orig_text"))
                    else:
                        prompt_text = _clean_text(seg.get("text"))
                    if not prompt_text:
                        prompt_text = _clean_text(seg.get("orig_text")) or _clean_text(seg.get("text"))
                    ref_cache[key] = (ref_path, prompt_text)
                return ref_cache[key]

            def synth_one(seg):
                ref_path, prompt_text = get_ref(seg)
                seed = int(params["seed"]) + idx_of[str(seg["id"])] * params["seed_step"]
                y, sr_out, info = voxcpm_synth_segment(model, seg, ref_path, prompt_text, params, seed, job_state)
                job_state["per_seg_extra"][str(seg["id"])] = info
                if y.size == 0:
                    raise RuntimeError(f"VoxCPM2 produced empty waveform for {seg['id']}")
                if params["trim_output_silence"] and y.size > int(0.4 * sr_out):
                    y2, _ = librosa.effects.trim(y, top_db=params["trim_top_db"], frame_length=1024, hop_length=256)
                    if y2.size >= int(0.1 * sr_out) and y2.size < y.size:
                        pad_n = int(0.03 * sr_out)
                        y = np.pad(y2, (pad_n, pad_n)).astype(np.float32)
                return y, sr_out
            wav_b64, stats = build_timeline(source, segs, synth_one)
            mode = params["prompt_mode"]
            prefix = params["dialect_style_prefix"]
            stats["voxcpm_prompt_mode"] = mode
            stats["voxcpm_cfg_value"] = params["cfg_value"]
            stats["voxcpm_inference_timesteps"] = params["inference_timesteps"]
            stats["voxcpm_dialect_style_prefix"] = prefix
            stats["voxcpm_style_prefix_enabled"] = bool(
                (mode == "reference" and params["style_prefix_in_reference"])
                or (mode == "hifi" and params["style_prefix_in_hifi"])
                or (mode == "continuation" and params["style_prefix_in_continuation"])
            ) and bool(prefix)
            stats["voxcpm_sr_model"] = sr_model
            stats["voxcpm_guidance_mode"] = params["guidance_mode"]
            stats["voxcpm_cdrg_lambda"] = params["cdrg_lambda"]
            stats["voxcpm_cdrg_anchor_mode"] = params["cdrg_anchor_mode"]
            stats["voxcpm_cdrg_anchor_scope"] = params["cdrg_anchor_scope"]
            stats["voxcpm_cdrg_text_prefix"] = params["cdrg_text_prefix"]
            stats["voxcpm_text_mode"] = params["text_mode"]
            stats["voxcpm_anchor_build_ms_sum"] = round(job_state["anchor_build_ms_sum"], 2)
            stats["voxcpm_chain_prompt"] = bool(params["chain_prompt"])
            stats["voxcpm_chain_resets"] = int(job_state["chain_resets"])
            return wav_b64, stats

        return synth_and_clear

    run_worker_server(args, load_model, make_convert)


if __name__ == "__main__":
    main()
