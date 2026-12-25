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

> **许可红线（再次强调）**：`RMSnow/Vevo2` 模型权重为 **CC BY-NC-ND 4.0**（署名-非商业性使用-禁止演绎）。短剧台词川话改写并合成语音属于演绎创作且用于商业短剧场景，**商业产品严禁集成、严禁随正式安装包分发、严禁对外提供商业服务**。本节与 `vevo2` 代码仅存在于研究分支 `feature/dialect-conversion` 的非商业研究对照实验中，用于回答一个核心科学问题：**如果把「内容、韵律、口音风格、音色」在模型结构上彻底拆开（而不是像 ICL/VC 那样共用一个声学或说话人前缀），能否同时拿到最高原音色相似度与最高川话可懂度？** 评分卡 `ROUTE_LICENSE["vevo2"]` 强制 `lic_sub = 0.0`；若后续决定淘汰，从仓库根执行 `python src/model_center/external/dialect/remove_dialect_routes.py --routes vevo2 --reason "..." --lab-root W:/QoderCN/dialect-lab` 可从模型中心删净代码、权重、组件、venv、清单与绑定。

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
- **台账与可逆删除**：`src/model_center/external/dialect/dialect_experiment_ledger.json` `routes.vevo2` 记录全部 8 个自有模型、1 个组件、1 个场景、1 个协议、11 个 `new_files`（已逐一核实磁盘存在）、5 个可逆 `hooks`（1 个带独立标记行的 `insert_after` + 4 个仅本路线占用的 `replace`），以及独立 `venvs/vevo2` 和实验目录；与同目录 `src/model_center/external/dialect/patchset.py` 的 `ROUTES` / `HOOKS` 完全一致。从仓库根执行 `python src/model_center/external/dialect/remove_dialect_routes.py --routes vevo2 --reason "..." --lab-root W:/QoderCN/dialect-lab --restart-lab` 可单路线移除并保留审计记录，依赖它的后续路线（若有）须先删或 `--cascade-dependents`；同目录 `verify_dialect_removal.py` 在隔离临时副本上验证全部路线的部分删除、级联依赖拒绝、全量删除后与方言引入前基线 `a959a183` 逐 blob 一致及磁盘清理边界。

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

上表最后一列「模型总耗时s」为 7 句 `model_ms` 之和（含 AR、FM、声码器与特征提取，不含模型加载与前后音频 IO 的准备开销）。后续 Round 3 及 r4–r11 的完整演进与最终正式烘焙结果统一见 §10（历史前瞻句保留作当时记录）。

## 9. Vevo2 表征与条件通道精确定论、失败根因与干净参考池规范（r4–r10 实证）

> 本节把 §8.1 的早期定性描述收紧到逐行代码级精确模型，并给出 r7–r10 多轮消融后**已证实**与**已证伪**的机理结论。以下结论均来自 `src/model_center/external/dialect/vevo2/worker.py` 逐行核对与干净参考池多轮内层实测。

### 9.1 `cs` 与 `pr` 的精确表征分工：口音示范上下文 vs 旋律轮廓 vs FM 音色条件

Vevo2 声码器采样率 24 kHz，特征 `hop_size=480`（50 Hz 帧率，`frame_len = len(speech24) // 480`），两条离散 token 链的输入与速率完全不同：

| 通道 | 量化器输入 | 下采样 | token 速率 | 物理含义 | 在 prompt / FM 中的位置 |
| --- | --- | --- | --- | --- | --- |
| `pr`（prosody） | 仅 24-bin chroma `ct`（`pr_tok.quantize(ct)`） | 8× | **6.25 Hz** | 纯音高走向与节奏轮廓（不含音素语义） | `<\|prosody_start\|>[style_pr(可选)] + [prosody_wav_pr]<\|prosody_end\|>` |
| `cs`（content_style） | **Whisper medium 语义特征 `wf` + chroma `ct`**（`cs_tok.quantize(wf, ct)`） | — | **12.5 Hz** | **音素内容 + 局部音高/发音风格联合编码**（故 `cs` 数恒约为 `pr` 数的 2 倍） | `<\|content_style_start\|>[style_cs * style_cs_repeat]`（**无闭合标签**，AR 在其后续写目标 `cs`） |

由此得到三个直接推论（后续所有调参均由此解释）：

1. **`style_cs` / `style_pr` / `sref.text` 是「已经说出的川话示范句」上下文**：LLM prompt 为 `chat(input_text = style_text + " " + target_text)` 后接韵律块与 `<|content_style_start|>[style_cs]`，AR 把自己摆在「刚说完 `sref` 这句川话」的位置继续往下说 `target_text`。因此风格参考的**发音法、语速、语调自然度**直接决定目标句的川话口音浓度（`Dia`）与字音完整度（`CER`）——这也是为什么脏池里直接读目标台词的 `cosy3_seg*` 会虚高指标（见 §9.6）。
2. **`prosody_wav_pr` 只提供目标句旋律/节奏骨架**：默认 `prosody_source="orig"`、`prosody_target_duration_mode="win"` 时取自原演员窗口语音的 chroma，经目标窗长比例缩放后作为 `prosody_wav_pr`。
3. **原演员音色主要由 FM 阶段的 `timbre_ref` 驱动**：扩散模型输入 token 为 `torch.cat([timbre_cs_codes, gen_cs_codes], dim=1)`，mel 条件为 `timbre_ref_mels`，二者全部来自 `timbre_ref`（由 `timbre_ref_mode` / `timbre_window_sec` 决定），与 AR 的风格参考 `sref` 解耦。这解释了为什么 `timbre_ref_mode` 改 `window_bounded` 或加大 `timbre_window_sec` 主要拉升 `Tim` / `cos20` / `cosTL`，而 `style_ref_mode` / `sref` 语速主要影响 `Dia` / `CER`。

### 9.2 `orig win` 糊字根因定论：`prosody_pad_ms=60` 引发 50 Hz chroma 线性插值涂抹

早期 `orig win`（直接用原演员窗口作 `prosody_wav`）在部分句子出现明显含混（如 `情绪分寸男拔挖得很`、`去被统夫搭建军`），而 `cs` 生成数完全正常。逐行核对 `worker.py` 后确认根因不在 AR 内容 token，而在 `prosody_ratio` 触发的插值重采样：

- 有界窗口截取 `_slice_exact_bounded(..., prosody_pad_ms, prev_end_ms, next_start_ms, total_s)` 的合法区间是 `[lo_lim, hi_lim]`（`lo_lim = 0 if prev_end is None or prev_end/1000 >= s else max(0, (prev_end/1000+s)/2)`，`hi_lim` 对称取与下一句起点中点中分，严格保证 `0 <= lo_lim <= s <= e <= hi_lim <= total_s`）。
- `win` 模式下 `target_dur = clamp(win_sec * pdr, 0.4*win_sec, 2.0*win_sec)`，`prosody_dur` 是**含 `prosody_pad_ms` 扩展后**实际切出的波形时长，`prosody_ratio = target_dur / prosody_dur`。
- 当 `prosody_pad_ms=60, pdr=1.0` 时，分母 `prosody_dur ≈ win_sec + pad` 大于分子 `win_sec`，得到 **`prosody_ratio ≈ 0.965`**（`< 1.0` 且 `!= 1.0`）。代码据此对 **50 Hz chroma 序列**执行线性 `F.interpolate` 缩短约 3.5%，随后才做 8× 下采样量化 `pr`。
- 线性插值在半音台阶之间造出**非整数半音的过渡频率**，并改变 8× 池化的相位对齐 → 每个音节的音高起讫点被抹糊约半个周期，AR 拿到的 `pr` 骨架含混 → 即便 `cs` token 数不变，声学上字音边界被拖糊。
- **修复验证（`prosody_pad_ms=0` 且 `prosody_dur_ratio=1.0`）**：`prosody_dur == win_sec` → `prosody_ratio == 1.0` 精确相等，**完全跳过 `F.interpolate`**，`prosody_wav_pr` 为 100% 原生未插值演员 `pr`（`pr` 计数恰好等于 `cs` 计数的一半）。r9/r10 `pad0` 全面恢复 `情绪分寸难把握得很` 原词，`却被屠夫高建军`、`隐忍戏`、`心头憋到一股劲` 在多个干净池配置精确命中。

### 9.3 两个已证伪的增强分支（保留负结果防重复踩坑）

1. **`prosody_stretch_mode="waveform"`（相位声码器波形拉伸）——证伪**：
   - 设想：不插值 chroma，而用相位声码器把 `prosody_wav` 波形拉伸到目标时长再提取 `pr`，避免频域涂抹。
   - 实测（r9）：`Q85 = 56.96–66.28`，`Tim = 20.6–25.6`，`cos20 = 12.5–16.9`，`cosTL = 0.63–0.73`，且 `rat` 反而升到 `1.07–1.11`。根因是相位声码器拉伸改变了波形谐波相位关系与包络锐度，重提的 `pr` token 序列本身发生畸变与计数膨胀，比直接对 chroma 插值更伤。
   - 处置：参数保留用于研究对照与校验，正式固定 `prosody_stretch_mode="chroma"`（配合 `prosody_pad_ms=0` 时根本不触发拉伸）。
2. **`style_cs_repeat=2`（重复风格参考 `cs` 段以加强口音上下文）——证伪**：
   - 实测（r10 共 4 组，`curated_low8` 与 `tape_wide8`、`lowf0_8` 全覆盖）：`Q85 = 29.71–43.31`（对照 `repeat=1` 为 70–73），`Tim = 6.00–16.82`，`cos20 = 0.00–8.59`，`CER = 0.611–0.796`，`Dia` 跌到地板分 8.03，`rat = 0.837–0.938`，并出现 `sliced_hard=1` 硬切。
   - 根因：把同一段 `style_cs` 连续拼两遍放在无闭合标签的 `<|content_style_start|>` 后，破坏了 prompt 文本 `style_text + " " + target_text` 与「已说 `cs` 序列」的一一对应关系——AR 看到两段范例 `cs` 却只对应一遍 `style_text`，续写位置推断错乱（把目标句当成范例内部的后续片段接续，或提前结束），导致大面积丢句、时长缩水与音色漂移。
   - 处置：生产固定 `style_cs_repeat=1`。

### 9.4 `window_bounded` 消除邻居串音与 `style_pitch_shift` 的 `wf`/`ct` 一致性边界

**（1）为什么 `window` 不如 `window_bounded`（新增模式）**

- 原 `window` 模式直接调用 `slice_reference_window`（`worker_common.py`）：以句中点为中心向两侧对称扩到 `target_sec`，**只受 `[0, total_s]` 边界约束，完全不看相邻句的起止时间**。短句（例如本基准 seg7 窗口仅 1.72s、seg3 仅 2.15s）为了凑够 6s 窗口，会把左右相邻句的对手戏台词人声拉进 `timbre_ref`。`timbre_ref` 一旦混入另一演员的声音，`timbre_cs_codes` 与 `timbre_ref_mels` 同时被污染 → `window` 模式的 `Tim`/`cosTL` 忽高忽低（个别配置 `cos20` 虽高但跨句音色不稳、CER 飙到 0.20+）。
- 新增 `timbre_ref_mode="window_bounded"` 与 `timbre_window_sec`（默认 6.0，下限 1.0，同时受 `max_prompt_sec` 约束）：
  - 先算邻居中点安全区间 `[lo_lim, hi_lim]`（与 §9.2 相同公式，保证不越过前后相邻句中点）；
  - 在 `[lo_lim, hi_lim]` 内以当前句中点 `mid=(s+e)/2` 为中心取长度 `want = min(hi_lim-lo_lim, max(e-s, min(timbre_window_sec, max_prompt_sec)))`，并夹紧在 `[lo_lim, hi_lim]` 内。
  - 效果：既能把 1.7s 的极短句音色上下文扩展到 6s（邻居离得远时），**又严格不采进邻居句人声**；短句也能拿到更充分的演员 mel/cs 音色统计量。r10 实证该模式把干净池 `Tim` 推上 29.5–29.81/30，`cos20` 多次满分 20.00，`cosTL` 稳定 0.80+，且不再出现 `window` 的串音幻觉前缀（如 r9 `window` 组 seg2 前多出「就是觉得」）。

**（2）`style_pitch_shift`（新增，默认 `False`）的机理与 `wf`/`ct` 失配边界**

- 原 `use_pitch_shift=True` 会同时移动 `prosody_wav` 的 `pr`（破坏演员原旋律走向）与风格参考。为此新增独立的 `style_pitch_shift`（及上限 `style_pitch_shift_max_semitones`，原默认 12）：
  - 仅对 `sref` 的 chroma `ct` 做 `pitch_shift`（`style_shift_steps = compute_shift_steps(sref.f0_med, timbre_f0, max_semitones)`，`compute_shift_steps` 先做模 12 半音折叠再夹到 `[-ms, ms]`）；
  - **Whisper `wf` 输入波形保持未移调**（与官方 `use_shifted_wav_to_extract_whisper=False` 一致），`prosody_wav_pr`（演员 `pr`）也完全不动。
  - 设计目标：把风格示范的音高域拉近演员 `timbre_f0`，让 AR 续写出的 `cs` 音高注册更贴合演员本音，减少「男声套女声参考导致音高飘高」。
- **r10 揭示的关键非对称性（`wf` 与 `ct` 一致性约束）**：因为 `cs` 是 `cs_tok.quantize(wf, ct)` 的**联合量化**，只移 `ct` 不移 `wf` 在移调幅度大时会让同一条 `cs` token 同时看到「未移调的 Whisper 音高上下文」与「移调后的 chroma 音高」两套矛盾线索：
  - **小幅移调（`|sh| ≈ 0–5` 半音）显著受益**：`curated_low8` 的 `fixed sri=5`（F0 145.3 Hz，`sh=-2~-5`）得 **Q85=73.18、Tim=29.51、cos20=20.00、cosTL=0.806**；`closest_f0`（`sri∈{0,2,5}`，`sh=-2~+1`）得 **Q85=72.48、Tim=29.81、Dia=19.04、cos20=20.00、cosTL=0.805、CER=0.159**。
  - **大幅移调（`|sh| ≥ 6–8` 半音）显著受害**：`closest_rate` 在 `curated_low8` 上大量选中 F0 188.2 Hz 的 `sri=7`（演员 F0 较低，`sh=-5~-8`），`ps=1` 反而使 Q85 从 70.03 跌到 66.21、`Tim` 从 27.67 跌到 27.56、`CER` 从 0.106 涨到 0.186；`tape_wide8` `fixed sri=5`（磁带变速拉高 F0 至 206.3 Hz，`sh=-6~-11`）更是跌到 Q85=62.23–62.97、`Tim=23.16–23.92`、`cosTL=0.68`。
- **工程副作用也是正面的**：参考特征缓存 `feat_cache` 的 key 是 `("cs_ref", ref_idx, shift)`（`worker.py:460–471`），移调值种类越多，缓存未命中时跑 Whisper medium + `cs_tok` 重提特征的次数越多。把 `style_pitch_shift_max_semitones` 收紧到 6 后，每个参考槽位的 `shift` 取值最多 `2*ms+1`（再叠加模 12 折叠后实际 ≤13）种，多段长视频推理时参考重编码开销严格有界。
- **r11 对 `ms=3/4/6` 与 `timbre_window_sec` 网格收敛的结论（详见 §10.1）**：`ms=3` 过紧（把 seg7 `sh` 从 `-4/-5` 夹浅，音高偏高导致 CER 升至 0.230、`Dia` 降至 17.27）；**`ms=6` 是甜点**——它与 `ms=12` 在 `window_bounded` 下输出逐位相同（因为实际选中的 `|sh|` 均 ≤5，未触发 6 的上限），同时对未见过的极低/极高音高演员防止 `|sh|≥7` 的大幅移调。`timbre_window_sec=8.0` 优于 6.0（`Q85` 从 73.18 升至 **73.74**、`CER` 从 0.177 降至 **0.159**、`cosTL` 从 0.806 升至 **0.822**、`mosT` 从 3.82 升至 **4.09**），且 `tw=8` 与 `tw=10` **逐位完全相同**（因 `max_prompt_sec=8.0` 默认封顶，见 §10.1 公式）。

### 9.5 川话音系与普通话 Whisper 的正字映射：为什么 CER≈0.10–0.12 已接近「字音说全」地板

多轮 `pad0` 实验中，高 Q85 配置的残余 `asr_cer_vs_target` 稳定在 **0.106–0.16**。逐句比对目标改写文本与模型中心 Whisper 回读文本，发现绝大多数「错字」并非吞字、糊字或漏句（此时 `cs` 数与 `pr` 数严格成 2:1，音节数与目标字数一致），而是**川话真实音系特征撞上普通话正字词表**：

| 川话语音现象 | 本基准真实案例（改写目标 → Whisper 回读） | 性质判定 |
| --- | --- | --- |
| `n/l` 混读（川话泥来母合流常见） | `摆龙门阵` → `摆劳门阵` / `白龙门阵`（`龙` 韵母受声母影响听感偏 `ao/u` 韵） | 川话口音被说出，普通话 ASR 选了近音字 |
| `啷个`（川话「怎么」）非普通话词 | `最近啷个样` → `最近来个样` / `浪个样` / `愣个样` / `哪个样` | 地道川话词被说出，普通话词表强行近音记字 |
| `ün → in` 韵母归并（川话普遍） | `却被屠夫高建军` → `却被屠夫高见见` / `高健`（`军 jūn` → `见/健 jiàn/jiàn` 近音） | 韵母 `ün→in` 是川话正音特征，非漏字 |
| 介词/连读与儿化近音 | `好久没跟你` → `好久没给你`；`剧里梁秀琴` → `距离梁秀琴` / `据理梁秀晴` | 同/近音字替换，音节完整 |
| 快语速下鼻音韵尾弱化 | `屠夫` → `土夫`、`婆家` → `婆业` / `破价`（部分配置） | 轻微声母/韵尾同化，需结合 MOS 判断是否刺耳 |

因此评估「可懂度/口音保真」必须**同时看 `Dia`（方言口音与可懂子项）、`mosT`（NISQA 配音自然度）与逐句文本差异类型**，不能把川话正字偏差与真糊字（如 r8 `pad60` 的 `男拔挖得很`）混为一谈。r10 的 `r10_cl8_cr_wbound`（CER=0.1062、Dia=20.37）7 句全部音节完整、无硬切、无幻觉前缀，残余 CER 几乎全部来自上表正字映射。

### 9.6 内层默认 `sc_style` 脏池泄漏的发现与干净参考池硬标准

**（1）为什么内层早期高分不能直接烘焙（脏池三宗罪）**

内层早期直接读取实验资产 `assets/models/vevo2-sc-style` 的 8 条参考做 `style_ref` 池。逐条核查其 `refs.json` 与来源后发现这 8 条（下称 dirty `sc_style`）由三类组成：
- `taiyizhenren` 官方示例（`taiyi_official_00`）：知名 IP 角色示例音，来源许可非商业研究约束，且音色辨识度极强（会把太乙真人声线带进 `cs` 风格）；
- MagicData 川话轻量集 2 条（`magicdata_05`、`magicdata_11`）：**明确非商业研究许可**；
- **CosyVoice3 用本评测集目标句合成的川话语音 5 条（`cosy3_seg0001`–`cosy3_seg0005`）**：这是最严重的一条——`input_text = style_text + " " + target_text` 会把参考句文本拼在目标文本前面，而参考 `style_cs` 又已经包含了这句目标台词的完整川话发音！相当于让模型「照着已经念过一遍的原句复述」，构成**评测目标文本与发音双重泄漏**。用脏池选出的 `style_ref_mode` / 参数 winner 在正式换成干净池后必然掉点，且即使指标好也不能合法合规地解释或分发。

**（2）干净池硬标准（本轮起内层与正式共同强制）**

- 全部由 **Qwen3-TTS（Apache-2.0）固定外部川话说话人（Eric / Uncle_Fu）合成非剧情日常川语句**（如肥肠粉、天气、公交车、牛肉面、衣服、煮米饭等生活句，**与三部评测短剧的任何台词零整句重叠**）；
- **零短剧演员克隆参考、零 MagicData、零太乙真人示例音**；参考池自身许可 Apache-2.0，整路线仅受 Vevo2 权重 CC BY-NC-ND 4.0 约束（非商业研究定位不变，见 §8 许可红线）。
- **区分「自然未变速」与「磁带线性重采样变速」两类来源并如实标注**：
  - 自然未变速参考（`factor=1.0`）：音高与共振峰均为说话人原生发声状态，无重采样伪影。代表池 `curated_low8`（8 条 8 个不同自然句，`factor` 全为 1.0，语速 3.85–4.82 字/秒，F0 118.0–188.2 Hz，槽位为人工交错排列而非按语速排序——内层 `--order-note` 必须如实写明这一点，不得谎称按语速升序）。
  - 磁带变速派生参考：对 Qwen3-TTS 合成音频做线性重采样（如 `factor=1.1/1.32`），时长缩短的同时 **F0 与共振峰同步上移**（如 `tape_wide8` F0 达 221–269 Hz，`lowf0_8` 的 2 条 `factor=1.1` 槽位同理），虽可拓宽 `closest_rate` 的高速语速覆盖，但音色带变速染色、源句有重复（`tape_wide8` 8 条仅 5 个不同源文本）。本轮实证表明 **`curated_low8`（纯自然未变速、8 句互不相同）在叠加 `window_bounded` 与小幅 `style_pitch_shift` 后全面优于磁带变速池**，因此正式烘焙优先选用纯自然未变速池（若最终 winner 来自其他池则按实写明）。
- **槽位顺序与参数的一致性**：正式烘焙用 `update_vevo2_sc_style_refs.py --pick <pool>:0,...,<pool>:7` 把胜出内层池的 **8 个槽位按原内层索引 0..7 原序**复制到正式 `assets/models/vevo2-sc-style`（覆盖 `sc_ref_00..07.wav`、重写 `refs.json` `version:2`、原子更新 `state/assets_manifest.json`）。之所以必须严格保持索引 0..7 对应，是因为 `style_ref_mode="fixed"` 直接用 `style_ref_index` 索引槽位，而 `closest_f0` / `closest_rate` 选出的 `sri` 也是槽位下标——只要 8 个 WAV 字节、文本与槽位下标完全一致，`load_vevo2_bundle` 从 WAV 重算的 `char_rate` 与 `f0_med` 在内层与正式就逐位一致，选出的 `sri` 也完全相同。
- **许可与来源文案同步**：`apply_formal_vevo2_update.py` 在停实验中心窗口内一次性原子更新 `worker.py DEFAULT_PARAMS`、`cmd/apexgod-model-center/catalog_dialect_vevo2.go` 目录描述、`docs/dialect/MODELS_LEDGER.md` 与实验侧 `gen_models_ledger.py` / `eval_scorecard.py` / `make_final_comparison_md.py` 的来源与许可说明（全部 `replace_once_idem` 唯一匹配断言 + `bake_default_params` `literal_eval` 回读断言 + 自动备份到 `LAB/backups/pre_formal_vevo2_tuning_<ts>/`），避免台账、代码与资产三者口径漂移。

## 10. 干净池收敛与正式烘焙参数（r10–r12 及正式模型中心实测）

### 10.1 r10/r11 干净池收敛：`curated_low8` + `fixed:5` + `style_pitch_shift`(`ms=6`) + `window_bounded`(`tw=8`)

以下全部数据来自 `pass:true` 的完整内层审计（r10 24/24 OK，r11 16/16 OK；评测片段 Clip B 前 24s 共 7 个对白句段，`rich`/`rich_v5` 川话改写目标，`seed=20261225, seed_step=1, fm_seed_fixed=True, temperature=1.0, top_k=25, top_p=0.8, prosody_pad_ms=0, prosody_stretch_mode="chroma", style_cs_repeat=1, whisper_dtype="bf16"`）。

**（1）关键配置实测汇总（干净池 `curated_low8`）**

| 内层配置名 | 风格参考模式 | `ps` / `ms` | `timbre_ref_mode` / `tw` / `trim` | FM 步数 | Q85↑ | Tim30↑ | Dia25↑ | cos20↑ | CER↓ | NISQA-TTS MOS↑ | cosTL↑ | 均长比 | 硬切/削波 |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `r11_cl8_fix5_ps_tw8_wbound`（= `tw10`） | `fixed` sri=5 | `1` / `12` | `window_bounded` / 8.0 / `0` | 32 | **73.74** | 29.21 | 19.04 | **20.00** | 0.1593 | **4.09** | **0.822** | 1.019 | 0 / 4 |
| `r11_cl8_fix5_ps_ms6_wbound`（= r10 `ps12`） | `fixed` sri=5 | `1` / `6`（=12） | `window_bounded` / 6.0 / `0` | 32 | 73.18 | 29.51 | 18.60 | **20.00** | 0.177 | 3.82 | 0.806 | 1.019 | 0 / 4 |
| `r11_cl8_fix5_ps_ms4_wbound` | `fixed` sri=5 | `1` / `4` | `window_bounded` / 6.0 / `0` | 32 | 73.00 | 29.52 | 18.38 | **20.00** | 0.186 | 3.83 | 0.806 | 1.019 | 0 / 5 |
| `r11_cl8_fix5_ps_ms3_wbound` | `fixed` sri=5 | `1` / `3` | `window_bounded` / 6.0 / `0` | 32 | 71.76 | 29.33 | 17.27 | **20.00** | 0.230 | 3.91 | 0.811 | 1.019 | 0 / 4 |
| `r11_cl8_fix5_ps_tw8_trim_wbound` | `fixed` sri=5 | `1` / `12` | `window_bounded` / 8.0 / `1` | 32 | 73.14 | 29.41 | 18.60 | **20.00** | 0.177 | 3.97 | 0.813 | 1.019 | 0 / 2 |
| `r11_cl8_cf0_ps_tw8_wbound` | `closest_f0` | `1` / `12` | `window_bounded` / 8.0 / `0` | 32 | 72.86 | 29.63 | 18.60 | **20.00** | 0.177 | 3.89 | 0.805 | 1.036 | 0 / 4 |
| `r11_cl8_fix6_wbound` | `fixed` sri=6 | `0` / — | `window_bounded` / 6.0 / `0` | 32 | 72.02 | 29.60 | 18.82 | **20.00** | 0.168 | 3.68 | 0.808 | 1.022 | 0 / 1 |
| `r10_cl8_cr_wbound` | `closest_rate` | `0` / — | `window_bounded` / 6.0 / `0` | 32 | 70.03 | 27.67 | **20.37** | 18.72 | **0.106** | 3.69 | 0.771 | 1.042 | 0 / 3 |
| `r11_cl8_fix5_ps_t080k15_wbound` | `fixed` sri=5 | `1` / `12` | `window_bounded` / 6.0 / `0`（t0.8/k15） | 32 | 70.85 | 28.73 | 18.82 | 19.32 | 0.168 | 3.35 | 0.785 | 1.019 | 0 / 4 |
| `r11_cl8_fix7_wbound` | `fixed` sri=7 | `0` / — | `window_bounded` / 6.0 / `0` | 32 | 63.86 | 25.41 | 19.48 | 16.75 | 0.142 | 3.30 | 0.727 | 1.046 | 0 / 5 |

**（2）三条精确恒等/单调规律（源码公式 + 逐位输出交叉验证）**

- **`compute_shift_steps` 精确公式**（`worker.py:307–318` 定义、`:743` 调用）：
  ```python
  # 调用：compute_shift_steps(sref["f0_med"], timbre_f0, max_semitones)
  steps = int(round(12.0 * math.log2(timbre_f0 / sref_f0_med)))
  if steps > 12:    steps = steps % 12     # Python 取模：>12 折回 0..11
  elif steps < -12: steps = steps % -12    # Python 负数取模：< -12 折回 -11..0
  if int(max_semitones) > 0:
      steps = max(-ms, min(ms, steps))     # ms<=0 表示不夹紧
  ```
  当 `timbre_f0`（演员音色窗中位基频）低于 `sref.f0_med`（风格参考基频 145.3 Hz）时 `steps` 为负，表示把风格参考 chroma **向下移调**到演员音高域。注意 `normalize_params` 对 `style_pitch_shift_max_semitones` 只转 `int`（`worker.py:109–114` `_INT_KEYS`），**不设下限钳制**。
- **为什么 `ms=6` 在 `window_bounded(tw=6 与 tw=8)` 下与 `ms=12` 严格逐位一致**：
  - `tw=6` 时 7 句的 `style_shift_steps` 绝对值均 ≤5（seg6 `sh=-5`、seg7 `sh=-4`），因此 `ms=6` 与 `ms=12` 都不触发夹紧；实测两者 Q85（73.18）、CER（0.177）、cosTL（0.806）及全部子分完全相同（r10 `ps12` 与 r11 `ms6` 跨轮复现亦相同）。而 `ms=4` 会把 seg6 的 `-5` 夹成 `-4`，使 seg6 ASR 改变（CER 0.177→0.186）；`ms=3` 同时把 seg6 `-5→-3`、seg7 `-4→-3`，CER 恶化到 0.230。
  - `tw=8` 时 7 句 `sh` 精确为 **`{-2, -2, -3, 0, -4, -5, -5}`**，最大 `|sh|=5 ≤ 6`。因此 **`ms=6` 对 `tw=8` winner 是严格恒等变换**，同时在外推到未见过的极低/极高音高演员时把 `|sh|` 封顶在 6，阻断 `|sh|≥7` 的 `wf`/`ct` 失配。
  - 固定种子（`fm_seed_fixed=True`，每句独立重置种子）下相同条件产生**逐位相同音频**：除上述 `ms6==ms12` 外，`ms3==ms4` 在 `closest_f0` 上（选中 `sh∈{-2..+1}`）亦逐位相同，交叉验证了确定性复现链成立。
- **为什么 `tw=8` 与 `tw=10` 逐位相同，而 `tw=8` 优于 `tw=6`**：`window_bounded` 在 `worker.py:675` 的目标窗长公式为
  `want = min(span, max(e - s, min(timbre_window_sec, max_prompt_sec)))`，其中 `span = hi_lim - lo_lim` 为前后相邻句中点限定的安全宽度。由于 `DEFAULT_PARAMS["max_prompt_sec"] = 8.0`（`worker.py:78`），当 `timbre_window_sec >= 8.0` 时 `min(timbre_window_sec, max_prompt_sec)` **恒等于 8.0**，所以 `tw=8` 与 `tw=10` 算出的每句 `[ws, we]` 窗口恒等（实测 Q85=73.742、CER、MOS、ASR 全部逐位一致）。而从 `tw=6` 扩到 `tw=8` 能让短句拿到更长的演员音色上下文（seg7 窗口 1.72s 可扩到邻居安全边界内的更长演员人声），把 `cosTL` 从 0.806 提升到 **0.822**（干净池最高跨句音色一致性）、NISQA-TTS MOS 从 3.82 提升到 **4.09**（干净池最高），代价仅是分段峰值张量显存增加约 24 MiB（5205→5229 MiB）。

**（3）烘焙参考池 `curated_low8` 的 8 个槽位真实明细（原序 0..7 不变）**

`curated_low8` 全部 8 条均为 Qwen3-TTS（Apache-2.0）固定外部川话说话人（Eric 或 Uncle_Fu）合成的**自然语速未重采样**非剧情日常川语句，`refs.json` 中 `max_clip3gram_jaccard = 0.0`，与三部评测短剧台词零整句重叠。槽位为人工交错排列（**非按语速或 F0 排序**）：

| 槽位 `style_ref_index` | 文件 | 来源 `id` / 变体 | 说话人 | 文本 | F0 中位 (Hz) | 时长 (s) | 语速 (字/s) |
| ---: | --- | --- | --- | --- | ---: | ---: | ---: |
| 0 | `sc_ref_00.wav` | `qwen3fast_uncle_brisk_s09` / `uncle_brisk` | Uncle_Fu | 楼下那家肥肠粉香得很，走嘛整一碗去。 | 138.7 | 4.16 | 3.85 |
| 1 | `sc_ref_01.wav` | `eric_tag_ins_08` / `eric_tag_ins` | Eric | 这件衣服穿起来合身得很，颜色也好看，就买这件算了。 | 146.4 | 4.81 | 4.58 |
| 2 | `sc_ref_02.wav` | `qwen3fast_eric_vivid_s04` / `eric_vivid` | Eric | 莫急嘛，坐下来喝口茶歇口气再慢慢说。 | 118.0 | 3.89 | 4.11 |
| 3 | `sc_ref_03.wav` | `qwen3fast_eric_brisk_s01` / `eric_brisk` | Eric | 搞快点嘛，再磨蹭下去就要迟到咯。 | 187.7 | 3.10 | 4.51 |
| 4 | `sc_ref_04.wav` | `qwen3fast_eric_brisk_s02` / `eric_brisk` | Eric | 老板儿，这碗牛肉面好多钱一碗嘛？ | 160.8 | 3.13 | 4.48 |
| **5（winner 固定选用）** | `sc_ref_05.wav` | `eric_tag_ins_05` / `eric_tag_ins` | Eric | 公交车马上就到站了，大家排队上车不要挤哈。 | 145.3 | 4.11 | 4.63 |
| 6 | `sc_ref_06.wav` | `qwen3fast_eric_brisk_s03` / `eric_brisk` | Eric | 外头落雨下得凶，赶紧把衣服收进来。 | 159.8 | 3.16 | 4.75 |
| 7 | `sc_ref_07.wav` | `qwen3fast_uncle_brisk_s06` / `uncle_brisk` | Uncle_Fu | 饭已经煮好了，赶紧洗手过来趁热吃。 | 188.2 | 3.11 | 4.82 |

- 为什么 `fixed` sri=5 优于 `closest_f0` / `closest_rate`：槽位 5 是 4.11s 的自然 Eric 川话日常句（语速 4.63 字/s 接近剧情川话偏快语速但不过冲，F0 145.3 Hz 与男/女演员中位基频差落在 `-2~-5` 半音甜区），8 槽中只有它兼具「自然非急口令（`eric_tag_ins` 自然陈述调，不像 `eric_brisk` 催促句自带高音急促感）+ 适中 F0 + 充足时长」。`fixed` 还使所有句段共享同一份 `style_cs` 特征缓存（仅按 `shift` 最多缓存 13 种移调），不会随 `closest_f0` 逐句跳换参考而引入音色/口音风格跳变。

### 10.2 r12 `flow_matching_steps` 速度-质量拐点与 PCM 级确定性验证；正式烘焙参数清单

**（1）确定性复现的严格验证（RIFF `data` chunk 级哈希）**

r12 在同一框架（`curated_low8`、`fixed` sri=5、`style_pitch_shift=True`、`ms=6`、`window_bounded` `tw=8`、`prosody_pad_ms=0`）上跑了 `fm=32` 首跑、完全相同的 `fm=32` 重复跑（`_rep`），并与 r11 `tw8`（`ms=12`）对照：

- 三组 7/7 句的 **`gen_cs_codes` 序列完全相同**（`[42, 47, 28, 38, 54, 56, 22]`），每句输出时长完全相同，`Q85=73.742`、`CER=0.1593`、`cosTL=0.822` 及全部子分逐项一致。
- 三组两两之间的 7 个 WAV 文件**整文件 SHA256 不同**，但解析 RIFF 后仅 **1 个字节**不同（偏移 60，位于 libsndfile `PEAK` chunk 的 Unix 时间戳字段）；提取 `data` chunk 的 float32 PCM 负载计算 SHA256，**7/7 句全部逐位相同**（样本 `max_abs_diff = 0.0`，`SNR = inf dB`）。
- 结论：`fm_seed_fixed=True` + 固定 `seed`/`seed_step` 下 Vevo2 从 AR `cs` token 到 FM/vocoder 的整条声学链是**样本级严格确定性**的；上述 `ms=6 == ms=12`、`tw8 == tw10` 的恒等结论均为**严格 PCM 逐位恒等**，不是指标近似。

**（2）r12 `flow_matching_steps` 扫描结果（含时钟漂移归一化）**

审计 `pass: true`（6/6 OK）。注意本轮连续运行期间 GPU 出现单调时钟漂移：相同 `cs` 序列的 AR 每 token 耗时 `ar_ms_per_tok` 从第 1 个配置的 **80.83 ms** 单调上升到第 6 个配置的 **93.03 ms**（+15.1%），因此单看首尾原始 `model_ms` 会低估步数缩减的真实加速比；表中同时给出 `fm_ms`（Flow Matching 阶段纯耗时）与按时钟漂移折算的加速关系。

| 配置名 | FM 步数 | Q85↑ | Tim30↑ | Dia25↑ | MOS20↑ | PR10↑ | CER↓ | mosT↑ | cosTL↑ | 均长比 | segPk (MiB) | `model_ms_sum` (ms) | `ar_ms` (ms) | `fm_ms` (ms) | AR 每 token (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `r12_win_fm32_ms6` | 32 | **73.74** | 29.21 | **19.04** | **15.79** | 9.71 | **0.1593** | **4.092** | 0.822 | 1.019 | 5229 | 49429 | 23199 | 23419 | 80.83 |
| `r12_win_fm32_ms6_rep` | 32（重复） | **73.74** | 29.21 | **19.04** | **15.79** | 9.71 | **0.1593** | **4.092** | 0.822 | 1.019 | 5229 | 52293 | 24770 | 26021 | 86.31 |
| `r12_win_fm28_ms6` | 28 | 73.24 | 29.11 | 18.82 | 15.53 | 9.77 | 0.1681 | 3.930 | 0.816 | 1.019 | 5229 | 48172 | 25240 | 21550 | 87.94 |
| `r12_win_fm24_ms6` | 24 | 72.90 | 29.13 | 18.82 | 15.37 | 9.58 | 0.1681 | 3.945 | 0.818 | 1.019 | 5229 | 46187 | 26105 | 18629 | 90.96 |
| `r12_win_fm20_ms6` | 20 | 71.81 | 29.32 | 17.94 | 14.92 | 9.62 | 0.2035 | 3.750 | **0.832** | 1.019 | 5229 | 42595 | 26029 | 15179 | 90.69 |
| `r12_win_fm16_ms6` | 16 | 73.42 | 29.37 | 18.60 | **15.81** | 9.64 | 0.1770 | 4.011 | 0.821 | 1.019 | 5229 | 41514 | 26700 | 13326 | 93.03 |

机理解读：
- **耗时结构：AR 与 FM 各占约一半**。`fm=32` 时 `ar_ms` 与 `fm_ms` 都约 23–26s（7 句合计）；单句平均 `fm_ms` 随步数近似线性变化（fm32 3345 ms → fm24 2661 ms → fm20 2168 ms → fm16 1904 ms，斜率约 **98 ms/步/句** + 约 0.2–0.5s 固定调用开销，未归一化部分含时钟漂移）。因此即使把 `fm` 从 32 砍半到 16，模型纯合成总耗时也最多下降约 **16–20%**，端到端 `convert_ms`（还含 Whisper `wf` 特征提取、chroma/mel 准备与写盘）降幅更小。
- **显存与步数无关**：6 组 `max_seg_peak_alloc_mib` 全为 **5229 MiB**（FM 步数是串行循环展开时间步，不并增加峰值激活显存）。
- **降步数引入额外字音幻觉**：`fm20` 与 `fm16` 都在 seg5 句首多生成一个「认为」音节（`认为情绪分寸难把握得很`），`fm20` 还把代词「她」听成「他」、`Dia` 跌至 17.94、`CER` 升至 0.2035；`fm24/fm28` 把「隐忍戏」读成「迎忍戏」并轻微拉低 `Dia`。
- **决策：正式默认保留 `flow_matching_steps=32`**。`flow_matching_steps` 仍在 `DEFAULT_PARAMS` 中开放可调（合法范围 1–128，`worker.py:177`），非商业研究场景若极端追求速度可自行下调至 16（Q85 约 73.42，但仍可能偶发句首多字），默认 32 保证最高可懂度与字音完整性。

**（3）正式烘焙到 `worker.py DEFAULT_PARAMS` 的 10 项变更**

以下 10 项经 `apply_formal_vevo2_update.py --dry-run` 验证（`changed_param_keys=10`）后正式烘焙，其余参数沿用 `worker.py` 原默认（`temperature=1.0, top_k=25, top_p=0.8, flow_matching_steps=32, style_cs_repeat=1, use_pitch_shift=False, max_prompt_sec=8.0` 等）：

| 参数键 | 原默认 → 新默认 | 作用机理 |
| --- | --- | --- |
| `prosody_source` | `"none"` → `"orig"` | 用原演员切片作为 `pr` 韵律轮廓来源（保留原演员语气/抑扬走向） |
| `prosody_target_duration_mode` | `"none"` → `"win"` | 目标韵律时长对齐当前句段窗口时长 |
| `prosody_pad_ms` | `60` → `0` | 消除 50 Hz chroma 线性插值涂抹根因（§9.2），字音不再糊 |
| `style_ref_index` | `3` → `5` | 固定选用 `curated_low8` 槽位 5（`eric_tag_ins_05`，F0 145.3 Hz，自然陈述川话句） |
| `style_pitch_shift` | `false` → `true` | 仅移调风格参考 chroma `ct` 逼近演员 `timbre_f0`，不破坏 `wf` 与演员 `pr` |
| `style_pitch_shift_max_semitones` | `12` → `6` | 甜点上限：`|sh|≤5` 区间严格恒等，外推时阻断 `|sh|≥7` 的 `wf`/`ct` 失配 |
| `timbre_ref_mode` | `"segment"` → `"window_bounded"` | 以邻居中点为安全边界扩展音色窗，短句也能拿到充分演员音色且无邻居串音 |
| `timbre_window_sec` | `6.0` → `8.0` | 配合默认 `max_prompt_sec=8.0`，把干净演员音色上下文上限扩到 8s（cosTL 0.822、mosT 4.09） |
| `max_out_dur_ratio` | `2.5` → `1.25` | 输出时长硬上限收紧到窗口的 1.25 倍，防未见片段长尾过度续写/循环 |
| `whisper_dtype` | `"fp32"` → `"bf16"` | `wf` 特征提取 Whisper medium 用 bf16，降低显存与特征准备耗时（已验证精度无损） |

**参考音频槽位**同步按内层原序烘焙 `curated_low8:0..7`（8 个 WAV + `refs.json` + `state/assets_manifest.json` 原子更新），`catalog_dialect_vevo2.go`、`MODELS_LEDGER.md` 与台账生成脚本中的参考来源说明同步更新为真实的 Qwen3-TTS Apache-2.0 外部说话人非剧情日常句说明，并明确保留 Vevo2 权重 CC BY-NC-ND 4.0 仅限非商业研究的许可红线。


## 11. 十路线川话正式基准（60 组冷暖对照 + C 段持出泛化）

### 11.1 基准设计、执行审计与口径声明

- **代码基线与冻结**：本节全部 60 组运行于 `feature/dialect-conversion` 未修改正式管线的状态（提交 `dfc68347`，`rich` 改写变体，模型中心隔离端口 `19531`，中心二进制/组件 shim/worker 均取自该基线构建或已烘焙的组件，基准全程未改仓库 `.go` 与在跑组件源码；60 组报告生成时间窗为 `2026-12-25 20:00:22` 至 `2026-12-26 01:13:14`，均晚于 `dfc68347`（`12:07:52`）与烘焙落盘（`19:38:15`），后处理复测于 `01:26:35` 完成；每个路线分组开跑前均由 `lab_admin` 重启隔离中心并重新绑定，组件 stage 从该时点仓库当前源码与资产重新组装）。Vevo2 使用 §10.2 已正式烘焙进 `vevo2/worker.py` 的参数与 `curated_low8` 干净参考池（Qwen3-TTS Apache-2.0 外部说话人非剧情日常句，零演员克隆泄漏）。
- **实验矩阵**：10 条路线 × 3 个切片 × 冷/暖两档 = **60 组**。冷轮每轮重启隔离中心并重新绑定后首次运行；暖轮在同一中心紧接冷轮第二次运行（不重绑不重启）。`total_s` 为 `dialect-cli` 报告端到端总耗时（音频抽取 + Demucs 分离 + Whisper ASR + LLM 改写 + 核心方言转换 + 变速混音封装，不含外部中心重启/绑定时间）；`net_s` 为扣除各路线完全一致的公共前处理（分离 + ASR）后的路线净耗时。
- **三切片角色分工**：Clip B =《改嫁屠夫后我把日子过红火了…》前 24.0s（720×1280，经 ASR 核准为**关于该剧的单人口播旁白**而非多人剧情对白，语速快，用于检验长段吞吐、男声旁白声纹一致性与长句改写）；Clip A =《重生刚分家，带龙凤胎深山暴富》第 3 集高光片段 10.03s（1012×1812，含 A1/A2/A3 三个发声角色，检验多角色保音色、防串人与 F0 保真）；Clip C = 留出视频《体育系糙汉变成漂亮女生的野野…》60.0–84.0s 共 24.0s（全部提示词、参数、参考池调优与选型全程未使用）。
- **执行完整性与自动补跑审计**：最终 60/60 全部到齐（`missing_runs=[]`，`formal_60_audit.json` 全部 `rc=0, report=True, wav_ok=True`）。执行期间有 2 个 C 段 cold 首尝子进程非零退出：`sc_c_sichuan_vevo2_cold`（第 1 次 `rc=1`、`wall_s=242.27s`，记录 `center_executor_failed`）与 `sc_c_sichuan_soulx_cold`（第 1 次 `rc=1`、`wall_s=177.60s`），同组其余 3 项首尝即过；chunk 调度器通过 `--skip-completed` 分别于 23:55:38 与 00:40:56 自动发起第 2 轮补跑，两项均 `rc=0` 成功。**下文所有均值与效果均只取自最终成功落盘的 `report.json` 与成片，未把失败首尝的残缺耗时混入。**
- **后处理 ASR / CAM++ 独立复测完整性**（中心在线重识别配音，不依赖转换当时 worker 内部 ASR）：暖轮 30/30 `asr_err` 为空、`asr_cer_vs_target` 全部有值（30/30 可评）；冷轮 29/30 可评，唯一失败为 `sc_a_sichuan_voxcpm_cold`（`asr_err = state=failed code=center_whisper_failed`，该样本 CER 记为缺测 None，未按 0 计入均值——因此表 11-3 中 `voxcpm` 的「冷 CER_t 均值」只对其成功回读的 B、C 两片求均值，样本量偏少需结合表注判读）。
- **改写确定性交叉证据**：`dialect_rewrite_qwen3tts.go:159` 设定 `Temperature: 0`，实测证实——凡 Whisper 分出的 ASR cue 列表与文本一致时，不同路线（共用 `dialect.rewrite`）拿到的改写文本与未改句位置**完全相同**（例如暖轮 B 段 7 个改词路线未改句完全一致地落在第 6、7 句；A 段未改句一致落在第 2 句）。反过来说，若冷/暖两轮 `highlight.transcribe` 分出的句数或边界不同，LLM 输入 cue 就不同，后续改写与效果也随之分叉（见 §11.5 第 3 点）。

### 11.2 耗时与 RTF 对比：LLM 改写是绝对瓶颈，级联 VC 次之

| 路线 | 定位 | 暖端到端总耗时均值 s (B/A/C) | 暖 LLM 改写 s (B/A/C) | 暖核心转换 s (B/A/C) | 暖路线净耗时均值 s | 暖核心 RTF | 冷端到端总耗时均值 s (min–max) | 冷 LLM 改写均值 s |
|---|---|---|---|---|---:|---:|---:|---:|
| `s2s` | 基线1 直接S2S | 46.5 (58.7/37.2/43.6) | 0.0 (0.0/0.0/0.0) | 18.3 (28.7/8.5/17.9) | 19.0 | 0.93 | 80.1 (50–107) | 0.0 |
| `cosy3` | 基线2 原词+川话instruct | 46.3 (57.3/40.9/40.6) | 0.0 (0.0/0.0/0.0) | 17.3 (27.9/9.7/14.3) | 17.9 | 0.91 | 89.6 (71–118) | 0.0 |
| `qwen3tts` | 基线3 改词+Eric预设 | 200.9 (269.1/158.3/175.4) | 130.7 (155.8/111.4/124.8) | 40.2 (81.4/14.6/24.5) | 171.6 | 1.96 | 232.4 (187–309) | 127.4 |
| `scclone` | 保音色1 改词+自然克隆 | 237.7 (317.1/210.2/185.6) | 157.7 (199.7/139.4/134.1) | 33.2 (62.4/18.4/18.7) | 192.1 | 1.74 | 295.4 (243–397) | 162.2 |
| `scseedvc` | 保音色2 Qwen源+SeedVC | 268.3 (362.6/200.2/241.9) | 130.9 (167.2/101.7/123.8) | 108.2 (163.2/70.9/90.3) | 240.0 | 5.88 | 249.7 (189–332) | 119.7 |
| `sccosyvc` | 保音色3 Qwen源+CosyFlow VC | 372.9 (630.3/223.2/265.3) | 140.2 (196.8/101.8/122.0) | 189.7 (378.8/82.7/107.7) | 331.1 | 9.50 | 414.5 (279–669) | 140.7 |
| `ming3` | 保音色4 Ming3+CAM++ | 245.8 (238.0/195.6/304.0) | 122.9 (149.1/103.5/116.3) | 89.7 (44.7/63.2/161.4) | 213.4 | 4.96 | 271.7 (233–321) | 124.1 |
| `soulx` | 保音色5 SoulX跨方言CoT | 251.7 (292.2/250.3/212.5) | 133.6 (162.7/119.4/118.7) | 76.9 (98.9/64.9/66.8) | 211.3 | 4.46 | 267.6 (233–323) | 125.8 |
| `voxcpm` | 保音色6 VoxCPM2(四川话) | 194.6 (285.2/140.3/158.4) | 133.1 (181.1/101.0/117.3) | 25.6 (51.9/10.6/14.4) | 160.2 | 1.27 | 257.3 (202–353) | 134.1 |
| `vevo2` | 保音色7 Vevo2解耦(NC) | 249.5 (357.7/217.6/173.1) | 154.2 (198.2/141.0/123.5) | 33.3 (57.5/22.4/20.1) | 188.4 | 1.82 | 289.8 (207–361) | 152.0 |

**耗时结论（按时长瓶颈从大到小）**：

1. **不改词的基线路线快出一个数量级**：`cosy3` 暖端到端均值 **46.3s**（路线净耗时仅 **17.9s**，核心转换 **17.3s**、RTF **0.91**）、`s2s` 暖 **46.5s**（净 **19.0s**，核心 RTF **0.93**）。它们省掉 100–200s 的 LLM 改写，其余 ~27s 是各路线完全相同的 Demucs + Whisper 公共前处理。冷启动总均值也仅 **89.6s / 80.1s**（其中核心转换冷启动均值 60.2s / 50.9s，含模型首次加载）。
2. **8 条改词路线的最大时间黑洞是 LLM 改写本身，而非声学转换**：暖轮 LLM 改写的三片均值在 **122.9s（`ming3`）到 157.7s（`scclone`）** 之间（单切片最低 **101.0s**（`voxcpm` A），最高 **199.7s**（`scclone` B）），占改词路线暖端到端总耗时的 **37.6%（`sccosyvc`）至 68.4%（`voxcpm`）**，其中 6 条单阶段改词路线全部落在 **50.0%–68.4%**。极端对比：`voxcpm` A 段暖核心转换只花 **10.6s**，却配了 **101.0s** 的文本改写；`qwen3tts` A 段暖核心转换 **14.6s**，改写 **111.4s**。
   - 根因一（**CPU llama-server 只吃 4 线程**）：`src/model_center/internal/shim/llama.go:116` 固定先 `launchLlama(req, 999)`，只有进程启动失败才在 `:119` 回退 `0`。当前本机绑定的是 **CPU 版 llama-server 二进制**，它接受 `--n-gpu-layers 999` 后忽略 GPU 层数、照常启动不报错，于是 `gpuLayers` 保持 `999`；随后 `llama.go:152` 与 `:194-199` 的 `llamaThreads(gpuLayers > 0)` 因 `gpuLayers>0` 走「GPU 分支」返回 **4 线程**（该分支本意是给 Vulkan 提交减少宿主线程争抢），而真正 CPU 推理应走 `cpucount.Physical()`（本机物理核数为 24）。
   - 根因二（**`rich` 变体强制输出 `plan` 字段 + 超宽 GBNF 区间重复**）：`dialect_rewrite_qwen3tts.go:141-145` 要求每条先写 `plan`（2–5 组『原词>川话替换词』，GBNF 限 2–120 字）再写 `text`，输出 token 量约为只输出 `text` 的 **2.5–3 倍**；`maxTokens` 公式也放大到 `768 + 96*n + Σ(2*字数+12)`（7 句约 **2100+**）。同时 `dialectRewriteGrammar` 的 `text ::= "\"" char{1,2048} "\""`（`:179`）与 `plan` 的 `char{2,120}`（`:183`）使用极大上界 `{m,n}` 区间重复，GBNF 编译与逐 token 栈状态匹配开销大，实测解码吞吐仅约 **4.4 tok/s**。
   - 根因三（**空槽 LRU 与 4 槽上下文切分**）：shim 固定传 `--parallel 4 --ctx-size 65536`（`shim/llama.go:151`），4 个槽平分 64K 上下文；连续请求在 llama-server 多槽调度下若命中非缓存前缀槽位或跨场景挤占后重入，会反复做**全量 prompt prefill**，`rich` 长 system guide + few-shot 示例 + JSON cues 的前缀开销被冷/暖轮反复支付。
3. **级联「LLM 源 TTS + VC」路线慢在两段声学串行与单音频会话互斥重载**：`scseedvc`（Qwen3 源 → Seed-VC）暖核心均值 **108.2s**、RTF **5.88**；`sccosyvc`（Qwen3 源 → CosyVoice3 Flow VC）暖核心均值 **189.7s**、RTF **9.50**，其 B 段暖核心高达 **378.8s**（B 段暖端到端 **630.3s**，冷端到端均值 **414.5s** 全场最慢）。模型中心的音频转换会话槽是互斥的，级联两步交替与 5 分钟 llama 保活并存时，源 TTS、VC、Whisper 等场景不断抢占/重载运行时，长句 B 段还要承担多次重载与流匹配/扩散步开销。

### 11.3 显存占用对比：整机绝对峰值 vs 超基线增量 vs PyTorch 张量峰值

**为什么必须同时看三种显存口径**（本节审计发现原 `vram_above_idle` 口径存在跨路线基线漂移）：

- **口径 A：整机绝对峰值 `peak_total_mib`**（`nvidia-smi` 在本运行时间窗内的整机显存峰值）——最直接回答「在 16GB 卡（本机 RTX 4060 Ti 总显存 **16380 MiB**）上会不会 OOM」。
- **口径 B：超基线增量 `peak_above_baseline_mib`**（原汇总表的 `vram_above_idle`）——等于本轮峰值减去**同组 cold 开跑前的驻留显存基线**。审计 `benchmark_summary.json` 发现两个混杂因素：① 各路线 cold 开跑前驻留基线本身在 **4595–6341 MiB** 之间漂移（受机器桌面/后台进程与上轮残留影响，例如 `vevo2` B 冷前基线 6312 MiB，而 C 冷前只有 5013 MiB），基线高就会把冷轮增量算小；② 暖轮开跑前**冷轮的转换 worker 与 llama-server 还没卸载**（如 `vevo2` 暖轮开跑前驻留已比其 cold 基线高 **8280 MiB**，`soulx` 高 **~4940 MiB**，`voxcpm` 高 **4867–6129 MiB**），因此暖轮「超基线增量」普遍比冷轮虚高 0.5–2.3 GB，甚至高于该路线冷轮整机绝对峰值增量。
- **口径 C：单场景 PyTorch 张量峰值 `torch_alloc_max` / `torch_reserved_max`**——由转换 worker 自己上报，排除了跨进程驻留、CUDA context 与 llama 叠加，最干净地反映「模型本体算子激活与张量缓存」规模（但不包含 CUDA context/cuDNN 等非张量开销）。

| 路线 | 冷整机绝对峰值 均值/最大 MiB | 暖整机绝对峰值 均值/最大 MiB | 超基线增量均值 冷/暖 MiB（原口径） | torch alloc max MiB | torch reserved max MiB | 暖峰值距 16380 MiB 上限余量（按暖均值） |
|---|---:|---:|---:|---:|---:|---:|
| `s2s` | 8525/8703 | 10370/10568 | 3607 / 5451 | 3439 | 3489 | 6010 MiB |
| `cosy3` | 10114/10153 | 10289/10372 | 5313 / 5488 | 4287 | 5168 | 6091 MiB |
| `qwen3tts` | 9116/9175 | 10967/10988 | 4351 / 6203 | 4108 | 4187 | 5413 MiB |
| `scclone` | 11058/11730 | 11226/11845 | 5340 / 5508 | 4287 | 5170 | 5154 MiB |
| `scseedvc` | 9276/9386 | 9826/9907 | 4405 / 4954 | 4146 | 4256 | 6554 MiB |
| `sccosyvc` | 9517/10452 | 11246/11969 | 4432 / 6161 | 4144 | 4255 | 5134 MiB |
| `ming3` | 8029/8085 | 9843/9943 | 3266 / 5080 | 2964 | 3083 | 6537 MiB |
| `soulx` | 9872/9950 | 11687/11719 | 4993 / 6808 | 4438 | 4845 | 4693 MiB |
| `voxcpm` | 11010/11115 | 12560/12933 | 5877 / 7427 | 5645 | 5985 | 3820 MiB |
| `vevo2` | 13971/14591 | 15009/15111 | 8260 / 9299 | 5211 | 8079 | 1371 MiB |

**显存结论**：

1. **第一梯队（最省显存）**：`ming3` 冷整机峰值均值仅 **8029 MiB**（暖 **9843**、暖最大 **9943**），单场景 `torch alloc` 也是全场最低 **2964 MiB**；`s2s`（冷 **8525** / 暖 **10370**）、`cosy3`（冷 **10114** / 暖 **10289**，暖最大仅 **10372**）与 `scseedvc`（冷 **9276** / 暖 **9826**，暖最大 **9907** 为全场最低暖最大）整机峰值都控制在 **10.4 GB 以内**。
2. **第二梯队（中等安全区，暖峰值 10.9–11.9 GB）**：`qwen3tts`（暖均 10967 / 最大 10988）、`soulx`（11687 / 11719）、`scclone`（11226 / 11845）、`sccosyvc`（11246 / 11969）。它们在 16GB 卡上有约 **4.4–5.4 GB** 余量，单阶段路线主要受 `dialect.rewrite` llama 与转换 worker 同驻叠加影响（llama 推理显存叠加详见第 4 点）。
3. **显存红线区（`voxcpm` 与 `vevo2`）**：
   - `voxcpm`：暖整机峰值均值 **12560 MiB**、最大 **12933 MiB**，`torch alloc max` **5645 MiB**（10 条中最高，48kHz 参考与 2.0B 级自回归骨干），暖余量约 3.8 GB。
   - `vevo2`：**暖整机绝对峰值均值高达 15009 MiB、最大 15111 MiB**，冷均值也达 **13971 MiB**（最大 **14591 MiB**）；`torch reserved max` **8079 MiB** 为全场最高（说明 FM/AR 多通道缓存池驻留块大）。在本机 16380 MiB 的 RTX 4060 Ti 上，暖均值距离满显存只剩 **1371 MiB**（最差一次只剩 **1269 MiB**）——若同时叠加更高分辨率的渲染编码、浏览器硬件加速或第二个常驻 worker，极易触发 CUDA OOM 或系统显存分页导致速度骤降。结合其 CC BY-NC-ND 4.0 非商业限制，`vevo2` 只适合离线研究对照，工程部署代价最高。
4. **llama 5 分钟空闲保活与音频 worker 叠加显存**：`src/model_center/internal/runtimeadapter/llama.go:295-297` 给 LLM 设了 **5 分钟空闲卸载计时器**。`dialect.rewrite` 完成后马上进入核心转换阶段（耗时几十秒到几百秒），此时 llama-server 仍在保活期、进程与显存完全不释放，与 Qwen3-TTS / CosyVoice3 / Vevo2 等转换 worker **同时在显存里叠加**，直接抬高了冷轮与暖轮的整机绝对峰值与超基线增量。这也是后处理与修复阶段需要联动治理的显存点（例如转换前主动释放或缩短改写场景专用保活）。

### 11.4 可懂度、音色相似度与原句未改动占比（效果总表）

- **指标口径**：`CER_t` = 中心 Whisper 识别配音相对「改写后目标台词 `final_text`」的繁简归一 CER（衡量**合成是否忠实说出了要它说的话**，越低越清晰/无漏字/无幻觉）；`CER_o` = 相对原 ASR 台词的 CER；`spk_cos` / `top1` / `margin` = 无监督说话人聚类口径（配音与原声说话人质心的余弦、归属命中率、对非本说话人的余弦差）；`A_spk_cos` / `A_top1` / `A_margin` = Clip A 按干净声纹参考 `A1/A2/A3` 各自成类的 3 分类指标。
- **重要口径区分**：`s2s` 与 `cosy3` **不做文本改写**（`final_text == original_text`），因此二者的 `CER_t` 与 `CER_o` 数值完全相同（衡量「原词经川话声学渲染后的可听回程度」），与改词路线的 `CER_t`（相对川话新词）不处于同一文本目标上，不应直接拿绝对值横比。
- **「暖原句未改动句占比」的精确定义**（避免误读）：`norm(original_text) == norm(final_text)` 的**句数占比**（去标点/空白、小写归一后整句完全相同的句段比例，按句计不按字数计）。它衡量的是 **LLM 原封照抄了多少句**，数值高 = 川话改词覆盖率低；它与 §11.5 讨论的「短句许可保留规则」与「长度护栏静默回退」直接相关。

| 路线 | CER_t 暖均值 ↓ (B/A/C) | CER_o 暖均值 ↓ | 冷 CER_t 均值 ↓ | spk_cos ↑ | top1 ↑ | margin ↑ | A_spk_cos ↑ | A_top1 ↑ | A_margin ↑ | 暖原句未改动句占比 (B/A/C) |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|---|
| `s2s` | 0.524 (0.192/0.769/0.610) | 0.524 | 0.547 | 0.094 | 0.413 | -0.006 | 0.105 | 0.000 | -0.032 | 不改词(100%同原文) |
| `cosy3` | 0.247 (0.217/0.231/0.293) | 0.247 | 0.462 | 0.449 | 0.897 | 0.194 | 0.364 | 1.000 | 0.134 | 不改词(100%同原文) |
| `qwen3tts` | 0.536 (0.301/0.846/0.462) | 0.613 | 0.438 | 0.025 | 0.405 | -0.050 | -0.024 | 0.000 | -0.129 | 28.6%/33.3%/33.3% |
| `scclone` | 0.123 (0.088/0.231/0.050) | 0.206 | 0.066 | 0.525 | 0.933 | 0.221 | 0.397 | 1.000 | 0.186 | 28.6%/33.3%/20.0% |
| `scseedvc` | 0.362 (0.283/0.462/0.342) | 0.463 | 0.329 | 0.517 | 0.889 | 0.209 | 0.364 | 0.667 | 0.126 | 28.6%/33.3%/33.3% |
| `sccosyvc` | 0.245 (0.221/0.385/0.128) | 0.367 | 0.399 | 0.553 | 0.944 | 0.231 | 0.487 | 1.000 | 0.275 | 28.6%/50.0%/16.7% |
| `ming3` | 0.351 (0.044/0.615/0.395) | 0.442 | 0.319 | 0.495 | 0.889 | 0.202 | 0.423 | 1.000 | 0.149 | 28.6%/33.3%/33.3% |
| `soulx` | 0.428 (0.248/0.600/0.436) | 0.583 | 0.335 | 0.523 | 0.778 | 0.177 | 0.470 | 1.000 | 0.232 | 28.6%/0.0%/50.0% |
| `voxcpm` | 0.533 (0.319/0.308/0.972) | 0.585 | 0.633* | 0.287 | 0.722 | 0.054 | 0.271 | 0.500 | 0.043 | 28.6%/50.0%/66.7% |
| `vevo2` | 0.410 (0.248/0.615/0.366) | 0.464 | 0.358 | 0.503 | 0.778 | 0.179 | 0.394 | 0.667 | 0.082 | 28.6%/33.3%/16.7% |

注：`*` `voxcpm` 冷 CER_t 均值仅由成功回读的 C、B 两片计算（A 冷后处理 ASR 报 `center_whisper_failed` 缺测），不可视为三片完整均值。

### 11.5 Clip A 多角色保音色与 F0 音高保真

Clip A 的干净参考实测特征：`A1` F0≈417 Hz（女声，1.87s）、`A2` F0≈301 Hz（1.26s）、`A3` F0≈289 Hz（0.43s 超短句「聋了」）；CAM++ 互余弦 `cos(A1,A2)=0.107`、`cos(A1,A3)=0.164`、`cos(A2,A3)=0.402`（A1 特征独立性强；A2/A3 基频接近且 A3 极短）。

| 路线 | A_spk_cos ↑ | A_top1 ↑ | A_margin ↑ | A_margin_min ↑ | CER_t (A) ↓ | Clip A F0 原声→配音 Hz（A1 / A2 / A3） | 音高与音色保真判读 |
|---|---:|---:|---:|---:|---:|---|---|
| `s2s` | 0.105 | 0.000 | -0.032 | -0.055 | 0.769 | A1: 425→214；A2: 292→192 | 女声 A1 425→214 Hz 压成低男声区，且串外部参考音色（A_top1=0.000、A_margin=-0.032） |
| `cosy3` | 0.364 | 1.000 | 0.134 | 0.063 | 0.231 | A1: 420→186；A2: 296→308；A3: 292→337 | CAM++ A_top1 虽为 1.000，但 A1 女声 420→186 Hz 基频被压低 234 Hz（听起来明显偏男声/低沉） |
| `qwen3tts` | -0.024 | 0.000 | -0.129 | -0.174 | 0.846 | A1: 423→147；A2: 319→135；A3: 293→219 | 固定 Eric 男声载体：A1 423→147 Hz、A2 319→135 Hz，角色性别与音色整体替换（A_spk_cos=-0.024） |
| `scclone` | 0.397 | 1.000 | 0.186 | 0.026 | 0.231 | A1: 422→266；A2: 274→337；A3: 289→254 | A_top1=1.000 归属全对，但 A1 仍从 422 降到 266 Hz（女声偏低沉），A2/A3 偏高 20–50 Hz |
| `scseedvc` | 0.364 | 0.667 | 0.126 | -0.102 | 0.462 | A1: 421→312；A2: 319→260；A3: 293→248 | A1 421→312 Hz 仍下压 109 Hz，A_top1=0.667 有一句串到别的参考类 |
| `sccosyvc` | 0.487 | 1.000 | 0.275 | 0.226 | 0.385 | A1: 421→263；A2: 287→319 | A_top1=1.000、A_margin 0.275 全场最高，但 A1 421→263 Hz 下压明显；warm ASR 把 A2/A3 并为一句 |
| `ming3` | 0.423 | 1.000 | 0.149 | 0.009 | 0.615 | A1: 416→339；A2: 312→372；A3: 292→285 | 三条 F0 偏差均在 ±77 Hz 内（±23%），女声区基本守住；A_top1=1.000，但 A 段 CER_t 偏高（0.615） |
| `soulx` | 0.470 | 1.000 | 0.232 | 0.190 | 0.600 | A1: 423→354；A2: 315→276；A3: 292→327 | **音高与女声域保持综合最好之一**：A1 423→354 Hz 仍在自然女声区间，A2/A3 偏差 <35 Hz，A_top1=1.000、A_margin 0.232 |
| `voxcpm` | 0.271 | 0.500 | 0.043 | -0.048 | 0.308 | A1: 422→148；A2: 288→348 | A1 422→148 Hz 女声被彻底压成男声区，A_top1=0.500（warm ASR 仅分出 2 段） |
| `vevo2` | 0.394 | 0.667 | 0.082 | -0.061 | 0.615 | A1: 424→425；A2: 304→301；A3: 293→393 | **A1/A2 均值基频几乎逐赫兹复现**（均值差 ≤3 Hz；A1 单句实测 424.5→424.6 Hz，A2 304→301 Hz），A_top1=0.667（A3 极短句偏离 293→393 Hz） |

### 11.6 正式基准暴露的五类系统性缺陷（直接驱动下一轮提速与修复）

#### （1）原句未改动句占比偏高：「短句保留规则」+「长度护栏静默回退」双重来源

代码与数据交叉定位到两条确切机制（`src/model_center/internal/runtimeadapter/dialect_rewrite_qwen3tts.go` 与 `runtimejobs/dialect_contract_qwen3tts.go`）：

- **机制 A：prompt 主动允许 `<10` 字残句不改**。`rich` 的 rule3（`dialect_rewrite_qwen3tts.go:116`）明确写着：`对不足 10 字的半句残句或固定剧名片段，允许只改最自然的虚词或保留原句骨架`。对照实测未改句清单，命中得严丝合缝：
  - Clip A 第 2 句 `老二跟你說話呢`（**7 字**，7260–8540ms）→ 7 个路线暖轮全部原样保留；
  - Clip C 未改句清一色是短残句：`好`（**1 字**，12000–12380ms）、`周元,手机`（**5 字**）、`自己拿`（**3 字**）——例如 `soulx` C 段 6 句里这 3 句全部未改，直接造成其 C 段未改占比 **50.0%**（3/6），`voxcpm` C 段更高达 **66.7%**（4/6，额外多一句 `其實你們這樣住也挺方便的` 长句也未改）。
- **机制 B：`srcN >= 6` 长度护栏静默回退原句且不打标记**（`dialect_rewrite_qwen3tts.go:242-248`）：当 `srcN >= 6` 且 LLM 输出字数落在 `[int(0.72*srcN+0.5), int(1.35*srcN+0.5)+2]` 之外时，代码直接把 `Text` 覆写回 `src` 原文（`:246`），**既不返回错误也不写日志/回执字段**。因此外部看到 `original_text == final_text` 时，无法区分是「LLM 自己没改」还是「LLM 改了但被长度护栏吞掉」。
  - 典型疑点：Clip B 第 6 句 `丈夫更在她生产期间背叛婚姻她带着两个孩子离婚`（**22 字**，17780–22280ms）在全部路线暖轮**都原封不动**（合法窗口为 16–32 字）。22 字的剧情长句并不属于 `<10` 字许可保留范围，最可能是 LLM 加了过多衬词/解释导致超 32 字（或大幅缩句 <16 字）后被 `:245` 静默回退（也可能是 LLM 在 `text` 字段直接照抄而 `plan` 另写一套，当前未落盘 `plan` 原文可供审计）。这同时暴露了 `plan` 字段花了大量 decode 时间却没被程序校验/利用的浪费。

#### （2）坏改写漏网：`plan` 的约定词「无」被写进 `text`，`srcN < 6` 无长度保护，TTS 直接念「无」

- 实测 `sc_c_sichuan_scclone_cold`（`report.json` `segments`）出现：
  - `seg-0005`（21150–22340ms，1190ms）`ORIG: 周元,手机 => FINAL: 无` —— 配音真的去合成并播放「无」这个字；
  - `seg-0006`（22820–24000ms）`ORIG: 自己拿 => FINAL: 自己个拿个` —— 3 字短句被叠词膨胀到 6 字；
  - 同片 `seg-0002` 在冷轮被改成 `你个啷个来了个你记得我个你哥提过个`（`ORIG: 你怎么来了你记得我你哥提过`）——大量无意义衬字 `个` 堆砌，导致改写文本字数膨胀 31%（`formal_text_stats.json` 中 Clip A 部分冷轮 `char_ratio_fin_over_orig` 达 **1.3077**）。
- **代码放行链路（逐行核实）**：`周元,手机` 共 **5 个 rune** → `dialect_rewrite_qwen3tts.go:242` 的 `if srcN >= 6` 长度护栏**直接跳过**；随后 `DialectRewriteResultValid`（`dialect_contract_qwen3tts.go:80-90`）只调 `dialectTextClean`，而后者（`dialect_contract.go:33-35`）**只检查 `utf8.ValidString` + 非空 + 长度 ≤ maxBytes + 不含 `\r\n\x00`**，不查字面占位词「无」、不查语义/否定词/疑问句保持、不限字数比；最后 `engine/internal/dialect/run.go:298-301` 也只查 `ID` 一致且 `strings.TrimSpace(Text) != `。**字面字符串 `"无"` 因此 100% 畅通无阻地进入 TTS 合成与混音成片。**「无」极可能是 LLM 受 prompt 中 `plan` 字段「没有可替换的词就写『无』」（`:141`）的约定干扰，误把 plan 的占位词写进了 `text`。

#### （3）ASR 分句边界在冷/暖轮之间波动（非 `GroupSegments` 丢句所致）

- 全部 60 组 `report.json` 的 `dropped_tiny_segments` **全部为 0**（`GroupSegments` 一个过短段都没丢，`pipeline.go:273`）。
- 但 30 对同路线同切片冷/暖对比中，有 **7 对**合并后段数不同：`s2s` A 冷 3 / 暖 2，`sccosyvc` A 冷 3 / 暖 2，`voxcpm` A 冷 3 / 暖 2，`cosy3` C 冷 5 / 暖 6，`s2s` C 冷 5 / 暖 6，`scclone` C 冷 6 / 暖 5，`scseedvc` C 冷 5 / 暖 6。例如 `scclone` C 段冷轮把末尾切成 `周元,手机`(21150–22340ms) 与 `自己拿`(22820–24000ms) 两段，暖轮则合并成 `周元,手机自己拿老子够不够`(21150–24000ms) 一段。
- 结论：段数差异来自上游 Whisper `highlight.transcribe`（`run.go:254-270`）在不同运行下的 VAD/cue 边界切分波动，而不是后处理合并丢弃。这不仅影响对齐评估（后处理按时间重叠匹配），还导致冷/暖轮送入 LLM 的 `cues` 不同 → `Temperature=0` 下输出依然不同，进而改变整条链路的音色与口音表现。工程上若要结果可复现与可比，需要固定 ASR cue 切分策略（或先固定转写快照再切方言）。

#### （4）多模型音色/音高漂移与局部整段崩坏

- **女声/高音被压成男声区**：Clip A `A1` 原声 ~422 Hz，被 `qwen3tts`（Eric 预设男声，423→147 Hz）压掉 276 Hz 属于「设计使然的不保原音色」，但**号称保音色的路线里** `cosy3`（420→186）、`voxcpm`（422→148）、`sccosyvc`（421→263）、`scclone`（422→266）、`scseedvc`（421→312）仍把 A1 明显拉低；`s2s` 更是 425→214 Hz 且 `A_top1=0` 整体串到外部参考音（Seed-VC 外部川话参考本身带音色泄漏，虽然定位就是 S2S 风格基线）。基频下压的共性诱因之一是 prompt 切片把邻居男声/背景人声混进了参考窗（或超短句借邻句补 prompt 时长）：例如 `voxcpm/worker.py:43` `min_prompt_sec=4.0`（默认），对 1.2s 的 A1 句会前后借音凑满 4s，若 `slice_segment_prompt` 的边界保护在极短相邻间距下仍混入了邻近男声/非目标片段，就会拉低 prompt F0 并稀释音色。
- **`voxcpm` C 段暖轮整段识别崩坏**：`sc_c_sichuan_voxcpm_warm` 的 6 句目标 `你死嘛 / 你咋个来了… / 好 / 其实… / 周元… / 自己拿`，经中心 Whisper 回读**只剩 `好 谢谢大家` 四个多字**（`CER_t = 0.972`），其中 seg-0001（580–1730ms，`final_text=你死嘛`）`campplus_cos` 仅 **0.2138**、`dub_f0_median_hz = null`（基频检测不到有效浊音，说明该段输出接近静音、纯噪声或极短促的哑音）。这是典型的 **AR 大模型在短 prompt/非自然文本（`你死嘛` 这类生硬拼接改写）下早停或退化成无效音频**，必须配合「输出能量/时长下限检测 + 失败回退原声（或重试）」护栏，而不是把哑音混进成片。
- **`cosy3` / `scclone` 川话浓度与清晰度的结构性张力**：`scclone` 的 `请自然口语表达` 并非漏配，而是 §7.3 探针 `p1_textonly` 的主动选型（改词后若用 `请用四川话表达` 即 `p1_instruct2`，CER 飙到 **40.3%**，字被念糊；更强地域描述 `p1_strong` CER **44.2%** 且出现负 `margin_min` 串人；`p1_textonly` 探针 CER 14.0% 不串人）。代价就是正式基准看到的：声学上川话腔调变淡、正字层面又受 rule3 `<10` 字许可保留与长度回退限制，导致「听得清但不够川 / 川句覆盖不全」。而 `cosy3` 用 `请用四川话表达` 不改词时 CER_t 为 **0.247**，说明在不改词条件下它清晰度尚可，但 A1 F0 压到 186 Hz。

#### （5）许可红线复核（商用分发一票否决）

- 本基准里**保音色综合表现靠前的多条路线有不可商用的许可证或组件约束**：`vevo2` 权重 **CC BY-NC-ND 4.0**（禁止商业使用与演绎，严禁进入任何商用安装包/服务，本次仅作四通道解耦的研究对照）；`s2s` 整路线与 `scseedvc` 的 VC 段使用 Seed-VC V2（**GPL-3.0**，且原生采样率上限 22.05 kHz）。
- 许可证干净（Apache-2.0 / MIT）且进入综合候选池的路线：`cosy3`（Apache-2.0，但不改词、F0 下压）、`qwen3tts`（Apache-2.0，固定 Eric 音色不保原演员）、`scclone`（Apache-2.0）、`sccosyvc`（Apache-2.0，但最慢且级联复杂度最高）、`ming3`（**MIT**，F0 保持较稳、冷显存最省 8029 MiB）、`soulx`（**Apache-2.0**，女声 F0 保持最佳、A_top1=1.0，但 CER_t 0.428 偏高）、`voxcpm`（Apache-2.0，但显存高、存在整段哑音崩坏与 F0 压男声风险）。`Qwen2.5-7B-Instruct`（`local-text` 改写模型）为 Apache-2.0，无额外限制。

### 11.7 正式基准综合结论与下一阶段工作优先级

按「真实男女对白场景能否用、好不好用」的标准（许可干净是商用前提），对 10 条路线形成如下分层判断（最终选型还须结合下一步男女混合对白 MG 片段实测，见 §12 后续增补）：

1. **免改词路线（速度/显存优先，但川话只靠声学腔调）**：`cosy3` 明显优于 `s2s`——`cosy3` 暖端到端 46.3s、冷 89.6s，CER 0.247、A_top1=1.0、Apache-2.0；缺点是女声 F0 压成男声区（420→186 Hz）且不替换任何川话词汇。`s2s` 虽最快最省显存之一，但音色串人严重（spk_cos 0.094、A_top1=0）、CER 0.524 且 GPL-3.0 + 22.05kHz，**不建议作为商用候选**。
2. **单阶段改词+保音色候选主力（Apache-2.0）**：
   - **`scclone`**：文本忠实度与稳定性第一（CER_t 暖 **0.123**、冷 **0.066**，B/C 段暖 CER_t 低至 0.088/0.050），spk_cos 0.525、top1 0.933、A_top1=1.0，暖整机峰值 11.2 GB 安全。两大短板：① 文本层面川话覆盖受 `<10` 字保留与长度静默回退影响；② 女声 F0 仍下压（A1 422→266 Hz）。
   - **`ming3`**：**MIT 许可最干净之一**，冷整机显存全场最低（8029 MiB）、`torch alloc` 最低（2964 MiB），Clip A 三条 F0 全部保持在 ±77 Hz 内、A_top1=1.0，B 段暖 CER_t 低至 **0.044**；短板是 A 段（0.615）与 C 段（0.395）CER_t 不稳（存在个别词被吞/幻听成 `三妹啊…` 等）。
   - **`soulx`**：Apache-2.0，女声 F0 与 A_margin 综合最自然（A1 423→354 Hz、A_top1=1.0、A_margin 0.232），适合对音色自然度要求高的女声对白；短板是整体 CER_t 0.428（A 段 0.600）偏高，且有 `<10` 字保留导致的 C 段 50% 未改。
   - **`sccosyvc`**：A_top1=1.0 与 A_margin=0.275 音色归属最好、Apache-2.0，但暖端到端均值 **372.9s**（B 段 **630.3s**）全场最慢，冷均值 **414.5s**，工程性价比低，作为级联 VC 对照保留。
   - **`voxcpm`**：单阶段核心转换极快（A 段暖 10.6s、暖 RTF 1.27），但文本改写拖慢整体、显存偏高（暖最大 12.9 GB）、A1 女声压成男声（422→148 Hz）、C 段暖整段崩坏（回读只剩「好 谢谢大家」）且冷后处理 ASR 失败 1 次，**当前状态不具备上线可靠性，必须加能量/时长回退护栏并修 prompt 切片**。
   - **`vevo2`**：F0 控制精度惊艳（A1 424→425 Hz）且干净参考池已消除演员克隆泄漏，但 **CC BY-NC-ND 4.0 严禁商用** + **暖整机峰值 15.0 GB（距 16GB 仅 ~1.3 GB 余量）** + A_top1 仅 0.667、A 段 CER_t 0.615，定位严格限定为「非商业研究性能天花板参照」。
3. **下一阶段硬指标与执行顺序**（均已由本节数据直接锁定根因，不凭猜测）：
   - **P0 先补真实男女对白基线**：现有 Clip A 是 10s 短高光、Clip B 是单人口播旁白、Clip C 未核性别角色数，缺少一段边界干净、成年男性与成年女性交替对话的标准片段。必须先在**未改代码**上跑男女混合片段（EP49 39.2–56.85s 夫妻对话 MG 基线，cold 10 路线）拿到「现在生成的结果」基线，再改代码做同片段前后对比。
   - **P1 LLM 改写 200s → 几十秒**（`shim/llama.go` 走 patchset/core hook）：① 修正 llama-server 后端识别，使 CPU 二进制不再因 `ngl=999` 只拿 4 线程（走物理核线程数，并保证 `--n-gpu-layers` 与实际后端一致）；② 精简 GBNF grammar（去掉 `char{1,2048}` / `char{2,120}` 超大区间展开，改用紧凑字符类循环规则）并优化 `plan` 生成开销；③ 控制 `--parallel` / 上下文分配与 prompt 前缀缓存命中，避免无谓全量 prefill；④ 保证 **patchset / 模型中心架构** 落地，不破坏标准构建与绑定链。
   - **P1 文本护栏与可观测性**：收紧 `rich` rule3 对剧情完整句的 `<10` 字保留漏洞（仅对 1–2 字语气词/纯人名允许不改，不得对 `老二跟你說話呢`/`周元,手机` 整句豁免）；所有长度比检查覆盖 `srcN < 6`（改为 `srcN >= 1` 的分档窗口），拦截字面 `无`/`未知` 等占位词、异常叠词堆砌（连续重复 `个` 等）与否定词/疑问语气篡改；长度回退或异常时改为**显式重试或回退原句并写入 `report.json` 标记**，杜绝无声吞改；改写完成后及时释放 llama 显存（或缩短改写专用空闲保活）降低与声学 worker 叠加峰值。
   - **P1 Worker 声学护栏**：转换后对每句输出做**能量峰值/有效浊音时长/与目标字数预期时长比**检测，出现哑音/近静音（如 `voxcpm` C 段 seg-0001）或超窗长尾时**重试有限次数，仍失败则回退该句原声**（宁可少一句方言也不能出哑片/念「无」）；修正 `voxcpm` `min_prompt_sec=4.0` 对短句的邻居借音策略与女声 F0 下压（`cosy3`/`scclone`/`voxcpm` prompt 窗纯化与 F0 保护）。
4. **基线留档**：本节的 `formal_all10_summary.md/.json`、`formal_60_audit.json`、`post_effect_warm.json`/`post_effect_cold.json`、两份 `benchmark_summary.json`（BA 与 C 目录）与 `machine_peak_vram_cold_warm.json` 共同构成本次未修改代码正式基线的完整证据集。
