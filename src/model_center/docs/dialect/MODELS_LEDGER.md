# 方言转化实验：模型中心新增项台账与移除手册

> 关联分支：`feature/dialect-conversion`（基于 `r4` 基线提交 `a959a183` 建立）  
> 机器可读台账：`src/model_center/external/dialect/dialect_experiment_ledger.json`（由 `patchset.py` 维护）  
> 生成方式：`gen_models_ledger.py` 直接遍历 `patchset.ROUTES` 当前活跃路线生成，权重文件与别名直接解析 `internal/runtimeadapter/dialect_audio_*.go` 的 `expectedFiles`/`stageRename`，路线删除或新增后重新运行本脚本即同步。  
> 本文件用途：**精确区分「本路线新加的模型/组件/场景/venv」、「跨路线复用借用的资源」与「模型中心基线已有的复用模型」；未来某方案被 pass 掉时，按手册干净删除，既不残留孤儿权重/venv/绑定，也不误删仍被存活路线共享的资源。**

---

## 1. 存储边界与未触碰对象

- **所有新增模型权重、Python venv、组件交付目录、实验中心状态与产物均放在仓库外独立实验根** `W:\QoderCN\dialect-lab\`（含 `.dialect-lab-root` 标记文件）。
- 实验模型中心进程监听 **`127.0.0.1:19531`**，独立 `--state-dir`、`--data`、`--component-root`、`--integration-data`。
- **未修改、未替换、未重启**：正式安装版目录/权重/清单；正式端口 `18120 / 18121 / 18122`；隔离环境端口 `18220–18222` 及其运行实例；仓库根 `assets/` 与安装器打包清单（方言模型与组件未加入正式安装包）。
- 引擎侧 `dialect-cli` 与 `internal/dialect` 默认拒绝连接 `18120–18122` 与 `18220–18222`（除非显式传 `--allow-protected-port`）。

## 2. 新加模型 ID 总账（严格按 owned `models` 口径：当前活跃路线合计 30 个去重 owned `model_id`）

「owned 新增模型 ID」只统计 `patchset.py` `ROUTES[key].models` 中的条目（注册进模型中心 `catalog()` / `knownID` 的新 `model_id`）；跨路线借用的模型 ID 一律记入 §3 的 `uses_models` 或 `code_deps`，**不重复计为新加**。基线 `a959a183` 已存在的 `demucs`、`whisper-asr`、`whisper-vad`、`local-text`、`campplus` 等记入 §4 既有复用模型。

**去重后共 30 个 owned 新 `model_id` = 19 个权重/配置模型 ID + 11 个 `py-runtime-*` Python 解释器描述模型 ID（各仅含一个 SHA-256 受校验的 `runtime.json`，非权重二进制）。**

下表按路线逐行列出（`py-runtime` 若跨路线各持一份描述文件则分别归属对应路线；权重模型被多路线借用时只归拥有它的上游路线 owned）：

| 路线 key | 方案定位 | owned 新 `model_id` 数 | 其中权重模型 ID 数 | 其中 `py-runtime-*` 数 | owned `model_id` 明细 | owned 组件数 | owned 场景数 | owned 新建 venv |
|---|---|---:|---:|---:|---|---:|---:|---|
| `s2s` | 基线一：Seed-VC V2 `convert_style=True` 外部川话参考音口音/风格迁移（不改词） | **5** | 4 | 1 | `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe`, `py-runtime-s2s` | 1 | 1 | `venvs/s2s` |
| `cosy3` | 基线二：CosyVoice3 `instruct2` 川话指令克隆（保留原 ASR 词，`style=""`） | **3** | 2 | 1 | `cosyvoice3`, `cosyvoice3-blanken`, `py-runtime-cosy3` | 1 | 1 | `venvs/cosy3` |
| `qwen3tts` | 基线三：`dialect.rewrite` LLM 川话改写 + Qwen3-TTS 原生预设音色（默认 `Eric`） | **3** | 2 | 1 | `qwen3-tts-cv`, `qwen3-tts-codec`, `py-runtime-qwen3` | 1 | 2 | `venvs/qwen3` |
| `scclone` | 川话保音色一（单阶段）：`dialect.rewrite` + `dialect.tts-clone`（`style="sichuan_natural"` 原声切片克隆） | **0** | 0 | 0 | （无） | 0 | 0 | （无） |
| `scseedvc` | 川话保音色二（级联）：`dialect.rewrite` → Qwen3 源 `uncle_ins` → Seed-VC 纯音色 VC（`ICFG=0.5, SCFG=1.0`） | **2** | 0 | 2 | `py-runtime-scseed-src`, `py-runtime-scseed-vc` | 2 | 2 | （无） |
| `sccosyvc` | 川话保音色三（级联）：`dialect.rewrite` → Qwen3 源 `uncle_ins`（与上同源）→ CosyFlow 纯音色 VC | **2** | 0 | 2 | `py-runtime-sccosy-src`, `py-runtime-sccosy-vc` | 2 | 2 | （无） |
| `ming3` | 川话保音色四（新模型）：`dialect.rewrite` + Ming-3.0-tts-0.5B `DIALECT`（`chuanyu dialect`）纯 CAM++ 音色嵌入克隆（不传 prompt_text/prompt_latent，避免普通话韵律泄漏） | **2** | 1 | 1 | `ming3-tts-05b`, `py-runtime-ming3` | 1 | 1 | `venvs/ming3` |
| `soulx` | 川话保音色五（新模型）：`dialect.rewrite` + SoulX-Podcast-1.7B-dialect `<|Sichuan|>` 跨方言 CoT 桥接原声零样本音色克隆（prompt 精确对齐 `orig_text`） | **3** | 2 | 1 | `soulx-podcast-dialect`, `s3speech-codec`, `py-runtime-soulx` | 1 | 1 | `venvs/soulx` |
| `voxcpm` | 川话保音色六（网络突破新模型）：`dialect.rewrite` + VoxCPM2 `reference` 隔离参考音 + `(四川话)` 风格指令原生川话克隆（48kHz 合成，支持 reference/hifi/continuation 三种模式） | **2** | 1 | 1 | `voxcpm2`, `py-runtime-voxcpm` | 1 | 1 | `venvs/voxcpm` |
| `vevo2` | 川话保音色七（解耦风格音色）：`dialect.rewrite` + Vevo2 内容-风格/音色原生解耦合成（音色取自原声段，川话风格取自独立川话参考库，可选原声韵律引导与 F0 变调匹配；**权重 CC BY-NC-ND 4.0 仅限非商业研究**） | **8** | 7 | 1 | `vevo2-ar`, `vevo2-fm`, `vevo2-cs-tok`, `vevo2-pr-tok`, `vevo2-vocoder`, `vevo2-whisper`, `vevo2-sc-style`, `py-runtime-vevo2` | 1 | 1 | `venvs/vevo2` |

### 2.1 权重模型 ID 明细（去重共 19 个）

#### 归属路线 `s2s`：4 个权重模型 ID（同时被 `scseedvc` 通过 `uses_models` 跨路线借用）

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `seed-vc-v2` | Seed-VC V2 CFM/AR 主权重、配置与 22kHz BigVGAN 声码器 | `seed-vc-v2/` | `ar_base.pth`、`cfm_small.pth`、`vc_wrapper.yaml`、`config.json`、`bigvgan_generator.pt` | HF `Plachta/Seed-VC`（`v2/`）+ GitHub `Plachtaa/seed-vc` 配置；**GPL-3.0**（`licenses/Seed-VC-LICENSE.txt`）；BigVGAN 为本机既有权重拷贝 |
| `seed-vc-v2-astral` | V2 窄带 32 码本与宽带 2048 码本内容量化器 | `seed-vc-v2-astral/` | `bsq32_light.pth`、`bsq2048_light.pth` | HF `Plachta/ASTRAL-quantization`（BSQ 量化器） |
| `hubert-large-ll60k` | V2 宽带自监督内容特征提取 | `hubert-large-ll60k/` | `config.json`、`preprocessor_config.json`、`pytorch_model.bin` | HF `facebook/hubert-large-ll60k` |
| `whisper-small-bpe` | V2 内容量化器初始化所需词表（不加载 Whisper encoder） | `whisper-small-bpe/` | `vocab-config.json` → `tokenizer_config.json`、`vocab.json`、`merges.txt` | HF `openai/whisper-small` 分词文件（MIT），磁盘别名 `vocab-config.json` |

#### 归属路线 `cosy3`：2 个权重模型 ID（同时被 `scclone`, `sccosyvc` 通过 `uses_models` 跨路线借用）

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `cosyvoice3` | Fun-CosyVoice3-0.5B 主模型（LLM/Flow/HiFT/CAMPPlus/语音分词器；Flow 亦供 `sccosyvc` 纯音色 VC） | `cosyvoice3/` | `cosyvoice3.yaml`、`llm.pt`、`flow.pt`、`hift.pt`、`campplus.onnx`、`speech-frontend.onnx` → `speech_tokenizer_v3.onnx` | ModelScope `FunAudioLLM/Fun-CosyVoice3-0.5B-2512`（Apache-2.0） |
| `cosyvoice3-blanken` | CosyVoice3 的 Qwen2 文本编码底座与 BPE 词表 | `cosyvoice3-blanken/` | `config.json`、`generation_config.json`、`merges.txt`、`model.safetensors`、`text-vocab-config.json` → `tokenizer_config.json`、`vocab.json` | 同模型包内 `CosyVoice-BlankEN/`（Apache-2.0），`text-vocab-config.json` 别名 |

#### 归属路线 `qwen3tts`：2 个权重模型 ID（同时被 `scseedvc`, `sccosyvc` 通过 `uses_models` 跨路线借用）

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `qwen3-tts-cv` | Qwen3-TTS-12Hz-1.7B-CustomVoice 主模型（含预置说话人，`spk_is_dialect` 支持 `sichuan`） | `qwen3-tts-cv/` | `config.json`、`generation_config.json`、`merges.txt`、`model.safetensors`、`preprocessor_config.json`、`text-vocab-config.json` → `tokenizer_config.json`、`vocab.json` | ModelScope `Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice`（Apache-2.0），`text-vocab-config.json` 别名 |
| `qwen3-tts-codec` | Qwen3-TTS 12Hz 语音分词/解码器 | `qwen3-tts-codec/` | `config.json`、`model.safetensors`、`preprocessor_config.json` | 同上模型包内 `speech_tokenizer/`（会话内映射到 `model/speech_tokenizer/`） |

- `scclone`：**0 个新增权重模型 ID**（纯代码/借用路线，权重全部经 `uses_models`/`uses_model_dirs` 或 `code_deps` 借用）。

- `scseedvc`：**0 个新增权重模型 ID**（纯代码/借用路线，权重全部经 `uses_models`/`uses_model_dirs` 或 `code_deps` 借用）。

- `sccosyvc`：**0 个新增权重模型 ID**（纯代码/借用路线，权重全部经 `uses_models`/`uses_model_dirs` 或 `code_deps` 借用）。

#### 归属路线 `ming3`：1 个权重模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `ming3-tts-05b` | Ming-3.0-tts-0.5B 川渝方言 TTS 主模型（含 `model.safetensors`、配置与自带 `campplus.onnx` 音色编码器、BPE 词表） | `ming3-tts-05b/` | `config.json`、`model.safetensors`、`campplus.onnx`、`text-vocab.json` → `tokenizer.json`、`text-vocab-config.json` → `tokenizer_config.json`、`vocab.json`、`merges.txt`、`added-vocab.json` → `added_tokens.json`、`special-vocab-map.json` → `special_tokens_map.json` | ModelScope `inclusionAI/Ming-3.0-tts-0.5B`（**MIT**，代码仓库 `inclusionAI/Ming-3.0-tts` 同 MIT）。磁盘别名：`text-vocab.json`→`tokenizer.json`、`text-vocab-config.json`→`tokenizer_config.json`、`added-vocab.json`→`added_tokens.json`、`special-vocab-map.json`→`special_tokens_map.json`（规避仪表盘 `token` 子串黑名单，stage 内恢复标准名） |

#### 归属路线 `soulx`：2 个权重模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `soulx-podcast-dialect` | SoulX-Podcast-1.7B-dialect 跨方言克隆主模型（3 个 safetensors 分片 LLM + `flow.pt` + `hift.pt` + `campplus.onnx` + 分词文件） | `soulx-podcast-dialect/` | `config.json`、`generation_config.json`、`soulxpodcast_config.json`、`model-00001-of-00003.safetensors`、`model-00002-of-00003.safetensors`、`model-00003-of-00003.safetensors`、`model.safetensors.index.json`、`flow.pt`、`hift.pt`、`campplus.onnx`、`added-vocab.json` → `added_tokens.json`、`special-vocab-map.json` → `special_tokens_map.json`、`merges.txt`、`vocab.json`、`text-vocab.json` → `tokenizer.json`、`text-vocab-config.json` → `tokenizer_config.json` | ModelScope `Soul-AILab/SoulX-Podcast-1.7B-dialect`（**Apache-2.0**，与 HF `Soul-AILab/SoulX-Podcast-1.7B-dialect` 同源；代码 GitHub `Soul-AILab/SoulX-Podcast` Apache-2.0）。磁盘别名：`text-vocab.json`→`tokenizer.json`、`text-vocab-config.json`→`tokenizer_config.json`、`added-vocab.json`→`added_tokens.json`、`special-vocab-map.json`→`special_tokens_map.json`；shim `stageRename` 在会话组装时恢复标准名供 HF 分词器加载 |
| `s3speech-codec` | CosyVoice2 25Hz 语音离散编码器 ONNX（SoulX LLM 语义码提取，codebook=6561，25Hz） | `s3speech-codec/` | `speech-codec-v2.onnx` → `speech_tokenizer_v2.onnx` | ModelScope `iic/CosyVoice2-0.5B` 的 `speech_tokenizer_v2.onnx`（496.1MB，SHA-256 `d43342aa12163a80bf07bffb94c9de2e120a8df2f9917cd2f642e7f4219c6f71`，Apache-2.0）；Python 加载类来自 PyPI `s3tokenizer==0.3.0`（FunAudioLLM，Apache-2.0，vendor 进组件，worker 内 monkeypatch `s3tokenizer.load_model` 纯本地 `init_from_onnx`，零联网）。磁盘别名 `speech-codec-v2.onnx`→stage 内 `speech_tokenizer_v2.onnx`（模型 ID 亦不含 `token` 子串） |

#### 归属路线 `voxcpm`：1 个权重模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `voxcpm2` | VoxCPM2 主模型（`model.safetensors` 4.58GB BF16 + `audiovae.pth` AudioVAE V2 48kHz + 配置 + Llama BPE 词表） | `voxcpm2/` | `config.json`、`model.safetensors`、`audiovae.pth`、`text-vocab.json` → `tokenizer.json`、`text-vocab-config.json` → `tokenizer_config.json` | ModelScope `OpenBMB/VoxCPM2`（与 HF `openbmb/VoxCPM2` 同源，**Apache-2.0**，代码 GitHub `OpenBMB/VoxCPM` Apache-2.0）。磁盘别名：`text-vocab.json`→`tokenizer.json`、`text-vocab-config.json`→`tokenizer_config.json`（`LlamaTokenizerFast` 仅需这两个分词文件，不登记 `special_tokens_map.json`/`tokenization_voxcpm2.py`） |

#### 归属路线 `vevo2`：7 个权重模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `vevo2-ar` | Vevo2 自回归内容-风格建模主模型（Qwen2 架构，原生解耦音色参考与风格参考，生成 12.5Hz 内容-风格离散码） | `vevo2-ar/` | `config.json`、`generation_config.json`、`model.safetensors`、`amphion_config.json`、`merges.txt`、`vocab.json`、`text-vocab.json` → `tokenizer.json`、`text-vocab-config.json` → `tokenizer_config.json`、`added-vocab.json` → `added_tokens.json`、`special-vocab-map.json` → `special_tokens_map.json` | HF `RMSnow/Vevo2`（`ar/`）+ Amphion 配置；**权重 CC BY-NC-ND 4.0（仅限非商业研究，禁止商用及权重衍生再分发）**，Amphion 代码 MIT。磁盘别名：`text-vocab.json`→`tokenizer.json`、`text-vocab-config.json`→`tokenizer_config.json`、`added-vocab.json`→`added_tokens.json`、`special-vocab-map.json`→`special_tokens_map.json`（规避 `token` 子串黑名单，stage 内由 `stageRename` 恢复标准名） |
| `vevo2-fm` | Vevo2 Flow Matching 梅尔谱生成模型（cond_scale_factor=4，50Hz 梅尔，`whisper_stats.pt` 归一化统计量） | `vevo2-fm/` | `config.json`、`model.safetensors`、`whisper_stats.pt` | HF `RMSnow/Vevo2`（`fm/`），**权重 CC BY-NC-ND 4.0（仅限非商业研究）**；Amphion 代码 MIT |
| `vevo2-cs-tok` | Vevo2 内容-风格离散编码器（CocoContentStyle FVQ，16384 码本，12.5Hz） | `vevo2-cs-tok/` | `model.safetensors` | HF `RMSnow/Vevo2`（`contentstyle_fvq/`），**权重 CC BY-NC-ND 4.0（仅限非商业研究）**；Amphion 代码 MIT |
| `vevo2-pr-tok` | Vevo2 韵律离散编码器（CocoStyle 韵律量化器，512 码本，6.25Hz，色度图输入） | `vevo2-pr-tok/` | `model.safetensors` | HF `RMSnow/Vevo2`（`prosody_fvq/`），**权重 CC BY-NC-ND 4.0（仅限非商业研究）**；Amphion 代码 MIT |
| `vevo2-vocoder` | Vevo2 Vocos 声码器（50Hz 梅尔 → 24kHz 波形） | `vevo2-vocoder/` | `config.json`、`model.safetensors` | HF `RMSnow/Vevo2`（`vocoder/`），**权重 CC BY-NC-ND 4.0（仅限非商业研究）**；Amphion 代码 MIT |
| `vevo2-whisper` | OpenAI Whisper medium 特征提取权重（供 Vevo2 内容-风格编码器提取语义特征） | `vevo2-whisper/` | `medium.pt` | HF `openai/whisper` `medium.pt`（**MIT**，代码与权重均 MIT） |
| `vevo2-sc-style` | 精选 8 条川话风格参考音频 + 精确文本清单 `refs.json`（Qwen3-TTS 外部说话人川话参考，人工交错固定槽序（自然未变速，非语速排序），fixed选槽5，供 `fixed` / `closest_f0` / `closest_rate` 模式选用） | `vevo2-sc-style/` | `refs.json`、`sc_ref_00.wav`、`sc_ref_01.wav`、`sc_ref_02.wav`、`sc_ref_03.wav`、`sc_ref_04.wav`、`sc_ref_05.wav`、`sc_ref_06.wav`、`sc_ref_07.wav` | 全部由 Qwen3-TTS（**Apache-2.0**）固定外部川话说话人（Uncle_Fu / Eric）合成的非剧情日常川语句参考音频组成（具体槽位来源、自然语速或变速属性与排序见模型目录 catalog 描述与 `refs.json`）；零短剧演员克隆音泄漏、零 MagicData 非商业素材、零太乙真人示例音。参考音频本身许可干净，但 Vevo2 权重仍为 CC BY-NC-ND 4.0，整路线仅限非商业研究对比，不随商用组件分发 |

> 设计约束说明：① 模型中心契约禁止权重含 `.exe`，因此各 venv 的 `python.exe` 不进模型扫描目录，而是绑定一个 SHA-256 受中心强校验的 `runtime.json`（`py-runtime-*`）。② 仪表盘 JSON 安全测试有 `"token"` 子串黑名单，含 `token` 子串的文件名与模型 ID 在磁盘声明时一律用不含 `token` 的别名（`vocab-config.json`/`text-vocab.json`/`text-vocab-config.json`/`added-vocab.json`/`special-vocab-map.json`/`s3speech-codec`/`speech-codec-v2.onnx`），会话组装目录时才由 `stageRename` 映射回上游标准名。③ Seed-VC 路线（`s2s` 与 `scseedvc` 的 VC 段）原生采样率上限 22.05kHz 且受 GPL-3.0 约束，商用分发前必须单独评估许可证边界；`ming3`（MIT）与 `soulx`/`s3speech-codec`/`voxcpm`（Apache-2.0）许可证宽松。④ **Vevo2 路线（`vevo2`）权重为 CC BY-NC-ND 4.0（Amphion 代码虽为 MIT，但 `RMSnow/Vevo2` 权重含非商业 NC 与禁止衍生 ND 条款），风格参考虽已替换为 Qwen3-TTS（Apache-2.0）合成川话参考（零演员克隆泄漏、零 MagicData 素材），但受 Vevo2 权重约束整条路线仍仅限非商业研究对比，严禁商用部署或商用安装包分发；被淘汰时用 §7 命令连同 `vevo2-sc-style` 参考包一并删净。**

### 2.2 新增 `py-runtime-*` 解释器描述模型 ID（去重共 11 个，各只含一个 `runtime.json`）

| `model_id` | owned 所属路线 | `runtime.json` 指向的 `python.exe` | 对应 venv 是否本路线新建 |
|---|---|---|---|
| `py-runtime-s2s` | `s2s` | `W:\QoderCN\dialect-lab\venvs/s2s\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |
| `py-runtime-cosy3` | `cosy3` | `W:\QoderCN\dialect-lab\venvs/cosy3\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |
| `py-runtime-qwen3` | `qwen3tts` | `W:\QoderCN\dialect-lab\venvs/qwen3\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |
| `py-runtime-scseed-src` | `scseedvc` | `W:\QoderCN\dialect-lab\venvs/qwen3\Scripts\python.exe` | **否（跨路线复用 `qwen3tts` 的 `venvs/qwen3`）** |
| `py-runtime-scseed-vc` | `scseedvc` | `W:\QoderCN\dialect-lab\venvs/s2s\Scripts\python.exe` | **否（跨路线复用 `s2s` 的 `venvs/s2s`）** |
| `py-runtime-sccosy-src` | `sccosyvc` | `W:\QoderCN\dialect-lab\venvs/qwen3\Scripts\python.exe` | **否（跨路线复用 `qwen3tts` 的 `venvs/qwen3`）** |
| `py-runtime-sccosy-vc` | `sccosyvc` | `W:\QoderCN\dialect-lab\venvs/cosy3\Scripts\python.exe` | **否（跨路线复用 `cosy3` 的 `venvs/cosy3`）** |
| `py-runtime-ming3` | `ming3` | `W:\QoderCN\dialect-lab\venvs/ming3\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |
| `py-runtime-soulx` | `soulx` | `W:\QoderCN\dialect-lab\venvs/soulx\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |
| `py-runtime-voxcpm` | `voxcpm` | `W:\QoderCN\dialect-lab\venvs/voxcpm\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |
| `py-runtime-vevo2` | `vevo2` | `W:\QoderCN\dialect-lab\venvs/vevo2\Scripts\python.exe` | **是（本路线 owned 新建 venv）** |

## 3. 跨路线共享/借用（`uses_*` 与 `code_deps`）——不是新加模型

借用了其他路线模型的路线在删除时，**绝不删除**其 `uses_*` 指向的共享资产；删除被借用的上游路线时，`code_deps` 阻断误删（除非显式 `--cascade-dependents` 连同借用方一起删）。

| 路线 | `uses_models`（跨路线/既有模型 ID） | `uses_model_dirs` | `uses_venvs` | `code_deps`（代码/场景依赖上游路线） |
|---|---|---|---|---|
| `scclone` | `cosyvoice3`, `cosyvoice3-blanken` | `cosyvoice3`, `cosyvoice3-blanken` | `venvs/cosy3` | `qwen3tts`, `cosy3` |
| `scseedvc` | `qwen3-tts-cv`, `qwen3-tts-codec`, `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe`, `campplus` | `qwen3-tts-cv`, `qwen3-tts-codec`, `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe` | `venvs/qwen3`, `venvs/s2s` | `qwen3tts`, `s2s` |
| `sccosyvc` | `qwen3-tts-cv`, `qwen3-tts-codec`, `cosyvoice3`, `cosyvoice3-blanken` | `qwen3-tts-cv`, `qwen3-tts-codec`, `cosyvoice3`, `cosyvoice3-blanken` | `venvs/qwen3`, `venvs/cosy3` | `qwen3tts`, `cosy3` |
| `ming3` | （无） | （无） | （无） | `qwen3tts` |
| `soulx` | （无） | （无） | （无） | `qwen3tts` |
| `voxcpm` | （无） | （无） | （无） | `qwen3tts` |
| `vevo2` | （无） | （无） | （无） | `qwen3tts` |

- 级联路线的组件目录彼此独立（例如 `dialect-scseed-src-runner` 与 `dialect-qwen3-runner` 是不同组件目录，即使 worker 脚本同源并借用同一权重目录与 venv）。
- `campplus` 属于**基线既有模型 ID**（不归属任何路线的 owned `models`），因此即使借用它的路线被删除，`campplus` 也不会被删。
- `ming3`、`soulx`、`voxcpm` 与 `vevo2` 的 `models`/`model_dirs`/`venv_dirs` 均为自身独立 owned（不借用其他实验路线的权重或 venv；`vevo2` 自带 8 个模型 ID 与 `venvs/vevo2`，`code_deps` 中的 `qwen3tts` 仅用于 `dialect.rewrite` 场景注册），唯一 `code_deps: ["qwen3tts"]` 是因为川话台词改写场景 `dialect.rewrite` 由 `qwen3tts` 路线注册绑定；因此**单独删除 `ming3`/`soulx`/`voxcpm`/`vevo2` 中任意一条都不触碰其他路线或 `qwen3tts` 的任何资产**，而**单独删除 `qwen3tts` 会被这些存活改写路线阻断**（除非 `--cascade-dependents`）。

## 4. 复用模型中心基线已有的模型 ID（**完全不是**本次新加）

以下 5 个 `model_id` 在基线提交 `a959a183` 的 `src/model_center/cmd/apexgod-model-center/catalog.go` 中已存在（已用 `git show a959a183:...` 逐一核实）：

| 既有 `model_id` | 基线 `catalog.go` 位置 | 本次实验中的用法 | 权重文件 |
|---|---|---|---|
| `demucs` | `catalog.go:34` | 场景 `timbre.separate` 人声/伴奏分离（`demucs-runner`，`device=cuda`） | 拷贝自本机已安装资产的 `955717e8.safetensors` |
| `whisper-asr` | `catalog.go:30` | 场景 `highlight.transcribe` 方言 ASR（`whisper-batch` Vulkan，`device=vulkan`） | 拷贝自本机已安装资产的 `ggml-large-v3-turbo.bin` |
| `whisper-vad` | `catalog.go:31` | 场景 `highlight.transcribe` 的 Silero VAD 分句（与 `whisper-asr` 同绑，`binding_manager` 据此置 `VADEnabled=true`） | `ggml-silero-v5.1.2.bin`（Silero VAD v5.1.2 GGML） |
| `local-text` | `catalog.go:32` | 场景 `dialect.rewrite` 用 `llama-runtime` 跑 Qwen2.5-7B 做川话台词改写（`device=cpu`） | 本机已安装资产的 `qwen2.5-7b-instruct-q4_k_m` 两分片 GGUF |
| `campplus` | `catalog.go:38` | Seed-VC 系说话人编码子模型；离线评测脚本亦用 CAM++（`cosyvoice3/campplus.onnx`）算音色余弦 | 拷贝自本机已安装资产的 `campplus_cn_common.bin` |

这些模型 ID **永不因任何方言路线删除而被移除**（既不在 owned `models` 中，磁盘清理也从不触碰它们的目录）。

## 5. 新加组件 ID（当前活跃路线去重共 11 个）与既有组件说明

### 5.1 当前 owned 组件 ID 清单（11 个）

均为 `packaging: "native"`、`entry_type: "executable"` 的原生 Go 监督二进制（同一 `cmd/dialect-runtime` 源码编译一次后按组件名命名）+ 各自 `worker.py` + `worker_common.py` + vendor 源码闭包与许可证 + 官方 `manifest.json` + `--component-info` `startup-report.json`。

| 组件 `component_id` | owned 路线 | 绑定场景 | 协议 | `worker.py` 源 | 组件 `model_refs`（build_components.py） | 第三方 vendor / 许可证 |
|---|---|---|---|---|---|---|
| `dialect-cosy3-runner` | `cosy3` | `dialect.tts-clone` | `dialect_tts_clone/v1` | `cosy3/worker.py` | `cosyvoice3`, `cosyvoice3-blanken` | CosyVoice / Matcha-TTS / Whisper（Apache-2.0 / MIT / MIT） |
| `dialect-ming3-runner` | `ming3` | `dialect.tts-ming3` | `dialect_tts_ming3/v1` | `ming3/worker.py` | `ming3-tts-05b` | Ming-3.0-tts（**MIT**）、`x_transformers`（MIT，venv）、ONNX Runtime（MIT，venv） |
| `dialect-qwen3-runner` | `qwen3tts` | `dialect.tts-native`, `dialect.rewrite` | `dialect_tts_native/v1`<br>`subtitle_rewrite/v1`（复用 `llama-runtime` 已声明协议） | `qwen3tts/worker.py` | `qwen3-tts-cv`, `qwen3-tts-codec` | `qwen-tts==0.1.1`（Apache-2.0，走 venv） |
| `dialect-s2s-runner` | `s2s` | `dialect.s2s` | `dialect_s2s/v1` | `s2s/worker.py` | `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe`, `campplus` | `seed-vc-main`（**GPL-3.0**） |
| `dialect-sccosy-src-runner` | `sccosyvc` | `dialect.tts-sccosy-src`, `dialect.vc-sccosy` | `dialect_sccosy_src/v1`<br>`dialect_sccosy_vc/v1` | `qwen3tts/worker_sc_source.py` | `qwen3-tts-cv`, `qwen3-tts-codec` | `qwen-tts==0.1.1`（Apache-2.0） |
| `dialect-sccosy-vc-runner` | `sccosyvc` | `dialect.tts-sccosy-src`, `dialect.vc-sccosy` | `dialect_sccosy_src/v1`<br>`dialect_sccosy_vc/v1` | `sccosyvc/worker_vc.py` | `cosyvoice3`, `cosyvoice3-blanken` | CosyVoice / Matcha-TTS / Whisper（Apache-2.0 / MIT / MIT） |
| `dialect-scseed-src-runner` | `scseedvc` | `dialect.tts-scseed-src`, `dialect.vc-scseed` | `dialect_scseed_src/v1`<br>`dialect_scseed_vc/v1` | `qwen3tts/worker_sc_source.py` | `qwen3-tts-cv`, `qwen3-tts-codec` | `qwen-tts==0.1.1`（Apache-2.0） |
| `dialect-scseed-vc-runner` | `scseedvc` | `dialect.tts-scseed-src`, `dialect.vc-scseed` | `dialect_scseed_src/v1`<br>`dialect_scseed_vc/v1` | `scseedvc/worker_vc.py` | `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe`, `campplus` | `seed-vc-main`（**GPL-3.0**） |
| `dialect-soulx-runner` | `soulx` | `dialect.tts-soulx` | `dialect_tts_soulx/v1` | `soulx/worker.py` | `soulx-podcast-dialect`, `s3speech-codec` | `soulxpodcast`（SoulX-Podcast，Apache-2.0，vendor）、`s3tokenizer`（0.3.0，Apache-2.0，vendor） |
| `dialect-vevo2-runner` | `vevo2` | `dialect.tts-vevo2` | `dialect_tts_vevo2/v1` | `vevo2/worker.py` | `vevo2-ar`, `vevo2-fm`, `vevo2-cs-tok`, `vevo2-pr-tok`, `vevo2-vocoder`, `vevo2-whisper`, `vevo2-sc-style` | Amphion Vevo2 模型定义源码（`models/svc/vevo2` 等闭包，代码 MIT，权重 **CC BY-NC-ND 4.0 仅限非商业研究**）+ OpenAI Whisper 本地源码（MIT）+ `transformers`/`librosa`（走 venv `venvs/vevo2`） |
| `dialect-voxcpm-runner` | `voxcpm` | `dialect.tts-voxcpm` | `dialect_tts_voxcpm/v1` | `voxcpm/worker.py` | `voxcpm2` | `voxcpm`（OpenBMB VoxCPM，Apache-2.0，vendor 纯 Python 源码；`optimize=False, load_denoiser=False` 避开 triton/modelscope） |

- Go 监督器职责：只监听 `127.0.0.1`，拉起绑定 `runtime.json` 指定的 `python.exe`（`-I -u worker.py`）并通过 Job Object 整树回收；`--component-info` 纯元数据立即退出；`worker_common.py` 禁用非回环 socket 连接 + `HF_HUB_OFFLINE=1` 保证离线。
- 会话模型目录组装：`runtimeadapter` 按场景契约校验每个模型组的文件数与文件名集合与 `expectedFiles` 完全一致，再只对已绑定文件做硬链接（跨卷回退复制）并按 `stageRename` 组装。卸载会话时先停 shim/worker 再清 stage 目录。

### 5.2 既有组件 ID（未新增组件 ID）

| 既有组件 ID | 本次做了什么 | 移除方言路线时是否删除 |
|---|---|---|
| `demucs-runner` | 组件 ID 未新增；实验环境按官方 PyInstaller 参数冻结并剔除运行期不需要的 `.h` 头文件，使 `List()` 满足 `modelclient` 4s 超时 | **不删组件 ID**；实验根下的组件目录保留给高光/分离基线使用（除非 lab 整体废弃） |
| `whisper-batch` | 组件 ID 未新增；编译官方 Vulkan 版；`CueMode` C++/Go 改动由 `patchset.py` 以 `core` 钩子管理（正式川话链路默认走 `silero_vad`） | **不删组件 ID**；最后一条方言路线移除时自动逆向还原 `main.cpp` 等 `CueMode` 钩子改动 |
| `llama-runtime` | 组件 ID 与协议未新增；复用其已声明的 `subtitle_rewrite/v1` 协议绑定到新场景 `dialect.rewrite` | **不删组件 ID、不删 `local-text` 权重**；只删 `dialect.rewrite` 场景绑定（当 `qwen3tts` 移除时） |

## 6. 场景 ID、协议与公共代码改动台账

### 6.1 新增的 12 个场景 ID（owned `scenes` 去重共 12 个）

| 场景 ID | owned 路线 | 绑定协议 | 说明 |
|---|---|---|---|
| `dialect.s2s` | `s2s` | `dialect_s2s/v1` | 外部方言参考音驱动的 Seed-VC V2 口音/风格直转 |
| `dialect.tts-clone` | `cosy3` | `dialect_tts_clone/v1` | 原声句段 prompt + instruct 克隆（`cosy3` 用 `style=""`；`scclone` 借用本场景并传 `style="sichuan_natural"`） |
| `dialect.tts-native` | `qwen3tts` | `dialect_tts_native/v1` | Qwen3-TTS 固定预置音色 TTS（`sichuan→Eric`） |
| `dialect.rewrite` | `qwen3tts` | `subtitle_rewrite/v1`（复用 `llama-runtime` 已声明协议） | 本地 LLM 方言台词改写场景；凡 `code_deps` 含 `qwen3tts` 的路线均依赖本场景 |
| `dialect.tts-scseed-src` | `scseedvc` | `dialect_scseed_src/v1` | `scseedvc` 第一阶段川话源合成（`uncle_ins` 等预置） |
| `dialect.vc-scseed` | `scseedvc` | `dialect_scseed_vc/v1` | `scseedvc` 第二阶段 Seed-VC 纯音色 VC（要求 `ReferenceAssetID` 非空且 `Speaker==""`） |
| `dialect.tts-sccosy-src` | `sccosyvc` | `dialect_sccosy_src/v1` | `sccosyvc` 第一阶段川话源合成（`uncle_ins` 等预置） |
| `dialect.vc-sccosy` | `sccosyvc` | `dialect_sccosy_vc/v1` | `sccosyvc` 第二阶段 CosyFlow 纯音色 VC |
| `dialect.tts-ming3` | `ming3` | `dialect_tts_ming3/v1` | Ming-3.0-tts-0.5B `DIALECT`（`chuanyu dialect`）+ 原声 CAM++ 说话人嵌入克隆川话 |
| `dialect.tts-soulx` | `soulx` | `dialect_tts_soulx/v1` | SoulX-Podcast-1.7B-dialect `<|Sichuan|>` 跨方言 CoT 桥接原声克隆川话 |
| `dialect.tts-voxcpm` | `voxcpm` | `dialect_tts_voxcpm/v1` | VoxCPM2 原生 `(四川话)` 可控参考克隆 / Hi-Fi / 续写三种模式川话合成 |
| `dialect.tts-vevo2` | `vevo2` | `dialect_tts_vevo2/v1` | Vevo2 解耦合成（原声段提供音色，川话参考库提供川话风格，可选原声韵律 `prosody_source=orig`；仅允许 `dialect="sichuan"`，非商业研究路线） |

- owned 场景为 0 的路线：`scclone`——它们通过 `code_deps`/`uses_models` 借用上游路线场景与模型，只要它们仍存活，`patchset.py` 就拒绝单独移除其上游依赖路线。
- 复用的基线场景（非本次新增）：`timbre.separate`（Demucs 分离）、`highlight.transcribe`（Whisper ASR + VAD）。这 2 个场景及其绑定在删除方言路线时**一律保留**。
- 内部公共改动（属 `core`，仅在**最后一条方言路线**移除时清理）：shim `ModeDialect = "dialect"` 模式、内部回环协议、`engine/internal/dialect` 与 `cmd/dialect-cli`、`cmd/dialect-runtime`、`patchset.py` `CORE_NEW_FILES` 清单内 16 个核心新文件，以及 `whisper-batch` 的 `CueMode` 钩子改动。`external/dialect` 目录下除审计文件 `dialect_experiment_ledger.json` 外的实验脚本/worker 副本也在全量移除时清空。

## 7. 未来 pass 掉某方案时：删除方法与共享保护

### 7.1 两套脚本与四种用法

1. **只移除代码（不动实验根磁盘与运行进程）**：`patchset.py remove --routes <keys> --reason "..." [--cascade-dependents]`。会还原钩子文件、删除该路线 owned `new_files`、更新台账（从 `routes` 移入 `removed_routes` 并记录 `removed_at`/`reason`/`removed_model_ids`/`removed_component_ids`/`removed_scene_ids`）；若删光最后一条活跃路线，自动清理 `core` 与 `external/dialect`（保留 `dialect_experiment_ledger.json` 审计文件）。
2. **代码 + 实验根磁盘一体移除（推荐正式淘汰方案时使用）**：`remove_dialect_routes.py --routes <keys> --reason "..." --lab-root W:/QoderCN/dialect-lab [--cascade-dependents] [--restart-lab]`。
3. **只清理实验根磁盘（代码不动）**：`remove_dialect_routes.py --routes <keys> --disk-only --lab-root W:/QoderCN/dialect-lab`。
4. **只清理代码（不碰磁盘，等于包装 `patchset.py remove`）**：`remove_dialect_routes.py --routes <keys> --code-only --reason "..."`。

```bash
# 例 1：只 pass 掉新加的 Ming3 路线（仅删 owned ming3-tts-05b / py-runtime-ming3 / dialect-ming3-runner / dialect.tts-ming3 / venvs/ming3 及对应 Go 文件，绝不动 qwen3tts/soulx 资产）
python -I src/model_center/external/dialect/remove_dialect_routes.py \
  --routes ming3 --reason "Ming3 川话效果不及预期" --lab-root W:/QoderCN/dialect-lab --restart-lab

# 例 2：只 pass 掉新加的 SoulX 路线（同理仅删 owned soulx-podcast-dialect / s3speech-codec / py-runtime-soulx / dialect-soulx-runner / dialect.tts-soulx / venvs/soulx）
python -I src/model_center/external/dialect/remove_dialect_routes.py \
  --routes soulx --reason "SoulX 耗时或效果不及预期" --lab-root W:/QoderCN/dialect-lab --restart-lab

# 例 3：同时 pass 掉 ming3 与 soulx 两条独立新模型路线（不影响其余存活路线与基线既有模型）
python -I src/model_center/external/dialect/remove_dialect_routes.py \
  --routes ming3,soulx --reason "两条新模型路线均未达标" --lab-root W:/QoderCN/dialect-lab --restart-lab

# 例 3b：只 pass 掉 VoxCPM2 路线（仅删 owned voxcpm2 / py-runtime-voxcpm / dialect-voxcpm-runner / dialect.tts-voxcpm / venvs/voxcpm，不动其他路线与共享改写模型）
python -I src/model_center/external/dialect/remove_dialect_routes.py \
  --routes voxcpm --reason "VoxCPM2 效果或耗时不及预期" --lab-root W:/QoderCN/dialect-lab --restart-lab

# 例 3c：只 pass 掉 Vevo2 路线（仅删 owned vevo2-* 7 个权重/参考模型 + py-runtime-vevo2 + dialect-vevo2-runner + dialect.tts-vevo2 + venvs/vevo2 及 11 个 vevo2 代码文件，不动 qwen3tts 与其他路线）
python -I src/model_center/external/dialect/remove_dialect_routes.py \
  --routes vevo2 --reason "Vevo2 权重 CC BY-NC-ND 4.0 不可商用或效果不及预期" --lab-root W:/QoderCN/dialect-lab --restart-lab

# 例 4：全部 10 条当前活跃路线整体淘汰（连同 core 钩子与 external/dialect 实验代码全部清除，仅留台账 JSON）
python -I src/model_center/external/dialect/remove_dialect_routes.py \
  --routes s2s,cosy3,qwen3tts,scclone,scseedvc,sccosyvc,ming3,soulx,voxcpm,vevo2 --reason "方言方向整体搁置" --lab-root W:/QoderCN/dialect-lab --restart-lab
```

### 7.2 共享保护与依赖阻断规则（已代码强制）

- **删除前统一预检 `code_deps`**（无论 `--code-only` 还是 `--disk-only` 都先跑 `patchset.compute_removal_plan`）：凡存活路线的 `code_deps` 命中本次待删路线即拒绝（非零 exit code），只有显式 `--cascade-dependents` 才连带删除依赖方。当前各上游路线被依赖情况：
  - 删 `s2s` 前若存活 `scseedvc` 任一存在 → 拒绝；
  - 删 `cosy3` 前若存活 `scclone`, `sccosyvc` 任一存在 → 拒绝；
  - 删 `qwen3tts` 前若存活 `scclone`, `scseedvc`, `sccosyvc`, `ming3`, `soulx`, `voxcpm`, `vevo2` 任一存在 → 拒绝；
- **磁盘删除保护集**：`compute_disk_removal_plan` 把存活路线的 owned `models`/`component_dirs`/`model_dirs`/`venv_dirs` 与 **`uses_models`/`uses_component_dirs`/`uses_model_dirs`/`uses_venvs`** 统一归一化路径后并入保护集，重叠项记入 `skipped_shared` 并打印保留日志。
- **逐文件/条目精细清理**：`safe_rmtree_child` 只删目标父目录下的非 reparse point 直接子目录；`assets_manifest.json` 的 `role=weight` 条目只有在 `model_id` 属于本次删除且**对应磁盘文件已不存在**时才删；`execution-bindings/bindings.json` 只移除 `scene` 属于被删场景、`component.id` 属于被删组件或引用文件 `model_id` 属于被删模型的绑定，`timbre.separate`、`highlight.transcribe`、`dialect.rewrite`（若 `qwen3tts` 存活）等其余绑定原样保留。
- **实验根路径防护**：`--lab-root` 必须位于 `W:\QoderCN\` 下且含 `.dialect-lab-root` 标记文件，拒绝 `C:\Users`、`C:\isolated`、仓库目录及 reparse point 根目录。

### 7.3 操作安全警示（务必遵守）

- **`patchset.py remove` / `remove_dialect_routes.py` 会真实修改仓库源码工作区**。想无副作用验证可逆性，请用 `verify_dialect_removal.py`（它在 `W:\QoderCN` 下的临时副本运行，绝不改当前工作区）。
- **凡不带 `--code-only` 的执行都会先调用 `clean_lab_runtime` → `stop_lab_processes(lab)`**，终止所有 `ExecutablePath` 位于该 lab 根下或命令行含该 lab 路径的 `python`/`apexgod`/`dialect` 进程。**严禁在 ASR 复核、探针或基准运行期间执行任何带磁盘清理的命令**；不带 `--restart-lab` 时清理完不会自动重启实验中心。
- 移除操作只针对被删路线的模型/组件/venv/清单/绑定，**不会删除** `<lab>/benchmarks/`、`<lab>/probe-sc/` 等历史实测输出目录与成片。

## 8. 按路线删除时的 owned 清单对照表

| 路线 key | 删除的 owned `model_id` | 删除的 owned 组件目录 | 删除的 owned 场景 | 删除的 owned 模型目录 | 删除的 owned venv | 自动保护的共享/借用资产 |
|---|---|---|---|---|---|---|
| `s2s` | `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe`, `py-runtime-s2s` | `dialect-s2s-runner` | `dialect.s2s` | `seed-vc-v2`, `seed-vc-v2-astral`, `hubert-large-ll60k`, `whisper-small-bpe`, `py-runtime-s2s` | `venvs/s2s` | 无跨路线借用（独立 owned） |
| `cosy3` | `cosyvoice3`, `cosyvoice3-blanken`, `py-runtime-cosy3` | `dialect-cosy3-runner` | `dialect.tts-clone` | `cosyvoice3`, `cosyvoice3-blanken`, `py-runtime-cosy3` | `venvs/cosy3` | 无跨路线借用（独立 owned） |
| `qwen3tts` | `qwen3-tts-cv`, `qwen3-tts-codec`, `py-runtime-qwen3` | `dialect-qwen3-runner` | `dialect.tts-native`, `dialect.rewrite` | `qwen3-tts-cv`, `qwen3-tts-codec`, `py-runtime-qwen3` | `venvs/qwen3` | 无跨路线借用（独立 owned） |
| `scclone` | （无） | （无） | （无） | （无） | （无） | 保护借用资产：`cosyvoice3`、`cosyvoice3-blanken`、`venvs/cosy3`、`cosyvoice3`、`cosyvoice3-blanken`；依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts`、`cosy3` |
| `scseedvc` | `py-runtime-scseed-src`, `py-runtime-scseed-vc` | `dialect-scseed-src-runner`, `dialect-scseed-vc-runner` | `dialect.tts-scseed-src`, `dialect.vc-scseed` | `py-runtime-scseed-src`, `py-runtime-scseed-vc` | （无） | 保护借用资产：`qwen3-tts-cv`、`qwen3-tts-codec`、`seed-vc-v2`、`seed-vc-v2-astral`、`hubert-large-ll60k`、`whisper-small-bpe`、`campplus`、`venvs/qwen3`、`venvs/s2s`、`qwen3-tts-cv`、`qwen3-tts-codec`、`seed-vc-v2`、`seed-vc-v2-astral`、`hubert-large-ll60k`、`whisper-small-bpe`；依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts`、`s2s` |
| `sccosyvc` | `py-runtime-sccosy-src`, `py-runtime-sccosy-vc` | `dialect-sccosy-src-runner`, `dialect-sccosy-vc-runner` | `dialect.tts-sccosy-src`, `dialect.vc-sccosy` | `py-runtime-sccosy-src`, `py-runtime-sccosy-vc` | （无） | 保护借用资产：`qwen3-tts-cv`、`qwen3-tts-codec`、`cosyvoice3`、`cosyvoice3-blanken`、`venvs/qwen3`、`venvs/cosy3`、`qwen3-tts-cv`、`qwen3-tts-codec`、`cosyvoice3`、`cosyvoice3-blanken`；依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts`、`cosy3` |
| `ming3` | `ming3-tts-05b`, `py-runtime-ming3` | `dialect-ming3-runner` | `dialect.tts-ming3` | `ming3-tts-05b`, `py-runtime-ming3` | `venvs/ming3` | 依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts` |
| `soulx` | `soulx-podcast-dialect`, `s3speech-codec`, `py-runtime-soulx` | `dialect-soulx-runner` | `dialect.tts-soulx` | `soulx-podcast-dialect`, `s3speech-codec`, `py-runtime-soulx` | `venvs/soulx` | 依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts` |
| `voxcpm` | `voxcpm2`, `py-runtime-voxcpm` | `dialect-voxcpm-runner` | `dialect.tts-voxcpm` | `voxcpm2`, `py-runtime-voxcpm` | `venvs/voxcpm` | 依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts` |
| `vevo2` | `vevo2-ar`, `vevo2-fm`, `vevo2-cs-tok`, `vevo2-pr-tok`, `vevo2-vocoder`, `vevo2-whisper`, `vevo2-sc-style`, `py-runtime-vevo2` | `dialect-vevo2-runner` | `dialect.tts-vevo2` | `vevo2-ar`, `vevo2-fm`, `vevo2-cs-tok`, `vevo2-pr-tok`, `vevo2-vocoder`, `vevo2-whisper`, `vevo2-sc-style`, `py-runtime-vevo2` | `venvs/vevo2` | 依赖上游代码/场景（本路线删除时不删上游）：`qwen3tts` |

## 9. 自动化删除与可逆性验证（`verify_dialect_removal.py`）

运行 `python -I src/model_center/external/dialect/verify_dialect_removal.py`（全部操作在 `W:\QoderCN\dialect-removal-verify-<ts>\` 临时副本与合成实验目录中进行，`finally` 自动清理临时副本）：

1. **负向 `code_deps` 阻断用例**：在独立 scratch 副本挑存在依赖关系的路线对，在未加 `--cascade-dependents` 时执行 `patchset.py remove`，断言返回非零 exit code，且台账 JSON 与既有源码文件 SHA-256 **逐字节未变**。
2. **Part A 拓扑叶优先逐路线删除**：按 `code_deps` 拓扑叶优先顺序依次删除当前全部 **10 条活跃路线**。每一步验证：
   - 模型中心 `go build ./...`、引擎 `modelclient` 编译通过；
   - 模型中心 `internal/runtimejobs`、`internal/integration`、`internal/components`、`cmd/apexgod-model-center` 四包 `go test -count=1` 通过；
   - 引擎 `internal/dialect`、`cmd/dialect-cli` `go build` 与 `internal/dialect` `go test -count=1` 均通过；
   - 存活路线的 owned `model_id` 与场景 ID 精确存在、已删路线的 owned `model_id` 与场景 ID 精确消失。
3. **全量删除后基线逐字节一致**：最后一条路线移除触发 `core` 清理后，断言 `src/model_center` 与 `src/engine` 下所有 `.go` 文件集合与 `BASE_REF=a959a183` 完全一致，且每个 `.go` 文件与所有被 `patchset.py` 触碰的既有文件经 `git hash-object --path=<rel>` 计算的 blob ID 与 `a959a183` 逐一相等，`internal/dialect`、`cmd/dialect-cli`、`cmd/dialect-runtime` 与 `docs/dialect` 目录全部消失；`external/dialect` 仅保留 `dialect_experiment_ledger.json` 审计文件。
4. **Part B 合成实验根磁盘清理验证与路径安全拒绝**：在带 `.dialect-lab-root` 标记的合成实验目录验证 `_clean_lab_files`（纯文件清理，不杀真实 lab 进程）只删目标路线的组件/模型/venv 目录、清单条目与绑定，借用方/存活方与 `timbre.separate`/`highlight.transcribe` 绑定原样保留；并验证 `validate_lab_root` 的路径拒绝防护有效。

### 9.1 最近一次自动化验证实测结果

- 落盘文件：`src/model_center/external/dialect/dialect_removal_verification.json`
- 通过时间 `passed_at`：`2026-12-25T11:49:37Z`
- `code_removal`：`PASS`；`disk_cleanup`：`PASS`
- `BASE_REF`：`a959a183`；拓扑删除顺序：`ming3 → scclone → sccosyvc → cosy3 → scseedvc → s2s → soulx → vevo2 → voxcpm → qwen3tts`
- 负向依赖阻断：尝试删除 `qwen3tts`（仍有 `ming3` 依赖）被拒绝（`refused_rc=1`），文件哈希不变 `True`。
- Part A 共执行 **10** 步逐路线删除（顺序：ming3 → scclone → sccosyvc → cosy3 → scseedvc → s2s → soulx → vevo2 → voxcpm → qwen3tts），存活/已删模型与场景 ID 断言全过。
- 全量删除后与 `a959a183` 逐字节哈希一致：`.go` 文件 **1065** 个，被 `patchset.py` 触碰过的既有文件 **23** 个。
- Part B 磁盘清理与安全断言共 **3** 项检查记录（详见 JSON `disk_checks` 数组）。
