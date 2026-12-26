# 第三方模型、代码、依赖与数据集许可证及归属说明（ATTRIBUTION AND LICENSES）

本文档属于 `src/model_center/external/dialect/lab_tools/` 复现工具包与分支 `feature/dialect-conversion` 的 10 条短剧对白方言转化路线，说明：

1. 各路线使用的上游 Python / C++ 源码（vendor 闭包与 native 构建源码）来源、精确 commit、许可证与本地修改；
2. Go 模块依赖（含实际链接进各二进制的依赖）与 PyInstaller 冻结组件（`demucs-runner`）捆绑依赖的许可证；
3. 99 个非运行时权重/配置文件（19 个方言 owned 权重模型 ID + 5 个基线复用模型 ID）以及 11 个 `py-runtime-*` 解释器描述文件的逐文件来源与许可证；
4. 随包 bundled 文件、数据集参考音、短剧切片与分离人声、短剧台词夹具的版权与许可边界；
5. 7 个 Python venv 运行期主要依赖许可证，以及按 10 条路线划分的商用合规速查结论。

**数据口径与免责声明**：所有文件计数、commit、sha256、许可证 API 字段均来自仓库内锁定 JSON、`patchset.py`/`dialect_experiment_ledger.json`、本机 Go module cache 中实际下载的 `LICENSE` 文件、`go list -deps`（`GOPROXY=off`）解析结果、封板实验室组件 `licenses/` 目录与 venv `METADATA`/`licenses/`（只读提取），以及生成本文档时记录的上游 HuggingFace / ModelScope / GitHub 官方 API 响应快照。本文档是工程归属与合规线索整理，**不构成正式法律意见**；商业部署前请由法务对照上游 LICENSE 原文最终复核。

## 1. 四条核心合规红线（先读）

1. **代码/组件开源许可证与模型权重许可证是两套独立约束，必须同时满足**。例如 Vevo2 的 Python 模型定义来自 Amphion（代码 **MIT**），但 `RMSnow/Vevo2` 权重是 **CC BY-NC-ND 4.0**——代码 MIT 绝不意味着 Vevo2 路线可商用。同理，Seed-VC 权重 `ar_base.pth`/`cfm_small.pth` 标 **GPL-3.0**，而落在同一组件目录里的 `bigvgan_generator.pt` 来自 `nvidia/bigvgan_v2_22khz_80band_256x`（**MIT**），必须按文件来源粒度标注，不能按目录一刀切。
2. **公开（PUBLIC）git 仓库严禁入库非授权音频与权重二进制**。工具包只随 git 携带：
   - `bundled_models/vevo2-sc-style/` 下 `refs.json` 与 8 个 `sc_ref_00.wav`..`sc_ref_07.wav`（Qwen3-TTS Apache-2.0 合成川话参考，非真人演员录音）；
   - `bundled_models/seed-vc-v2/vc_wrapper.yaml` 与 `NOTICE.txt`（Seed-VC GPL-3.0 配置文件原文，随附许可证声明与完整源码地址）。
   其余所有音频（短剧原片切片、Demucs 分离人声 `vocals.wav`、`clean_refs/*.wav`、MagicData / `cantonese_daily` 源 wav、拼接出的 `sichuan_ref.wav` / `cantonese_ref.wav`）与模型权重一律**不入 git**。
3. **推理时外部参考音也会被带进合规链**。经代码核实（`run_benchmark.py` L337–359 与 `s2s/worker.py` L111–144）：
   - 只有 **`s2s`** 路线在跑批时向 `dialect-cli` 传 `--ref`（`--ref <reference_summary.json 中对应 dialect 的 path>`），并在 worker 内把该参考音重采样到 22050 Hz 后作为 Seed-VC V2 的 `target_audio_path`（`convert_style=True`）。
   - 当 `dialect_name == "sichuan"` 时，`s2s` 推理使用的参考音是 **`references/sichuan_ref.wav`**，它由 **MagicData `MagicHub/magicdata-dialect-sichuanese-tts-lite`（仅限非商业研究）** 真人切片构成——因此 **`s2s` 不仅权重与代码受 GPL-3.0 约束，默认推理参考音还含非商业数据集素材**。
   - 若跑粤语组（`dialect_name == "cantonese"`），`s2s` 会使用 `cantonese_ref.wav`，来自 `ziyou-li/cantonese_daily`（**CC BY-NC-ND 4.0**）。
   - 其余 9 条路线的参考音均来自输入短剧片段自身（演员原声分离/切片，经 `ReferenceAssetID` 或段内切片传入）或 `vevo2-sc-style` 合成参考，**不读取** `references/sichuan_ref.wav` / `cantonese_ref.wav`（这两个文件同时供 `references/` 记录与离线参考用途；`post_effect_check.py` 评测声纹相似度用的是 `clean_refs/*.wav` 而非这两个拼接音）。
   - 若需为 `s2s` 更换自有可商用川话参考音：`dialect-cli` 原生支持 `--ref <wav> --ref-note <说明>`；`run_benchmark.py` 没有单独的 `--ref-wav` CLI 旗标，而是读取 `<lab>/references/reference_summary.json` 中 `refs[dialect_name]["path"]`（见源码 L195、L338），因此在实验室内可把 `reference_summary.json` 的 `sichuan.path` 改为自有参考 wav 路径。注意换参考音只消除 MagicData 数据集非商业限制，**不改变 Seed-VC/ASTRAL 权重的 GPL-3.0 属性**。

## 2. 上游 Python / C++ 源码与 Native 构建依赖

### 2.1 Python vendor 源码闭包（`data/vendor_sources_lock.json` 锁定 10 个源条目）

所有 vendor 文件按逐文件 sha256 锁定与校验（`fetch_vendor_sources.py` 的 `_check_tree` 在链接/复制前要求源整树全部匹配）。普通 `github_zip` 源解压后放在 `<lab>/downloads/src/<local_dir_name>`；特殊源见表中「落盘位置」列。

| key | 上游仓库 / PyPI 包 | 锁定版本（commit / wheel） | 许可证 | 校验文件数 | 类型 kind | 实验室落盘位置 |
|---|---|---|---|---|---|---|
| `seed-vc` | `Plachtaa/seed-vc` | `51383efd921027683c89e5348211d93ff12ac2a8` | GPL-3.0 | 55 | `github_zip` | <lab>/downloads/src/seed-vc-main |
| `cosyvoice` | `FunAudioLLM/CosyVoice` | `06becc8476ae40d1cb9afe8143e7311e650a301c` | Apache-2.0 | 51 | `github_zip` | <lab>/downloads/src/CosyVoice-main |
| `matcha` | `shivammehta25/Matcha-TTS` | `b48366574971a12e1e5129c4f35c4c90cab5cb4d` | MIT | 51 | `github_zip` | <lab>/downloads/src/Matcha-TTS-main |
| `whisper_20240930` | `openai/whisper` | `25639fc17ddc013d56c594bfbf7644f2185fad84` | MIT | 19 | `github_zip` | <lab>/downloads/src/whisper-20240930 |
| `ming3` | `inclusionAI/Ming-3.0-tts` | `c88c023ea6ccc08fd1e7a1d289cb6246c21deff1` | MIT | 55 | `github_zip` | <lab>/downloads/src/Ming-3.0-tts-main |
| `soulx_podcast` | `Soul-AILab/SoulX-Podcast` | `5ac9c0e1cfe596396200c7d38e3fd53b7b3fbf4b` | Apache-2.0 | 21 | `github_zip` | <lab>/downloads/src/SoulX-Podcast |
| `voxcpm` | `OpenBMB/VoxCPM` | `300e4260b509066151d623dc9c0aa922cf82232b` | Apache-2.0 | 39 | `github_zip` | <lab>/downloads/src/VoxCPM-main |
| `amphion` | `open-mmlab/Amphion` | `26f6883110181f1dbfe95c70a7c7dbaf4de5f42a` | MIT | 22 | `github_zip_with_local_patches` | <lab>/vendor_src/amphion_vevo2（LICENSE 另存 `<lab>/vendor_src/Amphion-LICENSE.txt`） |
| `s3tokenizer_wheel` | FunAudioLLM/s3tokenizer / `s3tokenizer==0.3.0` | wheel sha256 `c9e93b1892a124a2`（size 226368 B） | Apache-2.0 | 15 | `pypi_wheel` | <lab>/downloads/src/s3tokenizer_pkg |
| `whisper_pkg_alias` | openai/whisper（别名复制自 `whisper_20240930`） | 25639fc17ddc（同上游 commit） | MIT | 18 | `alias_copy` | <lab>/vendor_src/whisper_pkg/whisper（18 个文件，前缀为 `whisper/`） |

各 GitHub 源完整 zip URL（`s3tokenizer_wheel` 为 PyPI wheel URL，`whisper_pkg_alias` 复用 `whisper_20240930`）：

| key | 下载 URL |
|---|---|
| `seed-vc` | https://codeload.github.com/Plachtaa/seed-vc/zip/51383efd921027683c89e5348211d93ff12ac2a8 |
| `cosyvoice` | https://codeload.github.com/FunAudioLLM/CosyVoice/zip/06becc8476ae40d1cb9afe8143e7311e650a301c |
| `matcha` | https://codeload.github.com/shivammehta25/Matcha-TTS/zip/b48366574971a12e1e5129c4f35c4c90cab5cb4d |
| `whisper_20240930` | https://codeload.github.com/openai/whisper/zip/25639fc17ddc013d56c594bfbf7644f2185fad84 |
| `ming3` | https://codeload.github.com/inclusionAI/Ming-3.0-tts/zip/c88c023ea6ccc08fd1e7a1d289cb6246c21deff1 |
| `soulx_podcast` | https://codeload.github.com/Soul-AILab/SoulX-Podcast/zip/5ac9c0e1cfe596396200c7d38e3fd53b7b3fbf4b |
| `voxcpm` | https://codeload.github.com/OpenBMB/VoxCPM/zip/300e4260b509066151d623dc9c0aa922cf82232b |
| `amphion` | https://codeload.github.com/open-mmlab/Amphion/zip/26f6883110181f1dbfe95c70a7c7dbaf4de5f42a |
| `s3tokenizer_wheel` | https://files.pythonhosted.org/packages/6b/8f/ceddf749baf17405e755643e4d33c7c85bbb609a0c8cf43fc12aaea1c7ab/s3tokenizer-0.3.0-py3-none-any.whl |
| `whisper_pkg_alias` | 复用 `whisper_20240930` 的 zip_url |

### 2.2 Amphion 本地补丁与许可证声明（`kind = github_zip_with_local_patches`）

`amphion`（`open-mmlab/Amphion` commit `26f6883110181f1dbfe95c70a7c7dbaf4de5f42a`，MIT）为 Vevo2 提供模型定义源码闭包。为剥离方言路线不需要的 `pyworld` 等依赖并保证最小包内可导入性，`fetch_vendor_sources.py` 在落盘 `<lab>/vendor_src/amphion_vevo2` 时对上游 zip 做以下**受控本地修改**（均已在锁文件中记录并可逐字节校验）：

1. 原样保留 MIT 许可证文本到 `<lab>/vendor_src/Amphion-LICENSE.txt`（来自上游 zip 根目录 LICENSE），且组件打包时写入 `dialect-vevo2-runner/licenses/Amphion-MIT-LICENSE.txt`；
2. `transforms` 精确替换 1 处 import：
   - 文件：`models/codec/melvqgan/melspec.py`（相对 `vendor_src/amphion_vevo2`）；
   - 替换前：`import pyworld as pw\n`；
   - 替换后：`# pyworld removed from dialect vendor copy: MelSpectrogram never uses it (MIT).\n`；
   - 原因：方言路线只用 `MelSpectrogram` 频谱变换，从不调用 `pyworld` 的 `dio`/`cheaptrick`/`d4c` 声码器算法，但原模块顶层 `import pyworld` 会强制依赖 C 扩展 `pyworld`。
3. `local_stubs` 新增 **7 个**空包标记 `__init__.py`（内容完全相同，均为 79 字节的注释行 `# Amphion MIT license; package marker added for minimal dialect vendor bundle.` 加换行），列出如下：

| 序号 | `local_stubs` 相对路径（相对 `<lab>/vendor_src/amphion_vevo2`） | UTF-8 字节数 | 内容 sha256（前 16 位） |
|---|---|---|---|
| 1 | `models/codec/amphion_codec/__init__.py` | 79 | `250b3e9d69345694` |
| 2 | `models/codec/coco/__init__.py` | 79 | `250b3e9d69345694` |
| 3 | `models/codec/melvqgan/__init__.py` | 79 | `250b3e9d69345694` |
| 4 | `models/svc/flow_matching_transformer/__init__.py` | 79 | `250b3e9d69345694` |
| 5 | `models/svc/vevo2/__init__.py` | 79 | `250b3e9d69345694` |
| 6 | `models/vc/__init__.py` | 79 | `250b3e9d69345694` |
| 7 | `models/vc/flow_matching_transformer/__init__.py` | 79 | `250b3e9d69345694` |

另外，组件 `vevo2/worker.py` 的 `_bootstrap_sys_path` 仍保留了指向封板 `W:\QoderCN\dialect-lab\vendor_src\...` 的兜底路径字符串，但因组件打包时 vendor 目录排在 `sys.path` 最前且 `worker.py` sha256 受锁保护不能改，只要组件目录内自带 `vendor/` 完整闭包，运行时优先命中组件内 vendor，不会串读封板目录（详见技术指南 §10 已知坑）。

### 2.3 各组件目录内已随附的 `licenses/` 文件（封板组件目录实测）

以下清单直接读取 `<sealed_lab>/components/<cid>/licenses/` 目录得到；复现时 `build_components.py` 会把对应许可证重新打包进 `<lab>/components/<cid>/licenses/`（来源为 `<lab>/downloads/src`、`<lab>/vendor_src`、`<lab>/venvs/.../qwen_tts` 许可证或锁文件）：

| 组件目录 | `licenses/` 内文件（名称 / 字节数） | 对应许可证说明 |
|---|---|---|
| `demucs-runner` | （无 `licenses/` 目录） | （目录中无 `licenses/` 子目录——PyInstaller 产物内各 dist-info 仍保留元数据，见 §2.6） |
| `dialect-cosy3-runner` | `CosyVoice-LICENSE.txt`（11357 B）、`Matcha-TTS-LICENSE.txt`（1069 B）、`OpenAI-Whisper-LICENSE.txt`（1063 B） | CosyVoice（Apache-2.0）、Matcha-TTS（MIT）、OpenAI Whisper（MIT） |
| `dialect-ming3-runner` | `Ming-3.0-tts-LICENSE.txt`（1067 B） | Ming-3.0-tts（MIT） |
| `dialect-qwen3-runner` | `qwen-tts-LICENSE`（11343 B） | `qwen-tts` 包（Apache-2.0） |
| `dialect-s2s-runner` | `Seed-VC-LICENSE.txt`（35148 B） | Seed-VC（**GPL-3.0**） |
| `dialect-sccosy-src-runner` | `qwen-tts-LICENSE`（11343 B） | `qwen-tts` 包（Apache-2.0） |
| `dialect-sccosy-vc-runner` | `CosyVoice-LICENSE.txt`（11357 B）、`Matcha-TTS-LICENSE.txt`（1069 B）、`OpenAI-Whisper-LICENSE.txt`（1063 B） | CosyVoice（Apache-2.0）、Matcha-TTS（MIT）、OpenAI Whisper（MIT） |
| `dialect-scseed-src-runner` | `qwen-tts-LICENSE`（11343 B） | `qwen-tts` 包（Apache-2.0） |
| `dialect-scseed-vc-runner` | `Seed-VC-LICENSE.txt`（35148 B） | Seed-VC（**GPL-3.0**） |
| `dialect-soulx-runner` | `s3tokenizer-LICENSE.txt`（11357 B）、`SoulX-Podcast-LICENSE.txt`（11363 B） | `s3tokenizer`（Apache-2.0）、SoulX-Podcast（Apache-2.0） |
| `dialect-vevo2-runner` | `Amphion-MIT-LICENSE.txt`（1064 B）、`Whisper-MIT-LICENSE.txt`（1063 B） | Amphion（MIT）、OpenAI Whisper（MIT） |
| `dialect-voxcpm-runner` | `VoxCPM-LICENSE.txt`（11298 B） | VoxCPM（Apache-2.0） |
| `llama-runtime` | `llama-LICENSE`（1078 B） | llama.cpp（MIT） |
| `whisper-batch` | （无 `licenses/` 目录） | （目录中无 `licenses/` 子目录——见下方提示） |

**对外分发二进制时的许可证补齐提示**：`whisper-batch`（whisper.cpp，MIT）与 `demucs-runner`（Demucs MIT + PyTorch BSD-3-Clause 等）在组件根目录没有 `licenses/` 文件夹。MIT 与 BSD 许可证均要求「在软件的所有副本或实质部分中保留版权与许可声明」，因此若把这两个编译产物二进制分发给第三方，建议主动附带上游 `whisper.cpp` 与 `demucs` 的 LICENSE 文本（native tar.gz 包内自带 `LICENSE`；`demucs-runner` 各 `.dist-info` 目录内已含对应 LICENSE 文件但位于 PyInstaller `_internal` 内，显式附一份更稳妥）。

### 2.4 GPL-3.0 义务专项说明（Seed-VC 与 ASTRAL）

以下资产属于 GNU GPL-3.0：

| 资产类型 | 具体条目 | GPL 证据 |
|---|---|---|
| 权重文件（3 个） | `HF Plachta/Seed-VC` 的 3 个文件（逐文件名见 §3.3 `seed-vc-v2` 表，含 `v2/ar_base.pth` 等） | HF API `license = gpl-3.0`（`license:gpl-3.0` tag） |
| 权重/量化器（2 个） | `seed-vc-v2-astral/bsq32_light.pth`、`seed-vc-v2-astral/bsq2048_light.pth` 来自 `HF Plachta/ASTRAL-quantization` | HF API `license = gpl-3.0`（`license:gpl-3.0` tag）；`MODELS_LEDGER.md` L110 未标许可证，本文明确补充 |
| Python 源码闭包（55 个文件） | `seed-vc` vendor 源（`Plachtaa/seed-vc` commit `51383efd...`），打包进 `dialect-s2s-runner` 与 `dialect-scseed-vc-runner` 组件 `vendor/` | 上游仓库 GPL-3.0；组件 `licenses/Seed-VC-LICENSE.txt` 已随附 |
| 配置文件（bundled） | `bundled_models/seed-vc-v2/vc_wrapper.yaml`（实验室 `seed-vc-v2/vc_wrapper.yaml`） | 源自 Seed-VC 仓库 `configs/v2/vc_wrapper.yaml`（GPL-3.0），包内附 `NOTICE.txt` |

合规要点：

- **内部非商业研究对比**（在本地实验室运行 `s2s` 或 `scseedvc` 的 VC 段，不把组件/模型/二进制分发给公司外部第三方，也不作为对外网络服务提供）通常不触发 GPL 的对外源码披露义务；但默认 `s2s` 参考音 `sichuan_ref.wav` 本身还受 MagicData 非商业条款限制。
- **一旦对外分发**包含 `seed-vc-main` 源码闭包的组件目录、或链接/组合形成 GPL 衍生作品的二进制包，GPL-3.0 要求附带许可证文本、修改声明，并以对应源代码形式（Corresponding Source）提供所分发 GPL 部分的完整可构建源码；Seed-VC 原封不动按原许可证再分发时须保留版权与许可证声明并给出源码获取方式（本工具包的 `NOTICE.txt` 已按此写明上游 commit、源路径与仓库 URL）。
- 是否把「仅通过命令行/stdin 调用独立 worker 进程读取其输出的音频/文本」认定为 GPL 衍生作品存在司法与事实依赖的解释空间；**保守商业合规做法是：商用产品优先选用 MIT / Apache-2.0 路线（`ming3`、`soulx`、`voxcpm` 及基于 `cosy3`/`qwen3tts` 且无 Seed-VC 依赖的部分），避免分发 Seed-VC/ASTRAL 代码与权重**。

### 2.5 Native 构建源（`data/native_sources.json` 6 项）

`build_native.py` 纯从零编译时使用以下源包（其中 2 个 JSON 头文件/许可证随包内 `native_deps/` 直接提供，无需下载；4 个 `.tar.gz` 存到 `<lab>/downloads/native` 并强校验 sha256）：

| 文件 | 来源 URL / bundled 路径 | bytes | sha256（前 16 位） | 许可证 |
|---|---|---|---|---|
| `vulkan-loader.tar.gz` | https://codeload.github.com/KhronosGroup/Vulkan-Loader/tar.gz/fa218055ff4948b159f31d43f800c808a13d51df | 1867074 | `ae107edcf183b6fc` | Apache-2.0（KhronosGroup/Vulkan-Loader 上游 LICENSE.txt） |
| `vulkan-headers.tar.gz` | https://codeload.github.com/KhronosGroup/Vulkan-Headers/tar.gz/6802bb4733b63ed5efd3adb308a6c885ef180ea1 | 3416843 | `9044fbb356160e43` | Apache-2.0 OR MIT（KhronosGroup/Vulkan-Headers 上游许可证） |
| `whisper.tar.gz` | https://api.github.com/repos/ggml-org/whisper.cpp/tarball/4979e04f5dcaccb36057e059bbaed8a2f5288315 | 7585381 | `deb39eafbab81c95` | MIT（ggml-org/whisper.cpp 上游 LICENSE） |
| `llama-fd27b20.tar.gz` | https://api.github.com/repos/ggml-org/llama.cpp/tarball/fd27b2034905f8dadd8bd6d2cc44595f4929d391 | 39093612 | `c85cfdb95652f40b` | MIT（ggml-org/llama.cpp 上游 LICENSE） |
| `json.hpp` | https://raw.githubusercontent.com/nlohmann/json/v3.12.0/single_include/nlohmann/json.hpp | 953436 | `aaf127c04cb31c40` | MIT（nlohmann/json，随包附 `native_deps/json-LICENSE.MIT`） |
| `json-LICENSE.MIT` | https://raw.githubusercontent.com/nlohmann/json/v3.12.0/LICENSE.MIT | 1076 | `46a65cffd1ea9551` | MIT（nlohmann/json 许可证原文） |

补充说明：

- `whisper`（`ggml-org/whisper.cpp`）与 `llama`（`ggml-org/llama.cpp`）的 tar.gz URL 指向 commit `4979e04f...` 与 `fd27b2034905f8dadd8bd6d2cc44595f4929d391` 的 GitHub codeload 快照（tag `llama-fd27b20` 与 `dialectLlamaBinding` 白名单要求的 `BuildInputs` version `fd27b2034905f8dadd8bd6d2cc44595f4929d391`、SHA256 `c85cfdb95652f40b9014e83cf2d0b9c406c848a495de3fafc37b935581f7040d` 对应——上表给出 sha256 前 16 位，完整 64 位在 JSON 中）。
- 从零编译 `whisper-batch`（Vulkan 后端）还需要 `--vulkan-sdk` 指定 LunarG Vulkan SDK（默认 `W:/QoderCN/tools/VulkanSDK-1.4.363.0`）提供编译期头文件/加载库，并在运行时依赖机器上的 NVIDIA Vulkan 驱动 `vulkan-1.dll`；`vl`（Vulkan-Loader）产物只用于生成 `native-artifacts/vulkan-loader/build-evidence.json` 证据。
- 工具包自带 `native_deps/json.hpp`（953,436 B）与 `native_deps/json-LICENSE.MIT`（1,076 B）已随仓库分发，满足 MIT 许可证随源码保留声明的要求。
- `post_asr/main.go.txt`（staged 到 `<lab>/post-asr/main.go` 编译 `center-asr.exe`）为本仓库自有 Go 代码（纯标准库），随本仓库许可证发布，无第三方外部源码复制。

### 2.6 Go 模块依赖许可证（按 `go.mod` 声明 + module cache LICENSE 原文 + `go list -deps` 实测链接）

说明：`go.mod` 里声明的依赖（module graph）不等于最终链接进某个 `.exe` 的代码（link-time closure）。下表用 `GOPROXY=off go list -deps <main_pkg>` 分别实测了 4 个主包（`dialect-cli`、`apexgod-model-center`、`apexgod-shim`、`engine/cmd/engine`）的真实传递 import 闭包；标「否（4 个主包均未链接）」的模块只出现在 `go.mod` 间接依赖声明里，不被这 4 个二进制链接。

| `go.mod` 来源 | module | 版本 | direct / indirect | LICENSE 实读结果（文件名） | 链接进哪些二进制 |
|---|---|---|---|---|---|
| `src/model_center/go.mod` | `github.com/coder/websocket` | `v1.8.15` | direct | ISC（`LICENSE.txt`）：LICENSE.txt 为 ISC 文本（Permission to use, copy, modify, and distribute ...） | `apexgod-model-center`、`apexgod-shim` |
| `src/engine/go.mod` | `github.com/liuzl/gocc` | `v0.0.0-20231231122217-0372e1059ca5` | direct | Apache-2.0（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `golang.org/x/image` | `v0.45.0` | direct | BSD-3-Clause（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `golang.org/x/sys` | `v0.47.0` | direct | BSD-3-Clause（`LICENSE`） | `dialect-cli`、`engine` |
| `src/engine/go.mod` | `modernc.org/sqlite` | `v1.57.0` | direct | BSD-3-Clause（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `github.com/dustin/go-humanize` | `v1.0.1` | indirect | MIT（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `github.com/google/uuid` | `v1.6.0` | indirect | BSD-3-Clause（`LICENSE`） | 否（4 个主包均未链接） |
| `src/engine/go.mod` | `github.com/liuzl/cedar-go` | `v0.0.0-20170805034717-80a9c64b256d` | indirect | GPL-2.0（`LICENSE.md`）：仓库根 LICENSE.md 为 GNU General Public License Version 2 全文（18,046 字符） | `engine` |
| `src/engine/go.mod` | `github.com/liuzl/da` | `v0.0.0-20180704015230-14771aad5b1d` | indirect | Apache-2.0（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `github.com/mattn/go-isatty` | `v0.0.24` | indirect | MIT（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `github.com/ncruces/go-strftime` | `v1.0.0` | indirect | MIT（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `github.com/remyoudompheng/bigfft` | `v0.0.0-20230129092748-24d4a6f8daec` | indirect | BSD-3-Clause（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `golang.org/x/text` | `v0.41.0` | indirect | BSD-3-Clause（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `modernc.org/libc` | `v1.74.4` | indirect | BSD-3-Clause（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `modernc.org/mathutil` | `v1.7.1` | indirect | BSD-3-Clause（`LICENSE`） | `engine` |
| `src/engine/go.mod` | `modernc.org/memory` | `v1.11.0` | indirect | BSD-3-Clause（`LICENSE`） | `engine` |

**Go 依赖合规要点**：

1. `src/model_center/go.mod` 只有 **1 个**第三方依赖 `github.com/coder/websocket v1.8.15`（ISC，`LICENSE.txt`），链接进 `apexgod-model-center.exe` 与 `apexgod-shim.exe`。ISC 是宽松许可证，要求保留版权与许可文本即可商用。`src/model_center/go.mod` 无 `replace` 指令。
2. 方言复现工具链编译出的 `dialect-cli.exe` 在所有 16 个第三方模块中**只链接 `golang.org/x/sys`**（BSD-3-Clause），其余全部为标准库。
3. **基线 `engine/cmd/engine`（非方言工具链编译目标，仅模型中心 `src/model_center` 与 `dialect-cli` 为本工具包产物）** 经 `internal/shared/subtitletext/conversion.go` 链接了 `github.com/liuzl/gocc`（Apache-2.0），进而链接 `github.com/liuzl/cedar-go`——实测 `cedar-go` module 根 `LICENSE.md` 为 **GPL-2.0** 全文（18,046 字符），`liuzl/da` 为 Apache-2.0。如果未来对外分发完整 `engine` 主引擎二进制（高光/字幕主程序），需单独评估 `gocc`→`cedar-go`（GPL-2.0 许可证文件）这条传递依赖的 GPL 边界（例如以词典工具独立进程隔离，或确认上游 `cedar-go` 是否另有商业授权声明）。**此风险不波及方言复现的 `dialect-cli.exe`**（已实测 `dialect-cli` 依赖闭包不含 `gocc`/`cedar-go`/`subtitletext`）。
4. `src/engine/go.mod` 末尾有一条 `replace apexgod/billingserver => ../billing_server`，但 `engine` 源码无任何文件 import `apexgod/billingserver`，`engine/go.mod` 的 `require` 也未声明该模块，因此 `src/billing_server/go.mod` 中的 AWS SDK / aura-studio / viper 等依赖不会被拉入上述任何 engine 二进制。`billing_server` 自身是服务端 Lambda 代码，不在本工具包分发范围。

### 2.7 `demucs-runner` PyInstaller 冻结产物的捆绑依赖许可证

`demucs-runner`（既有组件 ID，复用于 `timbre.separate` 人声分离，非方言新增模型 ID）由 `build_native.py` 用 `freeze-venv` 执行 PyInstaller `--onedir --collect-all demucs --collect-all torch --collect-all torchaudio` 冻结生成。实测 `<sealed_lab>/components/demucs-runner/_internal` 与 `freeze-venv` 包元数据：

| 包名 | freeze-venv 版本 | 许可证元数据 | 是否随 `_internal` 捆绑说明 |
|---|---|---|---|
| `demucs` | `4.1.0` | MIT License | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |
| `einops` | `0.8.2` | MIT | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |
| `julius` | `0.2.8` | MIT License | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |
| `lameenc` | `1.9.0` | LGPL-3.0-or-later | **已实测打进 `_internal/lameenc.cp312-win_amd64.pyd`**（因 `--collect-all demucs` 收集 `demucs.audio` 的 mp3 写出依赖）；独立 `.pyd` 动态库形式便于满足 LGPL-3.0 用户替换/重链接条款 |
| `numpy` | `1.26.4` | Copyright (c) 2005-2023, NumPy Developers. | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |
| `pyinstaller` | `6.11.1` | GPLv2-or-later with a special exception which allows to use PyInstaller to build and distribute non-free programs (inclu | 仅构建期使用；其 bootloader 带 PyInstaller 特殊许可例外（GPL-2.0-or-later with bootloader exception），允许冻结闭源应用分发 |
| `soundfile` | `0.12.1` | BSD 3-Clause License | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |
| `torch` | `2.5.1+cu124` | BSD-3-Clause | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |
| `torchaudio` | `2.5.1+cu124` |  | 随 PyInstaller 打包进 `_internal`（含对应 `.dist-info`） |

- `demucs-runner` 内实测存在 PyTorch 动态库：`torch.dll`、`torch_cpu.dll`、`torch_cuda.dll`、`torch_global_deps.dll`、`torch_python.dll`（位于 `_internal/torch/lib/`，PyTorch 本体为 BSD-3-Clause）。PyTorch Windows CUDA wheel 内还捆绑了 NVIDIA CUDA / cuBLAS / cuDNN 等运行时 DLL，这些 NVIDIA 二进制组件适用 **NVIDIA CUDA 工具包最终用户许可协议（EULA）中的可再分发运行时条款**（NVIDIA 允许按 EULA 条件随应用分发指定运行时库，但不允许任意再分发整个开发工具包）。若对外商用分发 `demucs-runner`，需保留 PyTorch `LICENSE` 与 CUDA EULA 要求的声明。
- `freeze-venv` 中 `torch` 的 `METADATA` 写 `License: BSD-3-Clause` 或直接列版权块，其 `LICENSE` 文件正文包含 3 条 BSD 条件的 Redistribution 条款（合并了 Torch 历史上多个贡献者的版权块，正文总长超 50 万字符），因此按 **BSD-3-Clause** 归属。

## 3. 模型权重与运行时配置文件来源、许可证逐文件清单

### 3.1 权重口径与 URL 修订说明

- 模型中心资产盘点 `weight_manifest_110.json` 共 `110` 个盘点条目：`non_runtime_count` = **99** 个非运行时权重/配置文件（全部 `role="weight"`），`py_runtime_count` = **11** 个 Python 解释器运行时描述项（`py-runtime-*`，对应 11 个解释器 `runtime.json`，不携带模型权重）。
- 99 个非运行时文件中：
  - **90 个**来自公开上游下载 URL（`data/weights_urls.json`），全部强校验 `size` 与 `sha256`；
  - **9 个**为本工具包随 git 携带的 `bundled` 文件（`bundled_weight_files` 列表 9 项：`vevo2-sc-style/refs.json` 与 8 个合成参考 wav），另有 1 个 `seed-vc-v2/vc_wrapper.yaml` 同时在 `weights_urls.json` 与 `bundled_file_sources` 中——因为 HF `resolve` 裸链接对 YAML 返回 404，`fetch_weights.py` 优先从包内 `bundled_file_sources` 复制。
  - 因此 `url_weight_files`（90）+ `bundled_weight_files`（9）= 99，其中 `vc_wrapper.yaml` 在 90 的 URL 表里但下载时走 bundled 复制，实际 HTTP 下载权重为 **89 个文件**（外加 4 个参考源 wav 由 `prepare_inputs.py` 单独下载）。
- **URL 未钉 revision 的安全兜底**：`weights_urls.json` 中 HF 链接形如 `/resolve/main/...`、MS 链接形如 `/resolve/master/...`（即未固定 commit rev 的分支名），但每个文件均强制核对锁定 `sha256` 与字节数 `size`——上游仓库分支内容一旦变化导致 sha256 不符，下载器直接报错退出，不会静默装入错误权重。实验台账记录的原始 `download_weights.py` 曾存在「size 相同即跳过下载且不校 sha256」「URL 不钉 rev」两个弱点，本工具包已全部修复为 sha256 强校验。
- **HF 目录名 `demucs` vs HF cache 目录名**：基线 `demucs` 模型 ID 对应的文件相对路径是 `models--adefossez--HTDemucs/snapshots/cbc8a9b1a87023b7fd74e7b3412e6321c0eab003/955717e8.safetensors`（HF 缓存快照目录布局，model_id 是 `demucs`），组件 `demucs-runner` 绑定 `demucs` model_id 即可正常命中。同理 `campplus` 的权重文件是 `campplus/campplus_cn_common.bin`（28,036,335 B），注意它与 CosyVoice 自带的 `cosyvoice3/campplus.onnx` 是**两个不同的模型文件**，不能混用。

### 3.2 18 个上游模型源许可证汇总与证据冲突说明

下表按「上游模型仓库」汇总（把落盘到哪个 model_id 目录与来源仓库分开，避免 bigvgan 落在 `seed-vc-v2/` 目录而被误标 GPL 的问题）：

| 上游源 key | 文件数 | 文件所属 model_id（落盘目录前缀） | 许可证结论 | 证据与冲突说明 |
|---|---|---|---|---|
| `CDN:openaipublic.azureedge.net` | 1 | `vevo2-whisper` | **MIT** | OpenAI Whisper 官方 CDN `medium.pt`；GitHub `openai/whisper` SPDX `MIT`，台账 `vevo2-whisper` 标 MIT |
| `HF:Plachta/ASTRAL-quantization` | 2 | `seed-vc-v2-astral` | **GPL-3.0** | HF API `license:gpl-3.0`（台账未标，本文补充） |
| `HF:Plachta/Seed-VC` | 3 | `seed-vc-v2` | **GPL-3.0** | HF API `license:gpl-3.0` |
| `HF:Qwen/Qwen2.5-7B-Instruct-GGUF` | 2 | `local-text` | **Apache-2.0** | HF API `apache-2.0` |
| `HF:RMSnow/Vevo2` | 17 | `vevo2-ar`、`vevo2-cs-tok`、`vevo2-fm`、`vevo2-pr-tok`、`vevo2-vocoder` | **CC BY-NC-ND 4.0** | HF API `license:cc-by-nc-nd-4.0` |
| `HF:adefossez/HTDemucs` | 1 | `demucs` | **MIT** | HF 卡 License 字段空 `{}`，GitHub `facebookresearch/demucs` SPDX `MIT` |
| `HF:facebook/hubert-large-ll60k` | 3 | `hubert-large-ll60k` | **Apache-2.0** | HF API `apache-2.0` |
| `HF:ggerganov/whisper.cpp` | 1 | `whisper-asr` | **MIT** | HF API `mit` |
| `HF:ggml-org/silero-v5.1.2` | 1 | `whisper-vad` | **MIT** | HF API `mit` |
| `HF:nvidia/bigvgan_v2_22khz_80band_256x` | 2 | `seed-vc-v2` | **MIT** | HF API `license:mit` |
| `HF:openai/whisper-small` | 3 | `whisper-small-bpe` | **Apache-2.0 / MIT（见注）** | HF 卡 `apache-2.0`，GitHub `openai/whisper` `MIT` |
| `MS:FunAudioLLM/Fun-CosyVoice3-0.5B-2512` | 12 | `cosyvoice3`、`cosyvoice3-blanken` | **Apache-2.0** | MS API `License` 为空字符串；HF 同名官方模型卡 `FunAudioLLM/Fun-CosyVoice3-0.5B-2512` 为 `apache-2.0` |
| `MS:OpenBMB/VoxCPM2` | 5 | `voxcpm2` | **Apache-2.0** | MS API `apache-2.0` |
| `MS:Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` | 10 | `qwen3-tts-codec`、`qwen3-tts-cv` | **Apache-2.0** | MS API `apache-2.0` |
| `MS:Soul-AILab/SoulX-Podcast-1.7B-dialect` | 16 | `soulx-podcast-dialect` | **Apache-2.0** | MS API `apache-2.0` |
| `MS:iic/CosyVoice2-0.5B` | 1 | `s3speech-codec` | **Apache-2.0** | MS API 空、`iic/CosyVoice2-0.5B` HF API 超时；HF 官方同名 FunAudioLLM 卡 `FunAudioLLM/CosyVoice2-0.5B` 为 `apache-2.0`，与台账一致 |
| `MS:iic/speech_campplus_sv_zh-cn_16k-common` | 1 | `campplus` | **Apache-2.0** | MS API `License = "Apache License 2.0"` |
| `MS:inclusionAI/Ming-3.0-tts-0.5b` | 9 | `ming3-tts-05b` | **MIT** | MS API `mit` |

针对证据冲突的 6 个专门说明（全部经过生成本文档时的实时 API 探查，快照保存在生成脚本数据中）：

1. **ASTRAL 量化器 `HF Plachta/ASTRAL-quantization` = GPL-3.0**：仓库 `MODELS_LEDGER.md` 中 `seed-vc-v2-astral` 行未填写许可证（空白或 `-`），但 HF API `cardData.license` 明确返回 `gpl-3.0`、`tags` 含 `license:gpl-3.0`。`s2s` 与 `scseedvc` 的音色编码段都用它，故与 Seed-VC 同属 GPL-3.0 风险资产。
2. **`openai/whisper-small`：HF 卡 `apache-2.0` vs GitHub `MIT`**：HF API `cardData.license = "apache-2.0"`（tag `license:apache-2.0`），而 GitHub `openai/whisper` 仓库 SPDX `license.spdx_id = "MIT"`，台账 `whisper-small-bpe` 记 MIT。本实验只用 `merges.txt`、`vocab.json` 等分词表/配置文件（3 个文件），不下载 HF 的 PyTorch `.bin` 大权重；Apache-2.0 与 MIT 都是宽松可商用许可证，按两者中较严者（保留双方声明）处理即可。
3. **`HTDemucs`（`adefossez/HTDemucs`）HF 卡无 License 字段**：HF API `cardData.license = null`（`cardData` 为空或不含 license），但官方代码仓库 `facebookresearch/demucs` GitHub API `license.spdx_id = "MIT"`（上游 README 亦声明 MIT License）。故按上游仓库 **MIT** 归属。
4. **ModelScope 两个 CosyVoice 源 `License` 字段为空**：
   - `FunAudioLLM/Fun-CosyVoice3-0.5B-2512`：MS API `License` 为 `""`（空串），但 HF 官方同名仓库 `FunAudioLLM/Fun-CosyVoice3-0.5B-2512` 的 `cardData.license = "apache-2.0"`，且随附组件 `licenses/` 内含 CosyVoice `LICENSE`（Apache-2.0），故归属 **Apache-2.0**。
   - `iic/CosyVoice2-0.5B`（本实验只用其 `speech_tokenizer_v2.onnx` 给 `s3speech-codec` 提供 codec）：MS API `License` 为空，HF `iic/CosyVoice2-0.5B` 探查请求超时，但 FunAudioLLM 官方在 HF 的镜像 `FunAudioLLM/CosyVoice2-0.5B` API 返回 `cardData.license = "apache-2.0"`，且 `MODELS_LEDGER.md` 亦记 Apache-2.0，故归属 **Apache-2.0**。
5. **`medium.pt`（OpenAI CDN）探查超时的真相**：早期探查脚本把 `https://openaipublic.azureedge.net/main/whisper/models/...` 误当作 HF repo id 拼成 `https://huggingface.co/api/models/https://openaipublic...` 请求 HF，因而超时——并非 `medium.pt` 不可访问。它来自 OpenAI 官方 CDN，对应 `openai/whisper` 仓库（GitHub SPDX `MIT`），归属 **MIT**。
6. **`nvidia/bigvgan_v2_22khz_80band_256x`（2 个文件，HF `mit`）落在不同落盘位置**：

   - `seed-vc-v2/bigvgan_generator.pt`（model_id = `seed-vc-v2`，仓库内路径 `main:bigvgan_generator.pt`）→ **MIT**；
   - `seed-vc-v2/config.json`（model_id = `seed-vc-v2`，仓库内路径 `main:config.json`）→ **MIT**；

   因此尽管 `seed-vc-v2` 目录整体与 Seed-VC GPL-3.0 模型一起分发，其中 `bigvgan_generator.pt` 这一个文件的许可证仍是 MIT，逐文件标注才不会误伤。

### 3.3 按 24 个非 runtime model_id 逐组列出全部 99 个文件

- 「归属」列口径：`owned_by` 取自 `dialect_experiment_ledger.json` 各路线的 `models` 字段（该路线 owned 的模型 ID，被删除/裁剪时随路线清理权重）；`uses_models` 借用的模型 ID 或基线已有模型 ID 单独标注「复用/基线」。
- 对基线复用的 5 个 model_id（`campplus`、`demucs`、`local-text`、`whisper-asr`、`whisper-vad`），标注其在 `src/model_center/cmd/apexgod-model-center/catalog.go` 中的定义行号（用脚本实测定位），它们是本工程原本就存在的模型，不属于方言实验新增 owned 资产。

#### `campplus`（1 个文件，共 28,036,335 字节）

基线复用模型（非方言 owned；定义见 `src/model_center/cmd/apexgod-model-center/catalog.go` L38）。借用路线：`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `campplus/campplus_cn_common.bin` | 28036335 | `MS iic/speech_campplus_sv_zh-cn_16k-common` → `master:campplus_cn_common.bin` | Apache-2.0 | `3388cf5fd3493c9a` |

#### `demucs`（1 个文件，共 84,025,440 字节）

基线复用模型（非方言 owned；定义见 `src/model_center/cmd/apexgod-model-center/catalog.go` L34）。借用路线：多个/全部走 s2s 公共链

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `models--adefossez--HTDemucs/snapshots/cbc8a9b1a87023b7fd74e7b3412e6321c0eab003/955717e8.safetensors` | 84025440 | `HF adefossez/HTDemucs` → `main:955717e8.safetensors` | MIT | `d9fa14133cfcc034` |

#### `local-text`（2 个文件，共 4,683,073,632 字节）

基线复用模型（非方言 owned；定义见 `src/model_center/cmd/apexgod-model-center/catalog.go` L32）。借用路线：多个/全部走 s2s 公共链

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `local-text/qwen2.5-7b-instruct-q4_k_m-00001-of-00002.gguf` | 3993201344 | `HF Qwen/Qwen2.5-7B-Instruct-GGUF` → `main:qwen2.5-7b-instruct-q4_k_m-00001-of-00002.gguf` | Apache-2.0 | `dfce12e3862a5283` |
| `local-text/qwen2.5-7b-instruct-q4_k_m-00002-of-00002.gguf` | 689872288 | `HF Qwen/Qwen2.5-7B-Instruct-GGUF` → `main:qwen2.5-7b-instruct-q4_k_m-00002-of-00002.gguf` | Apache-2.0 | `539cf93f78e887ed` |

#### `whisper-asr`（1 个文件，共 1,624,555,275 字节）

基线复用模型（非方言 owned；定义见 `src/model_center/cmd/apexgod-model-center/catalog.go` L30）。借用路线：多个/全部走 s2s 公共链

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `whisper-asr/ggml-large-v3-turbo.bin` | 1624555275 | `HF ggerganov/whisper.cpp` → `main:ggml-large-v3-turbo.bin` | MIT | `1fc70f774d38eb16` |

#### `whisper-vad`（1 个文件，共 885,098 字节）

基线复用模型（非方言 owned；定义见 `src/model_center/cmd/apexgod-model-center/catalog.go` L31）。借用路线：多个/全部走 s2s 公共链

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `whisper-vad/ggml-silero-v5.1.2.bin` | 885098 | `HF ggml-org/silero-v5.1.2` → `main:ggml-silero-v5.1.2.bin` | MIT | `29940d98d42b91fb` |

#### `cosyvoice3`（6 个文件，共 4,434,750,149 字节）

方言 owned（owner 路线：`cosy3`）；借用路线：`scclone`、`sccosyvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `cosyvoice3/campplus.onnx` | 28303423 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:campplus.onnx` | Apache-2.0 | `a6ac6a63997761ae` |
| `cosyvoice3/cosyvoice3.yaml` | 6934 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:cosyvoice3.yaml` | Apache-2.0 | `f5a6b2c6f05139d0` |
| `cosyvoice3/flow.pt` | 1329116148 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:flow.pt` | Apache-2.0 | `a6fab32a7825e5b0` |
| `cosyvoice3/hift.pt` | 83202622 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:hift.pt` | Apache-2.0 | `b279d7641eb97ae5` |
| `cosyvoice3/llm.pt` | 2024669519 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:llm.pt` | Apache-2.0 | `69f43bd545131c30` |
| `cosyvoice3/speech-frontend.onnx` | 969451503 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:speech_tokenizer_v3.onnx` | Apache-2.0 | `23236a74175dbdda` |

#### `cosyvoice3-blanken`（6 个文件，共 992,278,954 字节）

方言 owned（owner 路线：`cosy3`）；借用路线：`scclone`、`sccosyvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `cosyvoice3-blanken/config.json` | 659 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:CosyVoice-BlankEN/config.json` | Apache-2.0 | `168aa1bd401abc3b` |
| `cosyvoice3-blanken/generation_config.json` | 242 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:CosyVoice-BlankEN/generation_config.json` | Apache-2.0 | `e558847a8b440261` |
| `cosyvoice3-blanken/merges.txt` | 1402109 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:CosyVoice-BlankEN/merges.txt` | Apache-2.0 | `ac8ff86a72bee708` |
| `cosyvoice3-blanken/model.safetensors` | 988097824 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:CosyVoice-BlankEN/model.safetensors` | Apache-2.0 | `130282af0dfa9fe5` |
| `cosyvoice3-blanken/text-vocab-config.json` | 1287 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:CosyVoice-BlankEN/tokenizer_config.json` | Apache-2.0 | `482bd97988142337` |
| `cosyvoice3-blanken/vocab.json` | 2776833 | `MS FunAudioLLM/Fun-CosyVoice3-0.5B-2512` → `master:CosyVoice-BlankEN/vocab.json` | Apache-2.0 | `ca10d7e9fb3ed185` |

#### `hubert-large-ll60k`（3 个文件，共 1,261,921,881 字节）

方言 owned（owner 路线：`s2s`）；借用路线：`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `hubert-large-ll60k/config.json` | 1600 | `HF facebook/hubert-large-ll60k` → `main:config.json` | Apache-2.0 | `52e48f7f44bf7f1b` |
| `hubert-large-ll60k/preprocessor_config.json` | 212 | `HF facebook/hubert-large-ll60k` → `main:preprocessor_config.json` | Apache-2.0 | `a2254a5b58f72cd4` |
| `hubert-large-ll60k/pytorch_model.bin` | 1261920069 | `HF facebook/hubert-large-ll60k` → `main:pytorch_model.bin` | Apache-2.0 | `45a299050945479a` |

#### `ming3-tts-05b`（9 个文件，共 3,003,264,527 字节）

方言 owned（owner 路线：`ming3`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `ming3-tts-05b/added-vocab.json` | 1785 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:added_tokens.json` | MIT | `34394b1e16d7da2d` |
| `ming3-tts-05b/campplus.onnx` | 28303423 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:campplus.onnx` | MIT | `a6ac6a63997761ae` |
| `ming3-tts-05b/config.json` | 4754 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:config.json` | MIT | `2fb0767361b3cd3f` |
| `ming3-tts-05b/merges.txt` | 1671853 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:merges.txt` | MIT | `8831e4f1a0444713` |
| `ming3-tts-05b/model.safetensors` | 2959055504 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:model.safetensors` | MIT | `45c4d78d8ad6b1d9` |
| `ming3-tts-05b/special-vocab-map.json` | 2726 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:special_tokens_map.json` | MIT | `2c2ec51b9da5db65` |
| `ming3-tts-05b/text-vocab-config.json` | 16260 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:tokenizer_config.json` | MIT | `12d6162c815edef2` |
| `ming3-tts-05b/text-vocab.json` | 11431389 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:tokenizer.json` | MIT | `87d54ca3b44ea2f8` |
| `ming3-tts-05b/vocab.json` | 2776833 | `MS inclusionAI/Ming-3.0-tts-0.5b` → `master:vocab.json` | MIT | `ca10d7e9fb3ed185` |

#### `qwen3-tts-codec`（3 个文件，共 682,295,662 字节）

方言 owned（owner 路线：`qwen3tts`）；借用路线：`sccosyvc`、`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `qwen3-tts-codec/config.json` | 2336 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:speech_tokenizer/config.json` | Apache-2.0 | `ee65bb901c876664` |
| `qwen3-tts-codec/model.safetensors` | 682293092 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:speech_tokenizer/model.safetensors` | Apache-2.0 | `836b7b357f5ea43e` |
| `qwen3-tts-codec/preprocessor_config.json` | 234 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:speech_tokenizer/preprocessor_config.json` | Apache-2.0 | `fcb3805e597e786d` |

#### `qwen3-tts-cv`（7 个文件，共 3,837,863,848 字节）

方言 owned（owner 路线：`qwen3tts`）；借用路线：`sccosyvc`、`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `qwen3-tts-cv/config.json` | 4908 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:config.json` | Apache-2.0 | `17a07f527a1c25ea` |
| `qwen3-tts-cv/generation_config.json` | 245 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:generation_config.json` | Apache-2.0 | `f1b90b4513f3b34c` |
| `qwen3-tts-cv/merges.txt` | 1671839 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:merges.txt` | Apache-2.0 | `599bab5407508877` |
| `qwen3-tts-cv/model.safetensors` | 3833402552 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:model.safetensors` | Apache-2.0 | `38b1d5971bdbd982` |
| `qwen3-tts-cv/preprocessor_config.json` | 127 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:preprocessor_config.json` | Apache-2.0 | `efdde1022ea9d769` |
| `qwen3-tts-cv/text-vocab-config.json` | 7344 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:tokenizer_config.json` | Apache-2.0 | `dc3c31c3bdaedd50` |
| `qwen3-tts-cv/vocab.json` | 2776833 | `MS Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` → `master:vocab.json` | Apache-2.0 | `ca10d7e9fb3ed185` |

#### `s3speech-codec`（1 个文件，共 496,082,973 字节）

方言 owned（owner 路线：`soulx`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `s3speech-codec/speech-codec-v2.onnx` | 496082973 | `MS iic/CosyVoice2-0.5B` → `master:speech_tokenizer_v2.onnx` | Apache-2.0 | `d43342aa12163a80` |

#### `seed-vc-v2`（5 个文件，共 1,161,429,058 字节）

方言 owned（owner 路线：`s2s`）；借用路线：`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `seed-vc-v2/ar_base.pth` | 358846893 | `HF Plachta/Seed-VC` → `main:v2/ar_base.pth` | GPL-3.0 | `42e2afabf97e5d85` |
| `seed-vc-v2/bigvgan_generator.pt` | 449228171 | `HF nvidia/bigvgan_v2_22khz_80band_256x` → `main:bigvgan_generator.pt` | MIT | `e95ba25972d3de06` |
| `seed-vc-v2/cfm_small.pth` | 353349694 | `HF Plachta/Seed-VC` → `main:v2/cfm_small.pth` | GPL-3.0 | `73ae18615dc8cb01` |
| `seed-vc-v2/config.json` | 1405 | `HF nvidia/bigvgan_v2_22khz_80band_256x` → `main:config.json` | MIT | `88a1f47acf747db0` |
| `seed-vc-v2/vc_wrapper.yaml` | 2895 | `HF Plachta/Seed-VC` → `main:configs/v2/vc_wrapper.yaml`（实际由包内 bundled 复制，字节一致） | GPL-3.0 | `2f35157afb40ee03` |

#### `seed-vc-v2-astral`（2 个文件，共 156,338,292 字节）

方言 owned（owner 路线：`s2s`）；借用路线：`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `seed-vc-v2-astral/bsq2048_light.pth` | 78181599 | `HF Plachta/ASTRAL-quantization` → `main:bsq2048/bsq2048_light.pth` | GPL-3.0 | `d7953115a60609c7` |
| `seed-vc-v2-astral/bsq32_light.pth` | 78156693 | `HF Plachta/ASTRAL-quantization` → `main:bsq32/bsq32_light.pth` | GPL-3.0 | `b01d6ba14a7af57e` |

#### `soulx-podcast-dialect`（16 个文件，共 4,712,296,848 字节）

方言 owned（owner 路线：`soulx`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `soulx-podcast-dialect/added-vocab.json` | 196284 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:added_tokens.json` | Apache-2.0 | `5a308c26b2b46436` |
| `soulx-podcast-dialect/campplus.onnx` | 28303423 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:campplus.onnx` | Apache-2.0 | `a6ac6a63997761ae` |
| `soulx-podcast-dialect/config.json` | 726 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:config.json` | Apache-2.0 | `35257cc3c9fbf72a` |
| `soulx-podcast-dialect/flow.pt` | 450575567 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:flow.pt` | Apache-2.0 | `ff4c2f867674411e` |
| `soulx-podcast-dialect/generation_config.json` | 202 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:generation_config.json` | Apache-2.0 | `9c2d806ffed1309c` |
| `soulx-podcast-dialect/hift.pt` | 83390254 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:hift.pt` | Apache-2.0 | `3386cc880324d4e9` |
| `soulx-podcast-dialect/merges.txt` | 1671853 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:merges.txt` | Apache-2.0 | `8831e4f1a0444713` |
| `soulx-podcast-dialect/model-00001-of-00003.safetensors` | 1989918504 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:model-00001-of-00003.safetensors` | Apache-2.0 | `4a89b39d9502f20d` |
| `soulx-podcast-dialect/model-00002-of-00003.safetensors` | 1484936040 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:model-00002-of-00003.safetensors` | Apache-2.0 | `209b6498a4b58afb` |
| `soulx-podcast-dialect/model-00003-of-00003.safetensors` | 655999104 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:model-00003-of-00003.safetensors` | Apache-2.0 | `e9e2b5ea54d61cfc` |
| `soulx-podcast-dialect/model.safetensors.index.json` | 25604 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:model.safetensors.index.json` | Apache-2.0 | `123c9e21dee265fa` |
| `soulx-podcast-dialect/soulxpodcast_config.json` | 736 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:soulxpodcast_config.json` | Apache-2.0 | `88b54ecdad5b915d` |
| `soulx-podcast-dialect/special-vocab-map.json` | 613 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:special_tokens_map.json` | Apache-2.0 | `76862e765266b85a` |
| `soulx-podcast-dialect/text-vocab-config.json` | 1499492 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:tokenizer_config.json` | Apache-2.0 | `cd5cb5b316967e07` |
| `soulx-podcast-dialect/text-vocab.json` | 13001613 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:tokenizer.json` | Apache-2.0 | `eeea5386700b5de1` |
| `soulx-podcast-dialect/vocab.json` | 2776833 | `MS Soul-AILab/SoulX-Podcast-1.7B-dialect` → `master:vocab.json` | Apache-2.0 | `ca10d7e9fb3ed185` |

#### `vevo2-ar`（10 个文件，共 1,040,802,782 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-ar/added-vocab.json` | 610573 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/added_tokens.json` | CC BY-NC-ND 4.0 | `77cf5f63ff5534b2` |
| `vevo2-ar/amphion_config.json` | 3218 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/amphion_config.json` | CC BY-NC-ND 4.0 | `9e11bff0f327ffc4` |
| `vevo2-ar/config.json` | 741 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/config.json` | CC BY-NC-ND 4.0 | `db9301f4a0fa80d0` |
| `vevo2-ar/generation_config.json` | 242 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/generation_config.json` | CC BY-NC-ND 4.0 | `093e6de399e71879` |
| `vevo2-ar/merges.txt` | 1402123 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/merges.txt` | CC BY-NC-ND 4.0 | `00dcb8513d3a190e` |
| `vevo2-ar/model.safetensors` | 1017897016 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/model.safetensors` | CC BY-NC-ND 4.0 | `b056f8b4f0616dd5` |
| `vevo2-ar/special-vocab-map.json` | 508897 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/special_tokens_map.json` | CC BY-NC-ND 4.0 | `9e07ba29b13691a8` |
| `vevo2-ar/text-vocab-config.json` | 3711314 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/tokenizer_config.json` | CC BY-NC-ND 4.0 | `96af47ca92ed831a` |
| `vevo2-ar/text-vocab.json` | 13891825 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/tokenizer.json` | CC BY-NC-ND 4.0 | `2b4afa3f042a3dd5` |
| `vevo2-ar/vocab.json` | 2776833 | `HF RMSnow/Vevo2` → `main:contentstyle_modeling/posttrained/vocab.json` | CC BY-NC-ND 4.0 | `ca10d7e9fb3ed185` |

#### `vevo2-cs-tok`（1 个文件，共 244,781,696 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-cs-tok/model.safetensors` | 244781696 | `HF RMSnow/Vevo2` → `main:tokenizer/contentstyle_fvq16384_12.5hz/model.safetensors` | CC BY-NC-ND 4.0 | `bebdcea39e2d0134` |

#### `vevo2-fm`（3 个文件，共 1,451,507,993 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-fm/config.json` | 2290 | `HF RMSnow/Vevo2` → `main:acoustic_modeling/fm_emilia101k_singnet7k_repa/config.json` | CC BY-NC-ND 4.0 | `e0ce1432ac20903e` |
| `vevo2-fm/model.safetensors` | 1451496488 | `HF RMSnow/Vevo2` → `main:acoustic_modeling/fm_emilia101k_singnet7k_repa/model.safetensors` | CC BY-NC-ND 4.0 | `ef3733b3f92cf8f3` |
| `vevo2-fm/whisper_stats.pt` | 9215 | `HF RMSnow/Vevo2` → `main:acoustic_modeling/fm_emilia101k_singnet7k_repa/whisper_stats.pt` | CC BY-NC-ND 4.0 | `6117052b3e23e907` |

#### `vevo2-pr-tok`（1 个文件，共 273,642,504 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-pr-tok/model.safetensors` | 273642504 | `HF RMSnow/Vevo2` → `main:tokenizer/prosody_fvq512_6.25hz/model.safetensors` | CC BY-NC-ND 4.0 | `754ba5928dfe4dd3` |

#### `vevo2-sc-style`（9 个文件，共 1,419,481 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-sc-style/refs.json` | 4729 | 随包 bundled `bundled_models/vevo2-sc-style/refs.json`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `ee390e8d9af4ec17` |
| `vevo2-sc-style/sc_ref_00.wav` | 199724 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_00.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `560d6aba4e844c4d` |
| `vevo2-sc-style/sc_ref_01.wav` | 230700 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_01.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `18f4d70c037c1d1f` |
| `vevo2-sc-style/sc_ref_02.wav` | 186924 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_02.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `1bd72ec2c92fa383` |
| `vevo2-sc-style/sc_ref_03.wav` | 149036 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_03.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `b7d59d7516a434d3` |
| `vevo2-sc-style/sc_ref_04.wav` | 150060 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_04.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `72d4bd568103e978` |
| `vevo2-sc-style/sc_ref_05.wav` | 197164 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_05.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `917ed27aaefda06f` |
| `vevo2-sc-style/sc_ref_06.wav` | 151596 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_06.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `eff9a8285cc1e1fe` |
| `vevo2-sc-style/sc_ref_07.wav` | 149548 | 随包 bundled `bundled_models/vevo2-sc-style/sc_ref_07.wav`（Qwen3-TTS 合成，见 `refs.json`） | Apache-2.0（Qwen3-TTS 合成） | `aac0c44a750a4ec8` |

#### `vevo2-vocoder`（2 个文件，共 1,020,208,485 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-vocoder/config.json` | 2069 | `HF RMSnow/Vevo2` → `main:vocoder/config.json` | CC BY-NC-ND 4.0 | `a6445bcc2182c43d` |
| `vevo2-vocoder/model.safetensors` | 1020206416 | `HF RMSnow/Vevo2` → `main:vocoder/model.safetensors` | CC BY-NC-ND 4.0 | `5b5d1a46b19351c9` |

#### `vevo2-whisper`（1 个文件，共 1,528,008,539 字节）

方言 owned（owner 路线：`vevo2`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `vevo2-whisper/medium.pt` | 1528008539 | `CDN openaipublic.azureedge.net` → `main/whisper/models/345ae4da62f9b3d59415adc60127b97c714f32e89e936602e85993674d08dcb1/medium.pt` | MIT | `345ae4da62f9b3d5` |

#### `voxcpm2`（5 个文件，共 4,960,717,881 字节）

方言 owned（owner 路线：`voxcpm`）

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `voxcpm2/audiovae.pth` | 376951122 | `MS OpenBMB/VoxCPM2` → `master:audiovae.pth` | Apache-2.0 | `94b5d51e107e0507` |
| `voxcpm2/config.json` | 4336 | `MS OpenBMB/VoxCPM2` → `master:config.json` | Apache-2.0 | `405f0dcd92f7feba` |
| `voxcpm2/model.safetensors` | 4580080592 | `MS OpenBMB/VoxCPM2` → `master:model.safetensors` | Apache-2.0 | `f7f964cfa9da2365` |
| `voxcpm2/text-vocab-config.json` | 5059 | `MS OpenBMB/VoxCPM2` → `master:tokenizer_config.json` | Apache-2.0 | `e78a3ebb48a0b943` |
| `voxcpm2/text-vocab.json` | 3676772 | `MS OpenBMB/VoxCPM2` → `master:tokenizer.json` | Apache-2.0 | `f8984687e4a92a35` |

#### `whisper-small-bpe`（3 个文件，共 1,612,102 字节）

方言 owned（owner 路线：`s2s`）；借用路线：`scseedvc`

| 相对路径（`rel`） | bytes | 上游来源（仓库内路径 / bundled） | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|
| `whisper-small-bpe/merges.txt` | 493869 | `HF openai/whisper-small` → `main:merges.txt` | Apache-2.0 / MIT（见注） | `2df2990a395e35e8` |
| `whisper-small-bpe/vocab-config.json` | 282683 | `HF openai/whisper-small` → `main:tokenizer_config.json` | Apache-2.0 / MIT（见注） | `2a4c4281cf9f51ac` |
| `whisper-small-bpe/vocab.json` | 835550 | `HF openai/whisper-small` → `main:vocab.json` | Apache-2.0 / MIT（见注） | `8f680bba319e01a6` |

注：所有文件的完整 64 位 sha256 与精确字节数均在 `lab_tools/data/weight_manifest_110.json`（`expected`）与 `weights_urls.json` 中；本表为可读性只显示 sha256 前 16 位，程序校验时以 JSON 全值为准。

### 3.4 11 个 `py-runtime-*` 模型 ID 与 Python 运行时许可证

11 个 `py-runtime-*` 条目（`py-runtime-cosy3`、`py-runtime-ming3`、`py-runtime-qwen3`、`py-runtime-s2s`、`py-runtime-sccosy-src`、`py-runtime-sccosy-vc`、`py-runtime-scseed-src`、`py-runtime-scseed-vc`、`py-runtime-soulx`、`py-runtime-vevo2`、`py-runtime-voxcpm`）在资产清单里各对应 **1 个 `runtime.json`**（不是模型权重文件），`runtime.json` 指向本实验物理 venv 的解释器路径（例如 `<lab>/venvs/cosy3/Scripts/python.exe`），由 `runtimeadapter` 的 `resolveDialectInterpreter` 读取并校验。

- 物理 venv 内的 `python.exe` 来自 **Python 3.12**，适用 **Python Software Foundation License（PSF-2.0，宽松开源许可证，允许商用与再分发）**。
- 实验台账里 `py-runtime-*` 目录本身只有几十到几百字节的 `runtime.json` 描述文件，真正的第三方 Python 包（torch、transformers 等）位于 `<lab>/venvs/<name>/` 下，体积数百 MB 到数 GB，**不随模型中心资产分发，而是各机器运行 `setup_venvs.py` 按 `requirements` 本地安装**；因此对外分发模型中心组件包时不会把 7 个 venv 的 site-packages 一起打包（除 PyInstaller 冻结的 `demucs-runner` 外）。

## 4. 随 git 携带的 bundled 文件许可与声明

### 4.1 `bundled_models/seed-vc-v2/vc_wrapper.yaml`（GPL-3.0）与 `NOTICE.txt`

- 文件来源：Seed-VC 官方仓库 `Plachtaa/seed-vc` commit `51383efd921027683c89e5348211d93ff12ac2a8` 中 `configs/v2/vc_wrapper.yaml`（GPL-3.0）。
- 包内字节数与 sha256 强绑定：`fetch_weights.py` 在复制 bundled `vc_wrapper.yaml` 后同样执行 `weight_manifest_110.json` 的 size/sha256 校验（与远端 URL 预期值完全一致，证明字节未被篡改）。
- 随附声明文件 `bundled_models/seed-vc-v2/NOTICE.txt` 全文如下（满足 GPL-3.0 版权声明、许可引用与源码获取地址要求）：

```text
NOTICE for bundled file: bundled_models/seed-vc-v2/vc_wrapper.yaml

Source project : Seed-VC (https://github.com/Plachtaa/seed-vc)
Source commit  : 51383efd921027683c89e5348211d93ff12ac2a8
Source path    : configs/v2/vc_wrapper.yaml
Copyright      : Plachtaa and Seed-VC contributors
License        : GNU General Public License v3.0 (GPL-3.0)
License text   : https://www.gnu.org/licenses/gpl-3.0.txt

This file is redistributed unmodified as part of the dialect conversion
reproduction toolkit. Full source code of Seed-VC is available from the
repository URL and commit hash above.

SHA-256 (LF bytes, 2895 bytes): 2f35157afb40ee03748fdd09b252f14bb8d1c8d7a3d2fd1136641a096c109e6e

Note on licensing scope: vc_wrapper.yaml is GPL-3.0 because it originates from
the GPL-3.0 Seed-VC project. The Seed-VC model weights referenced by it are
downloaded separately by fetch_weights.py from their upstream model hub and
remain subject to their own upstream terms.
```

### 4.2 `bundled_models/vevo2-sc-style/`：`refs.json` + 8 个 `sc_ref_*.wav`（合成川话参考音）

这 8 个参考 wav 不是真人录音，也不是短剧演员切片，而是实验室内用 **Qwen3-TTS（Apache-2.0）** 外部说明人（非角色克隆）合成的固定川话短句，供 `vevo2` 路线在川话风格模式（`sc-style`）下稳定指定川话韵律。其本身录音版权干净（Apache-2.0，无第三方声音权纠纷），但**使用它们的 `vevo2` 路线模型权重 `RMSnow/Vevo2` 是 CC BY-NC-ND 4.0，路线整体仍不可商用**。8 条参考如下：

| 文件 | `id` | 时长（秒） | F0 中位数（Hz） | `variant` | 合成文本 |
|---|---|---|---|---|---|
| `sc_ref_00.wav` | `qwen3clean_qwen3fast_uncle_brisk_s09` | 4.16 | 138.0 | `uncle_brisk` | 楼下那家肥肠粉香得很，走嘛整一碗去。 |
| `sc_ref_01.wav` | `qwen3clean_eric_tag_ins_08` | 4.805 | 150.4 | `eric_tag_ins` | 这件衣服穿起来合身得很，颜色也好看，就买这件算了。 |
| `sc_ref_02.wav` | `qwen3clean_qwen3fast_eric_vivid_s04` | 3.893 | 118.2 | `eric_vivid` | 莫急嘛，坐下来喝口茶歇口气再慢慢说。 |
| `sc_ref_03.wav` | `qwen3clean_qwen3fast_eric_brisk_s01` | 3.104 | 190.4 | `eric_brisk` | 搞快点嘛，再磨蹭下去就要迟到咯。 |
| `sc_ref_04.wav` | `qwen3clean_qwen3fast_eric_brisk_s02` | 3.125 | 156.0 | `eric_brisk` | 老板儿，这碗牛肉面好多钱一碗嘛？ |
| `sc_ref_05.wav` | `qwen3clean_eric_tag_ins_05` | 4.107 | 143.9 | `eric_tag_ins` | 公交车马上就到站了，大家排队上车不要挤哈。 |
| `sc_ref_06.wav` | `qwen3clean_qwen3fast_eric_brisk_s03` | 3.157 | 165.1 | `eric_brisk` | 外头落雨下得凶，赶紧把衣服收进来。 |
| `sc_ref_07.wav` | `qwen3clean_qwen3fast_uncle_brisk_s06` | 3.115 | 173.3 | `uncle_brisk` | 饭已经煮好了，赶紧洗手过来趁热吃。 |

### 4.3 `assets/demucs/` 下的两个 YAML（`htdemucs.yaml`、`htdemucs_ft.yaml`）

这两个文件是 Demucs 推理超参数配置（采样率、nfft、shift、overlap、segment 等参数键值），对应上游 `facebookresearch/demucs`（MIT 许可证）的模型配置格式，不含模型权重数据本身。运行时由 `demucs-runner` 读取以指定 HTDemucs 配置。

## 5. 数据集、参考音与实验素材的版权边界

### 5.1 4 个数据集源 wav 与 2 个拼接参考音（均不入 git）

`prepare_inputs.py` 根据 `data/ref_recipe.json` 从 HuggingFace datasets-server 下载 4 个公开语音数据集切片，并在本地 `<lab>/references/` 拼接生成 2 个参考音及 `.provenance.json` 来源声明文件：

| 源 wav 文件名 | 数据集来源 | 采样率（Hz） | 时长/帧数 | 许可证 | sha256（前 16 位） |
|---|---|---|---|---|---|
| `sichuan_clip_00.wav` | MagicHub/magicdata-dialect-sichuanese-tts-lite | 48000 | 610502 帧（12.719 s） | MagicData 川话 TTS Lite 非商业研究使用（MagicHub 数据集卡） | `100dac834e04b620` |
| `cantonese_clip_11.wav` | ziyou-li/cantonese_daily | 16000 | 89920 帧（5.620 s） | CC BY-NC-ND 4.0（`ziyou-li/cantonese_daily` HF 模型/数据集卡） | `8a6dfa3c48e551ea` |
| `cantonese_clip_08.wav` | ziyou-li/cantonese_daily | 16000 | 78880 帧（4.930 s） | CC BY-NC-ND 4.0（`ziyou-li/cantonese_daily` HF 卡） | `c5451dbb67875ba9` |
| `cantonese_clip_03.wav` | ziyou-li/cantonese_daily | 16000 | 67840 帧（4.240 s） | CC BY-NC-ND 4.0（`ziyou-li/cantonese_daily` HF 卡） | `1b95859f11939db7` |

2 个本地拼接参考音（`prepare_inputs.py` 按 `ref_recipe.json` 的 `order` 顺序拼接并插入 `silence_gap_sec` 静音，重采样到 44.1 kHz 单声道）：

| 目标文件（`<lab>/references/`） | 组成顺序 | 静音间隔（秒） | 输出采样率 | 时长（秒） | 许可证继承 | sha256（前 16 位） |
|---|---|---|---|---|---|---|
| `sichuan_ref.wav` | `sichuan_clip_00.wav` | 0.0 | 44100 | 12.719 | MagicData dialect Sichuanese TTS Lite non-commercial research use (MagicHub dataset card)（继承源数据集限制） | `253968262aa6d5de` |
| `cantonese_ref.wav` | `cantonese_clip_11.wav` → `cantonese_clip_08.wav` → `cantonese_clip_03.wav` | 0.25 | 44100 | 15.29 | cc-by-nc-nd-4.0 (ziyou-li/cantonese_daily HF card)（继承源数据集限制） | `58e3210f69ddc1c5` |

注意 `silence_gap_sec` 拼接处的**字节级可复现前提**：只要下载的 4 个源 wav sha256 与上表一致、ffmpeg 版本与重采样器参数一致，本地生成的 `sichuan_ref.wav` / `cantonese_ref.wav` 的 sha256 与上表一致；但如果换用 ffmpeg 大版本导致重采样滤波器实现改变，末尾样点可能有微小差异（不影响听感，但 sha256 会变）。

### 5.2 短剧原片切片与分离人声（严禁入 git，严禁对外分发）

- **短剧原片切片 A / B / C 与男女混合对白 MG**：
  - A、B、C 为内部测试用短剧集片段（其中 Clip A 有 3 个说话人角色 A1/A2/A3 子样本，B 为单人口播旁白场景对照，C 为另选单人口播核准片段），MG 取自测试片源第 49 集温泉片段（39.20 s 起 17.65 s，男「顾野」与女「婉清」对话）。
  - 版权归原短剧出品方/平台所有，演员享有肖像权与声音权益；**只可在本机实验室内做技术对比评测，不得上传到公开仓库、网盘公开分享或用于对外发布的演示片**。
  - `prepare_inputs.py` 只在本地把源视频切到 `<lab>/inputs/`；`fetch_weights.py` 不下载短剧视频。纯从零环境若手边没有同源片源，可使用 `--source-c` / 环境变量 `DIALECT_SOURCE_A` / `DIALECT_SOURCE_B` / `DIALECT_SOURCE_C` 或自有合法授权视频重切（见 `README.md` §3 `resolve_clip` 与自定义源规则）。
- **`clean_refs/*.wav`（`<lab>/probe-sc/clean_refs/`）**：
  - 由短剧原片经 `demucs`（HTDemucs）人声分离后挑选的 **8 条演员干净人声参考段**，供 `cosy3` / `qwen3tts` / `ming3` / `soulx` / `voxcpm` / `scclone` / `scseedvc` / `sccosyvc` 等路线做 zero-shot 音色克隆参考。
  - 这些 wav 含**真实演员声纹**，同样严禁入 git、严禁对外再分发；它们也在 `post_effect_check.py` 中作为计算 CAM++ 说话人相似度的参考基准。
  - 在非商业内部实验中可用 `--import-from-lab` 硬链接/复制导入（`import_from_lab.py` 会在本机 `<lab>` 内落盘，不写 git）。若要彻底摆脱演员声纹权利约束，可换用自有授权录音替换 `clean_refs/*.wav`（换后相似度绝对值不再与封板 60 组可比，但同批内横向比较仍成立）。

### 5.3 已入库的 `data/cues_fixture.json` 说明（如实披露）

`lab_tools/data/cues_fixture.json` **随 git 入库**，内容是短剧 A/B/C 若干代表句的**纯文本字幕（`text` 与 `*_baseline_rich_text` LLM 改写文本对照夹具）**，**不含任何音频波形、人脸图像或声纹特征**。它的唯一用途：

- `init_lab.py` 把它复制到新实验室 `<lab>/llm_speedup_prep/cues_fixture.json`，供后续 LLM 改写提速实验做固定 prompt 的对照输入（避免为测 LLM 延迟而先跑一遍 ASR）。
- 方言转化主推理链（`dialect-cli`、各 worker、模型中心绑定）**不读取** `cues_fixture.json`。
- 短字幕文本片段属于极少量文字引用，不含完整剧本；若后续判定台词文本亦需从严处理，删除该文件不影响方言主流程复现，仅影响离线 LLM 纯文本计时夹具（可自行生成等长中文句替换）。

## 6. Python venv 运行期依赖许可证

### 6.1 7 个物理 venv 概况与核心框架版本

实验使用 7 个物理 Python venv（`<lab>/venvs/<name>`），由 `setup_venvs.py` 安装：

| venv | 包总数（含依赖） | `torch` | `torchaudio` | `transformers` | `onnxruntime` | 使用它的路线 / worker |
|---|---|---|---|---|---|---|
| `cosy3` | 103 | `2.5.1+cu124` | `2.5.1+cu124` | `4.51.3` | `1.19.2` | `cosy3`、`scclone`、`sccosyvc`（CosyVoice3 / VC 链） |
| `ming3` | 69 | `2.6.0+cu124` | `2.6.0+cu124` | `4.46.3` | `1.19.2` | `ming3` |
| `qwen3` | 89 | `2.7.1+cu128` | `2.7.1+cu128` | `4.57.3` | `1.32.0` | `qwen3tts`、`scseedvc`/`sccosyvc`/`sccosyvc` 等 LLM 式 TTS 前端（详见各 adapter） |
| `s2s` | 63 | `2.5.1+cu124` | `2.5.1+cu124` | `4.46.3` | — | `s2s` |
| `soulx` | 61 | `2.7.1+cu126` | `2.7.1+cu126` | `4.57.1` | `1.19.2` | `soulx` |
| `vevo2` | 62 | `2.7.1+cu126` | `2.7.1+cu126` | `4.57.1` | `1.19.2` | `vevo2` |
| `voxcpm` | 50 | `2.7.1+cu126` | `2.7.1+cu126` | `4.57.1` | — | `voxcpm` |

主要跨路线共享包许可证汇总（从 7 个 venv 的 `.dist-info/METADATA` 的 `License-Expression` 或 `License` 字段与 classifier 实读，缺失字段处再核对 `.dist-info/LICENSE` 正文）：

| 包名 | 各 venv 版本集合 | 许可证（实读值） |
|---|---|---|
| `torch` | 2.5.1+cu124、2.6.0+cu124、2.7.1+cu126、2.7.1+cu128 | BSD-3-Clause |
| `torchaudio` | 2.5.1+cu124、2.6.0+cu124、2.7.1+cu126、2.7.1+cu128 | BSD-2-Clause |
| `transformers` | 4.46.3、4.51.3、4.57.1、4.57.3 | Apache 2.0 License |
| `x-transformers` | 2.11.24、2.9.2 | MIT License |
| `onnxruntime` | 1.19.2、1.32.0 | MIT License |
| `librosa` | 0.10.2、1.0.1 | ISC |
| `soundfile` | 0.12.1、0.14.0 | BSD 3-Clause License |
| `numpy` | 1.26.4、2.5.5 | BSD-3-Clause；BSD-3-Clause AND 0BSD AND MIT AND Zlib AND CC0-1.0；Copyright (c) 2005-2023, NumPy Developers. |
| `scipy` | 1.13.1、1.17.1、1.18.1 | BSD-3-Clause |
| `modelscope` | 1.20.0 | Apache License 2.0 |
| `hydra-core` | 1.3.2 | MIT |
| `omegaconf` | 2.3.0 | 见各包 METADATA/LICENSE |
| `pyworld` | 0.3.5 | MIT |
| `safetensors` | 0.8.0 | 见各包 METADATA/LICENSE |
| `tokenizers` | 0.20.3、0.21.4、0.22.2 | 见各包 METADATA/LICENSE |
| `numba` | 0.68.1 | BSD |
| `einops` | 0.8.0、0.8.1、0.8.2 | MIT |

另有部分路线专用的包（如 `qwen-tts` 0.1.1 Apache-2.0、`demucs` MIT、`julius` MIT、`openai-whisper` MIT、`vocos` MIT、`descript-audio-codec` 等）在其各自 venv 的 `.dist-info` 中均带有 OSI 宽松许可证元数据。Python 标准库与解释器本体为 PSF-2.0 许可证。

注意 `uv`（若用于快速创建/安装 venv，Astral 出品）双许可 **Apache-2.0 OR MIT**，宽松可商用。

## 7. 10 条路线许可证风险速查矩阵与商用建议

下表把每条路线的「上游 Python vendor 代码」「权重来源许可证」「推理参考音来源」三者合并评估，给出**内部研究可行性**与**对外商用/分发可行性**的工程结论：

| 路线 key | 上游 vendor 代码许可证 | 使用/借用的模型权重许可证要点 | 推理参考音是否含外部数据集非商业素材 | 内部非商业研究 | 对外商用 / 对外分发二进制+组件建议 |
|---|---|---|---|---|---|
| `s2s` | Seed-VC（**GPL-3.0**）+ Whisper（MIT） | Seed-VC `seed-vc-v2` 与 ASTRAL `seed-vc-v2-astral`（**GPL-3.0**）；campplus Apache-2.0；whisper-small Apache-2.0/MIT；bigvgan MIT | **含**：默认 `--ref` 为 `sichuan_ref.wav`（MagicData 非商业） | 可做内部对比 | **不建议商用/对外分发**：同时踩 GPL-3.0 权重+代码与 MagicData 非商业参考音两条红线（即使换自有 `--ref` 仍受 GPL-3.0 约束） |
| `scseedvc` | Seed-VC（**GPL-3.0**，VC 段 vendor）+ `qwen-tts`（Apache-2.0） | 一级 TTS 用 Qwen3-TTS CV（Apache-2.0），二级 VC 用 Seed-VC v2 + ASTRAL（**GPL-3.0**）；campplus Apache-2.0 | 不含（VC 段用原片分段或一级合成音做源，音色目标来自 `clean_refs` 短剧演员人声，仅限内部） | 可做内部对比 | **不建议对外分发**：含 Seed-VC GPL-3.0 vendor 与权重；若商用须把第二级 VC 换成非 GPL 方案或取得 Seed-VC 商业授权 |
| `vevo2` | Amphion（**MIT**，本地仅去 `pyworld` import）+ Whisper（MIT） | **`RMSnow/Vevo2` 全部 17 个权重文件为 CC BY-NC-ND 4.0（非商业 NC + 禁演绎 ND）**；Hubert Apache-2.0 | 川话风格参考为 `vevo2-sc-style` 合成音（Apache-2.0），但模型权重本身禁商用 | 可做内部对比（不得改变权重再分发） | **严禁商用**：CC BY-NC-ND 4.0 明确禁止商业用途，且 ND 禁止基于模型的演绎分发（微调变体） |
| `cosy3` | CosyVoice（Apache-2.0）+ Matcha-TTS（MIT）+ Whisper（MIT） | Fun-CosyVoice3-0.5B（Apache-2.0）、CosyVoice2 `speech_tokenizer`（Apache-2.0） | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈许可证允许商用评估**（CosyVoice Apache-2.0 + Matcha MIT）；商用时参考音换成获授权的录音即可 |
| `qwen3tts` | `qwen-tts`（Apache-2.0） | Qwen3-TTS-12Hz-1.7B-CustomVoice（Apache-2.0） | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈许可证宽松（全 Apache-2.0）**，最适合商用优先评估；替换为自有授权参考音即可 |
| `ming3` | Ming-3.0-tts（**MIT**） | Ming-3.0-tts-0.5b（**MIT**） | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈全 MIT 宽松**，商用候选；参考音换自有授权录音 |
| `soulx` | SoulX-Podcast（Apache-2.0）+ `s3tokenizer`（Apache-2.0） | SoulX-Podcast-1.7B-dialect（Apache-2.0）+ `s3speech-codec`（Apache-2.0） | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈全 Apache-2.0 宽松**，商用候选（注意 SoulX 自带方言能力对四川话覆盖强，具体效果见指南 §9） |
| `voxcpm` | VoxCPM（Apache-2.0） | VoxCPM2（Apache-2.0） | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈 Apache-2.0 宽松**，商用候选 |
| `scclone` | 复用 `cosy3` vendor（Apache-2.0）+ `qwen3tts` 前端（Apache-2.0） | 复用 `cosyvoice3`（Apache-2.0）+ `qwen3-tts-cv`（Apache-2.0），不新增 owned 权重 | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈全 Apache-2.0 宽松**（第一级 Qwen3 改写音色描述/台词、第二级 CosyVoice3 克隆），参考音换授权录音即可 |
| `sccosyvc` | CosyVoice（Apache-2.0）+ `qwen-tts`（Apache-2.0） | 复用 `cosyvoice3`（Apache-2.0）+ `qwen3-tts-cv`（Apache-2.0），不新增 owned 权重 | 使用短剧 `clean_refs` 演员参考（内部研究） | 可做 | **技术栈全 Apache-2.0 宽松**（一级 Qwen3-TTS 川话合成 + 二级 CosyVoice3 VC），参考音换授权录音即可 |

跨路线通用法律提示（无论选哪条宽松路线都不能省略）：

1. **输入短剧原声与克隆参考音**：测试用的短剧切片与 `clean_refs` 含演员声音与肖像相关权益。商业落地时必须使用已取得合法授权的原片素材和克隆参考声（或签约声音授权），并遵守《民法典》关于声音权益参照肖像权保护的规定与平台规范；**本指南的「路线技术栈宽松可商用」结论不包含输入素材本身的版权授权**。
2. **LLM 方言改写模型**：10 条路线里带 LLM 改写阶段的路线调用的是模型中心 `local-text`（`Qwen2.5-7B-Instruct-GGUF`，**Apache-2.0**），同样宽松。
3. **说话人/ASR 辅助模型**：`campplus`（Apache-2.0）、`whisper-asr`（`ggerganov/whisper.cpp` MIT，`ggml-large-v3-turbo.bin` 转换自 OpenAI Whisper turbo 权重——HF `openai/whisper-large-v3-turbo` 官方模型卡同为 MIT）、`whisper-vad`（Silero VAD `ggml-org/silero-v5.1.2`，MIT）均为宽松许可证。
4. **对外分发模型中心与 `dialect-cli`**：只需附 `coder/websocket`（ISC）与 `golang.org/x/sys`（BSD-3-Clause）的版权与许可证文本；`dialect-cli` 不链接 `cedar-go`，无 GPL-2.0 传染问题（完整 `engine` 主引擎另见 §2.6 第 3 点）。
