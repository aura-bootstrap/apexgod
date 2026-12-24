# 短剧对白方言转化方案调研、模型中心架构实施与对比方法

> 分支：`feature/dialect-conversion`（从 `r4` 最新提交 `a959a183` 建立）  
> 新增模型/组件/场景台账与一键删除手册：见同目录 [`MODELS_LEDGER.md`](./MODELS_LEDGER.md)  
> 本文所有模型推理均通过模型中心场景绑定、shim 回环隔离与受控组件执行；不使用外部云 TTS API，不在引擎进程内加载模型，也不绕过模型中心直接跑推理脚本。

---

## 1. 问题拆解：短剧「对白方言转化」到底改什么？

做短剧方言配音时，需求其实分成三个不同维度，不同方案就是在这些维度上取舍：

1. **语言/词汇层（说什么字）**：普通话「你在干什么？」→ 四川话「你在搞啥子？」→ 粤语「你做紧乜嘢？」。
   - 只改发音不改字词，本地人一听仍会觉得是「普通话台词套方言腔」（粤语尤其明显，「干什么」粤语口语不会说这几个字，而是「做乜嘢」）。
2. **口音/韵律层（怎么发音）**：川音、粤腔、东北腔、京腔，以及语调、情绪风格。
3. **声纹/角色一致性层（像谁在说话）**：
   - **保留原演员音色**：用原演员的声纹做克隆/迁移。短剧多角色、男女声混合时至关重要。
   - **换成固定方言音色**：直接用模型自带的方言主播音色。口音地道稳定，但所有台词可能变成同一个男声（如 Qwen3-TTS 开源 CustomVoice 的两个方言音色 `Eric`、`Dylan` 都是男声），遇到女声角色或多人同场对话会有角色串声风险。

此外，短剧出片还有两个硬工程约束：
- **音画同步与封装安全**：背景音乐/音效不应被抹掉；成片时长须与母带容器时长一致（本仓库 `timbre` 红线为混音与基准差 `< 0.1s`）；视频流最好 `-c:v copy` 零重编码、避免损伤画质与 NVENC 显存占用。
- **显存与吞吐**：本机为 RTX 4060 Ti 16GB（且桌面常驻约占 5GB），既要跑得动，又要避免多模型同时驻留把显存打满。

---

## 2. 技术路线全景与选型（三类机制互补方案，**全部实施**）

按「信息转换机制」可把本地方案分为三大类。调研中我们**只把能在本地离线权重、16GB 显存、Windows x64 模型中心架构下完整落地的路线列为实施路线**；**这三类路线全部做了代码实施与真实模型中心接入**。闭源云 API 与超大端到端语音模型在 §2.4 作为「未纳入本地实施的外部边界」单独说明，不冒充已实施路线。

### 2.1 路线一（方案一 `s2s`）：语音到语音直接口音与风格迁移（S2S Accent/Style VC）

- **核心模型**：**Seed-VC V2**（`hubert-bsqvae-small` 分支，`convert_style=True`）。
  - 官方定位即 *Voice & Accent Conversion*：`convert_style=true` 时用 AR 模型对源语音内容 token 与目标参考语音共同条件化，迁移参考音频的**口音、发音习惯与情绪风格**，CFM 扩散 + BigVGAN 生成波形。
  - 对比：Seed-VC v1（本仓库 `timbre.convert` 现有权重）只做 *timbre*（音色）转换，不改口音；因此方案一必须用 V2 并开启 `convert_style`，不能拿现有 v1 凑数。
- **链路**：模型中心 `timbre.separate`（Demucs 分离人声/BGM）→ `highlight.transcribe`（仅取对白时间段定位，用于按段对齐防串词；**不依赖其文本**）→ 模型中心新场景 `dialect.s2s`（`dialect-s2s-runner` 组件）→ 槽位时长对齐 → 与原 BGM 混音 → `-c:v copy` 封装。
- **优点**：不改字词、保留原句韵律骨架与情绪节奏；参考方言越地道口音越像；参数规模小（CFM 67M + AR 90M + HuBERT/声码器等配套）。
- **局限与风险**：
  - 文本字面不变 → 词汇仍是普通话书面词（如「干什么」不会自动变成「做乜嘢」），粤语类词汇差异大方言听感会打折扣；
  - 口音迁移强度受参考音频与 CFG 参数影响，`similarity_cfg_rate` 高时也会把参考说话人的音色带进来（可能不像原演员）。

### 2.2 路线二（方案二 `cosy3`）：ASR 保留台词 + 方言指令克隆配音（Instruct Cloning TTS）

- **核心模型**：**Fun-CosyVoice3-0.5B-2512**（阿里 FunAudioLLM，0.5B，Apache-2.0）。
  - 官方支持 **9 种语言 + 18 种以上中文方言/口音**（`cosyvoice/utils/common.py` `instruct_list` 明确列出：广东话、东北话、四川话、上海话、天津话、山东话、河南话、陕西话、山西话、湖南话、湖北话、闽南话等），官方推理示例 `example.py` 直接使用 `inference_instruct2(..., "You are a helpful assistant. 请用广东话表达。<|endofprompt|>", prompt_wav)`。
  - `inference_instruct2` **不需要参考音频文本**（内部走 `frontend_zero_shot` 提取声纹/韵律 prompt 特征后删除 `llm_prompt_speech_token`），正好适合用原演员自己的声音切片做克隆 prompt。
- **链路**：模型中心 `timbre.separate` → `highlight.transcribe`（**整句模式 `cue_mode`** 获得准确台词文本与句段起止）→ 以每句前后扩展的干净人声窗口（2–12s）作声纹 prompt，原 ASR 文本 + 服务端固定方言指令 → 模型中心新场景 `dialect.tts-clone`（`dialect-cosy3-runner` 组件，`instruct2`、FP16）→ 槽位时长对齐 → 混原 BGM 封装。
- **优点**：**保留原演员音色与角色区分度**；字面台词保持原意不跑偏；支持方言种类多（粤语、四川话、东北话、上海话、天津话等 18+）；0.5B 模型权重小、加载快。
- **局限与风险**：字面文本仍是普通话词汇（同方案一），粤语深度本地化不如先改写文本；长句扩速对齐过度会有赶话感（本实施限制只在超出槽位 1.2 倍且未触下一句起点时才加速，变速比封顶 2.5）。

### 2.3 路线三（方案三 `qwen3tts`）：ASR + LLM 方言文本本地化 + 原生方言音色 TTS（深度本地化配音）

- **文本改写模型**：复用模型中心既有 `llama-runtime` 组件与 `local-text` 模型（实验绑定 **Qwen2.5-7B-Instruct Q4_K_M GGUF**，官方锁定的 `b12182` `avx2` 构建在 CPU 上运行）。
  - 新增独立场景 **`dialect.rewrite`**（绑定组件已声明的 `subtitle_rewrite/v1` 协议，**不修改 llama 组件 manifest**）。
  - 为什么不复用 `subtitle.rewrite`：字幕微改场景定位是「校对」，系统提示词明确「不得翻译、增删信息」，且结果校验 `rewriteFactsPreserved` 强制中文否定词多重集完全一致——粤语「没有→冇」、四川话「没有→莫得」会被直接判为篡改事实而拒绝。`dialect.rewrite` 用独立的方言专家提示词 + 每方言固定词典与 few-shot 示例 + GBNF 语法锁定输出 JSON 结构（ID、条数、顺序严格一致），结果校验只查结构与单行非空，让词汇和句法真正能方言化，同时提示词要求保留数字、否定含义、专有名词与剧情事实，字数一般不超过原句约 1.25 倍（配音时长约束）。few-shot 示例全部选用与短剧冲突无关的中性日常句（买菜、天气、做饭等）并硬性禁止「串句/借用示例词语」——早期曾把短剧常见句做示例，导致示例句意串入相邻短句，已在正式基准前修正。`Temperature=0` 保证可复现。
- **语音合成模型**：**Qwen3-TTS-12Hz-1.7B-CustomVoice**（阿里 Qwen，2026-01 开源，Apache-2.0）。
  - 支持 10 种主要语言与多种方言音色，`generate_custom_voice(text, speaker, language, instruct)` 支持自然语言指令控制语气情绪。
  - 内置 9 个官方音色中两个原生方言音色：`Eric`（Chengdu male / **Sichuan Dialect**）与 `Dylan`（youthful Beijing male / **Beijing Dialect**）。
  - 方案三服务端白名单绑定 `sichuan → Eric`、`beijing → Dylan`（`Speaker` 字段只允许空或与方言匹配的原生音色，防止错配）。
- **链路**：`timbre.separate` → `highlight.transcribe`（`cue_mode`）→ `dialect.rewrite`（分块 ≤40 句/次，复用中心常驻 llama 会话）→ `dialect.tts-native`（`dialect-qwen3-runner` 组件，`bf16` + `sdpa`）→ 槽位时长对齐 → 混原 BGM 封装。
- **优点**：**台词词汇、俗语、语序都真正变成方言**（「干什么」→「搞啥子」/「做乜嘢」），方言地道感最强；发音是原生方言音色，无「普通话硬套腔」；LLM 跑 CPU 时不占 GPU 显存。
- **局限与风险**：
  - **音色是内置固定男声**（Eric/Dylan 均男声），女声演员会变成男声，多角色混用同一方言时全变成同一个人说话；
  - 链路多一级 LLM 推理与二次文本加工（多一道文本语义偏离风险，需对比原句与改写句核验事实保留）；
  - 7B Q4_K_M 在 CPU 上推理改写需要一定时间（本报告实测分项耗时）；开源 CustomVoice 方言音色目前只有四川话与北京话两种（北京话以外的东北话/上海话等不能走原生音色白名单）。

### 2.4 候选引擎/外部方案对比与为什么不单列为第 4 条本地路线

| 候选 | 开放权重/许可 | 方言能力 | 克隆/控制方式 | 参数/标称显存 | 处理结论 |
|---|---|---|---|---|---|
| **Seed-VC V2** | 开放权重（HF `Plachta/Seed-VC`） | 参考语音驱动的口音/情绪风格迁移（语言无关参考） | 参考音频 `convert_style=true`，`intelligibility_cfg_rate` / `similarity_cfg_rate` 可调 | CFM 67M + AR 90M + 编码器/声码器 | **选为路线一核心** |
| Seed-VC v1（现有 `timbre.convert`） | 开放权重（已在中心） | 仅音色转换（`f0_condition=false` 分支不改口音） | 参考音频换声 | 98M CFM + Whisper small | 只做音色，不足以做方言口音转化，**不作独立方言方案** |
| **Fun-CosyVoice3-0.5B-2512** | 开放权重，Apache-2.0 | **18+ 中文方言**（官方 `instruct_list` 明确列出） | `instruct2` 方言指令 + 零样本克隆（无需 prompt 文本） | 0.5B；FP16 实测 torch 分配约 4.3GB | **选为路线二核心** |
| **Qwen3-TTS 1.7B CustomVoice** | 开放权重，Apache-2.0 | 内置 `Dylan` 北京话、`Eric` 四川话原生方言音色 + instruct | 内置音色 + 自然语言指令；另有 Base 克隆模型（Base 无 instruct 列） | 1.7B bf16；权重 3.83GB + codec 0.68GB | **选为路线三声学模型**（原生方言音色代表） |
| Qwen3-TTS 0.6B CustomVoice / 1.7B VoiceDesign / Base | 开放权重，Apache-2.0 | 0.6B CustomVoice 文档未标 instruction 列（仅 9 音色选择）；VoiceDesign 用语言描述造音色（标称中文普通话/英文为主）；Base 主打 3 秒克隆 | 音色选择 / 音色设计 / 声纹克隆 | 0.6B / 1.7B | 属 Qwen3-TTS 同族变体；VoiceDesign 更适合「设计新角色声」，非方言口音主力；Base 可替代路线二克隆引擎，机制与路线二相同（ASR→TTS 克隆），故不另立路线 |
| VoxCPM2（2B）/ VoxCPM1.5 | 开放权重，Apache-2.0 | 宣称 9 种中文方言（川、粤、吴、东北、河南、陕西、山东、天津、闽南） | 可控克隆（参考音频 + 文本前 `(style)` 控制） | 官方表：VoxCPM2 ~8GB、1.5 ~6GB、0.5B ~5GB | 同属「ASR 后 TTS 可控克隆/配音」机制；可控性稳定性官方自述会有波动需多次重试。作为路线二同类备选引擎，不单列为第 4 条机制路线 |
| IndexTTS2 / GPT-SoVITS / Fish Speech | 开放权重（部分非纯商用许可，需逐项核对） | 主打音色克隆/情绪控制，方言多靠社区微调或特定语种分支（GPT-SoVITS 有粤语社区版） | 参考音频克隆 ± 微调 | 1.5B 或 SoVITS 组合 | 原生多方言覆盖不如 CosyVoice3 官方指令表完整；属 TTS 配音机制同类备选 |
| **云端 API**：阿里云 CosyVoice v3.5 / qwen-audio-tts 方言复刻、火山 Seed-TTS 3.0 等 | **闭源权重、云端 API 按量计费**（部分明确不支持商用克隆限制需看条款） | 云端标称支持十几种中文方言（如 CosyVoice 云标称 21+ 方言、豆包 Seed-TTS 3.0 新闻标称 17 方言） | 云端声音复刻 / 系统音色 | 服务端推理（本地 0 模型显存，但占外网带宽与费用） | **不纳入本地模型中心实施**：违背本仓库本地模型中心离线权重、资产绑定与无外传架构；仅在调研中作为行业效果参照记录 |
| 超大端到端 Speech-LLM（Step-Audio 130B、Qwen-Omni 大档、GLM-4-Voice 等） | 部分开放或云端 | 部分支持方言对话，但**可控「保台词/保音色/保时长配音」输出约束弱** | 端到端对话生成，难以精确逐句按时间码配音 | 130B 远超 16GB 显存；部分端到端模型需 vLLM 等重服务栈 | 不适合「给既有短剧成片精确替换台词配音」场景，**不纳入实施** |

---

## 3. 遵循现有模型中心架构的实施设计

### 3.1 严格遵守的中心原则

1. **场景（scene）与绑定（binding）驱动**：引擎通过 `modelclient` 读取中心能力、冻结 `ExecutionBindingRef` + `ExecutionComponentRef`、开启 `OpenRuntimeSession`（非密任务路由 scope），所有权重与参考音频均经中心资产接口上传或按清单绑定文件路径解析。
2. **组件证据链完整**：新组件均有受控 `manifest.json`（官方 `cmd/build -mode manifest` 生成，逐文件大小与 SHA-256）、真实执行 `--component-info` 生成的 `startup-report.json`（如实写 `clean_environment: "not_verified"`、`inference: "not_tested"`），并在中心通过 `verify-component` 得到 `Integrity=matched`、`FilesState=complete` 后才绑定与执行。
3. **权重与组件分离**：模型权重在 `assets_manifest.json` 中以 `role=weight` 条目注册在 `<root>/models` 下；`.exe` 不充当模型权重；组件与权重各自哈希与身份校验。Python 解释器用 `runtime.json`（路径 + SHA-256）绑定并在中心执行前校验哈希。
4. **离线、无外传、无任意参数注入**：
   - 中心 → shim 只走本机回环 HTTP；shim → 监督器/模型进程也只走 `127.0.0.1`。
   - Python worker 设置 `HF_HUB_OFFLINE=1` 等离线变量并安装 **非回环 socket 连接拦截器**（除 `127.0.0.1` 外禁止 connect/sendto）。
   - shim 只从类型化字段构造**固定 CLI 模板**（包括 ASR `CueMode` 只切换 `-ml 1` 与 `-ml 60` 两个受控模板之一，其余参数逐字固定），不接收自由参数数组。
   - 方言指令（`请用XX话表达`）与情绪指令均来自服务端/worker **固定白名单映射**，客户端传入的 `dialect`/`style` 只接受枚举值，杜绝 `<|...|>` 特殊 token 注入。
   - 模型内生成的 `mp3` 预览编码被纯内存 PCM 容器替代，避免 `pydub` 在 PATH 被剥离后尝试拉起未绑定 `ffmpeg` 子进程。

### 3.2 复用与新增的边界

- **直接复用（不新增模型 ID）**：
  - `timbre.separate`（Demucs）：分离人声与 BGM，保留背景伴奏；
  - `highlight.transcribe`（Whisper `whisper-batch`）：句段定位与转写；
  - `llama-runtime` + `local-text`：方言台词文本改写算力；
  - 中心常驻会话管理思想：`dialectRuntime`（GPU 语音模型常驻会话，按模型/设备/绑定文件哈希缓存 identity，5 分钟空闲自动卸载、引用计数防误拆、失败回收、执行前锁独占重负载槽并卸载 llama 防止抢显存）；`dialect.rewrite` 直接挂在既有 `llamaRuntime` 引用计数会话池上（与 `highlight.score`/`subtitle.rewrite` 同模型时共享同一个 llama-server）。
- **引擎侧共享前处理但按段精确还原**：
  三条路线产出的都是**与源人声轨精确等长的 44.1kHz 立体声 PCM16 人声轨**（44 字节标准头、无多余 RIFF chunk，满足中心 `timbreWAV` 严格校验与 ±0.1s 时长校验）。引擎把这条新人声轨与 Demucs 的 `accompaniment.wav`（原 BGM）用 `amix` 等比混合，再按母带容器时长 `atrim` 钉长、`aac` 编码、视频流 `-c:v copy` 封装回 MP4。

### 3.3 为什么给模型中心 ASR 增加受控 `CueMode`（重要根因记录）

实测中发现：既有 `highlight.transcribe` 批式作业固定参数是 `-ml 1 -sow`（`max_len=1`、`split_on_word=true`），这是为高光词级时间轴对齐设计的。在 `max_len=1` 下 whisper.cpp 的上下文 prompt 携带也被截断，10 秒短剧对白只输出了 11 个零散汉字（如「关琴不要老」「二」），既产生明显识别幻觉又耗时约 40s（CPU large-v3-turbo）。

处理方式：在不改变任何既有行为的前提下（`CueMode=false` 时参数与代码路径逐字不变，官方 `batch_test.cpp` 原断言全过），给 `TranscribeInput`/`JobOptions` 增加 `cue_mode` 开关并仅在 `whisper-batch` 非流式非 VAD 场景开放：
- `CueMode=true`：固定模板 `-ml 60 -sow`（C++ 内 `max_len=60`、`split_on_word=false`），按 whisper 句段输出完整句段文本与句段起止；仍走 `highlight.transcribe` 场景、`whisper-batch` 组件与既有严格 JSON/时间戳校验链。
  - 实测根因修复：汉字在 BPE 词表中常拆成 3 个单字节 token，`max_len=60` 按长度切段时可能在多字节 UTF-8 中间切开，直接拼段会产生半个汉字的非法 UTF-8，导致 JSON 序列化抛异常报 `batch_failed`；C++ `CueMode` 分支因此复用 `stream/main.cpp` 既有的 `utf8_status` 先把字节流装配成完整 UTF-8 字符组再按段归集，并做段间时间戳单调夹紧（非法字节组按既有规则丢弃重同步），并在 `catch` 链补充 `std::exception::what()` 诊断输出。修复后 24s 真实音频稳定返回 12 段干净完整中文句段（无 CueMode 的 `-ml 1 -sow` 路径逐字未动）。
- 代码改动全部纳入 `patchset.py` 的 `core` 可逆补丁，并在 `batch_test.cpp` 增加两种模板的单元断言（官方 `build.ps1` 的 CTest 门禁已跑通）。

### 3.4 架构图（Mermaid 核心版）

```mermaid
flowchart LR
    A["短剧视频"] --> E["引擎 dialect 流水线"]
    E -->|"Upload + Submit (会话 scope)"| C["模型中心 apexgod-model-center"]
    C -->|"回环 HTTP 绑定快照"| S["apexgod-shim (dialect 模式)"]
    C -->|"timbre.separate"| D["demucs-runner"]
    C -->|"highlight.transcribe (cue_mode)"| W["whisper-batch"]
    C -->|"dialect.rewrite"| L["llama-runtime"]
    C -->|"dialect.s2s / tts-clone / tts-native"| S
    S --> R1["dialect-s2s-runner (Seed-VC V2)"]
    S --> R2["dialect-cosy3-runner (CosyVoice3)"]
    S --> R3["dialect-qwen3-runner (Qwen3-TTS)"]
    E --> M["ffmpeg 混原 BGM + -c:v copy 封装"]
```

---

## 4. 效果与耗时/显存评估方法

### 4.1 测试素材与方言

- 使用本机真实短剧素材（非合成假片）：
  - 《重生刚分家，带龙凤胎深山暴富》高光片段（竖屏 1012×1812，约 10.03s）；
  - 另一部真实视频片段（`yuye-改嫁屠夫后我把日子过红火了#改嫁屠夫后我把日子过红火了_xWT111.mp4` 前 24.0s，竖屏 720×1280）——经实测 ASR 确认为**关于该剧的单人口播旁白**（非多人剧情对白，语速较快、合并后约 6 个长句段），用于检验长段吞吐、男声旁白声纹克隆一致性与 LLM 长句改写；其精确源文件、时长与 SHA-256 已记录在报告中。
- 主对比方言：**四川话**（三条路线原生都支持，可做严格同素材同参数横向对比）。
- 正式实测矩阵（全部经模型中心执行）共 **9 组 ×（冷 + 暖）= 18 次完整跑片**：
  - 主横向对比（切片 B，24.0s，四川话）：`s2s` / `cosy3` / `qwen3tts` 各冷、暖 1 次（6 次）；
  - 跨素材复核（切片 A，10.03s，四川话）：三条路线各冷、暖 1 次（6 次）；
  - 方言广度展示（切片 B）：粤语跑 `s2s`（粤语参考音）与 `cosy3`（`请用广东话表达`）、北京话跑 `qwen3tts`（`Dylan` 原生京味音色）各冷、暖 1 次（6 次）。

### 4.2 指标口径（杜绝把公共耗时伪装成模型快慢）

每条路线输出一份引擎生成的 JSON 报告（`schema=1`），记录：
- **分阶段墙钟耗时（ms）**：
  - `extract_ms`：抽音轨与参考音频标准化；
  - `separate_ms`：模型中心 Demucs 分离（每作业经中心/shim 拉起冻结 runner，含进程与模型冷启动）；
  - `asr_ms`：模型中心 `highlight.transcribe`（Whisper large-v3-turbo **Vulkan GPU** 批式，`cue_mode=true`，绑定组件 `whisper-batch` `4979e04-batch-v4-vulkan`）；
  - `rewrite_ms`：方案三 LLM 方言改写（`dialect.rewrite`，常驻 llama 会话）；
  - `convert_ms`：路线核心方言转换（`dialect.s2s` / `dialect.tts-clone` / `dialect.tts-native`，常驻 `dialectRuntime` 会话）；
  - `mix_mux_ms`：混音与封装；`total_ms`：端到端总墙钟。
- **派生时间指标**：
  - 核心转换 RTF = `convert_ms / 1000 / 视频时长秒`；
  - **路线净耗时** = `rewrite_ms + convert_ms + mix_mux_ms`（剔除三路线共用的分离与 ASR 开销，用于更公平地比较核心配音机制快慢）；
  - **端到端总耗时**（完整跑一条路线用户实际等待的时间），区分**冷会话（重启中心后首次跑）**与**暖会话（同路线连续第二次跑，模型已常驻）**。
- **显存口径（双路互证 + 连续时间轴采样）**：
  - 基准编排器 `run_benchmark.py` 启动**单一全局** `nvidia-smi --query-gpu=memory.used -lms 200` 采样器贯穿整个 18 次矩阵，按每次 run 的精确 `[t0, t1]` 时间窗截取样本，记录：窗口内**整机峰值显存 `peak_total_mib`**、**干净空闲基线 `clean_idle_baseline_mib`**（每组 cold 重启中心、模型完全卸载后的最近 3 秒中位数）、**峰值相对干净空闲增量 `peak_above_baseline_mib`**、以及**当次 pass 前驻留基线 `pre_pass_resident_baseline_mib`**（用于衡量暖 run 相对已驻留状态的新增显存）；
  - 中心日志同时记录 worker 上报的 `torch_max_alloc_mib` / `torch_reserved_mib`（PyTorch 实际张量分配峰值与预留峰值，不含 CUDA context/cuBLAS 工作区等外部开销）。整机峰值增量与 PyTorch 分配之差正好解释「张量显存」与「进程真实显存占用」的差额；
  - 每次冷启动测试前重启实验中心（杀掉全部中心下属 shim/Python 子进程）、重新绑定并验证 6 个场景可用、静置约 8s 后再开跑，确保没有上一条路线模型驻留污染冷基线；
  - **为什么 `dialect.rewrite` 的 llama 绑定在 CPU 上跑**：① 与 7B 文本 LLM 争抢同一张 16GB 卡会抬高且混淆各路线的方言配音显存；② CPU AVX2 llama 与 GPU TTS 分阶段执行互不抢占计算资源。`rewrite_ms` 如实计入方案三 CPU 改写耗时，报告中同时给出「若把 7B Q4_K_M 放到 GPU 跑」的显存与耗时影响估算；
  - **numba JIT 预热**：`librosa.effects.time_stretch` 首次调用有约 20s 的 numba 编译开销，属于 Python DSP 库初始化而非模型推理；已在 worker `load_model` 阶段用 0.16s 噪声预先触发一次编译（计入模型加载而非 `seg_synth_ms`），并单独记录 `stretch_dsp_ms`（实际变速 DSP 耗时）与 `stretched_segments`。
- **效果与可用性客观检查**：
  - 成片容器与视频流核验：ffprobe 确认有 h264 视频流（`codec_name` 与源一致、分辨率不变）、AAC 音频流，时长差 `<150ms`（实测一般 `<20ms`）；输出 SHA-256 与原片不同；
  - 转写对比：对方案二/三输出人声（及成片音轨）做文本对照，方案二检查原词保留情况，方案三保存 `original_text` vs `final_text` 逐句对照供人工审阅方言词汇地道度与事实保留；
  - 时长伸缩统计：worker `stats` 记录 `stretched_segments` 与平均拉伸比，评估是否因强行压缩时长导致语速失真；
  - 场景适用边界：特别记录「原演员性别/角色数 vs 固定内置男声 Eric/Dylan」和「字面保留 vs 方言词汇本地化」的听感取舍，给出选型建议（哪类短剧该用哪条路线，或哪条路线应被 pass 掉并一键移除）。

> **正式实测已完成（18/18 全部 `rc=0`）**：完整数值表、冷/暖加速、双口径显存、逐句方言改写对照、F0 声纹/性别保持实测与二次 ASR 字错率详见同目录 **[`BENCHMARK_RESULTS.md`](./BENCHMARK_RESULTS.md)**，机器可读汇总与哈希见 [`BENCHMARK_METRICS.json`](./BENCHMARK_METRICS.json)；原始 JSON 报告与成片存于实验目录 `W:\QoderCN\dialect-lab\benchmarks\formal\`。
>
> 核心结论一句话：保原声与短剧情绪短句清晰度首选 **方案二 `cosy3`**（女声短句冷反向 CER 7.7%、F0 基本不变）；地道方言词改写与北京话/旁白音质首选 **方案三 `qwen3tts`**（Dylan 京味 CER 4–5%，但女声会变男声 Eric/Dylan、CPU LLM 改写每分块 44–67s、偶有语义错改）；**方案一 `s2s`** 虽显存最省（冷整卡增量 ~3.65 GiB），但短剧短句糊字严重（CER 92–100%）且输出音高被方言参考音（F0~210Hz）拉高，建议作为首要 pass 候选。

---

## 5. 参考来源（调研来源 URL）

- CosyVoice / Fun-CosyVoice3 官方仓库与说明（18+ 方言、`instruct2`、wetext/无 ttsfrd 回退、模型规格）：https://github.com/FunAudioLLM/CosyVoice 、https://huggingface.co/FunAudioLLM/Fun-CosyVoice3-0.5B-2512 、https://www.modelscope.cn/models/FunAudioLLM/Fun-CosyVoice3-0.5B-2512
- Qwen3-TTS 官方仓库与模型卡（0.6B/1.7B、CustomVoice/Base/VoiceDesign、Dylan/Eric 方言音色表、`generate_custom_voice` API）：https://github.com/QwenLM/Qwen3-TTS 、https://huggingface.co/Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice
- Seed-VC 官方仓库与 README（v2 `hubert-bsqvae-small` *Voice & Accent Conversion*、`convert_style`、`intelligibility-cfg-rate`/`similarity-cfg-rate` 参数）：https://github.com/Plachtaa/seed-vc 、https://huggingface.co/Plachta/Seed-VC
- VoxCPM 官方仓库（VoxCPM2 2B / 1.5 / 0.5B 方言、可控克隆、VRAM 对比表与稳定性说明）：https://github.com/OpenBMB/VoxCPM
- 阿里云百炼语音合成/音色复刻文档（云端 CosyVoice / Qwen-Audio-TTS 方言列表与声音克隆支持边界）：https://help.aliyun.com/zh/model-studio/tts-model/ 、https://help.aliyun.com/zh/model-studio/voice-cloning-user-guide
- WenetSpeech-Chuan 四川话语料与方言 TTS 研究参考：https://arxiv.org/abs/2509.18004
- 方言 S2S/TTS 参考提示音来源（仅本地非商业实验使用，不入库不分发）：HF `MagicHub/magicdata-dialect-sichuanese-tts-lite`、`ziyou-li/cantonese_daily`（CC BY-NC-ND 4.0），来源与哈希记录于实验目录 `references/*.provenance.json`。
