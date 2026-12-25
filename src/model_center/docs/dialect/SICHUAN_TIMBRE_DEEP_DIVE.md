# 川话对白「保原演员音色」深度调研与路线设计报告

> 范围：只做**川话（四川话）**，目标是在保持/提升川话对白可懂度的同时，让处理后的声音**听起来仍是原演员本人**（原音色、原声线性别与音高区间，不串到其他演员或固定预设男声）。
> 架构约束：所有正式候选路线严格遵循现有**模型中心架构**（引擎 `internal/dialect` → `modelclient` → 模型中心场景/绑定/任务 → `apexgod-shim` `dialect` 模式 → 原生 Go supervisor `dialect-runtime` → 绑定 venv 的 Python worker 回环 HTTP `/health`、`/v1/convert`），不在引擎进程内加载模型、不直接拉起模型子进程。
> 台账约束：每条路线新增哪些模型中心模型 ID、组件、场景，复用/跨路线借用哪些模型与 venv，淘汰后如何干净删除且不波及其他路线，详见同目录 [`MODELS_LEDGER.md`](./MODELS_LEDGER.md) 与 `external/dialect/dialect_experiment_ledger.json`。

---

## 1. 结论先行（核心判断）

1. **开源界目前没有任何单一模型能在「零额外微调」条件下同时解耦四件事：原演员音色 + 地道川话用词 + 川话音系口音 + 原情绪/韵律。** 把四者全塞给一个端到端克隆模型（纯 ICL 提示克隆或固定预设音色）必然互相污染：
   - 用**固定预设音色**说川话（如 Qwen3-TTS CustomVoice 的 `Eric`）：川话口音最正、最稳，但**音色直接变成预设配音员**——女声台词也会变成成都男声 `Eric`。
   - 用**原声提示 + 川话 instruct** 让 CosyVoice3 `instruct2` 直接克隆（P1 单阶段）：音色能保住一部分（本机实测干净参考余弦约 `0.33–0.43`），但**口音强度受提示词口音牵制**——提示词是普通话原声，模型在「贴近提示词音色/发音习惯」与「说地道川话」之间拉扯，口音偏轻或发音漂移。
   - 用**外部川话参考音直接 Seed-VC S2S**（方案一 `s2s`）：川话口音来自参考音，但 Seed-VC 在 `convert_style=True` 下把参考音的**音色也一起带过来**，结果变成「参考配音员的川话」，不是原演员的川话。
2. **正解是「通道隔离（Channel Separation）+ 级联分工」**：
   - **文本通道**：ASR 原词 → 本地 LLM（模型中心既有 `local-text` Qwen2.5-7B，`dialect.rewrite` 场景）改写成地道川话词汇与句式（如「什么→啥子、不要→莫得、没有→没得、说话→摆龙门阵/说话噻」等），只负责**川话用词**，不碰声学。
   - **口音/韵律中间载体（源语音）**：用一个**能稳定输出川话发音**的 TTS 先合成「川话源语音」，它只提供**川话音系、声调曲线与节奏**，音色允许是中间载体（由下一阶段覆盖）。本实验选模型中心已接入的 **Qwen3-TTS CustomVoice 1.7B**，通过两种已实测的手段触发川话发音：预置方言说话人 `Eric`（成都男），或**任意预置说话人 + 覆盖 `spk_is_dialect` 编解码器方言标签 / 文本 `instruct`**（后文详述两种机制差别）。
   - **音色通道（独立音色转换 VC）**：用**纯音色 VC** 把「川话源语音」的音色替换为**原片段分离人声中切出的原演员参考声**，同时保持源语音的内容、时长与川话发音。关键开关是 Seed-VC 的 `convert_style=False`（只换音色、不搬参考音口音/风格）和 CosyVoice3 的 `inference_vc` / `frontend_vc`（Flow 音色转换，不吃文本转写、不做 ICL 韵律克隆）。
3. **「参考声从哪来、怎么切、怎么对齐」比换更大的模型更决定成败**。我们在真实素材上定位到三个此前导致「音色像别人/不像原演员」的隐性工程根因（见 §3）：Whisper `CueMode` 跨静音合并与 token 时间戳漂移导致**参考声切片混入旁人台词或纯静音**、Seed-VC 单阶段参考音同时充当「口音+音色」双角色、级联中间产物与参考窗口错位。三者在本次均做了代码级修复或规避，并用 Silero VAD 取代 `CueMode` 作为正式链路的句段边界来源。
4. **音色与韵律必须分开度量，不能只看单一指标**：
   - CAM++ 说话人嵌入余弦衡量「声线像不像」，但**不衡量音高高低**——男声载体若把女声台词的音高 F0 拉到 150 Hz，哪怕 VC 后声纹余弦尚可，听感仍是「女声演员变男嗓」。因此必须同时看 **F0 中位数（对比原声同句）**、**CAM++ 对干净原演员参考的余弦**、以及**多说话人 cast margin / Top-1 命中率**（防止「女一变女二」「女声变男旁白」）。
   - 官方 CAM++ 同说话人阈值约 `0.31`，且 `<0.5s` 的极短片段嵌入噪声大；TTS 文献常见 SIM 区间约 `0.665–0.72`，不能用 `0.95` 当及格线，也不能跨集/跨演员比较绝对余弦。本报告统一以**同素材、同句、同一干净参考库**做横向对比，并用 ASR 二次转写 CER 兜底「为了像音色把字说糊」的情况。

---

## 2. 通道隔离机理与四类技术路线

### 2.1 为什么「端到端一个模型全包」难以兼得原音色与川话

语音生成可粗略分解为四个因子：
- **文本内容 `T`**：说了哪些字、哪些方言词（「啥子」 vs 「什么」）。
- **音系与口音 `A`**：声母韵母的实际发音（平翘舌、边鼻音 `n/l`、韵尾 `en/eng`、川话特有韵母与儿化）、调值走向（川话阴平、阳平、上声、去声与普通话调值差异大，川话去声常读降升/低降而非普通话 51 高降）。
- **音色 `S`**：声道长度/形状决定的频谱包络、共振峰位置、音色质感，通常由 speaker embedding（x-vector / ECAPA / CAM++）或参考梅尔谱均值/全局条件承载。
- **韵律与情绪 `P`**：基频 F0 曲线、能量、语速、停顿位置。

主流开源 TTS/克隆模型的条件注入方式决定了 `S`、`A`、`P` 是否纠缠：

| 机制 | 代表 | `S`（音色）来源 | `A`（口音）来源 | 是否解耦 |
|---|---|---|---|---|
| 纯 ICL / 上下文梅尔提示克隆 | CosyVoice3 `instruct2`（不给方言标签时）、GPT-SoVITS、FireRedTTS | 提示音频的梅尔谱前缀 + speaker 向量 | **提示音频自身的口音** + instruct 文本软约束 | 部分解耦：instruct 能推口音，但声学前缀把口音往提示音频拉 |
| 固定说话人嵌入 + 方言标签/预设 | Qwen3-TTS `CustomVoice`（`Eric` 预设 / `spk_is_dialect`） | **模型内置说话人 embedding**（`Eric` 本人） | 方言标签或 `instruct` | 口音强，但 `S` 写死为预设人，**与原演员无关** |
| 纯音色 VC（解耦内容与音色） | Seed-VC V2 `convert_style=False`、CosyVoice3 `inference_vc`、OpenVoice V2 `ToneColorConverter`、RVC v2 | **独立音色参考音频**（或 speaker 向量） | **完全由源语音（source）的发音与 F0 决定** | **解耦**：源语音管字与口音，参考声只管音色 |
| 四通道显式控制 VC/TTS | Amphion Vevo / Vevo2（内容、风格/口音、韵律、音色分参考） | 独立音色参考 | 独立口音/风格参考或源音 | 设计上最彻底，但权重多为非商业许可（见 §4） |

**由此得到级联必然形式**：
`原视频 → Demucs 分离人声 → Whisper(Silero VAD) 分句 → LLM 川话改写文本 → 川话源语音 TTS（管川话发音+时长） → 纯音色 VC（用原片段干净人声做音色参考，管原音色） → 时长对齐与淡入拼接 → 与原 BGM 混音`。

这条链路中，音色参考只用**原片该片段的原演员声**，绝不引用外部川话配音员的音色；川话口音只由**川话源语音**承载，绝不期望 VC 去「发明」川话口音（VC 是保源发音的）。

### 2.2 为什么级联后音色还受「源语音」影响？

理想纯音色 VC 应当把任意源音换成参考音色，但实测并非如此，原因有三：

1. **F0 与频谱共振峰纠缠**：VC 模型（尤其扩散/Flow 类非完全端到端解耦结构）在 `intelligibility_cfg` 与 `similarity_cfg` 之间折中。源音若与参考音色基频差太远（男声源 130 Hz 配女声参考 330 Hz），模型为了保 intelligibility（可懂度/清晰度）会部分保留源音的音高与发声方式，导致**音色向男声偏移**或声音发虚。本机探针实测：以男声 `Uncle_Fu` 源合成的女声台词（原声 F0 304–430 Hz），VC 后 F0 明显低于原女声，这正是必须检查 `f0_A_segs` 的原因。
2. **CFG（Classifier-Free Guidance）双参数**：Seed-VC 暴露 `intelligebility_cfg_rate`（ICFG，保源内容/清晰度权重）与 `similarity_cfg_rate`（SCFG，贴近目标音色权重）。SCFG 调高更贴参考音色，但过高会带噪或扭曲发音；ICFG 降低更贴参考声线，过低则字糊（CER 升高）。因此不能拍脑袋定 `0.7/0.7`，必须用「CER + 干净参考余弦 + F0」联合扫参选型。
3. **参考声切片的「纯度」与时长**：参考声若切到静音、BGM 残留或**隔壁演员的一句台词**，speaker 向量就会被污染或拉向邻居。反之，切片若切得太碎（<1s），VC 的参考 embedding 也不稳。本次统一用原片段分离人声，并按句段窗口加边界保护切片（Cosy3 worker 的 `slice_segment_prompt` 会避开相邻句段起点/终点，Seed-VC/CosyFlow VC worker 按精确参考窗口切原声）。

### 2.3 纯音色 VC 三剑客对比（机制与工程属性）

| 维度 | Seed-VC V2（`convert_style=False`） | CosyVoice3 `inference_vc` / CosyFlow VC | OpenVoice V2 `ToneColorConverter` |
|---|---|---|---|
| 原理 | 语音 codec/内容特征 → 扩散声学模型，双 CFG（ICFG 内容、SCFG 音色） | 源音语音 token + 参考音色向量/梅尔 → Flow Matching 流匹配 + HiFT 声码器 | 梅尔谱层音色转换网络 + 基频参考，声码器重建 |
| 源韵律/F0 保持 | 保留源时长（`length_adjust=1.0`）与源 F0 趋势；`convert_style=False` 时不搬参考口音/情绪 | 保留源 token 序列对应时长与韵律骨架 | 显式保留源 F0（可用 `pitch_shift` 调）与时长 |
| 采样率 | **22.05 kHz**（高频带宽上限约 11 kHz，女声齿音明亮度略逊于 24k/44.1k） | **24 kHz**（原生 24k 声码器） | 22.05 kHz（声码器） |
| 音色参考长度 | 支持数秒干净参考，按句切原声窗口 | `prompt_wav`（原声片段）+ `prompt_wav` 前置处理 | 参考 mel 统计（全局音色） |
| 代码 / 权重许可证 | **代码 GPL-3.0；权重 GPL-3.0**（商用分发需注意传染性/合规） | **Apache-2.0**（CosyVoice 代码与 CosyVoice3 权重均 Apache-2.0） | **代码 MIT；V2 权重 MIT**（输出带水印机制） |
| 本机实测音色参考余弦（单阶段 VC 8 句） | `A_seg` 最高约 `0.44–0.45`（配男声源） | `A_seg` 最高约 `0.45`（`cosyvc_uncle_ins`） | 未做主力（音色迁移力弱于扩散/Flow VC，且偏「变声」听感） |
| 本机实测耗时与显存 | 8 句 VC 约 **12.5 s**；`torch_max_alloc` 约 **2.86 GB**（需另加源 TTS 阶段，但中心单会话槽串行释放后可复用显存） | 8 句 VC 与 Seed-VC 同量级（秒级）；Flow 推理显存较低 | 最快最轻，但保真度与音色相似度上限较低 |
| 是否需训练 | 零样本免训练 | 零样本免训练 | 零样本免训练 |

补充：RVC v2（MIT）在单演员上音色极像，但**需要为每个演员单独训练**（短剧一集多名演员、换剧换人，不符合短剧批量生产免训练要求）；KNN-VC 需要目标说话人语音库覆盖目标音素，川话特殊音素覆盖差。故本次级联 VC 主力选 **Seed-VC V2（纯音色模式）** 与 **CosyFlow VC** 两条对照路线，分别对应 `scseedvc` 与 `sccosyvc`。

---

## 3. 本仓库原链路的代码级根因实证（为什么之前「音色不像」）

深度排查源码与真实运行产物后，确认原链路有四个具体工程问题，而非单纯「模型不行」：

### 3.1 Whisper `CueMode` 的 `-ml 60 -sow` 会跨静音合并，句段窗口混入数秒空白与下一句人声

- 模型中心 shim 的转写任务构造（`src/model_center/internal/shim/jobs.go`）在 `Transcribe.CueMode == true` 时给 `whisper-cli` 传 `-ml 60 -sow`（`max-len=60` 字符 + split-on-word），目的是字幕长句不切词；`run.go` 旧逻辑在未开 Silero VAD 时固定 `CueMode: true`。
- 实测在素材 A（10.03s）上，`CueMode` 把 `1950ms` 处的碎片一直合并到 `8500ms`，产出 **`1950–8500ms`（6.55 秒）宽句段**，其中包含约 **5 秒静音**和 **7.2–8.5s 才出现的「老二跟你说话呢」**。Whisper 的 segment 起止时间来自 token 时间戳，本身在静音段存在数秒级漂移（「老二跟你说话呢」实际发声在 ~7.24–8.5s，但宽句段起点被标到 1.95s）。
- 后果：按 `[start_ms, end_ms]` 去原声切**音色参考切片**时，切出的是「大片静音 + 另一个演员后面那句台词」，prompt/VC 参考声直接串人！探针 `probe_manifest.json` 里 `A2` 的 `start_ms=1950, end_ms=8500` 就是这个病灶的直接证据。
- **修复**：
  1. 模型中心本身已支持 Silero VAD：当 `highlight.transcribe` 绑定文件里包含 `whisper-vad`（`ggml-silero-v5.1.2.bin`，模型中心基础 `catalog.go` 既有模型，**非本实验新增**）且组件支持 VAD（`whisper-batch` `4979e04-batch-v2/v3/v3-vulkan/v4-vulkan`，`modelclient.WhisperVADSupported`）时，`RuntimeCapability.VADEnabled` 为 `true`（`binding_manager.go:238–245`）。
  2. **旧 VAD 接入方式（`VAD: true, CueMode: false` → `-ml 1 -sow --vad`）在方言场景实测翻车（已废弃）**：该组合走 `whisper-batch/main.cpp` 非 `cue_mode` 分支，对 Silero 外部检出的每个孤立小语音段单独调 `whisper_full_with_state` 解码（`no_context=true, max_len=1, split_on_word=true`），再经流式 `TokenAccumulator` 按 token 时间戳过滤归并。结果（素材 A/B 实测）：
     - **跨段上下文断裂导致识别漂移**：素材 A「关琴不要」被听成「快跳」、「聋了」被听成「龍蠟」，整句漏掉「老二跟」；
     - **输出碎成单字/双字碎片**：素材 A 仅出 `[0.29-0.71] 快`、`[0.71-1.11] 跳` 等 7 个碎片，素材 B 碎成约 148 段；
     - **引擎分组二次丢字**：引擎 `GroupSegments` 会丢弃时长 `<120ms` 的 item 与 `<200ms` 的分组，单字词级结果大量 `<120ms` 被丢弃，导致送 LLM 改写与合成的文本直接少字。
  3. **最终方案：`VAD=true, CueMode=true`（`-ml 0`）原生 VAD 句级模式 `vad_sentence`**：
     - `run.go` 通过 `resolveASRVAD(cap)` 判定可挂 Silero VAD 时提交 `Transcribe{VAD: true, CueMode: true, Stream: false}`（`report.asr_mode = "silero_vad"`；未挂 VAD 时回落 `VAD: false, CueMode: true` 即 `-ml 60 -sow` `cue_mode`）。
     - 模型中心校验层允许 `CueMode && VAD`（仅当 `whisper-batch` 非流式），shim `jobArgs` 对此组合传 `-ml 0 -sow --vad --vad-model`（不再触发旧 `ml=1` 外部 ranges 循环）；无 VAD 的 `CueMode` 仍传 `-ml 60`。
     - `whisper-batch/main.cpp` 新增 `vad_sentence` 分支（参数层校验 `-ml 0` 必须配 `--vad`、`ml=60` 禁止配 `--vad`）：跳过外部 `vad` ranges 预扫描，直接设置 `whisper_full_params`：`vad=true, vad_model_path=..., no_context=false, max_len=0, split_on_word=false, token_timestamps=true`，`vad_params` 取 `min_silence_duration_ms=200, max_speech_duration_s=15.0f, speech_pad_ms=100, samples_overlap=0.0f`，对全音频调用一次 `whisper_full`。
     - whisper.cpp 内部 `whisper_vad` 会把 Silero VAD 语音段以 0.1s 静音拼成连续语音流并记录 `vad_mapping_table`（原音频时间轴 ↔ 拼接流时间轴映射），再对连续流做保留上下文的完整解码；**只有 `whisper_full_get_segment_t0/t1` 会自动经 `vad_mapping_table` 映射回原音频时间轴**（厘秒单位，代码内 `×10` 转毫秒），因此输出句段既有上下文完整、不断句漏字，又有贴合原发声位置的句级起止时间，且句级时长均在秒级，不会触发 `GroupSegments` `<120ms` 丢弃。每段以单元素 `tokens`（`text` 与段 `offsets` 一致）输出，满足 `whisperBatchItems` 契约校验。

### 3.2 级联音色参考不能直接用「宽句段首尾」硬切，且参考窗与输出放置窗要对齐

- 即使开了 VAD，Whisper 给的时间戳仍略宽于真实发声边缘，且相邻句间隔很短时容易擦到上一句尾音/下一句起音。
- 原声侧参考切片需做有界收缩与相邻句段保护（`cosy3/worker.py` 的 `slice_segment_prompt(src_mono, sr_src, ..., min_prompt_sec=1.2, max_sec=8.0)`：限制在句段内并向邻居边界让位，太短则保护性扩展但不越过邻居）。
- **级联中间产物的时长漂移对齐**：VC worker 若把「源 TTS 拼好的时间轴」重新按源音频内容时长放置，一旦源 TTS 某句比原窗口长、被 DSP 拉伸，后续句段起点偏移就会与 `reference.wav`（原片人声轨）按 `[start_ms, end_ms]` 切的参考窗错位——第 N 句的源音会被配上第 N+1 句的音色参考！
- **修复**：`external/dialect/worker_common.py` 的 `build_vc_timeline` 保证 stage-1 输出的每一句都严格放在原句 `[start_ms, ...]` 网格上；stage-2 VC 参考切片与源切片都在**同一原片时间轴网格**上对齐，对 stage-1 输出严格按该句已放置的 `[i0, i0+limit_len)` 区间切源（在 `sr_out` 网格上），避免二次漂移累积。

### 3.3 单阶段「克隆 + 川话 instruct」的音色-口音拉锯

- `cosy3`（`instruct2` + 原声 prompt + 川话 instruct）让同一个梅尔声学前缀同时承担「给音色」和「给发音」两个职责。提示词说的是普通话，模型模仿其音色时连带模仿了普通话韵母和调值。
- 探针初期观察到：把 instruct 从 `请用四川话表达。` 改成更明确的地域与口音描述（`请用地道四川话成都口音口语表达，语气自然。`，探针 `p1_strong`）能让 A 短句参考余弦从 `0.347` 升到 `0.434`——但**繁简归一（OpenCC `t2s`）后复测 CER 揭穿了假象**：`p1_strong` 总 CER 高达 44.2%（B 段 41.7%）且出现负 margin 串人，反而 `请自然口语表达`（`p1_textonly`）CER 仅 14.0% 且完全不串人（详见 §7.3）。这一正一反实证了「单看音色余弦不看 CER 会选出把字念糊的方案」。

### 3.4 模型中心运行时与 ASR 客户端的稳定性边界（压测/评测踩坑实证）

在批量用模型中心做二次 ASR 效果评测时，还发现并实证了模型中心自身的几条硬边界（这些不是模型精度问题，但不处理会让评测假死或大批超时）：

1. **Whisper 输入采样率硬要求 16 kHz**：绑定 `whisper-batch` 的 `whisper-cli` 非 16kHz（如 44.1kHz、24kHz 浮点/PCM 测试 wav）直接报 `center_executor_failed`。`run.go` 主链路已先用 ffmpeg 转出 `vocals_16k.wav`（16kHz 单声道 PCM16）再上传；离线评测工具也必须统一转 16kHz PCM16。
2. **Runtime ID 字符白名单**：`opaqueRuntimeID` 只允许 `[a-zA-Z0-9_-]` 且长度 1..128，`/`、`.` 会触发 `center_request_invalid`（ASR 列表的 `id` 与 `RequestID` 必须清洗为字母数字/下划线）。
3. **Spool 单会话 32 槽上限与回收条件**：`runtimehttp/handler.go` 的 `uploadGateLocked` 在同一会话 `sessionCount >= 32`（含在途上传）时直接拒绝 `507 center_spool_full`；槽位回收依赖任务终态后的 `Acknowledge`（`reclaimInputsLocked`）或下次 507 触发回收。批量转写必须**每 ~10–20 个任务轮换一次新 `RuntimeSession`（新随机 `SessionID` + 新 `taskID`）**并及时 Ack。
   - 注意：`CloseRuntimeSession` 在客户端是**本地 no-op**，不会释放服务端会话；真正隔离靠新 `SessionID`。
   - 注意：`OpenRuntimeSession` **不是纯本地操作**——它内部调用 `EnsureRunning(ctx)` 访问中心健康接口，必须给有界 `context.WithTimeout`。
4. **HTTP 客户端超时与并发通道**：`modelclient.newHTTPClient` 设置 `DisableKeepAlives: true` 和 `ResponseHeaderTimeout`（`RuntimeClient` 默认 30s）。中心 `runtimejobs` 的 `maxConcurrentTranscriptions = 4`，且非转写任务（分离/合成）持读写锁期间转写必须排队（`canStartLocked` 要求 `writes == 0 && reads == 0`），队列满 8 报 `429 center_runtime_busy`；取消任务在 executor 真正退出前不释放并发槽。
   - 因此离线二次 ASR 客户端 `center-asr` 做了加固：每个 item 总预算 75s 覆盖 Upload/Submit/Query/Result/Ack，失败立即 `Cancel` + 丢弃旧会话重开新会话 + `CloseIdleConnections()`，**每完成一项原子落盘一次增量 JSON**，避免长跑一次抖动全批报废。
5. **离线 `center-asr.exe` 与模型中心二进制同源编译硬约束（陈旧客户端「服务端全绿但客户端 panic」实证）**：`modelclient.RuntimeCapabilities` 内部调用 `c.Bindings()` 并用**客户端二进制自己编译进去的 `RuntimeScene` 表**跑 `validateBindingSnapshot` / `selection.Validate(scene)`。当新增了方言场景（`extraDialectScenes()` 在新增 `runtime_dialect_*.go` 中注册）而离线 `center-asr.exe` 仍是旧 `src/engine` 编译产物时，会出现极具迷惑性的假故障：
   - 服务端 `/health`、`/api/integration/runtime-capabilities`（服务端校验）、`wait_asr_scene_ready()` **全部显示 `available`**，`/api/bindings` 返回的绑定 JSON 也完全合法；
   - 但旧 `center-asr.exe` 在客户端侧校验新场景绑定失败（`errRuntimeInvalid` → 报错 `center_result_invalid`），重试 30 次（约 60s）后触发 Go `panic` 退出（**退出码 `rc=2`**，不是 1）；
   - 更隐蔽的是内层评测 `inner_sweep_eval.py` 对「ASR 全部失败返回 0 条文本」**不会令 `eval_rc` 非零**，而是让 `asr_cer_vs_target=None` → 子分 `intel_cer_15=0.0`，把每个配置的 Q85 静默拉低 11–15 分，若不核查 `evaluated` 计数与 `asr_map` 就会把「ASR 全挂」误读成「模型效果变差」。
   - **纪律**：只要改动过 `src/engine` 的 `RuntimeScene` / 方言模型表 / `RuntimeDialect` 契约，必须**用同一份 `src/engine` 重新编译** `center-asr.exe`、`dialect-cli.exe`、`apexgod-model-center.exe` 后再跑评测；`run_inner_cycle.py` 的收尾门禁（`synth_rc != 0 or eval_rc != 0 or evaluated < result_json_count` → 退出码 1）是拦住这类静默降分的最后防线。Go 子进程 stderr 含中文时，Python 端禁止裸用 `text=True`（本机 cp936 下会 `UnicodeDecodeError`），须用 `encoding="utf-8", errors="replace"` 或直接读 UTF-8 落盘 JSON。

### 3.5 单配音会话槽与级联显存

模型中心 `runtimeadapter/dialect_common.go` 只有一个 `e.dialect *dialectRuntime` 槽位（代码级核实 `dialect_common.go:64–126, 404–455`），这条机制直接决定级联的显存峰值与冷暖耗时形态，必须讲清三个细节：
1. **同一时刻只有一个方言音频 worker 驻留，任务结束后默认 5 分钟空闲保活**：`refs == 0` 且成功完成时只启动 `idleDialect` 的 **5 分钟**空闲计时器，不立即卸载；`dialect.rewrite`（llama CPU）、`timbre.separate`（demucs）与 `highlight.transcribe`（whisper）走各自独立的运行时槽位，不占 `e.dialect`。
2. **单音频阶段路线（`s2s`/`cosy3`/`qwen3tts` 音频步/`scclone`）的「暖轮」才是真模型常驻**：第二条运行紧接着第一条跑（间隔 < 5 分钟），`identity` 相同则不触发卸载，直接复用驻留 worker，省去模型加载。
3. **级联路线（`scseedvc`/`sccosyvc`）的「暖轮」音频两段模型其实仍会重载两次（单槽互斥驱逐）**：`dialectCacheIdentity` 由 `engine` + `files` + `models` 等哈希而成，第一步 `qwen3-tts` 与第二步 `seedvc-v2`/`cosyvoice3` 的 `identity` 必然不同。第一步结束进入第二步时，`state.session != nil && state.identity != identity` 立即调用 `unloadLocked()`（`StopDialect` + `session.Close()` 杀掉第一步 shim/worker 进程并清理 stage 目录）再加载第二步；到相邻第二轮（benchmark 的 warm pass）第一步开始时，槽里驻留的是第二步 VC 模型，`identity` 仍不同，**再次杀掉 VC worker 重载 Qwen 源模型，第二步再杀一次重载 VC 模型**。因此级联的「暖轮」只暖了 Demucs 分离、Whisper ASR 与 LLM 改写（以及 OS 文件页缓存），**两段音频模型每轮都重新加载**，这是单槽架构下必然出现的冷暖耗时差收窄现象，报告用实测数据验证这一点。
- 因此**稳态整机峰值显存 ≠ 两段模型显存简单相加**（两段串行且前者先被卸载，峰值取决于较大的一段叠加当时其余常驻模型）；基准报告同时记录 `nvidia-smi` 200ms 整机峰值（减干净空闲基线）与各阶段 worker 自报 `torch_max_alloc_mib`/`torch_max_reserved_mib` 双重口径。

---

## 4. 外部候选方案全景调研与许可证约束（为什么有的能进模型中心、有的只能记录）

调研覆盖当前开源语音克隆 / 方言 TTS / 音色转换主要方案，按「能否零样本保原音色 + 说川话」与「许可证能否随商业产品集成」两个维度筛选：

| 方案 | 机制与川话支持 | 保原音色能力评估 | 代码 / 权重许可证 | 本次结论 |
|---|---|---|---|---|
| **Seed-VC V2**（Plachta/seed-vc） | 零样本 VC；`convert_style=True` 迁移口音+风格，`False` 纯音色转换（丢弃 90M AR 模块，只留内容提取+时长+扩散） | 纯音色模式下高（本机 8 句余弦最高 ~0.45）；需独立川话源 | **代码 GPL-3.0 / 权重 GPL-3.0** | **纳入级联 `scseedvc` 的音色 VC 阶段**；许可证风险在报告中显式声明 |
| **CosyVoice3 `inference_vc` / `instruct2`**（FunAudioLLM/CosyVoice） | 24kHz Flow-Matching；`instruct2` 支持方言自然语言指令，支持 `inference_vc` 纯音色转换 | `instruct2` 单阶段音色中等（~0.33–0.43）；`inference_vc` 级联音色高（`A_seg` 最高 ~0.446） | **Apache-2.0 / Apache-2.0** | **单阶段基线 `cosy3`、改词消融 `scclone`、级联 `sccosyvc` 全部采用**，许可最干净 |
| **Qwen3-TTS 1.7B `CustomVoice`**（QwenLM/Qwen3-TTS） | 内置预置说话人（`Eric` 成都男、`Dylan` 北京男、`Vivian`、`Serena`、`Uncle_Fu` 等）；1.7B 支持 `instruct`；内部维护 `spk_is_dialect` 字典标记说话人是否走方言 codec 控制 | 直接用预置音色则**不保原演员音色**（`qwen3tts` 基线痛点）；作为**川话源语音发生器**极佳 | **Apache-2.0 / Apache-2.0** | **保留为基线 `qwen3tts`**，并作为两条级联路线的**川话源语音阶段**复用同一权重（跨路线共享模型） |
| Qwen3-TTS `Base` `generate_voice_clone` | 有 `x_vector_only_mode=True`（只用说话人向量、不做 ICL 梅尔前缀克隆） | 理论上比 ICL 更不容易带入口音，但**当前模型中心绑定的是 `custom_voice` 检查点而非 `base`**，且 `Base` 的 `generate_voice_clone` 无 `instruct` 参数（不能直接给川话指令） | Apache-2.0 | 本轮不为此额外下载 Base 权重；留作后续备选方向记录 |
| **OpenVoice V2**（myshell-ai/OpenVoice） | `ToneColorConverter` 在梅尔层做音色替换，保留源 F0 与语速 | 音色替换温和，音色像但「川话味」完全取决于源；对强川话源友好 | **代码 MIT / V2 权重 MIT** | 可作为未来轻量第三级联备选；本轮已有两条更强 VC 覆盖该机制位 |
| **Amphion Vevo2**（`RMSnow/Vevo2`） | 原生四通道解耦（内容 `cs`、韵律 `pr`、风格 `style`、音色由 `cs` 提取源隐式承载/解耦）；官方 `vevo2_melody_control` 支持 `target_text`（新文本）+ `prosody_wav_path`（原声韵律）+ `style_ref_wav_path`（川话风格）+ `timbre_ref_wav_path`（原演员音色）+ `use_pitch_shift` | **机制上最彻底的内容×韵律×口音风格×音色解耦**（详见 §8） | 代码 **MIT**（Amphion）+ Whisper MIT，但**权重 `CC-BY-NC-ND 4.0`（非商业、禁演绎、禁止再分发演绎物）** | **在研究分支 `feature/dialect-conversion` 完整接入模型中心（`vevo2` 路线）做深度调参与真实视频对比研究**（§8）；**商业短剧产品严禁集成、严禁随正式版发布**，评分卡强制许可子分 `lic_sub=0.0` 并显著标注非商业边界 |
| **WenetSpeech-Chuan / `WSChuan-TTS`（`CosyVoice2-Chuan` 0.5B）** | 川话专用语料训练；提供**川话参考音色池**与 `inference_instruct2('用四川话说这句话')` | 单独用它仍是「川话说话人音色」；但其**川话参考池可作为「川话口音源」或音色/口音分离对照** | **Apache-2.0 / Apache-2.0** | 许可友好、口音最正；本轮为控制模型中心新增权重规模与显存，先复用已接入的 Qwen3 川话源验证通道隔离假设，报告列为后续增强方向 |
| **Step-Audio-EditX** | 支持 `[Sichuanese]` 标签做方言编辑/转换 | 编辑式保留部分原特征，但非严格说话人向量锁定 | 代码 Apache-2.0，**HF 权重许可证未明确标注** | 权重许可不明，不纳入正式模型中心 |
| **VoxCPM2**（2B） | `(四川话)` 标签 + `reference_wav_path` | 仍是 ICL 克隆，音色与口音存在同样前缀纠缠 | Apache-2.0 | 机制与 `cosy3` 同类，不构成新的通道隔离机制，不重复加模型 |
| **Ming-3.0-tts** | `controls={"dialect": "chuanyu dialect"}` + `use_spk_emb=True` | 支持方言控制与说话人向量，但官方明确部分控制项**一次任务只能选其一**（不能同时锁音色又指定方言） | MIT | 「一次只能开一个控制」恰说明其未做通道解耦，不适合本课题 |
| **IndexTTS2 / Spark-TTS / Fish-Speech(S2) / GPT-SoVITS / FireRedTTS3** | ICL 为主，无原生可靠川话标签（或需微调） | ICL 前缀口音污染明显 | IndexTTS2 bilibili 许可；Spark-TTS CC-BY-NC-SA；Fish-Speech 商业受限 | 不纳入 |
| **RVC v2** | 每说话人监督训练 SVC | 训练后音色极像，但每换一部剧一个演员都要训练 | MIT | 不满足短剧批量免训练需求 |
| **KNN-VC** | 最近邻特征匹配 VC | 需目标说话人大量川话发音库 | MIT | 无演员川话原声库（原演员本身不会说川话！），逻辑上不成立 |
| **独立川话口音转换（AC, Accent Conversion）权重** | 专门「普通话→川话口音」不换成别人音色 | 学术上有概念，**未找到经核实可直接下载且许可清晰的成熟中文→川话开源权重** | — | 现实路线只能用「川话 TTS 源 + VC」近似实现 AC+音色分离 |

**许可证结论小结**：在许可干净（Apache-2.0 / MIT）且无需每演员训练的开源组合里，**「LLM 川话改写 + 川话 TTS 源 + 纯音色 VC（CosyFlow VC）」是许可证与架构最干净的组合**；**Seed-VC 级联（`scseedvc`）音色上限有竞争力，但其 GPL-3.0 代码/权重许可是商用集成的硬约束**；**Vevo2（`vevo2`）的 `CC BY-NC-ND 4.0` 权重比 GPL 更严格（额外禁止演绎与商用，且短剧对白川话改写+合成属于演绎使用）**，因此 `vevo2` 虽在本研究分支完整落地模型中心用于回答「四通道彻底解耦能否在效果上碾压 ICL/VC」，但**只作非商业研究对照上限，绝不进入商业发布包**；三者均在台账、组件清单与评分卡中显式标注。

---

## 5. 音色、音高、口音可懂度与工程代价的评测方法论

为避免「指标好听听感差」或「某个指标自欺」，本实验采用五维交叉验证：

1. **干净演员参考 CAM++ 余弦（`clean_seg_cos` / `A_seg_clean_cos` / `B_seg_clean_cos`）**
   - 声纹模型：模型中心既有 `campplus.onnx`（`cosyvoice3` 目录内，**既有复用模型**，非新增），CPU ONNX 推理，80 维 kaldi fbank（去均值、dither=0），先做 20ms hop、0.25 峰值 RMS 门限的 `active_trim` 去首尾静音。
   - **干净参考库**：不使用被 `CueMode` 污染的宽窗口，而是人工核准的原片分离人声纯发声区间：
     - 素材 A 三名角色/发声源：参考间互余弦验证：
       - `A1`（演员 1，`230–2100ms`），独立说话人向量 `S1_A1`；
       - `A2`（`7240–8500ms`，「老二跟你说话呢」真实发声段）、`A3`（`8880–9310ms`）属同一演员 2，合成说话人向量 `S2_A2A3`；
       - `B` 素材旁白男声（取 B1–B5 各句 `active_ms` 干净发声段），说话人向量 `B_male`。
     - 干净参考交叉余弦实测 `≤ 0.072`，证明三个说话人参考向量彼此高度可分。
2. **多说话人区分 margin 与 Top-1（防「女一变女二 / 变男声」）**
   - 对素材 A 每一句，计算配音声纹对本人说话人向量的余弦 `c_own` 与对其他两个说话人向量最大值 `max(c_other)`：
     - `margin = c_own - max(c_other)`，`margin > 0` 才算「是本角色而不是隔壁角色」；同时报告 `margin_min`（最差一句有没有串人）和 `Top-1 命中率`（三说话人中自己排第一的比例）。
   - 参考 CAM++ 官方同说话人判定阈值 `0.31`：由于 A3 仅 ~0.43s（有效发声更短），短句余弦系统性偏低，因此**看相对排序与 margin，不机械卡 0.31**。
3. **基频 F0（`pyworld` harvest，只统计浊音帧，范围 60–600 Hz）**
   - F0 不受窗口内静音长度影响（静音帧不计入中位数），直接检验「女声台词是否被男声载体压成男声调」。素材 A 原声女声干净参考实测：`A1 = 420.0 Hz`、`A2 = 280.3 Hz`、`A3 = 295.6 Hz`（B 旁白男声各句约 106–128 Hz）。
4. **反向二次 ASR 字符错误率（CER，模型中心 `highlight.transcribe` 离线复核）**
   - 全部计时和显存采样结束后，再把每条路线的 `dubbed_vocals.wav` 通过模型中心 ASR 重新识别，分别计算相对「配音目标川话文本 `final_text`」的 `CER_target` 和相对「原台词 `original_text`」的 `CER_orig`（统一转小写、去标点空白只留字母数字后算编辑距离）。
   - 计算前先对两边文本统一做 **OpenCC `t2s` 繁转简**（Whisper 听写川话常输出繁体，不归一会虚增 CER 10–30 个百分点）再转小写、去标点空白。计算前先对两边文本统一做 **OpenCC `t2s` 繁转简**（Whisper 听写川话常输出繁体，不归一会虚增 CER 10–30 个百分点）再转小写、去标点空白。`CER_target` 衡量「想让它说的川话，它有没有说清楚」；`CER_orig` 辅助观察原普通话词被保留/改变的程度（川话改写后 `CER_orig` 适度升高是合理的，因为「什么」改成了「啥子」，关键看 `CER_target` 低不低）。
5. **工程代价：冷/暖端到端与转换耗时、RTF、分阶段耗时、显存双口径**
   - 冷会话：重启隔离模型中心、清掉驻留后第一次跑（含组件进程拉起与权重加载）；暖会话：紧接着同组跑第二次（worker 模型驻留）。
   - 显存同时记录：`nvidia-smi` 200ms 全局整机峰值（减干净空闲基线、减 pass 前驻留基线两个口径）和中心 stderr 结构化日志里 worker 自报的 `torch_max_alloc_mib`/`torch_max_reserved_mib`（多阶段逐段记录），以及每句 `seg_synth_ms`、拉伸补偿 `stretch_dsp_ms` 和报告 `step_timings`（每个模型中心场景的真实 wall time）。

---

## 6. 六条川话路线设计（3 基线对照 + 1 单阶段消融 + 2 级联保音色）

正式模型中心基准在**同一分支、同一隔离实验中心（127.0.0.1:19531）**下对比以下 6 条路线（`run_benchmark.py --profile sichuan-sc`），全部固定 `dialect=sichuan`：

| 路线 key | 定位 | 文本处理 | 音色来源 | 川话发音来源 | 模型中心场景链 |
|---|---|---|---|---|---|
| `s2s` | 基线一：直接 S2S 口音迁移 | 不改词（直接源音） | **外部川话参考音自带音色（串人）** | 外部川话参考音（Seed-VC `convert_style` 迁移风格） | `dialect.s2s`（`s2s` worker，Seed-VC V2） |
| `cosy3` | 基线二：原词 + 川话 instruct 克隆 | **不改词**（原 ASR 文本） | 原片句段分离人声切片 prompt | CosyVoice3 `instruct2` 提示词 `请用四川话表达` | `dialect.tts-clone`（`cosy3` worker） |
| `qwen3tts` | 基线三：LLM 川话改写 + 固定预设音色 | **LLM 川话改写** | **固定预设 `Eric`（成都男声）** | `Eric` 预设方言 codec + 文本 instruct | `dialect.rewrite` → `dialect.tts-native` |
| `scclone` | **保音色路线一（单阶段改词+自然口语克隆）**：LLM 川话改词 + 原声克隆 | **LLM 川话改写** | 原片句段分离人声切片 prompt（`source.wav` 邻居保护切片） | CosyVoice3 `instruct2` 专属 `style="sichuan_natural"` → `请自然口语表达`（探针 `p1_textonly` 选型，**不影响 `cosy3` 基线**） | `dialect.rewrite` → `dialect.tts-clone`（复用 `cosy3` 组件、场景、权重与 venv，0 新增权重模型） |
| `scseedvc` | **保音色路线二（级联：Qwen 川话源 + Seed-VC 纯音色 VC）** | **LLM 川话改写** | **第二阶段 Seed-VC 的原片参考音色**（`refOrigVocals: true` 用原始 `vocals.wav`） | 第一阶段 Qwen3 `uncle_ins` 源；Seed-VC `convert_style=False` `ICFG=0.5, SCFG=1.0` | `dialect.rewrite` → `dialect.tts-scseed-src` → `dialect.vc-scseed` |
| `sccosyvc` | **保音色路线三（级联：Qwen 川话源 + CosyFlow 纯音色 VC）** | **LLM 川话改写** | **第二阶段 CosyFlow VC 的原片参考音色** | 第一阶段 Qwen3 `uncle_ins` 源（与 `scseedvc` 完全同源）；CosyFlow 纯音色 VC | `dialect.rewrite` → `dialect.tts-sccosy-src` → `dialect.vc-sccosy` |

### 6.1 对照设计的关键严谨性说明

- **`cosy3` vs `scclone` 的最终差异项（如实说明不是严格单变量）**：两者共用同一个 worker（`cosy3/worker.py`）、同一个模型中心场景（`dialect.tts-clone`）、同一份权重与同一个 venv。最终落地时两者有**两处设计差异**：① `scclone` 经 `dialect.rewrite` 做 LLM 川话改词（`cosy3` 保留原 ASR 词）；② `scclone` 使用专属 `style="sichuan_natural"`（instruct 为 `请自然口语表达`），而 `cosy3` 用 `style=""`（instruct 为 `请用四川话表达`）。为什么不在 `scclone` 里只用 `style=""` 做纯改词单变量？因为探针显示「改词 + 强压川话 instruct」组合（`p1_instruct2`）CER 高达 40.3%，会把字念糊；`scclone` 的目标是交付「单阶段保原音色且听得清」的最优单阶段方案，因此同时采用改词与自然口语 instruct，报告中如实并列这两处差异，不宣称 `cosy3`→`scclone` 是单变量因果。`scclone` 与 `cosy3`/`qwen3tts` 之间存在 `code_deps` 依赖登记（移除 `cosy3` 或 `qwen3tts` 会被依赖检查阻断，除非 `--cascade-dependents`）。
- **`qwen3tts` 基线保持诚实不动**：`route_qwen3tts.go` 的 `speakerAllowed: true`，基准不传 `--speaker` 时中心契约 `runtime_dialect_qwen3tts.go` 将空 speaker 归一为 `"Eric"`（worker `SPEAKER_MAP["sichuan"] = "Eric"`）。我们**不修改 `qwen3tts` 基线的 speaker 去美化它**，因为它就是「固定预设音色不保原演员」的对照组。
- **`scclone` 专属 instruct 通过专用 style 与 `cosy3` 基线严格隔离（已落地）**：`cosy3` 默认 `style=""` 走原 `build_instruct("sichuan", "")` 代码路径字节级不变；`scclone` 在 `route_scclone.go` 的 `steps` 中固定 `style: "sichuan_natural"`（`run.go` 的 `stepStyle` 逻辑让非空 `st.style` 覆盖 `opts.Style`），三处 `dialectStyleValid`（`runtimejobs/dialect_contract.go`、`integration/runtime_dialect_types.go`、`engine/modelclient/runtime_dialect_types.go`——第三处是客户端本地提交前校验，漏改会直接 `center_request_invalid`）同步放行 `sichuan_natural`，`cosy3/worker.py` `build_instruct` 仅在 `dialect=="sichuan" and style=="sichuan_natural"` 时提前返回 `请自然口语表达` instruct，其余分支完全不动。
- **Qwen3 川话源 `spk_is_dialect` 标签覆盖与文本 instruct 的区别**（`qwen3tts/worker_sc_source.py`）：
  - Qwen3-TTS 内部 `talker`/`code predictor` 配置里的 `spk_is_dialect` 字典（键为小写说话人名，如 `vivian`、`uncle_fu`、`eric`）决定该说话人在 codec token 层是否开启方言声学条件；部分说话人原生 `spk_is_dialect=False`（普通话说话人），仅把 `instruct` 写成「请用四川话表达」时模型仍偏向用普通话语音读字。
  - `worker_sc_source.py` 的 `SOURCE_PRESETS` 区分三类：
    - `eric`：`("Eric", False, "用自然地道的方言口语说这句话。")`——显式把 `spk_is_dialect["eric"]` 设为 `False`（**覆盖了权重原生 `"sichuan_dialect"`**），只靠 `Eric` 音色与文本 instruct；
    - `*_tag`（如 `vivian_tag`、`uncle_tag`）：临时把对应说话人 `spk_is_dialect` 改为 `"sichuan_dialect"`，`instruct` 留空（纯标签驱动）；
    - `*_tag_ins`（如 `vivian_tag_ins`）：开 `"sichuan_dialect"` 标签**同时**给 `用四川话口语表达。` 文本 instruct；
    - `*_ins`（如 `serena_ins`、`uncle_ins`）：`use_tag=False` 即把 `spk_is_dialect` 设为 `False`，只靠文本 instruct `请用四川话表达。`（最终入选的 `uncle_ins` 即属此类）。
  - 所有覆盖都在 `try/finally` 中恢复原值（原本无该键则 `pop` 删除），`torch.manual_seed(20261224)` 在**每一句**合成前重置保证可复现，`max_new_tokens=1024`。

## 7. 探针选型实证（8 句真实片段 · 22 个合成变体 + 6 个源音变体 · 繁简归一复测）

在正式接入模型中心六路线矩阵前，先用真实分离人声切片在隔离 GPU 上对候选机制做小规模受控探针（每变体合成全部 8 句，种子固定 `20261224`），用数据决定 `scclone` 的 instruct、`scseedvc`/`sccosyvc` 的源说话人预置与 Seed-VC 引导系数，避免拍脑袋写死参数。

### 7.1 探针语料、两项关键评测修正与真值噪声声明

- **探针语料**：素材 A（10.03s 片段）3 个原始 ASR 句段 + 素材 B（24.0s 片段）5 个句段，共 8 句。全部探针句子的时间窗、原 ASR 词（`orig_text`）与 `dialect.rewrite` 川话改写目标词（`target_text`）取自 `probe_manifest.json` 实测记录：

| 句 ID | 探针时间窗(ms) | 原 ASR 词 `orig_text` | 川话改写目标 `target_text` |
|---|---|---|---|
| A1 | 230–1720 | 关琴不要 | 关琴莫要 |
| A2 | 1950–8500 | 老二跟你说话呢 | 老二跟你说话噻 |
| A3 | 8830–9540 | 聋了 | 聋了嗦 |
| B1 | 130–3320 | 宝姐好久没跟你好好聊聊天了最近怎么样 | 宝姐好久没跟你摆龙门阵咯最近啷个样 |
| B2 | 3450–7020 | 这部改嫁屠夫后我把日子过红火了就是我导演 | 这部改嫁屠夫后我把日子过红火了就是我导演嘞 |
| B3 | 7290–13050 | 拍摄时最难的就是隐忍戏表面默默承受委屈内心憋着一股劲 | 拍勒时候最难嘞就是隐忍戏表面不吭声受委屈心头憋着一股劲 |
| B4 | 13190–17660 | 这个情绪分寸很难把握距离梁秀琴连生两个女儿遭婆家嫌弃 | 勒个情绪分寸好难把握剧头梁秀琴连生两个女儿遭婆家嫌弃 |
| B5 | 17790–22180 | 丈夫更在他生产期间背叛婚姻他带着两个孩子离婚 | 丈夫还在她生娃儿嘞时候背叛婚姻她带起两个娃儿离婚 |

  - **探针 A2 时间窗宽窗说明**：探针阶段实验中心 `highlight.transcribe` 尚未绑定 `whisper-vad`（Silero VAD 模型），Whisper `CueMode`（`-ml 60 -sow`）跨静音合并把 A2 切成 `1950–8500ms`（6.55s 宽窗，含长段停顿）却对应 7 字目标词 `老二跟你说话噻`。正式模型中心基准现已为 `highlight.transcribe` 绑定 `whisper-vad`（Silero VAD 分句），正式基准素材 A 的句段切分会更贴近真实发声边界（句数可能不再等于探针的 3 句）；好在二次 ASR CER 是对**整段拼接文本**计算编辑距离（不受分句粒度影响），音色余弦则按时间重叠匹配干净演员参考计算，跨分句粒度仍可比。B 段川话改写真实地道（摆龙门阵、啷个、嘞、勒个、剧头、生娃儿、带起）。
- **评测修正一：Whisper 听写川话常输出繁体，CER 必须先做 OpenCC `t2s`**。首轮未做繁简归一时，ASR 把川话识别成繁体（如 `關琴模樣`、`龍了嗦`），直接算字符编辑距离把繁简差异误算为错字，普遍虚增 CER 10–30 个百分点。本节全部数字均已用 `opencc` `t2s` 繁转简 + 去标点空白 + 转小写后重算（正式报告 `post_effect_check.py` 与 `summarize_benchmark.py` 亦已同步接入 `t2s`）。
- **评测修正二：探针 `target_text` 本身继承了首轮 ASR 的疑似误听，A 段绝对 CER 不能全部归咎于合成模型**：
  - A1 原片上下文疑为「关起（门）不要…」，首轮 ASR 听成 `关琴不要`，LLM 顺词改成 `关琴莫要`。实测**未经任何 VC 的原始 Qwen 源语音**（`rawsrc_eric`/`rawsrc_uncle_ins`）念这段词，ASR 同样识别成 `管情模样`/`管琴魔幼`（A1 单句 CER 0.75–1.0）——模型按给定文本念了，但给定文本本身不是自然词，且后续 Whisper 又听回近音字。
  - A3 `聋了嗦` 仅 3 个字（原句窗口仅 710ms），错 1 个字 CER 即 0.333（如 `p1_textonly` 识别为 `聋了索`），识别为 `龙郎索`（`rawsrc_uncle_ins`）或 `弄得说`（`p1_instruct2`）时单句 CER 达 1.0。
  - A2 `老二跟你说话噻` 的句尾语气词 `噻` 常被识别为 `撒`/`咋`/`在` 或直接省略（8 字目标固定贡献 ~0.14 CER）。
  - **结论**：A 段 CER 含真值 ASR 噪声与 3–4 字超短句放大效应，**选型以 B 段长句 `CER_target`（11–15 字以上真实川话长句）为主可懂度证据，结合 A 段干净参考音色余弦、多说话人 margin/Top-1（不串人）、F0 区间以及速度/显存综合决策**；B 段文本干净，B 段 CER 是各变体真实发音清晰度的灵敏指标。

### 7.2 原声干净参考基线

- 原声干净参考 F0（`pyworld` harvest 浊音帧中位数）：`A1=420.0 Hz`、`A2=280.3 Hz`、`A3=295.6 Hz`（A2/A3 同属演员 2）；B 旁白男声各句约 106–128 Hz。三个干净说话人参考向量互余弦 `≤ 0.072`。
- 注意：**纯音色 VC 不等于保留源语音 F0 不动**——扩散式 VC 会把输出音高部分重塑到参考说话人的自然音域（见 §7.4 实测）。

### 7.3 单阶段 CosyVoice3 `instruct2` 四组提示词消融（`p1_*`）

| 变体 | 文本输入 / instruct | CER(t2s) 总 (A/B) | CER(对原词) | A句参考余弦 | A说话人余弦 | A margin 均/最小 | B参考余弦(最小) | A1/A2/A3 F0 (Hz) | 合成总耗时 | torch峰值分配(MiB) |
|---|---|---|---:|---:|---:|---|---|---|---:|---:|
| `p1_textonly` | `You are a helpful assistant. 请自然口语表达。<|endofprompt|>`（直接给川话目标词） | **14.0% (35.7%/11.3%)** | 32.0% | 0.330 | 0.348 | 0.276 / 0.250 | 0.868 (0.806) | 307.3 / 255.8 / 269.2 | 67.8s | 4290 |
| `p1_instruct2` | `You are a helpful assistant. 请用四川话表达。<|endofprompt|>`（与 `cosy3` 基线 instruct 相同，但词已改写） | **40.3% (42.9%/40.0%)** | 53.6% | 0.347 | 0.348 | 0.250 / 0.196 | 0.807 (0.770) | 193.6 / 258.0 / 256.4 | 73.6s | 4290 |
| `p1_pinyin` | `pinyin_text`（对 `啷` 等字内联 `[l][ǎng]` 注音）+ `请用四川话表达` instruct | **40.3% (42.9%/40.0%)** | 53.6% | 0.347 | 0.348 | 0.250 / 0.196 | 0.799 (0.770) | 193.6 / 258.0 / 256.4 | 75.2s | 4290 |
| `p1_strong` | `You are a helpful assistant. 请用地道四川话成都口音口语表达，语气自然。<|endofprompt|>` | **44.2% (64.3%/41.7%)** | 49.6% | 0.434 | 0.358 | 0.218 / -0.045 | 0.798 (0.773) | 339.0 / 257.0 / 264.6 | 79.2s | 4295 |

**单阶段探针结论**：
1. **强压川话口音 instruct 会严重损伤吐字清晰度（把字念糊）**：`p1_instruct2`（`请用四川话表达`）CER 高达 40.3%（B 段 40.0%），B3 被 ASR 听成 `拍列时候嘴难内疚是阴暗席标面不吭声手微曲行头别坠已孤警`（单句 CER 0.63），A1 F0 掉到 193.6 Hz。把 instruct 加强成地域口音描述（`p1_strong`）不仅没救回清晰度（CER 44.2%，B 段 41.7%），还出现 **`A margin_min = -0.045`（最差一句声纹被判成另一说话人，发生串人）**。给 `啷` 加内联拼音（`p1_pinyin`）也完全没有改善（CER 同为 40.3%），证明瓶颈不在多音字提示，而在「用文本指令强扭声学前缀发音」这一机制本身。
2. **`p1_textonly`（只要求「自然口语表达」，不指定口音标签）全面胜出**：
   - **CER 14.0%（B 段仅 11.3%）**，在全部 22 个合成变体中最低（第二名 `cosyvc_uncle_ins` 总 CER 19.4% / B 14.8%）。例如 B3 反向 ASR 为 `拍了时候最难累就是隐忍戏表面不吭声受委屈心头憋着一股劲`（单句 CER 仅 0.07），川话方言词 `隐忍戏`、`受委屈`、`心头`、`一股劲` 与 LLM 改写几乎逐字吻合。
   - **防串人最稳**：A 说话人 margin 均值 0.276、**最小值 0.250 为全部变体最高**（其余变体最小 margin 最高仅 0.209），没有一句被判成其他角色；B 段干净参考余弦均值 **0.868**（最低 0.806）也是全场最高之一。
   - **音色绝对余弦的诚实取舍**：`p1_textonly` 的 A 句段干净参考余弦均值 `0.330` 低于 `p1_strong` 的 `0.434` 和级联方案的 `0.44–0.45`（A 短句 CAM++ 噪声大、且自然口语 instruct 下语气更平和）。它是「单阶段不改声学前缀结构、靠原声 prompt 直接克隆」路线里**可懂度最高、最快、音色归属不串人**的折中点。
   - **最快**：8 句纯合成仅 67.8s（其余单阶段 73.6–79.2s，级联总耗时 114–248s），torch 峰值分配约 4290 MiB。
   - **机理一句话**：把「川话词汇与句式」交给上游 LLM 改写（`摆龙门阵/啷个样/拍勒时候` 等方言词本身携带强烈方言语音线索），让 CosyVoice3 用原演员音色「自然念这段方言词」，不再强迫它同时模仿原声普通话调值又强扭成川话腔。

### 7.4 级联变体（18 组：6 源预置 × 3 种 VC 配置，另附 6 组 VC 前原始源音）

级联统一使用 LLM 川话改写 `target_text` 作为源合成文本；纯音色 VC 阶段 `convert_style=False`（Seed-VC）或 `frontend_vc`+`token2wav`（CosyFlow），音色参考切片来自原片干净人声轨（不参考源 TTS 的音色）。Seed-VC 两档配置为 `c0.7_0.7`（ICFG=0.7, SCFG=0.7）与 `c0.5_1.0`（ICFG=0.5, SCFG=1.0）。

#### 18 个级联合成变体总表（按总 CER 升序）

| 变体 | CER(t2s) 总 (A/B) | CER(对原词) | A句参考余弦 | A说话人余弦 | A margin 均/最小 | B参考余弦(最小) | A1/A2/A3 F0 (Hz) | 源合成+VC=总耗时(s) | 源/VC torch峰值分配(MiB) |
|---|---|---:|---:|---:|---|---|---|---|---|
| `cosyvc_uncle_ins` | 19.4% (57.1%/14.8%) | 34.4% | 0.446 | 0.402 | 0.292 / 0.184 | 0.871 (0.852) | 306.1 / 313.5 / 324.1 | 214.8+33.1=247.9 | 4224/4079 |
| `p3_uncle_ins_c0.7_0.7` | 21.7% (35.7%/20.0%) | 32.8% | 0.440 | 0.410 | 0.198 / 0.111 | 0.760 (0.682) | 324.5 / 278.2 / 296.9 | 214.8+13.4=228.2 | 4224/2860 |
| `p3_uncle_ins_c0.5_1.0` | 21.7% (42.9%/19.1%) | 33.6% | 0.453 | 0.435 | 0.274 / 0.209 | 0.750 (0.662) | 332.1 / 277.8 / 293.7 | 214.8+13.0=227.8 | 4224/2861 |
| `cosyvc_vivian_tag_ins` | 26.4% (50.0%/23.5%) | 36.8% | 0.375 | 0.335 | 0.237 / 0.087 | 0.871 (0.831) | 351.3 / 281.9 / 244.5 | 111.8+30.0=141.8 | 4182/4049 |
| `cosyvc_eric` | 27.1% (50.0%/24.3%) | 36.8% | 0.425 | 0.425 | 0.263 / 0.116 | 0.826 (0.776) | 273.7 / 306.5 / 312.0 | 102.4+31.8=134.2 | 4196/4054 |
| `p3_eric_c0.7_0.7` | 28.7% (42.9%/27.0%) | 40.8% | 0.379 | 0.381 | 0.182 / 0.034 | 0.741 (0.704) | 139.9 / 251.4 / 364.1 | 102.4+22.9=125.3 | 4196/2853 |
| `p3_eric_c0.5_1.0` | 28.7% (42.9%/27.0%) | 38.4% | 0.385 | 0.397 | 0.245 / 0.150 | 0.736 (0.701) | 140.4 / 250.5 / 364.6 | 102.4+12.3=114.7 | 4196/2860 |
| `p3_vivian_tag_ins_c0.7_0.7` | 33.3% (78.6%/27.8%) | 42.4% | 0.289 | 0.280 | 0.179 / 0.131 | 0.803 (0.776) | 137.9 / 296.7 / 265.2 | 111.8+12.8=124.6 | 4182/2861 |
| `p3_vivian_tag_ins_c0.5_1.0` | 34.9% (85.7%/28.7%) | 44.8% | 0.315 | 0.304 | 0.193 / 0.115 | 0.795 (0.767) | 141.1 / 295.0 / 267.3 | 111.8+12.5=124.3 | 4182/2859 |
| `cosyvc_uncle_tag` | 39.5% (64.3%/36.5%) | 48.0% | 0.415 | 0.376 | 0.228 / 0.025 | 0.848 (0.792) | 317.3 / 351.5 / 296.0 | 180.7+31.2=211.9 | 4191/4052 |
| `cosyvc_vivian_tag` | 39.5% (71.4%/35.6%) | 50.4% | 0.335 | 0.308 | 0.211 / 0.073 | 0.827 (0.774) | 319.9 / 283.0 / 286.4 | 103.2+30.9=134.1 | 4182/4047 |
| `cosyvc_serena_ins` | 41.9% (71.4%/38.3%) | 52.8% | 0.327 | 0.295 | 0.183 / 0.060 | 0.837 (0.795) | 346.1 / 292.7 / 257.4 | 177.0+31.3=208.3 | 4201/4057 |
| `p3_uncle_tag_c0.7_0.7` | 41.9% (57.1%/40.0%) | 48.8% | 0.377 | 0.364 | 0.161 / -0.043 | 0.773 (0.725) | 285.8 / 302.3 / 337.6 | 180.7+13.1=193.8 | 4191/2860 |
| `p3_serena_ins_c0.7_0.7` | 43.4% (78.6%/39.1%) | 54.4% | 0.360 | 0.377 | 0.203 / 0.118 | 0.794 (0.707) | 286.1 / 240.7 / 291.2 | 177.0+12.6=189.6 | 4201/2857 |
| `p3_vivian_tag_c0.7_0.7` | 43.4% (71.4%/40.0%) | 54.4% | 0.327 | 0.336 | 0.183 / 0.165 | 0.748 (0.728) | 137.1 / 239.2 / 278.0 | 103.2+12.9=116.1 | 4182/2856 |
| `p3_vivian_tag_c0.5_1.0` | 43.4% (71.4%/40.0%) | 54.4% | 0.320 | 0.317 | 0.188 / 0.173 | 0.741 (0.711) | 133.1 / 239.0 / 278.1 | 103.2+12.8=116.0 | 4182/2861 |
| `p3_uncle_tag_c0.5_1.0` | 45.0% (71.4%/41.7%) | 50.4% | 0.424 | 0.400 | 0.175 / 0.042 | 0.765 (0.710) | 300.9 / 305.5 / 338.5 | 180.7+13.0=193.7 | 4191/2855 |
| `p3_serena_ins_c0.5_1.0` | 46.5% (100.0%/40.0%) | 57.6% | 0.367 | 0.381 | 0.203 / 0.079 | 0.786 (0.700) | 305.6 / 243.2 / 299.3 | 177.0+12.3=189.3 | 4201/2861 |

#### 6 组第一阶段源语音（未做 VC 前）实测

| 源变体 | CER(t2s) 总 (A/B) | A1/A2/A3 F0 (Hz) | B句F0中位(Hz) | 源合成总耗时 | torch峰值分配(MiB) |
|---|---|---:|---:|---:|---:|
| `rawsrc_eric` | 21.7% (50.0%/18.3%) | 122.2 / 187.0 / 194.6 | 157 | 102.4s | 4196 |
| `rawsrc_uncle_ins` | 20.9% (50.0%/17.4%) | 194.3 / 203.4 / 168.6 | 129 | 214.8s | 4224 |
| `rawsrc_vivian_tag_ins` | 23.3% (50.0%/20.0%) | 240.9 / 245.7 / 212.1 | 245 | 111.8s | 4182 |
| `rawsrc_vivian_tag` | 37.2% (57.1%/34.8%) | 226.8 / 261.9 / 211.2 | 242 | 103.2s | 4182 |
| `rawsrc_uncle_tag` | 36.4% (57.1%/33.9%) | 161.4 / 256.3 / 232.3 | 144 | 180.7s | 4191 |
| `rawsrc_serena_ins` | 38.8% (50.0%/37.4%) | 237.2 / 236.5 / 191.6 | 243 | 177.0s | 4201 |

#### 源预置与 Qwen3 原生方言标签配置对照（解释音色与清晰度差异根因）

查绑定权重 `qwen3-tts-cv/config.json` 原生 `talker_config.spk_is_dialect`：`serena/vivian/uncle_fu/ryan/...` 均为 `false`（母语为普通话），只有 `eric: "sichuan_dialect"` 与 `dylan: "beijing_dialect"` 原生开启方言 codec 标记。`worker_sc_source.py` 的 `SOURCE_PRESETS` 每次都显式写入 `tc.spk_is_dialect[speaker] = "sichuan_dialect"`（`use_tag=True`）或 `False`（`use_tag=False`），并在 `finally` 恢复原值（原本无该键则 `pop` 删除）；`torch.manual_seed(20261224)` 在**每一句**合成前重置：

| 预置 key | 底层 speaker | `spk_is_dialect` 临时覆盖 | instruct 文本 |
|---|---|---|---|
| `eric` | `Eric` | `False`（覆盖了原生 `"sichuan_dialect"`） | `用自然地道的方言口语说这句话。` |
| `vivian_tag` | `Vivian` | `"sichuan_dialect"` | `""`（空 instruct） |
| `vivian_tag_ins` | `Vivian` | `"sichuan_dialect"` | `用四川话口语表达。` |
| `uncle_tag` | `Uncle_Fu` | `"sichuan_dialect"` | `""`（空 instruct） |
| `serena_ins` | `Serena` | `False` | `请用四川话表达。` |
| `uncle_ins` | `Uncle_Fu` | `False` | `请用四川话表达。` |

#### 级联探针关键机理与选型结论

1. **纯音色 VC 确实把音高区间拉回参考说话人，但源音基频落点仍有残余影响**：`uncle_ins` 源音 F0 为 194.3 / 203.4 / 168.6 Hz，经 Seed-VC `c0.5_1.0` 转换后 A2/A3 F0 变为 **277.8 / 293.7 Hz**，与原女声实测 **280.3 / 295.6 Hz** 几乎一比一贴合（A1 为 332.1 Hz）；经 CosyFlow VC 后 A1/A2/A3 F0 为 **306.1 / 313.5 / 324.1 Hz**（全部进入女声区间，略高于 A2/A3 原声）。相反，若源用男声 `eric`（A1 源 F0 122.2 Hz），Seed-VC 后 A1 F0 仍只有 **140.4 Hz**（女声台词被压成男基频，A 句余弦仅 0.385），`vivian_tag` 系源经 Seed-VC 后 A1 F0 也掉到 **133–141 Hz** 男低音区间且 A 句余弦仅 0.29–0.32（源参考短句与 codec 音色串扰导致目标说话人特征跑偏）。因此「选基频高且川话咬字清晰的源」对 VC 保女声至关重要。
2. **文本 instruct 对源清晰度至关重要**：同为 `Uncle_Fu` 开方言标签，纯标签无文本 instruct 的 `uncle_tag` 源 CER 36.4%（VC 后 39.5–45%），远差于加 `请用四川话表达。` 且不开标签的 `uncle_ins`（源 CER **20.9%**，VC 后 19.4–21.7%）。`serena_ins` 源 CER 38.8%，VC 后 A3 甚至吐出英文 `Lona saw`（单句 CER 2.33），直接淘汰。
3. **Seed-VC 引导系数选 `ICFG=0.5, SCFG=1.0`**：在 `uncle_ins` 源上，`c0.5_1.0` 相比默认 `c0.7_0.7` 总 CER 持平（21.7%），但 A 句参考余弦更高（0.453 vs 0.440）、A 说话人余弦更高（0.435 vs 0.410）、margin 均值/最小值全面更高（**0.274 / 0.209** vs 0.198 / 0.111）、F0 更贴原女声。方向符合 Seed-VC 参数语义：降低内容/可懂度约束权重（ICFG 0.5）可减少对源说话人内容的照抄，提高说话人相似度引导（SCFG 1.0）强化目标音色注入。
4. **两条级联统一用 `uncle_ins` 做源，构成「同源只换 VC 后端」的干净对照**：
   - **Seed-VC VC（`scseedvc`）优势在速度与显存**：VC 阶段仅 **13.0s / torch 峰值分配 2861 MiB**，相比 CosyFlow VC 的 **33.1s / 4079 MiB** 快约 **2.5 倍**、张量峰值分配少约 **1.2 GB**；A 句参考余弦 0.453、margin_min 0.209 略高，F0 最贴原声。代价是 B 段音色余弦 0.750（最低 0.662）明显低于 CosyFlow 的 0.871（最低 0.852），CER 21.7% 略逊于 CosyFlow 的 19.4%，且受 **GPL-3.0** 许可与 22.05kHz 原生输出采样率上限约束。
   - **CosyFlow VC（`sccosyvc`）优势在音色还原上限、长句清晰度与许可证**：B 段音色余弦 **0.871（最低 0.852）** 在全部 22 个合成变体中最高，B 段 CER **14.8%**（总 19.4%）在级联方案中最低，代码与权重均 **Apache-2.0**、原生 24kHz 输出。代价是 VC 阶段更慢更吃显存。
   - **为什么不给 `sccosyvc` 单独选更快的 `eric` 源**（`cosyvc_eric` 总耗时 134.2s 比 `cosyvc_uncle_ins` 的 247.9s 快约 1.85 倍，因为 `eric` 源合成 102.4s vs `uncle_ins` 214.8s）：`cosyvc_eric` 的 B 余弦 0.826、A 余弦 0.425、CER 27.1% 全面逊于 `cosyvc_uncle_ins`（0.871 / 0.446 / 19.4%）。统一 `uncle_ins` 使两条级联唯一变量只剩 **VC 后端（Seed-VC vs CosyFlow）**，公平回答「哪个 VC 更保音色」；同时把 `uncle_ins` 源合成较慢（探针 8 句 214.8s，含逐句自回归解码）与 `eric` 快 2.1 倍的备选方案如实记录——若业务后续更看重吞吐，只需把 `route_sccosyvc.go` / `route_scseedvc.go` 中 `steps[0].speaker` 改为 `"eric"` 单常量即可切换。

### 7.5 探针结论正式落到代码的最终参数

| 路线 | 落地的代码改动 | 关键参数值 | 依据（探针变体实测） |
|---|---|---|---|
| `scclone` | `route_scclone.go` 指定 `steps: [{scene: "dialect.tts-clone", style: "sichuan_natural"}]`；三处 `dialectStyleValid`（`runtimejobs/dialect_contract.go`、`integration/runtime_dialect_types.go`、`engine/modelclient/runtime_dialect_types.go`）同步放行 `sichuan_natural`；`cosy3/worker.py` `build_instruct` 仅对 `dialect=="sichuan" and style=="sichuan_natural"` 返回专属 instruct | `You are a helpful assistant. 请自然口语表达。<|endofprompt|>`；每句提示音由原声 `source.wav` 经 `slice_segment_prompt`（邻居边界保护、1.2s 下限、8s 上限）切片 | 探针 `p1_textonly`：CER 14.0%（B 11.3%）最低、A margin_min 0.250 最高不串人、B 余弦 0.868、速度最快 67.8s |
| `scseedvc` | `route_scseedvc.go` `steps[0].speaker` 改为 `"uncle_ins"`；`scseedvc/worker_vc.py` 改 `ICFG = 0.5`、`SCFG = 1.0`（`DIFFUSION_STEPS` 保持 25） | 源 `Uncle_Fu`（`use_tag=False`）+ `请用四川话表达。`；Seed-VC `convert_style=False`，`refOrigVocals: true` 用原片人声做音色参考 | 探针 `p3_uncle_ins_c0.5_1.0`：A_seg 0.453、A_spk 0.435、margin 0.274/0.209、F0 [332.1, 277.8, 293.7] 最贴原女声、CER 21.7%，VC 仅 13s / 2.86GB |
| `sccosyvc` | `route_sccosyvc.go` `steps[0].speaker` 改为 `"uncle_ins"`（`sccosyvc/worker_vc.py` 纯音色 VC 参数不变） | 与 `scseedvc` 完全相同的源语音阶段；CosyFlow `frontend_vc`+`token2wav` 纯音色转换，`refOrigVocals: true` | 探针 `cosyvc_uncle_ins`：B 余弦 0.871 全场最高、CER 19.4%（B 14.8%）、A_seg 0.446、margin 0.292/0.184；与 `scseedvc` 共源构成纯 VC 后端对照 |

---

## 8. 第七条川话保音色路线 `vevo2`：Vevo2 四通道解耦完整落地与非商业研究对照

> **许可红线（再次强调）**：`RMSnow/Vevo2` 模型权重为 **CC BY-NC-ND 4.0**（署名-非商业性使用-禁止演绎）。短剧台词川话改写并合成语音属于演绎创作且用于商业短剧场景，**商业产品严禁集成、严禁随正式安装包分发、严禁对外提供商业服务**。本节与 `vevo2` 代码仅存在于研究分支 `feature/dialect-conversion` 的非商业研究对照实验中，用于回答一个核心科学问题：**如果把「内容、韵律、口音风格、音色」在模型结构上彻底拆开（而不是像 ICL/VC 那样共用一个声学或说话人前缀），能否同时拿到最高原音色相似度与最高川话可懂度？** 评分卡 `ROUTE_LICENSE["vevo2"]` 强制 `lic_sub = 0.0`；若后续决定淘汰，`remove_dialect_routes.py --routes vevo2` 可一键从模型中心删净代码、权重、组件、venv、清单与绑定。

### 8.1 Vevo2 通道解耦机制与官方 prompt / codec 逐行核对

对照 `Amphion-main/models/svc/vevo2/vevo2_utils.py` 与官方推理示例核实，本课题「保原演员音色 + 说川话改写台词」精确对应官方 **`vevo2_melody_control`** 调用形态：

- **四路输入各归其位**：
  - `target_text = 川话改写台词`（内容通道文本条件）；
  - `prosody_wav_path = 原声片段 orig_seg`（韵律 `pr` 码本，来自原演员节奏与停顿，`prosody_target_duration_mode` 控制按目标窗口 `win` 或字数比 `text_ratio` 重采样 `pr` 帧数）；
  - `style_ref_wav_path = 川话参考音频`、`style_ref_wav_text = 川话参考文本`（口音/风格 `content_style` 通道，提取**移调后**色度图 `chroma` 做音高偏移 `pitch_shift` 对齐目标音区，而 **Whisper 特征坚持从「未移调」原音频提取** `use_shifted_wav_to_extract_whisper=False`——本仓库 `worker.py` 的 `_get_style_cs` 在 `shift != 0` 与 `shift == 0` 两条分支均与此一致，已逐行核对无偏差）；
  - `timbre_ref_wav_path = 原演员音色参考`（由 `cs_tok` 量化出的 `cs` 内容-音色码在 continuation prompt 尾部提供说话人条件）。
- **官方 chat prompt 拼装**（`follow_prosody=True`）：
  - system 提示固定为 `User will provide you with a text. Please first generate a good prosodic instruction, then vocalize the text based on it.`；
  - `input_text = style_text + " " + target_text`；
  - 用户序列 = `gen_chat_prompt(input_text, True, use_prosody)` + `<|prosody_start|>` + `style_pr` + `prosody_pr` + `<|prosody_end|>` + `<|content_style_start|>` + `style_cs` 码块；演员自身的音色条件不走 AR prompt，而是在扩散阶段以 `timbre_cs_codes`（拼在 AR 生成的 `gen_cs_codes` 之前经 `cond_emb`）与 `timbre_ref_mels`（`prompt`）注入 FM。
- **官方默认采样/流匹配超参与本仓库默认一致**：`top_k=25, top_p=0.8, temperature=1.0, min_new_tokens=15, flow_matching_steps=32`；Flow-Matching `cfg=1.0, rescale_cfg=0.75`。`fm_cfg=0.0` 在 r1 被实测证明会摧毁音色（见下表 `v_tts_s1_fm16_cfg0` 的 `cosFull` 从 0.85+ 崩到 0.36），后续调参一律禁用 `fm_cfg=0`。
- **音色参考来源与显存基线**：`timbre_ref_mode` 支持 `segment`（当前句原声）/ `window` / `reference`（干净人声参考）。AR 主干按 `bfloat16` 加载，`medium.pt` Whisper 特征提取器默认 `fp32`（权重约 3.08 GB，是 `max_seg_peak_alloc_mib ≈ 6646 MiB` 的主要来源之一，r2 专设 `whisper_dtype="bf16"` 对照组验证能否在不掉点前提下省约 1.5 GB 显存）。

### 8.2 模型中心接入清单与台账可逆删除

严格遵循现有模型中心架构（协议 + 场景 + 契约 + 组件清单 + 监督器 profile + 引擎路由 + 台账 + 可逆钩子），`vevo2` 为第七条独立川话保音色路线：

- **场景 / 协议 / 引擎**：场景 `dialect.tts-vevo2`，协议 `dialect_tts_vevo2/v1`，`engine="vevo2"`；引擎侧 `extraScenes: {"dialect.rewrite"}`（先经模型中心 `dialect.rewrite` 做 LLM 川话改写，再调 `dialect.tts-vevo2` 合成），川话硬约束 `dialect == "sichuan"`、`speaker == ""`、风格 `sichuan_natural` 在 `engine/internal/dialect/route_vevo2.go`、`integration/runtime_dialect_vevo2.go`、`worker.py` 三层同时强制。
- **新增 8 个模型中心模型 ID（全部为本路线新加，台账 `models` 归属唯一）**：`vevo2-ar`、`vevo2-fm`、`vevo2-cs-tok`、`vevo2-pr-tok`、`vevo2-vocoder`、`vevo2-whisper`、`vevo2-sc-style`（川话风格参考音频池模型条目）、`py-runtime-vevo2`（独立 Python 运行时，`runtime.json` 记录 `python` 解释器绝对路径与 `sha256`）。**复用** `dialect.rewrite` 场景与 `qwen3tts` 路线注册的改写模型（`code_deps: ["qwen3tts"]`，故只删 `qwen3tts` 而保留 `vevo2` 会被依赖门禁拒绝）、以及基线 `demucs` / `whisper-asr` / `whisper-vad`。
- **组件与适配**：组件 `dialect-vevo2-runner`（版本 `1.0.0-dialect-vevo2-cuda`），主模型目录 `primaryDir="ar"`，`interpreterModel="py-runtime-vevo2"`，`extraDirs` 挂 `fm, cs, pr, voc, whisper, sc_style` 共 28 个预期文件基名；4 个含敏感子串的词表文件名在磁盘上以 `text-vocab.json` 等别名落盘（`stageRename` 映射回运行时名），模型 ID 与目录名均通过 `dashboard_snapshot_test.go` 禁用子串检查；监督器 hook `vevo2-supervisor-profile` 注册在 `cmd/dialect-runtime/main.go`。
- **台账与可逆删除**：`dialect_experiment_ledger.json` `routes.vevo2` 记录全部 8 个自有模型、1 个组件、1 个场景、1 个协议、11 个 `new_files`（已逐一核实磁盘存在）、5 个可逆 `hooks`（1 个带独立标记行的 `insert_after` + 4 个仅本路线占用的 `replace`），以及独立 `venvs/vevo2` 和实验目录；与 `patchset.py` 的 `ROUTES` / `HOOKS` 完全一致，支持 `python remove_dialect_routes.py --routes vevo2 --reason "..." --lab-root W:/QoderCN/dialect-lab --restart-lab` 单路线移除并保留审计记录，依赖它的后续路线（若有）须先删或 `--cascade-dependents`。

### 8.3 内层合成评测 Round 1（Clip B `spec_B_rich.json`，7 句）与关键现象

内层评测直接加载仓库 `vevo2/worker.py` 在固定片段集上合成，用模型中心 `highlight.transcribe`（Whisper + VAD + CueMode）回读转写，计算 Q85（满分 85 = 音色 30 + 方言可懂 25 + MOS 20 + 音高节奏 10）四维分解。`cos_tl` 是把每句拉伸到目标窗长后的 CAM++ 余弦，`cosFull` 是不拉伸原始合成段的 CAM++ 余弦（更接近生产链路——生产 `worker_common.build_timeline` 只在合成段超过槽位 `1.2×` 时才拉伸，比例在 `0.99–1.07` 的参数组合在生产中**0 拉伸**）。

| 内层配置 | 关键参数差异 | Q85 | 音色30 | 方言25 | MOS20 | 音高节奏10 | cos_tl | cosFull | CER(对改写目标) | CER(对原词) | F0相对误差中位 | 合成RTF | 均长比 | 极端句数 | 峰值alloc MiB |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `v_origpros_s1_win` | 原声韵律+`win`对齐, s1参考 | **69.66** | **29.15** | 16.21 | **14.86** | 9.44 | 0.806 | 0.884 | 0.252 | 0.392 | 0.039 | 1.49 | **1.019** | **0** | 6646 |
| `v_tts_s3_pitch` | 无原声韵律, s3参考, 音高偏移 | 68.16 | 25.41 | **20.20** | 13.70 | 8.85 | 0.739 | 0.857 | **0.092** | **0.258** | 0.080 | 1.59 | 1.125 | **0** | 6653 |
| `v_origpros_s3_text` | 原声韵律+`text_ratio`, s3参考 | 67.10 | 25.61 | 18.31 | 13.33 | **9.85** | 0.739 | **0.895** | 0.168 | 0.267 | **0.010** | **1.47** | 1.075 | **0** | 6646 |
| `v_tts_s3_base` | 无原声韵律, s3参考, 不偏移 | 65.34 | 24.44 | 17.89 | 14.63 | 8.38 | 0.721 | 0.847 | 0.185 | 0.308 | 0.114 | 1.69 | 1.252 | **0** | 6649 |
| `v_origtext_s1` | 不改写(`text_mode=orig`)+原声韵律 | 64.17 | 25.02 | 17.46 | 12.39 | 9.30 | 0.724 | 0.870 | 0.142 | **0.142** | 0.049 | 1.54 | 1.067 | **0** | 6646 |
| `v_origpros_s1_none` | 原声韵律但`duration_mode=none` | 64.07 | 25.32 | 16.63 | 12.81 | 9.30 | 0.723 | 0.868 | 0.235 | 0.325 | 0.049 | 1.48 | 1.067 | **0** | 6646 |
| `v_tts_closestf0` | TTS模式按F0最近选参考 | 59.27 | 21.32 | 18.10 | 10.60 | 9.25 | 0.651 | 0.821 | 0.177 | 0.308 | 0.053 | 1.94 | 1.544 | **0** | 6665 |
| `v_tts_s1_base` | 无原声韵律, s1参考 | 51.14 | 14.43 | 17.05 | 12.03 | 7.64 | 0.521 | 0.643 | 0.219 | 0.350 | 0.165 | 1.78 | 1.444 | **0** | 6673 |
| `v_tts_s1_fm16_cfg0` | `fm16 + fm_cfg=0` | 36.13 | 5.78 | 13.69 | 8.85 | 7.81 | 0.293 | 0.360 | 0.353 | 0.450 | 0.153 | 1.25 | 1.444 | **0** | 6673 |
| `v_origpros_s4_nopr` | 关 `prosody_style_prefix` | 35.57 | 11.33 | 7.26 | 9.56 | 7.41 | 0.432 | 0.635 | 0.714 | 0.700 | 0.181 | 1.33 | 0.754 | 2 | 6646 |
| `v_tts_s0_base` | s0 太乙真人参考 | 34.04 | 6.63 | 20.41 | 2.00 | 5.00 | 0.319 | 0.426 | 0.084 | 0.250 | 0.758 | 2.40 | 2.187 | 3 | 6714 |

对照基线（同一片段集、同一评测链）：`cosy3` 路线最佳内层配置 `scclone_neutral_base` 的 Q85 为 **67.787**（Tim 26.111、Dia 20.839、MOS 11.757、PR 9.08、cos 0.7511、CERt 0.042、合成 RTF 1.73）。

Round 1 得出 5 条明确机理结论，直接指导 Round 2 配置设计：

1. **韵律参考给「原声 `pr`」能同时救音色和音高，但必须配 `prosody_target_duration_mode="win"` 约束输出时长**：`v_origpros_s1_win` 拿下最高 Q85（69.66）、最高音色分（29.15，比 `cosy3` 最佳的 26.11 高 3 分，`cosFull` 达 0.884）与次高 MOS（14.86），均长比 1.019 几乎零拉伸。而不约束时长（`duration_mode=none`）或不用原声韵律（`prosody_source=none` 配 s1）时，模型会按川话参考自己的节奏自由发挥，均长比飙到 1.25–1.54，音色分跌到 14–25。
2. **纯 TTS 韵律模式（`prosody_source=none`）配 `use_pitch_shift=True` 可懂度最高**：`v_tts_s3_pitch` CERt 仅 **0.092**（远低于原声韵律路线的 0.17–0.25），方言分 20.20 追平 `cosy3`，Q85 68.16 也高于 `cosy3` 最佳。说明原声 `pr` 虽然锁住了原演员节奏与音色，但也把「普通话原声的音节时长/停顿分布」带进了川话新词，长词替换处容易念糊（如 `宝姐好久` 被带偏成 `发现嚎啸`）；纯风格韵律让模型按川话参考的自然韵律重新分音节，咬字更准。
3. **风格参考 `s0`（太乙真人官方示例，F0 ≈ 251.8 Hz）与短剧演员声线严重失配**：虽然 CERt 低到 0.084，但输出均长比 **2.19**（3 句极端时长）、F0 误差 **0.758**、音色余弦 0.32、MOS 2.0，直接淘汰。`s1`（MagicData 川话女声，F0 ≈ 247 Hz）在 `prosody_source=orig` 下表现极好，但在 `prosody_source=none` 下节奏失控（均长比 1.44），说明 **TTS 模式下参考自身的 `pr`/`cs` 时长先验对输出节奏影响极大**。
4. **`prosody_style_prefix` 与 FM `cfg=1.0` 不可动**：关掉 `prosody_style_prefix`（`v_origpros_s4_nopr`）CERt 飙到 0.714；把 FM `cfg` 降到 0（`v_tts_s1_fm16_cfg0`）音色余弦崩到 0.36。这两条负面消融封死了两条「想当然提速/简化」的岔路。
5. **两个必须在后续轮次交叉验证的评测偏差**：
   - **风格参考 3–7 的文本重叠偏差**：`refs.json` 中索引 3–7 的川话参考音频是用 CosyVoice3 合成的，而参考文本直接取自 **Clip B 本身的台词句子**（如 `宝姐…`、`这部改嫁屠夫后…`、`表面默默承受委屈…梁秀琴…`）。由于 Vevo2 的文本条件是 `[style_text, target_text]` 拼接，当 `style_ref_index=3/5` 时，`input_text` 的前缀与目标文本存在**字面重叠**（continuation 模型可能「顺着已读过的词往下接」），这会高估 s3/s5 在 Clip B 上的 CERt 与稳定性，**不能排除过拟合 Clip B**。因此所有候选默认参数必须同时在外部非重叠参考（0/1/2，`taiyizhenren` 与 MagicData 川话句）和独立片段（Clip A `spec_A_rich.json` 含 0.38s 极短窗 `聋了`，以及留出片段 Clip C）上交叉验证。
   - **Whisper 方言正字归一化推高 `CERt`**：回读 ASR 会把地道的 `啷个` 识别成普通话正字 `哪个`、把 `建` 识别成同音 `见`，同时能正确保留 `摆龙门阵`、`闷起`、`梁秀琴`。这部分 CER 是「ASR 正字偏好」而非合成错字，分析时需结合 `asr_concat` 人工抽查与 `CERo`/`cosFull` 交叉判断，不能盲目为压低 ASR CER 而牺牲川话地道度。

### 8.4 内层合成评测 Round 2（Clip B `spec_B_rich.json`，17 组）与提速/省显存工程验证

Round 2 围绕「时长硬上限（`max_out_dur_ratio`）」、「FM 扩散步数（32/24/16）」、「Whisper 特征精度（fp32/bf16）」、「采样温度/top-k」以及风格参考使用方式（省略参考文本、裁剪 `cs`、重复 `cs`）展开。17 组全部合成与回读成功（`cycle_status.json`: `synth_rc=0, eval_rc=0, evaluated=17`），`cycle` 门禁保证任何一组失败都不会静默把 ASR 0 文本按 `CERt=0` 计分（见 §3.4 与 §8.5 的 `inner_sweep_synth.py` 失败语义）。

> 带 `*` 的「合成RTF」为单次墙钟测量。本轮后半段恰逢同机另一会话的 Android 模拟器（`space-arena-lab` 的 `qemu-system-x86_64 -gpu host`，实测单进程持续占用约 4.7–5.4 个 CPU 核并产生 GPU 图形负载）与另一变异测试任务并发，**张量形状完全相同**的 `v2_op_s1_pad0`（287 codes / 32 步）与 `v2_op_s1_win_ctl`（286 codes / 32 步）单 token AR 耗时从约 62 ms/code 漂移到 113.5 ms/code，FM 从 16.6s 漂移到 35.8s。因此**后段配置的 RTF 绝对值被外部负载抬高**，不可直接横向比较；前段 `fm16`（7.2s FM）在模拟器干扰显著增大前测得，与 `fm24`（12.1s）、`fm32`（16.6s）形成干净阶梯。所有固定种子质量指标（`cos`、`CER`、`MOS`、`F0`、生成码数、时长比）与 `torch.cuda.max_memory_allocated` 不受墙钟争用影响，仍然有效。

| 内层配置 | 关键参数差异 | Q85 | 音色30 | 方言25 | MOS20 | 音高10 | cos_tl | cosFull | CERt | CERo | F0误差 | 合成RTF* | 均长比 | 最大长比 | alloc中位/峰值MiB | FM耗时s | 模型总耗时s |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `v2_tts_s3_pitch_cap125` | 无原声韵律,s3,音高偏移,max_out_dur_ratio=1.25 | **70.25** | 27.59 | 20.41 | 13.52 | 8.73 | 0.783 | 0.882 | 0.084 | 0.250 | 0.089 | 3.57* | 1.142 | 1.272 | 6647 / 6650 | 38.2 | 80.9 |
| `v2_op_s5_win` | 原声韵律+win, s5参考 | **69.36** | 27.75 | 17.05 | 14.87 | 9.69 | 0.776 | 0.867 | 0.218 | 0.317 | 0.021 | 1.75* | 1.023 | 1.042 | 6645 / 6646 | 18.4 | 39.7 |
| `v2_op_s3_win` | 原声韵律+win, s3参考 | **69.09** | 26.64 | 18.31 | 14.55 | 9.59 | 0.753 | 0.891 | 0.168 | 0.267 | 0.028 | 1.79* | 1.054 | 1.079 | 6645 / 6646 | 18.5 | 40.6 |
| `v2_op_s1_win_ctl` | 原声韵律+win, s1参考(r2对照) | **68.57** | 28.96 | 15.37 | 15.11 | 9.14 | 0.798 | 0.873 | 0.286 | 0.350 | 0.060 | 1.59* | 1.019 | 1.042 | 6645 / 6645 | 16.6 | 36.1 |
| `v2_op_s1_t08` | 原声韵律+win, s1, temperature=0.8 | **68.20** | 28.61 | 16.42 | 13.38 | 9.79 | 0.798 | 0.866 | 0.244 | 0.350 | 0.015 | 1.69* | 1.022 | 1.042 | 6645 / 6646 | 18.2 | 38.3 |
| `v2_op_s1_fm16_cfg1` | 原声韵律+win, s1, flow_matching_steps=16 | **67.96** | 29.23 | 14.95 | 14.77 | 9.01 | 0.799 | 0.867 | 0.302 | 0.367 | 0.069 | 1.11* | 1.019 | 1.042 | 6645 / 6646 | 7.2 | 25.1 |
| `v2_op_closestf0_win_pitch` | 原声韵律+win, closest_f0, 音高偏移 | **67.93** | 27.92 | 17.05 | 14.00 | 8.97 | 0.772 | 0.872 | 0.218 | 0.317 | 0.072 | 3.55* | 1.022 | 1.042 | 6646 / 6646 | 39.8 | 80.5 |
| `v2_op_s1_pitch` | 原声韵律+win, s1, 音高偏移 | **67.41** | 29.33 | 15.58 | 12.96 | 9.54 | 0.827 | 0.877 | 0.277 | 0.367 | 0.032 | 1.73* | 1.014 | 1.034 | 6647 / 6647 | 17.7 | 39.2 |
| `v2_op_s1_fm24_cfg1` | 原声韵律+win, s1, flow_matching_steps=24 | **67.35** | 28.86 | 15.37 | 13.77 | 9.35 | 0.794 | 0.875 | 0.286 | 0.350 | 0.046 | 1.40* | 1.019 | 1.042 | 6645 / 6646 | 12.1 | 31.7 |
| `v2_op_s1_whbf16` | 原声韵律+win, s1, whisper_dtype=bf16 | **67.16** | 28.86 | 14.74 | 13.95 | 9.61 | 0.802 | 0.868 | 0.311 | 0.392 | 0.027 | 1.74* | 1.014 | 1.034 | 5171 / 6582 | 17.7 | 39.4 |
| `v2_op_s1_pad0` | 原声韵律+win, s1, prosody_pad_ms=0 | **67.06** | 28.16 | 17.68 | 11.57 | 9.65 | 0.783 | 0.875 | 0.193 | 0.292 | 0.024 | 3.10* | 1.023 | 1.042 | 6645 / 6646 | 35.8 | 70.3 |
| `v2_op_s1_topk5_t09` | 原声韵律+win, s1, top_k=5, temp=0.9 | **66.83** | 27.67 | 16.00 | 13.62 | 9.55 | 0.770 | 0.849 | 0.261 | 0.383 | 0.032 | 1.85* | 1.022 | 1.042 | 6645 / 6646 | 19.7 | 41.8 |
| `v2_op_s1_pitch_dur105` |  | **64.40** | 25.24 | 16.21 | 13.55 | 9.40 | 0.725 | 0.849 | 0.252 | 0.342 | 0.042 | 1.91* | 1.072 | 1.116 | 6647 / 6647 | 16.7 | 43.3 |
| `v2_tts_s1_pitch_cap125` | 无原声韵律,s1,音高偏移,cap=1.25 | **55.78** | 19.79 | 14.32 | 13.68 | 8.00 | 0.619 | 0.713 | 0.328 | 0.433 | 0.140 | 3.38* | 1.193 | 1.272 | 6648 / 6651 | 31.6 | 76.5 |
| `v2_op_s1_nostyletext` | omit_style_ref_text=True | **52.43** | 18.11 | 16.42 | 9.60 | 8.30 | 0.571 | 0.750 | 0.244 | 0.350 | 0.119 | 1.92* | 1.374 | 1.892 | 6645 / 6694 | 17.9 | 43.4 |
| `v2_op_s1_trim_max64` | trim_style_silence=True, style_ref_max_codes=64 | **46.14** | 14.03 | 14.32 | 9.14 | 8.65 | 0.486 | 0.661 | 0.328 | 0.433 | 0.095 | 2.51* | 1.845 | 2.419 | 6646 / 6667 | 20.3 | 56.9 |
| `v2_op_s1_repeat2` | style_cs_repeat=2 | **34.38** | 12.61 | 7.51 | 9.26 | 5.00 | 0.469 | 0.698 | 0.613 | 0.667 | 0.542 | 2.11* | 1.468 | 2.169 | 6645 / 6671 | 20.2 | 47.7 |

（`alloc中位/峰值` 取 7 句各自 `torch.cuda.max_memory_allocated` 的中位数与最大值；`cos_tl` 是拉伸到窗口后的段 CAM++ 余弦，`cosFull` 是不拉伸原始合成段余弦。）

#### Round 2 核心结论

1. **新总分第一：`v2_tts_s3_pitch_cap125`（Q85 = 70.25）超过原声韵律冠军（69.66）与 `cosy3` 最佳基线（67.79）**。
   - 与 r1 同一分支未设 1.25 上限的 `v_tts_s3_pitch`（Q85 68.16，`cos_tl` 0.739，最大长比 1.347）相比，仅加入 `max_out_dur_ratio=1.25` 就让 `cos_tl` 从 0.739 升到 **0.783**、`cosFull` 从 0.857 升到 **0.882**、音色分从 25.41 升到 **27.59**，同时保持 `CERt` **0.084**、`Dia` **20.41**、均长比 **1.142**（最大 1.272）。
   - 机理：`prosody_source="none"` 让 AR 按川话参考自然分音节（`CERt` 0.084 远低于原声韵律的 0.25–0.29），但少数句会自由延展到 1.35–1.62× 窗口；`max_out_dur_ratio=1.25` 抑制极端长尾后，后续时间对齐拉伸率更贴近 1.0，时间拉伸失真减少，CAM++ 与 MOS 同时受益。
   - 反向对照 `v2_tts_s1_pitch_cap125`（同参数只把参考换成 `s1`）Q85 暴跌到 **55.78**（`cos_tl` 0.619，`CERt` 0.328）：TTS 模式下低基频参考 `s3`（F0 ≈ 98.6 Hz，接近演员原声区）远比 247 Hz 女声参考 `s1` 稳。**但 `s3` 存在与 Clip B 台词的文本重叠，70.25 是否能在无重叠片段复现，必须靠 §8.5 的 Clip A 交叉验证判定**。
2. **`flow_matching_steps=16`（`fm16`）是近乎无损的大幅提速开关**：`v2_op_s1_fm16_cfg1` 相对同配置 `v2_op_s1_win_ctl`（32 步）：
   - FM 耗时 **16.6s → 7.2s（-56.6%）**，7 句模型总耗时 **36.1s → 25.1s（约 -30.5%）**；
   - `cos_tl` **0.799 vs 0.798**（持平）、`Tim` **29.23 vs 28.96**（略升）、均长比 **1.019 / 最大 1.042 完全一致**；Q85 67.96 vs 68.57 的 0.61 分差异来自 `CERt` 0.302 vs 0.286 的个别同音字回读波动。
   - 中间档 `fm24`（24 步）FM 耗时 12.1s、Q85 67.35，速度收益与质量均不如 `fm16` 划算。
3. **`whisper_dtype="bf16"` 可省约 1.46 GB 稳态显存，且几乎不伤音色，但必须用 `autocast` 与启动期加载两个工程修正**：
   - 显存收益：稳态句 `peak_alloc` 中位数从 **6645 MiB 降到约 5155–5187 MiB**（省 **约 1.47 GB**，-22.2%）；`cos_tl` **0.802 vs 0.798**、`Tim` **28.86 vs 28.96** 基本无损（Q85 67.16 vs 68.57 的落差同样主要来自首句 `CERt` 回读波动）。
   - **坑 1（bf16 直接转换报 `RuntimeError: expected scalar type Float but found BFloat16`）**：OpenAI Whisper `model.py` 自定义 `LayerNorm.forward` 里写的是 `super().forward(x.float()).type(x.dtype)`——非 autocast 环境下输入被强转回 fp32，而 `.to(bf16)` 已把 `weight` 变成 bf16，`F.layer_norm` 直接拒绝混合精度。修复：`embed_audio` 调用包在 `torch.autocast(device_type="cuda", dtype=torch.bfloat16, enabled=(want_dtype == torch.bfloat16))` 中，让 autocast 统一处理 LayerNorm 权重精度。
   - **坑 2（运行中途切换精度导致首段显存峰值不降）**：最初 `load_vevo2_bundle` 固定按 fp32 加载 Whisper 并在启动时预计算全部风格参考特征，首段再 `.to(bf16)` 时 PyTorch 分配器在释放 fp32 块前先分配 bf16 块，导致首段峰值仍达 6582 MiB（其余句 5155–5187）。第二轮已改为 `load_vevo2_bundle(..., whisper_dtype=...)` **加载即 bf16** 并用 bf16 预热缓存，同时实验扫参脚本 `inner_sweep_synth.py` 按 `whisper_dtype` 分组 `load_key` 一次加载整组，彻底消除组内 dtype 切换与首段重复分配峰值。
4. **风格参考 `cs` 通道的三个「破坏性简化」被负向消融证伪**：
   - `omit_style_ref_text=True`（不给参考音频配文本）：均长比飙到 **1.374 / 最大 1.892**，MOS 跌到 9.60，Q85 52.43。说明 Vevo2 的 `content_style` 编码器依赖 `style_text + target_text` 的文本前缀对齐参考韵律边界，不能只给音频不给文本。
   - `trim_style_silence=True, style_ref_max_codes=64`（裁掉参考静音并截断 `cs` 码长）：均长比 **1.845 / 最大 2.419**、Q85 46.14。截断参考 `cs` 会破坏参考句的完整韵律-内容对应。
   - `style_cs_repeat=2`（把参考 `cs` 块重复两遍塞进 prompt）：均长比 **1.468 / 最大 2.169**、Q85 34.38、`F0` 误差 0.542，模型误以为要唱两遍旋律或拖长韵律，输出出现「呵呵呵」等幻觉填充。`style_cs_repeat` 必须恒为 1。
5. **其它参数细节**：
   - `orig` 韵律下 `use_pitch_shift=True`（`v2_op_s1_pitch` / `pitch_dur105`）虽然把 `cos_tl` 推高到 0.827、均长比压到 1.014，但 MOS 从 15.11 掉到 12.96 / 13.55（移调色度与原声 `pr` 冲突引入可感知的音高毛刺），得不偿失。
   - `prosody_pad_ms=0`（`v2_op_s1_pad0`）让 MOS 从 15.11 掉到 11.57，说明 `_slice_exact_bounded` 默认 60ms 边缘保护对保持韵律完整与 MOS 很有必要，保留默认 60。
   - 采样侧 `temperature=0.8`（68.20）或 `top_k=5, temp=0.9`（66.83）在 `orig` 韵律上均未超过 1.0 基线（受同音字回读波动主导）；r3 改在 TTS 高分分支上测低温与更紧时长上限（1.12/1.18/1.20/1.25）。

#### 8.4.1 极短窗（`win_sec < 1.28s`，`win_codes < 16`）比例化上限与下界修复

在内层测试中发现原参数化存在一个只在极短台词（如 0.38s 的「聋了」）触发的硬截断缺陷：

- **原公式缺陷**：`min_out_codes_floor` 默认 16 个 `content_style` 码（12.5 Hz，即 1.28s），而 `max_token_margin` 固定为 10。对于 `win_sec = 0.38s`（窗口仅 4.75 codes）且 `max_out_dur_ratio=1.25` 的窗口，旧逻辑给出 `floor_max = 12`、`max_codes = max(16, round(4.75*1.25)) = 16`——硬上限 16 codes 对应的音频时长（1.28s）竟是窗口（0.38s）的 **3.37 倍**，完全失去「按时长上限约束」的意义；而若把 `min_out_codes_floor` 直接改小，又会影响长句下界。
- **修复方案（只改 `win_codes < 16.0` 分支，`win_sec >= 1.28s` 逐点验证 0 差异）**：
  - 比例化 `margin = min(max_token_margin, max(2, round(win_codes * 0.25)))`，生成 `floor_max` 从 12 降为 6；`max_new_tok` 下界改为 `max(floor_max, round(win_codes * max_out_dur_ratio) + margin)`。
  - 硬切下界 `floor_codes` 在 `win_codes < floor_codes` 时收敛为 `min(floor_codes, max(6, round(win_codes)))`，再取 `max_codes = max(floor_codes, round(win_codes * max_out_dur_ratio))`。
  - 凡发生硬切（`sliced_hard=True`）且波形长度 > 0.1s，末尾追加 **30ms 线性淡出**（`fade_n = min(int(0.03*24000), y.size//4)`），消除硬切点的咔哒爆音（同时保护 MOS 的 discontinuity 子项）。
  - 数值等价性验证：在 `win_sec ∈ [1.28, 20.0]`、比例 `0.1/0.3/0.5/1.0/1.25/1.5/2.0/2.5/3.0` 全网格上与旧公式对比，输出 **0 处差异**；`0.38s` 窗口在 `ratio=1.25` 下 `(max_new_tok, max_codes)` 从旧的 `(16, 16)` 变为 `(8, 6)`，在 `ratio=2.5` 下从 `(22, 16)` 变为 `(14, 12)`。

### 8.5 共享机器测速与显存测量纪律（外部租户共存时）

实验期间宿主机并非独占，观察到两类非本实验进程负载：
1. `W:\QoderCN\space-arena-lab\android-sdk\emulator\qemu\windows-x86_64\qemu-system-x86_64.exe ... -gpu host`（另一会话的 Android 模拟器）：持续消耗约 4.7–5.4 个 CPU 核并占用 GPU 图形管线与部分显存。
2. 另一会话的 Flutter 变异测试（`msr-mutate-p11/run_flutter_mutations_p11.py`）间歇性拉起编译与测试进程。

由此确定五条测量纪律（写入文档以防后续误读基准表）：

1. **绝不杀外部进程**：`qemu-system-x86_64` 与 `msr-mutate` 属于其它会话的在跑工作，`lab_admin.stop_lab_processes()` 只匹配可执行路径或命令行含 `W:\QoderCN\dialect-lab` 的进程，绝不碰 `C:\isolated\apexgod`（18220–18222）或任何非本实验目录进程。
2. **质量与进程内显存指标免疫外部负载**：固定种子（`seed=20261225, seed_step=1, fm_seed_fixed=True`）下生成的音频内容、`CER`、CAM++ `cos`、NISQA/DNSMOS `MOS`、`F0` 误差不随 CPU/GPU 争用变化；`torch.cuda.max_memory_allocated`（报告中的 `torch_alloc_mib` / `peak_alloc_mib`）是**本进程私有显存峰值**，也不受外部进程显存波动影响，作为显存对比的**主指标**。
3. **整卡 `nvidia-smi` 峰值显存只作辅助参考**：GPU 处于 WDDM 模式，`nvidia-smi --query-compute-apps` 无法按进程拆分显存（显示 `[N/A]`），只能采全卡 `memory.used`；外部模拟器显存波动会抬高或压低 `peak_above_baseline_mib`，报告中必须同时给出 `baseline_mib` 与外部负载说明。
4. **墙钟耗时与 RTF 必须多轮重复或避开争用窗口**：AR 自回归逐 token 解码对 CPU 调度延迟极敏感（单步 kernel 小，CPU 被抢核会直接拉长 `ar_ms`），FM 也受 GPU 图形负载抢占影响。对比配置耗时须使用 `--group-suffix` 分组重复测量取中位数/最优区间，并在表格旁注明测量时的外部负载状态；绝不用单轮被抢占的 RTF 给路线判死刑或发金牌。
5. **Go 离线客户端与中心二进制必须同源同批**：`center-asr.exe` / `dialect-cli.exe` 内置 `RuntimeCapabilities` 重试（30 次失败后 Go panic，退出码 `rc=2`），若中心组件扫描瞬态 `incompatible` 或场景未绑定，CLI 会静默返回空 ASR 文本并触发 `intel_cer_15=0.0` 扣 11–15 分。正式评测前必须确认 `/api/integration/runtime-capabilities` 中 `dialect.rewrite`、`dialect.tts-vevo2`、`highlight.transcribe` 三者均为 `available`，且 `run_inner_cycle.py` 的 `evaluated == result_json_count` 与 `asr_err_global == ""` 门禁通过。

#### Round 2 逐组细表补充说明

上表最后一列「模型总耗时s」为 7 句 `model_ms` 之和（含 AR、FM、声码器与特征提取，不含模型加载与前后音频 IO 的准备开销）。Round 3 将在 TTS 高分分支（`s3/s5/closest_f0` + `cap 1.12–1.25`）上叠加 `fm16` 与 `whisper_dtype="bf16"`（启动期 bf16 加载版）检验能否把「Q85 70+」与「FM 减半 + 省 1.5GB 显存」同时拿下，并测试此前从未测过的 `prosody_source="style_ref"`（直接用川话参考韵律按窗口缩放，而非普通话原声韵律）。
