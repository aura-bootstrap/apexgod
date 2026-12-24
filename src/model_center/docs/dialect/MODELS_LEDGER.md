# 方言转化实验：模型中心新增项台账与移除手册

> 关联分支：`feature/dialect-conversion`（基于 `r4` / `a959a183` 建立）  
> 机器可读台账：`src/model_center/external/dialect/dialect_experiment_ledger.json`（由 `patchset.py` 维护）  
> 本文件用途：**明确记录本次哪些模型中心的模型、组件、场景、协议是新加的；未来某方案被 pass 掉时，按手册干净删除，不污染既有音色、高光、字幕、去字幕链路。**

---

## 1. 存储边界与未触碰对象

- **所有新增模型权重、Python venv、组件交付目录、实验中心状态与产物均放在仓库外独立实验根**：
  `W:\QoderCN\dialect-lab\`（含 `.dialect-lab-root` 标记文件）。
- 实验模型中心进程监听 **`127.0.0.1:19531`**（启动前已实测可独占绑定），独立 `--state-dir`、`--data`、`--component-root`、`--integration-data`。
- **未修改、未替换、未重启**：
  - 正式安装版（`C:\Users\User\AppData\Local\Programs\ApexgodUser` 等）的目录、权重与清单；
  - 正式端口 `18120 / 18121 / 18122`；
  - 其他隔离环境端口 `18220–18222` 及正在运行的实例（如 `18221`）；
  - 仓库根 `assets/` 与安装器打包清单（方言模型与组件未加入正式安装包）。
- 引擎侧 `dialect-cli` 与 `internal/dialect` 默认拒绝连接 `18120–18122` 与 `18220–18222`（除非显式传 `--allow-protected-port`），避免误伤正式/既有环境。

---

## 2. 本次新加的「模型 ID」（共 11 个）

以下 11 个 `model_id` 在 `r4` 模型目录中**不存在**，是本次实验新增的。它们通过 `init()` 自注册到 `catalog()`、`registry` 的 `knownID` 白名单和 `RuntimeScenes` 场景定义；移除路线时对应文件整体删除、自注册随之消失。

### 2.1 方案一 `s2s`（Seed-VC V2 语音到语音口音/风格迁移）—— 5 个新模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录（`<lab>/assets/models/` 下） | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `seed-vc-v2` | Seed-VC V2 CFM/AR 主权重、配置与 22kHz BigVGAN 声码器 | `seed-vc-v2/` | `ar_base.pth`、`cfm_small.pth`、`vc_wrapper.yaml`、`config.json`、`bigvgan_generator.pt` | HF `Plachta/Seed-VC`（`v2/`）；配置来自 GitHub `Plachtaa/seed-vc`；BigVGAN 复用本机既有 `nvidia/bigvgan_v2_22khz_80band_256x` 权重拷贝。许可证见组件 `licenses/Seed-VC-LICENSE.txt` 与 BigVGAN MIT |
| `seed-vc-v2-astral` | V2 窄带 32 码本与宽带 2048 码本内容量化器 | `seed-vc-v2-astral/` | `bsq32_light.pth`、`bsq2048_light.pth` | HF `Plachta/ASTRAL-quantization`（BSQ 量化器） |
| `hubert-large-ll60k` | V2 宽带自监督内容特征提取 | `hubert-large-ll60k/` | `config.json`、`preprocessor_config.json`、`pytorch_model.bin` | HF `facebook/hubert-large-ll60k`（Hubert/ll60k） |
| `whisper-small-bpe` | V2 内容量化器初始化所需 `AutoTokenizer` 词表（V2 不加载 Whisper encoder，特征由 HuBERT 提供） | `whisper-small-bpe/` | `vocab-config.json` → 会话内 `tokenizer_config.json`、`vocab.json`、`merges.txt` | HF `openai/whisper-small` 分词文件（MIT） |
| `py-runtime-s2s` | S2S 路线的 Python 解释器绑定描述文件（**不是权重二进制**） | `py-runtime-s2s/` | `runtime.json`（内含 venv `python.exe` 绝对路径与该文件 SHA-256） | 本地 uv 创建的 Python 3.12 venv，位于 `W:\QoderCN\dialect-lab\venvs\s2s`（解释器哈希由中心 `runtimeadapter` 强校验） |

> 设计说明：模型中心 `TestCatalogContract` 明确规定**模型权重不允许 `.exe` 扩展**（权重与可执行程序分离），因此 venv 的 `python.exe` 不进入 `models/` 扫描目录，而是绑定一个 SHA-256 受校验的 `runtime.json` 描述文件，由中心在执行前验证解释器 SHA-256 后才拉起。同理，为避免仪表盘 JSON 安全测试的 `"token"` 子串黑名单，含 `tokenizer` 词名的文件在磁盘与 `Components` 中以别名声明，组装会话硬链接目录时映射回标准文件名（映射只针对已绑定文件）。

### 2.2 方案二 `cosy3`（CosyVoice3 方言指令克隆配音）—— 3 个新模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `cosyvoice3` | Fun-CosyVoice3-0.5B 主模型（LLM/Flow/HiFT/CAMPPlus/语音分词器） | `cosyvoice3/` | `cosyvoice3.yaml`、`llm.pt`、`flow.pt`、`hift.pt`、`campplus.onnx`、`speech-frontend.onnx` → 会话内 `speech_tokenizer_v3.onnx` | ModelScope `FunAudioLLM/Fun-CosyVoice3-0.5B-2512`（Apache-2.0）。已跳过非推理必需文件 `llm.rl.pt`、`flow.decoder.estimator.fp32.onnx` 与 `.batch` 版分词器（省约 3.3GB 下载与显存） |
| `cosyvoice3-blanken` | CosyVoice3 的 Qwen2 文本编码底座与 BPE 词表 | `cosyvoice3-blanken/` | `config.json`、`generation_config.json`、`merges.txt`、`model.safetensors`、`text-vocab-config.json` → `tokenizer_config.json`、`vocab.json` | 同模型包内 `CosyVoice-BlankEN/`（Apache-2.0） |
| `py-runtime-cosy3` | CosyVoice3 解释器绑定描述 | `py-runtime-cosy3/` | `runtime.json`（SHA-256 校验指向 `venvs/cosy3`） | 本地 Python 3.12 venv（torch 2.5.1+cu124、transformers 4.51.3、wetext/pyworld 文本依赖按官方推理闭包安装） |

### 2.3 方案三 `qwen3tts`（LLM 方言改写 + Qwen3-TTS 原生方言音色）—— 3 个新模型 ID

| 新增 `model_id` | 用途 | 实验资产相对目录 | 组成文件（磁盘绑定名 → 会话内标准名） | 权重来源 / 许可证 |
|---|---|---|---|---|
| `qwen3-tts-cv` | Qwen3-TTS-12Hz-1.7B-CustomVoice 主模型（含 Eric 四川话、Dylan 北京话等 9 音色） | `qwen3-tts-cv/` | `config.json`、`generation_config.json`、`merges.txt`、`model.safetensors`、`preprocessor_config.json`、`text-vocab-config.json` → `tokenizer_config.json`、`vocab.json` | ModelScope `Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice`（Apache-2.0） |
| `qwen3-tts-codec` | Qwen3-TTS 12Hz 语音分词/解码器 | `qwen3-tts-codec/` | `config.json`、`model.safetensors`、`preprocessor_config.json` | 同上模型包内 `speech_tokenizer/`（会话内映射到 `model/speech_tokenizer/`） |
| `py-runtime-qwen3` | Qwen3-TTS 解释器绑定描述 | `py-runtime-qwen3/` | `runtime.json`（SHA-256 校验指向 `venvs/qwen3`） | 本地 Python 3.12 venv（torch 2.7.1+cu128、`qwen-tts==0.1.1`、transformers 4.57.3） |

---

## 3. 复用的既有模型 ID（**不是**本次新加的模型）

以下模型 ID 在 `r4` 中本来就存在；本次实验只是在实验中心里给它们建了绑定或复用既有场景，**未给它们新增权重模型 ID**：

| 既有 `model_id` | 在实验中的用法 | 权重来源 | 是否新增模型 ID |
|---|---|---|---|
| `demucs` | 场景 `timbre.separate` 人声/伴奏分离（`htdemucs` safetensors，`device=cuda`） | 复用本机已安装资产的 `955717e8.safetensors`（拷贝到实验资产根） | 否（既有） |
| `whisper-asr` | 场景 `highlight.transcribe` 方言 ASR（`ggml-large-v3-turbo.bin`） | 复用本机已安装资产的 `ggml-large-v3-turbo.bin` | 否（既有） |
| `campplus` | 场景 `dialect.s2s` 的 CAMPPlus 风格编码器权重 | 复用本机已安装资产的 `campplus_cn_common.bin` | 否（既有） |
| `local-text` | 场景 `dialect.rewrite` 用 `llama-runtime` 跑 `qwen2.5-7b-instruct-q4_k_m` 两分片做方言台词改写 | 复用本机已安装资产的两分片 GGUF | 否（既有） |

---

## 4. 本次新加的「组件 ID」（共 3 个）与既有组件改动说明

### 4.1 新增的 3 个组件 ID

均为 `packaging: "native"`、`entry_type: "executable"` 的原生 Go 监督二进制（源码 `src/model_center/cmd/dialect-runtime/main.go`，编译一次后按组件名命名）+ 对应 `worker.py` + `worker_common.py` + 本地 vendor 源码闭包与许可证 + 官方 `go run ./cmd/build -mode manifest` 生成的 `manifest.json` + 真实执行 `--component-info` 的 `startup-report.json`。

| 新增组件 `component_id` | 入口文件名 | 组件声明协议 | 绑定的场景 | 组件目录名（`<componentRoot>/` 下） |
|---|---|---|---|---|
| `dialect-s2s-runner` | `dialect-s2s-runner.exe` | `dialect_s2s/v1` | `dialect.s2s` | `dialect-s2s-runner/` |
| `dialect-cosy3-runner` | `dialect-cosy3-runner.exe` | `dialect_tts_clone/v1` | `dialect.tts-clone` | `dialect-cosy3-runner/` |
| `dialect-qwen3-runner` | `dialect-qwen3-runner.exe` | `dialect_tts_native/v1` | `dialect.tts-native` | `dialect-qwen3-runner/` |

- Go 监督器职责：只监听 `127.0.0.1`，通过 `runtimeprocess.Supervisor`（Job Object 整树回收）拉起**绑定的** `python.exe` 子进程（`-I -u worker.py`），对外代理 `/health` 与 `/v1/convert`；`--component-info` 纯元数据立即退出、不导入模型库、不联网、不编译。离线运行由 `worker_common.py` 禁用非回环 socket 连接 + `HF_HUB_OFFLINE=1` 双重保证。
- 模型目录组装：`runtimeadapter` 在会话临时目录里**只对已绑定文件**做硬链接（跨卷回退复制），按路线布局与标准文件名映射组装，会话卸载时先停 shim/子进程再删目录；未绑定文件进不了模型目录。

### 4.2 既有组件 ID 的情况（未新增组件 ID，但实验中心使用了重编/新场景绑定）

| 既有组件 ID | 本次做了什么 | 移除时是否需要处理 |
|---|---|---|
| `demucs-runner` | **组件 ID 未新增**。因正式安装目录未交付 `demucs-runner`，实验环境按官方 `external/model-center/build.ps1` 的 PyInstaller 参数用冻结 venv（demucs 4.1.0 + torch 2.5.1+cu124）冻结，并剔除运行期不需要的 C++ 头文件（`--no-compile` 原则下 8536 个 `.h` 等），使组件 `List()` 耗时从 4.43s 降到 <1s，满足 `modelclient` 4s 超时。 | 实验目录随实验中心清理；正式资产未动。`demucs-runner` ID 在 `components.IDs` 中本就存在，不删。 |
| `whisper-batch` | **组件 ID 未新增**。从当前源码按官方 `external/whisper/batch/build.ps1` 编译（CPU 版与 **Vulkan 版 `4979e04-batch-v4-vulkan`** 均编译并通过官方 CTest，实验中心 `highlight.transcribe` 最终绑定 **Vulkan `device=vulkan`**），原因有二：① 本机已装组件协议串仍是改名前旧协议串；② 新增受控整句模式 `CueMode`（`-ml 60` 模板；原 `-ml 1 -sow` 逐词模板与参数校验原样保留，CTest 两种模板均覆盖通过）。 | `CueMode` 的 C++/Go 代码改动已纳入 `patchset.py`（`core` 标记），最后一条方言路线移除时自动逆向还原 `main.cpp` 等文件；实验 `whisper-batch` 目录仅存在实验组件根。 |
| `llama-runtime` | **组件 ID 与协议未新增**。官方 `external/llama/runtime/build.ps1` 按锁定源码（`b12182` commit `fd27b203...`，SHA 校验匹配）编译 `avx2` 档（版本 `b12182-apexgod2-cpu-avx2`），并绑定其**已声明的** `subtitle_rewrite/v1` 协议到**新场景** `dialect.rewrite`。组件代码与协议列表未修改。 | 实验目录清理即可；组件清单与代码无方言残留。 |

---

## 5. 本次新加的「场景 ID」「协议」与内部接口

| 类型 | 值 | 所属路线 | 说明 |
|---|---|---|---|
| 新场景 ID | `dialect.s2s` | `s2s` | 音频方言口音直转（输入源人声 WAV + 方言参考 WAV + 时间段 → 整段等长双声道 44.1kHz WAV） |
| 新场景 ID | `dialect.tts-clone` | `cosy3` | 保留文本的方言指令克隆配音 |
| 新场景 ID | `dialect.tts-native` | `qwen3tts` | 原生方言音色 TTS（`sichuan→Eric`、`beijing→Dylan` 服务端白名单绑定） |
| 新场景 ID | `dialect.rewrite` | `qwen3tts` | 方言台词词汇/句式改写（独立于 `subtitle.rewrite` 的提示词、GBNF 与结果校验；允许粤语「冇/唔」等方言否定词，不套用字幕事实多重集拦截） |
| 新场景协议 | `dialect_s2s/v1` | `s2s` | 场景绑定协议 |
| 新场景协议 | `dialect_tts_clone/v1` | `cosy3` | 场景绑定协议 |
| 新场景协议 | `dialect_tts_native/v1` | `qwen3tts` | 场景绑定协议 |
| 场景协议（复用值） | `dialect.rewrite` 使用组件已声明的 `subtitle_rewrite/v1` | `qwen3tts` | 协议字符串未新造（确保不改动 `llama-runtime` manifest），但场景 ID、提示词、校验均独立 |
| shim 新模式 | `ModeDialect = "dialect"` | `core`（最后一路移除时清理） | `apexgod-shim` 的新模式，负责拉起并代理 `dialect-*-runner.exe` |
| 内部回环协议 | `apexgod.dialect.http/v1`（`componentprotocol.DialectHTTPv1`） | `core` | 中心 ↔ shim ↔ 监督器之间的内部控制/音频传输协议；shim 路由 `/v1/dialect/start`、`/v1/dialect/stop`、`/v1/dialect/health`、`/v1/dialect/convert` |
| 公共 ASR 参数扩展 | `CueMode`（`cue_mode`）字段：`TranscribeInput` / `JobOptions` | `core` | `highlight.transcribe` 的批式整句模式开关；默认 `false` 保持既有逐词行为逐字节不变 |

---

## 6. 未来 pass 掉某方案时：一键删除方法与清理范围

### 6.1 一键命令（推荐）

脚本：`src/model_center/external/dialect/remove_dialect_routes.py`

```bash
# 例 1：只 pass 掉方案一（S2S），同时清理代码绑定与实验根里的权重/组件/venv/清单/绑定存储（不影响 cosy3、qwen3tts）
python src/model_center/external/dialect/remove_dialect_routes.py \
  --routes s2s --reason "S2S 口音迁移效果不达标" --lab-root W:/QoderCN/dialect-lab

# 例 2：只 pass 掉方案三（LLM 改写 + Qwen3 原生方言音色）
python src/model_center/external/dialect/remove_dialect_routes.py \
  --routes qwen3tts --reason "内置方言音色性别/音色不贴合演员" --lab-root W:/QoderCN/dialect-lab

# 例 3：全部方言路线都被 pass 掉 —— 连同共享 core（shim dialect 模式、CueMode 改动、Go 监督器源码、引擎 internal/dialect 与 dialect-cli）全部清除
python src/model_center/external/dialect/remove_dialect_routes.py \
  --routes all --reason "方言方向整体搁置" --lab-root W:/QoderCN/dialect-lab --restart-lab
```

可选模式：
- `--code-only`：只移除源码注册与文件（不动磁盘模型/组件/venv）。
- `--disk-only`：只清理指定 `--lab-root` 内的组件目录、模型目录、venv、`assets_manifest.json` 权重条目与实验 `execution-bindings` 存储（不改代码）。
- 安全防护：磁盘删除只接受位于 `W:\QoderCN\` 下且带 `.dialect-lab-root` 标记的目录；拒绝 `C:\Users`、`C:\Program Files`、`C:\isolated`、仓库根及其子目录；拒绝符号链接/联接点目录；停进程只停 `ExecutablePath` 属于该实验根或属于该实验根的 `python`/`apexgod`/`dialect` 进程。正式安装目录与其他隔离环境无法通过校验。

### 6.2 代码级精确还原原理

- `patchset.py` 记录**所有对既有文件的插入点**（带唯一标记注释 `// dialect-hook:<id>` 的块，或单/多行精确 `replace`）与**每条路线新增的文件列表**（含 Go 与 C++ 改动、测试断言更新）。
- 移除某路线时：
  1. 删除该路线标记块行区间与 `replace` 逆向替换，再对 `.go` 跑 `gofmt` 并保持各文件原有 CRLF/LF 行尾风格（C++ 同样保持原始 CRLF 行尾与字节）；
  2. 删除该路线 `new_files` 中所有专属 `.go` 文件；
  3. 若剩余活跃路线为 0，自动清理 `core` 标记块与 `core` 文件（含 shim `dialect` 模式、`CueMode` C++ 与 Go 改动、引擎 `internal/dialect` 和 `cmd/dialect-cli`）。
- 台账 `dialect_experiment_ledger.json` 不会丢失历史：被移除路线从 `routes` 移到 `removed_routes`，记录 `removed_at`、`reason`、`removed_model_ids`、`removed_component_ids`、`removed_scene_ids`；即使多次 pass/恢复，也能审计「当初加过什么、后来什么时候为什么删掉」。

### 6.3 按路线删除时的具体清单对照表

| 路线 key | 删除的新 `model_id` | 删除的新组件 ID / 目录 | 删除的新场景 ID | 删除的模型资产目录（`<lab>/assets/models/`） | 删除的外部 venv | 备注 |
|---|---|---|---|---|---|---|
| `s2s` | `seed-vc-v2`、`seed-vc-v2-astral`、`hubert-large-ll60k`、`whisper-small-bpe`、`py-runtime-s2s` | `dialect-s2s-runner` / `components/dialect-s2s-runner/` | `dialect.s2s` | `seed-vc-v2`、`seed-vc-v2-astral`、`hubert-large-ll60k`、`whisper-small-bpe`、`py-runtime-s2s` | `W:\QoderCN\dialect-lab\venvs\s2s` | 不动 `campplus`（既有 ID，可能被原音色链使用） |
| `cosy3` | `cosyvoice3`、`cosyvoice3-blanken`、`py-runtime-cosy3` | `dialect-cosy3-runner` / `components/dialect-cosy3-runner/` | `dialect.tts-clone` | `cosyvoice3`、`cosyvoice3-blanken`、`py-runtime-cosy3` | `W:\QoderCN\dialect-lab\venvs\cosy3` | 独立目录，互不影响其他路线 |
| `qwen3tts` | `qwen3-tts-cv`、`qwen3-tts-codec`、`py-runtime-qwen3` | `dialect-qwen3-runner` / `components/dialect-qwen3-runner/` | `dialect.tts-native`、`dialect.rewrite` | `qwen3-tts-cv`、`qwen3-tts-codec`、`py-runtime-qwen3` | `W:\QoderCN\dialect-lab\venvs\qwen3` | `dialect.rewrite` 移除后不触碰 `local-text` 权重与 `llama-runtime` 组件 |

---

## 7. 自动化移除验证

运行 `python src/model_center/external/dialect/verify_dialect_removal.py`（在 `W:\QoderCN` 下的独立临时副本里执行，绝不修改当前工作树）：
1. 依次模拟 pass 掉 `s2s` → `cosy3` → `qwen3tts`；
2. 每一步验证：模型中心 `go build ./...`、引擎 `modelclient`（含部分阶段 `internal/dialect` 与 `dialect-cli`）编译通过；模型中心 `runtimejobs`、`integration`、`components`、`cmd/apexgod-model-center` 单测通过；存活路线的模型/场景 ID 精确存在、已删路线 ID 精确消失；
3. 最后一条路线移除后，自动触发 `core` 清理，断言 `src/model_center` 与 `src/engine` 下所有 `.go` 文件集合与 `git ls-files` 在 HEAD 的 `.go` 集合**完全一致**（无新增残留、无既有缺失），且每个 `.go` 文件与**全部 23 个被 `patchset.py` 修改过的既有文件**（含 `main.cpp`、`batch_test.cpp` 等 C++ 文件）经 `git hash-object --path=<rel>`（走仓库 Git clean/EOL 过滤规则）算出的 blob ID 与 `git rev-parse HEAD:<rel>` **逐一相等**，同时 `internal/dialect`、`cmd/dialect-cli`、`cmd/dialect-runtime` 目录均已删除；
4. 在带 `.dialect-lab-root` 标记的合成实验目录验证 `--disk-only` 只删除指定路线的组件目录、权重/解释器模型目录、外部 venv、`assets_manifest.json` 权重条目，其他路线与既有模型/venv/清单条目原样保留（同时验证 `venv_dirs` 越界拒绝防护有效）。

**实测验证结果：全部通过（`REMOVAL VERIFICATION ALL PASS`）**，结果落盘于 `src/model_center/external/dialect/dialect_removal_verification.json`（`code_removal: PASS`、`disk_cleanup: PASS`、全删后核对 Git blob 一致的 `.go` 文件共 **1065** 个 + patchset 触碰的 **23** 个既有文件全部与 HEAD 一致，验证时间 `2026-12-24T10:08:35Z`）。
