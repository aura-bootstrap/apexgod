# 短剧对白方言转化复现工具包（dialect lab_tools）

本目录（`src/model_center/external/dialect/lab_tools/`）是分支 `feature/dialect-conversion` 上 10 条短剧对白方言转化方案的**自包含复现实验工具包**，与详细技术指南 `src/model_center/docs/dialect/TEN_SCHEMES_TECHNICAL_GUIDE.md` 配套使用。

设计目标：

1. **从零可复现**：不依赖封板实验室存在，在全新的实验根目录（默认 `W:/QoderCN/dialect-repro`）下重建权重、上游 Python 源码、7 个推理 venv、native 组件、Go 二进制与 11 个方言 runner 组件，完成参考音/切片准备、中心启动绑定、基准跑批与效果评测。
2. **有封板实验室时可走快速导入通道**：通过各专项脚本的 `--import-from-lab`、`--link-mode hardlink|copy` 以及下载脚本的 `--cache-dir` 复用已下载权重、vendor 源码、输入切片、参考音源 wav、8 条 `clean_refs` 和 3 个预编译 native 组件，跳过数十 GB 下载和 C++/PyInstaller 编译。
3. **完全兼容 `python -I -B`**：所有顶层脚本只用 Python 标准库与同目录 `_common.py`。因为 `-I` 会把脚本目录从 `sys.path` 移除，每个脚本首行显式执行 `sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))` 再 `import _common`；全程 `-B` 不在仓库生成 `__pycache__`。
4. **离线 CPU 自检**：`verify_bundle.py` 不联网、不碰 GPU、不启动/停止任何中心、不读写任何实验室目录。

## 1. 路径约定与安全红线（务必先读）

- `<repo>`：apexgod 代码仓库根目录，例如 `W:/github.com/aura-bootstrap/apexgod`。当前分支须为包含本工具包且 `external/dialect/dialect_experiment_ledger.json` 已激活 10 条路线的 `feature/dialect-conversion`。
- `<sealed_lab>`：封板实验室 `W:/QoderCN/dialect-lab`（60 组正式基线与 MG cold 基线封板处）。**全程只读**。
- `<lab>`：新建的复现实验室根目录，默认 `W:/QoderCN/dialect-repro`。由 `_common.validate_new_lab_root` 与 `_common.ensure_writable_lab_root` 强制检查：
  - 必须位于 `W:\QoderCN` 之内（不能等于 `W:\QoderCN` 本身），且不能在 `W:\QoderCN/tools` 内；
  - **不能是封板实验室 `W:\QoderCN\dialect-lab` 本身或其任何子目录**（封板只读，所有写入接口直接抛错拒绝）；
  - 不能与 `<repo>` 重叠（不能放在 git 仓库目录内或其上级）；
  - 若目录中已存在 `.dialect-lab-root` 标记文件，再次运行 `init_lab.py` 必须显式加 `--force` 才会覆盖初始化。

安全红线：

1. **严禁触碰正式与隔离正式端口**：`18120`、`18121`、`18122`、`18220`、`18221`、`18222`。`_common.validate_port` 直接拒绝这些端口（`FORBIDDEN_PORTS = [18120, 18121, 18122, 18220, 18221, 18222]`）；`dialect-cli` 自身也有端口保护。工具包默认端口为 `19531`（`C.DEFAULT_PORT`）——**封板实验室默认端口也是 `19531`，若封板中心正在 `19531` 上运行，新建复现环境必须用 `init_lab.py --port 19541`（或其它空闲非保护端口）另起端口**。改端口须重跑 `init_lab.py --lab-root <lab> --port <新端口> --force` 并带全 `--repo`/`--ffmpeg-bin`/`--system-python`/`--source-*` 参数，因为 `--force` 会重写 `install_info.json` 对应字段（未传的字段回落默认值/空串）。
2. **封板实验室只读**：`--import-from-lab` 只从它读取文件，绝不向其中写入，绝不调用它的 `lab_admin.py` 或重启它的中心。
3. **外层命令行与参数一律使用正斜杠（`W:/QoderCN/...`），不要用反斜杠路径**：原因有代码级证据：
   - staged `lab_admin.py` 的 `stop_lab_processes()`（经 `init_lab.py` 改写）用 PowerShell 匹配 `$_.ExecutablePath.StartsWith('<lab_win>')` 或 `($_.CommandLine.Contains('<lab_win>') -and $_.Name -match 'apexgod|dialect|python')` 后 `taskkill /PID ... /T /F`，其中 `<lab_win>` 是**当前本 lab 的反斜杠绝对路径**。虽然 `-ne $PID` 排除了 PowerShell 自身，但如果你的外层 Python 进程命令行里包含 `<lab_win>` 的反斜杠形式（例如参数写了 `W:\QoderCN\dialect-repro`），外层 Python（名字匹配 `python`）会被一起 `taskkill /T /F` 杀掉，导致脚本半途自杀。而正斜杠形式不会匹配 `<lab_win>`。
   - staged `run_formal_all_seq.py`、`post_formal_pipeline.py`、`summarize_formal_all.py` 顶层有 `sys.argv` 反斜杠检查（发现 `\` 直接 `SystemExit`）；`lab_tools` 的 `start_lab.py`、`run_benchmarks.py`、`run_eval.py` 在调子进程前显式调用 `C.assert_forward_argv(argv)`（检查包括 `argv[0]` 在内的所有元素，含 `\` 即抛 `RuntimeError`）。
   - 从 Bash 启动时**脚本路径本身也用正斜杠**传给 `python -I -B`（例如 `python -I -B W:/github.com/.../lab_tools/init_lab.py ...`），避免 `sys.argv[0]` 含反斜杠。Git Bash 的 MSYS 路径转换不会把正斜杠 Windows 路径转成反斜杠。
4. **永不结束 `qemu-system-x86_64` 进程，永不结束任何与本实验无关的进程**：
   - `start_lab.py --cmd stop` 只 `taskkill` `ExecutablePath` 以 `<lab>` 绝对路径开头的进程（因此杀不到 `.exe` 位于系统 Python 目录的 orchestrator 进程）；
   - staged `lab_admin.py stop`/`restart` 的 `stop_lab_processes()` 除匹配 `<lab_win>` 路径前缀外，还匹配命令行含 `<lab_win>` 且进程名为 `apexgod|dialect|python` 的进程。
5. **编码与 stdout 纪律**：
   - 运行脚本统一用 `python -I -B <正斜杠脚本路径>`，**不要加 `-X utf8`**（`PYTHONIOENCODING=utf-8` 已由 `C.base_env()` 注入子进程，顶层脚本自身调 `C.ensure_utf8_stdout()`）。
   - **不要用 Bash `>` 重定向 Python stdout 去写含中文的文件**（Windows 下可能按 cp936 编码写坏）；本工具包写 JSON/MD 一律在 Python 内部用 `Path.write_text(..., encoding="utf-8", newline="\n")` 或 `C.write_json`/`C.write_text`。
   - Windows `curl` 传中文 JSON body 须先存 UTF-8 文件再 `--data-binary @file`，响应含中文用 `-o resp.json` 落盘再读。
6. **git 与公开仓库版权红线**：
   - 本工具包入库文件严禁出现 `.go`（用 `post_asr/main.go.txt`）、`.exe`/`.dll`/`.pyc`/`__pycache__`、MP4、模型权重二进制（除已核准的 8 个合成参考 wav）、短剧人声 `clean_refs/*.wav`、MagicData/`cantonese_daily` 源 wav 或拼接参考 `sichuan_ref.wav`/`cantonese_ref.wav`。
   - 目录名严禁叫 `bin`（根 `.gitignore` 忽略 `bin/`，`verify_bundle.py` 禁止 `bin` 目录）。`<lab>/bin/` 在仓库外磁盘允许存在编译出的 `.exe`。
   - 运行 `patchset.py apply/remove`、`remove_dialect_routes.py`、`verify_dialect_removal.py` 会修改 git tracked 文件，**只能在临时 `git worktree` 中运行**（验证后 `git worktree remove --force` + `git worktree prune`），绝不能在主工作树实验性执行。`init_lab.py` 默认不改仓库代码（只有显式传 `--apply-patchset` 且台账缺路线时才调 `patchset.py apply`）。

## 2. 硬件、系统与软件前置依赖

| 类别 | 要求 | 说明 / 探测逻辑 |
|---|---|---|
| 操作系统 | Windows 10 / 11 x64 | 依赖 PowerShell、`taskkill`、`netstat`、NTFS `os.link` |
| GPU | NVIDIA GPU（建议显存 16 GiB 及以上）+ 驱动 + `nvidia-smi` | 11 个音频方言场景绑定 `device=cuda`；`whisper-batch` 绑定 `device=vulkan`；`llama-runtime` 基线绑定 `device=cpu`（版本 `b12182-apexgod2-cpu-avx2`）。耗时与显存指标依赖 `nvidia-smi` |
| 磁盘空间 | 99 个非运行时权重文件合计 **35936.2 MiB（约 35.09 GiB）**；另需 7 个推理 venv + 1 个 `freeze-venv`（含多版本 PyTorch CUDA 轮，数十 GB）、native 源码与构建目录、demucs PyInstaller 产物（数 GB）以及基准视频/wav 产物 | 建议预留 **120 GiB 以上**可用磁盘（估算值）。`hardlink` 仅同一 NTFS 卷内有效，`os.link` 失败或跨卷时 `_common.link_or_copy` 自动回退复制 `shutil.copy2` |
| Python 3.12 | 必需（创建 7 个推理 venv） | `_common.find_python312()`：先 `uv python find 3.12`，再查 `~/.pyenv/pyenv-win/versions/3.12*`，再查 PATH 中版本为 3.12 的 `python`；找不到抛错并提示先 `uv python install 3.12` |
| 系统 Python（orchestrator） | Python 3.12/3.13/3.14 等标准库可用的 Python 3 | 运行 `lab_admin.py`、`run_formal_*.py`、`post_formal_pipeline.py` 等纯编排脚本。由 `init_lab.py --system-python` 指定；不传则 `C.find_system_python()`（优先 `C:/Python314/python.exe`、`C:/Python313/python.exe`、`C:/Python312/python.exe`，再退 PATH）。写入 `install_info.json` 为正斜杠路径 |
| uv | 必需 | `C.find_uv()` 查 PATH、`~/.local/bin/uv.exe`、`~/.cargo/bin/uv.exe`、`~/.pyenv/pyenv-win/shims/uv.exe` |
| Go | 必需，`GOTOOLCHAIN=go1.25.5` | `C.find_go()` 查 `C:/Program Files/Go/bin/go.exe` 或 PATH。本机无 gcc，Go 测试**均不带 `-race`**；`GOFLAGS=-mod=readonly`、`GOPROXY=https://goproxy.cn,direct` |
| ffmpeg / ffprobe | 必需 | `init_lab.py --ffmpeg-bin <目录>`（也可传 `ffmpeg.exe` 路径，自动取父目录），或自动探测 `FFMPEG_BIN` 环境变量、`%LOCALAPPDATA%/Programs/ApexgodUser/assets/runtime_bins/ffmpeg`、PATH。目录下须同时有 `ffmpeg.exe` 与 `ffprobe.exe` |
| Vulkan SDK | 从零编译 `whisper-batch`（Vulkan 版）时需要 | `build_native.py --vulkan-sdk` 指定（默认 `W:/QoderCN/tools/VulkanSDK-1.4.363.0`）。走 `build_native.py --import-from-lab` 导入预编译 native 组件则不需要 |
| C++ 编译链 | 从零编译 `vl`/`whisper`/`llama` 时需要 MSVC 与 CMake | 官方 `src/model_center/external/{vulkan-loader,whisper/batch,llama/runtime}/build.ps1` 调用。走 `--import-from-lab` 不需要 |
| 网络与代理 | 下载 HF / ModelScope / GitHub / PyPI 需要网络 | 默认代理 `http://127.0.0.1:7897`。各脚本代理优先级见 §8 支持矩阵；`--proxy` 指定代理、`--no-proxy` 强制只直连 |

## 3. 两条复现路线总览

以下命令统一假设在 Git Bash 中设置：

```bash
LT=<repo>/src/model_center/external/dialect/lab_tools
LAB=W:/QoderCN/dialect-repro
SEALED=W:/QoderCN/dialect-lab
```

### 3.1 路径 B：导入封板资产 + 本机重建 Go 与 11 个方言组件（有封板环境时推荐）

核心思想：权重、vendor 源码、输入切片、参考音源 wav、8 条 `clean_refs` 直接复制或硬链接；3 个预编译 native 组件（`whisper-batch`、`llama-runtime`、`demucs-runner`）直接拷贝组件目录；**11 个方言 runner 组件与全部 Go 二进制用当前仓库源码重新构建**，使 worker sha256 与 exe mtime 满足 staged `precheck()`，同时省去下载和 C++/PyInstaller 编译。

```bash
python -I -B $LT/verify_bundle.py
python -I -B $LT/init_lab.py --lab-root $LAB --port 19541 --import-from-lab $SEALED --link-mode hardlink
python -I -B $LT/fetch_weights.py --lab-root $LAB --import-from-lab $SEALED --link-mode hardlink
python -I -B $LT/fetch_vendor_sources.py --lab-root $LAB --import-from-lab $SEALED --link-mode hardlink
python -I -B $LT/setup_venvs.py --lab-root $LAB
python -I -B $LT/build_native.py --lab-root $LAB --import-from-lab $SEALED --overwrite
python -I -B $LT/build_go.py --lab-root $LAB
python -I -B $LT/prepare_inputs.py --lab-root $LAB --import-from-lab $SEALED --link-mode hardlink
python -I -B $LT/prepare_clean_refs.py --lab-root $LAB --import-from-lab $SEALED --link-mode copy
python -I -B $LT/start_lab.py --lab-root $LAB --cmd restart
```

路径 B 每一步的要点与易错点：

1. **`init_lab.py --import-from-lab` 只把源实验室路径字符串写进 `install_info.json` 的 `import_from_lab` 字段，不会自动复制任何资产！** 真正的导入由后续 `fetch_weights.py`、`fetch_vendor_sources.py`、`prepare_inputs.py`、`prepare_clean_refs.py`、`build_native.py` 各自的 `--import-from-lab` 完成（或者一次性用 `import_from_lab.py --what all`，见 §8）。
2. **`prepare_inputs.py` 在路径 B 不要加 `--skip-refs`**：
   - `build_references` **不是**直接复制目标 `sichuan_ref.wav`，而是先找 4 个源 wav（`sichuan_clip_00.wav`、`cantonese_clip_11.wav`、`cantonese_clip_08.wav`、`cantonese_clip_03.wav`），查找顺序 `<lab>/cache/ref_src/` → `<from_lab>/references/` → `<from_lab>/cache/ref_src/`（匹配 bytes+sha 后复制到 `<lab>/cache/ref_src/`），找不到再走 HuggingFace `/assets/` 列表取签名 URL 下载；
   - 随后用 ffmpeg 重采样 44100 Hz 单声道 `pcm_s16le`，按配方顺序拼接并在片段间插入静音，写出 `references/sichuan_ref.wav` 与 `references/cantonese_ref.wav` 并**强校验 sha256 与字节数与封板完全一致**（不一致抛 `RuntimeError`）；
   - 若加 `--skip-refs` 跳过该步且本地原本没有参考音，`needsRef=true` 的路线（如 `s2s`）会缺参考音。`--skip-clips` 才用于只想准备参考音时。
3. `prepare_inputs.py` 切片导入：在 `--import-from-lab` 源 lab 的固定 6 个目录（`inputs`、`benchmarks/sc_all10_rich_v1/inputs`、`sc_all10_rich_v1_clipC/inputs`、`sc_timbre/inputs`、`mixed_gender`、`mixed_gender_base/inputs`）中找 `out_name` 且 **sha256 等于 `clips_recipe.json` 期望值**，匹配则用 `link_or_copy(mode=args.link_mode)` 放入 `<lab>/inputs/`。若显式传了 `--source-a` 等非空参数，则**显式源优先于 `--import-from-lab`**，用 ffmpeg 现切（跨 x264 版本 sha 可能不同；加 `--strict-clip-sha` 时 sha 不等封板直接报错）。全齐打印 `PREPARE INPUTS OK` 返回 `0`；缺必需项（含 MG）打印 `PREPARE INPUTS INCOMPLETE` 返回 `2`。
4. `setup_venvs.py` **没有** `--import-from-lab`（venv 内 `pyvenv.cfg` 与脚本绑定绝对路径，跨目录搬运会坏），因此会在本机新建 7 个推理 venv 和 `freeze-venv`，安装 `opencc-python-reimplemented==0.1.7` 到 `<lab>/pylibs`（除非 `--skip-pylibs`），写入 11 个 `runtime.json` 与 `state/assets_manifest.json`（110 条 `role=weight` 记录）。不传 `--only` 才会生成完整 110 条清单（详见 §5 `setup_venvs.py` 条目）。
5. `build_native.py --import-from-lab $SEALED --overwrite` 把封板 `components` 下的 `whisper-batch`、`llama-runtime`、`demucs-runner` 完整目录 `shutil.copytree` 到 `<lab>/components/`（**不是硬链接**；目标已存在时不传 `--overwrite` 会抛错）。它**不写** `native-artifacts`、**不刷新** `assets_manifest.json`（manifest 已在第 4 步由 `setup_venvs.py` 生成，之后不要再重跑 `build_native.py --import-from-lab` 覆盖方言组件目录——它只动这 3 个 native 目录）。
6. `build_go.py --lab-root $LAB` 必须放在 `fetch_vendor_sources.py` **之后**跑：它会跑 Go 单测（不带 `-race`），编译 4 个 Go 二进制到 `<lab>/bin/` 和 `<lab>/post-asr/center-asr.exe`，然后调用 staged `build_components_staged.py` relink 11 个方言组件（组件 vendor 闭包取自 `<lab>/downloads/src` 与 `<lab>/vendor_src`），最后跑 staged `precheck()`，全过打印 `BUILD GO OK` 返回 `0`。
7. `prepare_clean_refs.py`：优先复用 `<lab>/probe-sc/clean_refs/<wav>`（sha 匹配）；否则从 `--from-lab` → `--import-from-lab` → **`C.SEALED_LAB`（无条件只读兜底，即使不传 import 参数也会尝试读封板 `probe-sc/clean_refs`）** 复制；再否则从 `--formal-dir` 或 `<lab>/benchmarks/` 下 formal/sc_all10 目录的 `work/run-*/vocals.wav` 切。正常完成返回 `0`，但**须看打印的 `sha_exact=8/8`**（若找不到精确 `source_vocals_group` 的 sha 匹配 vocals，会退用同 clip 其它 run 的 vocals 切，sha 就不等于 `clean_refs_meta.json` 目标值，但脚本仍返回 `0`）。注意从 `clean_refs` 评测路线比对指标时，sha 不精确等于历史参考条件不同。它的 `--link-mode` 参数当前未生效（固定 `mode="copy", force_copy=True`）。
8. `start_lab.py --cmd restart` 调用 `<lab>/scripts/lab_admin.py restart`（内部先 `stop_lab_processes` 再启动中心并 `bind_all`），随后查 `/api/integration/runtime-capabilities` 核对 `bindings_14.json` 14 个场景状态并写 `<lab>/state/start_verify.json`；14 场景全 `available` 打印 `START LAB OK` 返回 `0`。若已存在其它 lab 的中心占用同一端口（`ExecutablePath` 不在 `<lab>` 下），直接抛 `RuntimeError` 拒绝触碰。

### 3.2 路径 A：纯从零复现（无封板实验室可用）

```bash
python -I -B $LT/verify_bundle.py
python -I -B $LT/init_lab.py --lab-root $LAB --port 19541 --ffmpeg-bin <ffmpeg目录> --source-a <源视频A.mp4> --source-b <源视频B.mp4> --source-c <源视频C.mp4> --source-mg <源视频MG.mp4>
python -I -B $LT/fetch_weights.py --lab-root $LAB
python -I -B $LT/fetch_vendor_sources.py --lab-root $LAB
python -I -B $LT/setup_venvs.py --lab-root $LAB
python -I -B $LT/build_native.py --lab-root $LAB --vulkan-sdk <VulkanSDK目录>
python -I -B $LT/build_go.py --lab-root $LAB
python -I -B $LT/prepare_inputs.py --lab-root $LAB --source-a <源视频A.mp4> --source-b <源视频B.mp4> --source-c <源视频C.mp4> --source-mg <源视频MG.mp4>
python -I -B $LT/prepare_clean_refs.py --lab-root $LAB --from-lab $SEALED
python -I -B $LT/start_lab.py --lab-root $LAB --cmd restart
```

路径 A 说明：

- 若完全没有封板 `clean_refs` 可用，跳过上面第 9 步 `prepare_clean_refs.py`，改为**先跑正式基准**（§4），再从本次正式基准产出的 `vocals.wav` 提取（见下文第 3 步）。
- `fetch_weights.py` 对全部 99 个非运行时权重统一按「目标已存在且 sha/bytes 匹配（`already`）→ `bundled_file_sources` 包内强制复制（`bundled`）→ `--import-from-lab`（`imported`）→ `<cache_dir>/<sha16>_<name>`（`cache_linked`）→ URL 下载（`downloaded`）」优先级获取；其中 10 个文件在 `bundled_file_sources` 中（8 个川话参考 wav + `refs.json` + `seed-vc-v2/vc_wrapper.yaml`）命中第 2 优先级直接包内复制（代码注释说明强制复制是为避免包内仓库文件与实验室文件共享 inode）。`weight_manifest_110.json` 中的 11 个 `py-runtime-*` 不在 `fetch_weights.py` 下载范围内，而由 `setup_venvs.py` 在 `<lab>/assets/models/py-runtime-<venv>/runtime.json` 生成。
- `build_native.py` 纯从零编译顺序固定为 `vl`（Vulkan-Loader）→ `whisper`（依赖 `vl` 的 `native-artifacts/vulkan-loader/build-evidence.json`，没有则报错提示先 `--only vl`）→ `llama`（`--llama-profile` 仅支持 `avx2`）→ `demucs`（需要 `freeze-venv` 已就绪，PyInstaller `--onedir` 冻结）。C++ `build.ps1` 的 BuildDirectory 位于 `<lab 同级目录>/dialect-repro_native_build/<step>_<时间戳>`，脚本故意不预先 `mkdir`（`build.ps1` 要求目录不存在）。

### 3.3 staged `run_benchmark.py` 的 `resolve_clip` 精确输入解析规则（自定义视频必读）

`init_lab.py` 会把 `<lab>/scripts/run_benchmark.py` 中的 `clip_a`、`clip_b`、`clip_c` 获取逻辑替换为 `resolve_clip(ck, default_src, dst, duration_sec, start_sec, cli_src=None)`，其中 `a_def`/`b_def`/`c_def` 来自 `clips_recipe.json` 的 `clips.<K>.default_source`（封板原机源路径），`CLIP_EXPECTED_SHA` 来自 `clips_recipe.json` 的 `expected_sha256`。`run_formal_chunk.py` 的 `RUN_BENCH` 和 `run_mixed_gender_eval.py` 的 `RUN_BENCH_PATH` 都被改写为 `<lab>/scripts/run_benchmark.py`（不会调用仓库原版）。

`resolve_clip` 源码逻辑逐条如下（顺序与条件以代码为准）：

1. 计算 `exp_sha = CLIP_EXPECTED_SHA.get(ck, '')`；**对 `ck == 'C'` 且 (`abs(start_sec - 60.0) > 1e-3` 或 `abs(duration_sec - 24.0) > 1e-3`) 时把 `exp_sha` 置为 `''`**（非标准窗口 C 不启用缓存 sha 门槛）。
2. `env_src = os.environ.get(f'DIALECT_SOURCE_{ck}', '')`；`use_env_or_cli = bool(env_src) or bool(cli_src and ck == 'C' and os.path.abspath(cli_src) != os.path.abspath(default_src))`。
   - 若 `use_env_or_cli` 为真：取 `src_p = env_src or cli_src`；若 `src_p` 不是已存在文件则 `raise SystemExit('clip <ck> explicit source missing: ...')`；否则调用 `prep_input_clip(src_p, dst, duration_sec, start_sec)` 现场 ffmpeg 切到 `dst`（**不切前清理旧 dst 时行为由 `prep_input_clip` 决定，且不校验封板 sha**）。
3. 若未走第 2 步：依次检查候选 `dst` 与 `<lab>/inputs/<dst.name>`：若文件存在且 `(not exp_sha or sha256_file(cand) == exp_sha)`，直接复用该文件（返回 `path/source` 均为该候选路径、`sha256` 为实算 sha）。
4. 若缓存未命中且 `default_src` 存在（`os.path.isfile(default_src)`）：从 `default_src` 现切到 `dst`。
5. 以上全部失败：`raise SystemExit('clip <ck> unavailable: no source (...) and no pre-cut cache (...)')`。

由此得出铁律：

- **严格复现封板 60 组条件**：用 `prepare_inputs.py --import-from-lab` 把 sha 与封板一致的切片放入 `<lab>/inputs/`。默认窗口（A 0–10.03s、B 0–24s、C 60–84s）下第 3 步 sha 精确命中，不重编码。
- **用自己的源短剧视频跑自定义实验**：`prepare_inputs.py --source-a ...` 只会把切片写到 `<lab>/inputs/` 并写 `inputs/clip_inputs_actual.json`，**不会把 `--source-a` 写回 `install_info.json`**，而 staged `resolve_clip` 也不读 `install_info.json`！因此：
  - 跑 A/B/C 基准时，要么 `export DIALECT_SOURCE_A=<你的A.mp4> DIALECT_SOURCE_B=<你的B.mp4> DIALECT_SOURCE_C=<你的C.mp4>`（优先级最高，强制现切；注意 C 自定义窗口与 60/24 不同或 `<out_dir>/inputs/` 无同名缓存时也须避免误命中已有非标准 C 缓存——最稳妥就是显式设置 `DIALECT_SOURCE_C`）；
  - 或对 C 用 `DIALECT_SOURCE_C` 或 `--clip-c-src`（`args.clip_c_src` 与 `c_def` 不同也会触发第 2 步 `cli_src` 分支）；
  - MG 模式不走 `resolve_clip`：`run_benchmarks.py --mode mg` 直接用 `--source-mg` 指定的文件（不存在时回退 `<lab>/inputs/<MG out_name>`，两者都不存在返回 `2`）。
- `run_benchmark.py` 源文件 L184–191 在按 `--clips-keys` 过滤 `matrix` **之前**就无条件执行 `clip_a = resolve_clip(...)` 与 `clip_b = resolve_clip(...)`（见技术指南 §10 已知坑），因此**即使只跑 B 或 C 子集，A 和 B 的 `resolve_clip` 也必须能解析成功**。自定义源实验建议同时设置可读的 `DIALECT_SOURCE_A`/`DIALECT_SOURCE_B` 或保证 `<lab>/inputs/` 下有 sha 匹配的 A/B 缓存，否则会在准备 A 时直接 `SystemExit`。
- 换用自己的视频后，LLM 改写文本与分段数都会变化：跨路线之间的耗时/显存/相对自身 ASR 指标仍可横向对比，但绝对数值不能直接与封板 60 组等同条件对比。

## 4. 跑批与评测操作手册

### 4.1 跑批 `run_benchmarks.py`（4 种 `--mode`）

完整参数表见 §5 `run_benchmarks.py` 条目。特别注意各参数**实际透传范围**（以 `run_benchmarks.py` 源码 L83–143 为准）：`--passes`、`--run-effect`、`--allow-during-formal`、`--source-mg`、`--gt` **只对 `mg` 模式生效**；`--chunk-plan`、`--clips-keys` 只对 `smoke`/`suite` 生效；`--group-suffix` 对 `smoke`/`suite`/`mg` 生效；`--routes` 对 `smoke`/`suite`（转成 `--chunk-plan`）与 `mg`（传 `--routes`）生效，但对 `formal-seq` **不生效**；`--ba-dir`/`--c-dir` 只对 `formal-seq` 生效；`--rewrite-variant` 对四种模式都生效；`--max-attempts` 不是本脚本参数（suite 子进程内部默认 `--max-attempts 2`）。

默认**会先跑 staged `run_formal_suite.precheck()`**（除非传 `--skip-precheck`，该旗标不会透传给子进程——外层跳过 precheck 后 suite 子进程内部仍会再跑一次自己的 precheck，除非 suite 自己通过）：校验 11 个方言组件 `worker.py`/`worker_common.py` 的 sha 与仓库一致、组件 `.exe` mtime 不早于 `cmd/dialect-runtime` 源码最新 mtime、`<lab>/bin/dialect-cli.exe` 与 `<lab>/bin/apexgod-model-center.exe` mtime 不早于对应 Go 源码目录最新 mtime；不通过返回 `2`。这就是为什么改完 Go 代码或 worker 后必须重跑 `build_go.py`。

| 模式 | 调用对象与默认输出 | 默认范围与返回码 | 实时进度文件（外层 stdout 被 capture，不要只盯控制台） |
|---|---|---|---|
| `smoke` | staged `run_formal_suite.py`；默认 `<lab>/benchmarks/smoke_repro` | 未传 `--chunk-plan`/`--routes` 时默认 `vevo2,s2s`；`--clips-keys` 未传由 suite 默认 `B,A`；suite 固定跑 cold+warm（suite 无 `--passes` 参数，本脚本的 `--passes` 不透传）。suite 内部 precheck 失败 rc=4；chunk 未完成或 rc!=0 时 suite rc=3；全过 rc=0；外层 `run_benchmarks` 自身 precheck 失败 rc=2 | `<out_dir>/suite_<clips><suffix>.log`、`<out_dir>/chunk_<tag><suffix>_<clips>.log`（实时 append）、`chunk_status_*.json`、`suite_status<suffix>_<clips>.json`、每 chunk 后更新的 `benchmark_summary.json` |
| `suite` | staged `run_formal_suite.py`；默认 `<lab>/benchmarks/suite_custom` | `--routes` 按每 2 个一组生成 `--chunk-plan`（组内 `,`、组间 `;`）；两者都不传则用 suite 默认 `DEFAULT_CHUNK_PLAN`（5 组：`vevo2,scclone;sccosyvc,voxcpm;ming3,soulx;cosy3,qwen3tts;s2s,scseedvc`），clips 默认 `B,A`。suite 子进程 `--max-attempts` 默认 2（本脚本不透传自定义尝试次数）。含 `C` 时加 `--clip-c-start 60 --clip-c-duration 24`。rc：外层 precheck 失败 2，suite 内部 precheck 失败 4，chunk 失败 3，全过 0 | 同上（默认后缀文件名见目录内 `suite_*.log`） |
| `formal-seq` | staged `run_formal_all_seq.py` | 先跑 BA（`clips_keys="B,A"`，默认 `<lab>/benchmarks/sc_all10_rich_v1`，`suite_status_BA.json`）再跑 C（`clips_keys="C"`，默认 `<lab>/benchmarks/sc_all10_rich_v1_clipC`，`suite_status_C.json`）。每阶段 `--max-attempts 3`、`max_suite_passes=3`；已完成阶段 `ALREADY_DONE` 跳过。`--ba-dir`/`--c-dir` 经 env `DIALECT_BENCH_BA_DIR`/`DIALECT_BENCH_C_DIR` 传给子进程。all_ok 返回 `0`，否则返回 `3` | `<lab>/benchmarks/sc_all10_rich_v1_outer.log` 与 `sc_all10_rich_v1_clipC_outer.log`（实时 append，含 suite 全部 stdout/stderr）、`<lab>/benchmarks/formal_gpu_monitor.jsonl`（每 60s 一行 GPU 监控）、两目录下的 `suite_status_*.json` 与 `chunk_*.log` |
| `mg` | staged `run_mixed_gender_eval.py`；默认 `<lab>/benchmarks/mixed_gender_repro` | 输入取 `--source-mg` 或 `<lab>/inputs/<MG out_name>`，不存在返回 `2`。写 `<out_dir>/mg_ground_truth.json` 并传 `--gt`。每个 run 写 `<out_dir>/runs/<run_name>/cli.log`、`output_dialect.mp4`、`report.json` 并更新 `<out_dir>/benchmark_summary.json`（顶层键 `inputs, runs`）。`--run-effect` 额外用 `cosy3` venv 跑 `mg_effect_check.py` 输出 `mg_effect_summary.json`（若 `mg_effect_check.py` rc!=0 则 `raise SystemExit(rc)`）。**单 run `dialect-cli` 失败只记入 `benchmark_summary.json` 的 `runs[i].rc`，不会让脚本非零退出**：脚本末尾只打印 `MG_RUNS_DONE ok_records=<成功数> out_dir=...` 并正常退出（`main()` 返回 None → 进程 rc=0），**因此必须检查打印的 `ok_records` 或 summary 中的 `rc`**。默认 `--allow-during-formal` 未开时若检测到正式跑批进行中会拒绝并发运行 | `<out_dir>/runs/<run_name>/cli.log` 与每 run 更新的 `<out_dir>/benchmark_summary.json` |

`run_formal_all_seq.py` 内部细节：

- 阶段内 `wait_gpu_quiet` 每 60s 查 GPU，直到整机显存 `< 8000 MiB` 且 `util < 30%`（最多等 900s 后继续）；阶段失败轮间 sleep 15s。
- `suite_done` 要求 5 个 chunk 全部 `chunk_done`、`rc==0`、`ok_count == want_pairs_count`。
- 它自身 stdout 被 `run_benchmarks.py` capture，磁盘上**不会自动生成 `formal_all_seq_stdout.log`**；`post_formal_pipeline.py` 只读该文件打印 `done_lines` 日志，文件不存在不影响审计与后处理。

**重要：外层输出缓冲**——`run_benchmarks.py` 和 `run_eval.py` 调用 `C.run_cmd(..., check=False)` 时未传 `log_path`，采用 `capture_output=True`，因此子进程 stdout **在子进程结束后才一次性返回给外层打印**。跑长任务期间看实时进度请直接 `tail -f` 上表列出的磁盘日志文件或查看状态 JSON，不要以为控制台无输出就是卡死。

### 4.2 正式序列跑完后的完整评测顺序（60 组正式评测）

1. `python -I -B $LT/run_benchmarks.py --mode formal-seq --lab-root $LAB`（完成后 `formal-seq` 返回 `0`；若只是部分路线实验失败也可先看 `formal-summary`）。
2. 准备 `clean_refs`：
   - 路径 B 已导入 sha 精确匹配的 `clean_refs` 时可直接用；
   - 路径 A 或重切：`python -I -B $LT/prepare_clean_refs.py --lab-root $LAB --formal-dir <LAB>/benchmarks/sc_all10_rich_v1,<LAB>/benchmarks/sc_all10_rich_v1_clipC`，确认输出 `sha_exact=8/8`（若与封板不是同一 vocals 源，重切 vocals 的 sha 会因 GPU/Demucs 波动不同，此时 `clean_refs.json` 仍可用于 `--clean-ref-by-id` 评测，只是参考干声非封板字节）。
3. `python -I -B $LT/run_eval.py --stage formal-pipeline --lab-root $LAB`（一键后处理流水线，调 staged `post_formal_pipeline.py`）。内部步骤与退出码：
   - 返回 `3`：`formal_procs_alive()` 非空。它用 PowerShell **全机器范围**正则匹配任何 python 命令行含 `run_formal_all_seq|run_formal_suite|run_formal_chunk|run_benchmark\.py`（排除 `post_formal_pipeline`）——**别的 lab 正在跑基准也会阻断它**，必须先等其它基准跑完。
   - 返回 `2`：`audit_runs()` 审计缺 run。读取 `BA_DIR/benchmark_summary.json` 和 `C_DIR/benchmark_summary.json`（缺文件直接抛 `FileNotFoundError`），期望 60 个 `sc_{b,a,c}_sichuan_<route>_<cold\|warm>`；单 run 有效要求 `rc==0`、`report` 非空，且 `Path(report_path).parent/work/run-*/` 下同时存在 `dubbed_vocals.wav` 与 `vocals.wav`。审计写入 `<lab>/benchmarks/formal_60_audit.json`（注意路径固定在 `<lab>/benchmarks/` 下，不随 `--out-dir` 改变）。
   - 返回 `4`：中心重启失败（传 `--skip-center-restart` 跳过重启直接用当前在线中心）。
   - 中心重启后用 `cosy3` venv 跑两遍 staged `post_effect_check.py`（warm/cold，参数 `--clean-ref-by-id --no-merge --item-timeout <item-timeout>`，默认 `300s`），非零 rc 返回 `5`。每个 pass 期望 30 项，不等于 30 只打印 WARNING 不直接 fail。
   - 再跑 staged `summarize_formal_all.py`，失败返回 `6`；汇总 `present_count != 60` 或 `missing_runs` 非空返回 `7`；全过返回 `0`。
   - `backfill_clip_c_fixture` 从 C 批 `benchmark_summary.json` 取 `route=="vevo2" and pass=="warm"`（否则首个 `sc_c_*` 且 `rc==0`）run 的 segments 按 `(start_ms, str(id))` 排序，回填 `<lab>/llm_speedup_prep/cues_fixture.json` 的 `C` 与 `C_baseline_rich_text`。
   - 传 `--out-dir <目录>` 时通过 env 指定 `DIALECT_LOG_DIR=<目录>/post_formal_pipeline_logs`、`DIALECT_EFFECT_DIR=<目录>/post_effect_by_id`、`DIALECT_OUT_PREFIX=<目录>/formal_all10_summary`（`DIALECT_OUT_PREFIX` 是**文件前缀**，生成 `<前缀>.json` 和 `<前缀>.md`）；不传 `--out-dir` 时默认写到 `<lab>/benchmarks/formal_all10_summary.{json,md}` 与 `<lab>/benchmarks/post_effect_by_id/`。
4. 自定义子集或不想重跑重启流程时用 `run_eval.py --stage formal-summary`：
   - 用 `cosy3` python 对 `warm`、`cold` 各跑一次 `post_effect_check.py`，输出到 `--out-dir`（默认 `<lab>/benchmarks`）下的 `post_effect_warm.json` 与 `post_effect_cold.json`（任何一遍 rc!=0 立即返回该 rc，不继续后续步骤）；
   - 再用 `sys_py -I -B` 跑 `summarize_formal_all.py`（传 `--ba-dir --c-dir --effect-warm --effect-cold --out-prefix <out_dir>/formal_all10_summary`）。`summarize_formal_all.py` **容忍缺 run**：只在报告中写 `missing_runs`/`present_count` 并打印 `SUMMARY_WRITTEN present=N/60 missing=...`，本身不因缺 run 非零退出（这与 `formal-pipeline` 的严格 60 组门禁不同）。`--routes` 仅透传给 `post_effect_check.py` 过滤效果检查路线，`summarize_formal_all.py` 仍按存在的 run 汇总。

### 4.3 男女混合对白（MG）跑批与三种评测

```bash
python -I -B $LT/run_benchmarks.py --mode mg --lab-root $LAB --out-dir W:/QoderCN/dialect-repro/benchmarks/mg_cold_new
python -I -B $LT/run_eval.py --stage mg-fixed-gt --lab-root $LAB --formal <LAB>/benchmarks/mg_cold_new
python -I -B $LT/run_eval.py --stage mg-effect   --lab-root $LAB --formal <LAB>/benchmarks/mg_cold_new
python -I -B $LT/run_eval.py --stage mg-full-dub --lab-root $LAB --formal <LAB>/benchmarks/mg_cold_new
```

- MG 目录定位：`--formal` > `--out-dir` > `<lab>/benchmarks/mixed_gender_repro`（注意 `run_benchmarks.py --mode mg` 默认 out_dir 是 `mixed_gender_repro`，而封板基线目录名是 `mixed_gender_base`；**两者都不等于封板 `mixed_gender_base`**，所以默认跑新实验不会覆盖封板）。目录下无 `benchmark_summary.json` 时三个 `mg-*` stage 都返回 `2`。
- GT 准备 `ensure_mg_gt_in_dir`：按「`--gt` 指定文件 → `<mg_dir>/mg_ground_truth.json` 已存在 → `<lab>/inputs/mg_ground_truth.json` → `<lab>/benchmarks/mixed_gender_base/mg_ground_truth.json`」顺序选源，写入 `<mg_dir>/mg_ground_truth.json`；若其中 `cut_clip_path` 指向的文件不存在，则从 `<mg_dir>/inputs/` 或 `<lab>/inputs/` 找 `clips_recipe.json` 中 MG 的 `out_name` 并更新路径与 `clip_sha256`。
- 三种评测都是调用 `cosy3` venv python 跑 staged 脚本，rc 直接透传：
  - `mg-fixed-gt`：`mg_fixed_gt_eval.py --formal <mg_dir> --gt <gt> --center <url>`（可加 `--reuse-asr` 传 `--reuse-asr`）。固定人工 GT 10 句口径，是 MG 主口径；
  - `mg-effect`：`mg_effect_check.py --formal <mg_dir> --gt <gt> --center <url>`（按分离/分段口径）；
  - `mg-full-dub`：`mg_full_dub_asr.py <mg_dir>`（位置参数，整片重识别 ASR 口径）。
- **MG warm 补跑**：封板磁盘上 MG **只有 cold、无 warm**。若要补 warm，必须在新目录跑 `python -I -B $LT/run_benchmarks.py --mode mg --lab-root $LAB --passes cold,warm --out-dir <LAB>/benchmarks/mg_cold_warm_new`（精确 `--passes` 取值以 staged `run_mixed_gender_eval.py` argparse 为准），**绝不把 warm 写进封板 `mixed_gender_base`**。

## 5. 顶层脚本逐一说明与参数表（参数表由 AST 从源码生成）

### 5.1 `_common.py`

纯标准库公共库，**无 CLI（无 argparse）**，不能单独作为脚本执行功能。提供：`validate_new_lab_root` / `ensure_writable_lab_root`（强制 `<lab>` 在 `QODERCN_ROOT` 内、非 `QODERCN_ROOT` 本身、不在 `tools/`、非封板 `SEALED_LAB` 及子目录、不与 `<repo>` 重叠）、`validate_port`（拒绝 `FORBIDDEN_PORTS`）、`norm_fwd`、`assert_forward_argv`、`link_or_copy`（同卷 `os.link` 失败回退 `shutil.copy2`；`force_copy` 用于 `.json` 等需防硬链接改写共享原文件的场合）、`file_matches`（同时核对 bytes 与 sha256）、`download_file`（`.part` 临时文件 + 代理/直连多模式重试 + size/sha256 校验）、`base_env`、`run_cmd`、`http_json`、`load_install_info`、`find_python312`、`find_uv`、`find_go`、`find_system_python`、`detect_ffmpeg_dir` 等。

### 5.2 `verify_bundle.py`

纯离线 CPU 自检，不访问任何实验室目录、不联网、不碰 GPU。检查项：(1) 包内文件无禁用后缀（`.go,.exe,.dll,.pyc,.pyo,.mp4,.mp3,.zip,.7z,.tar,.gz,.bin,.safetensors,.pth,.onnx,.gguf,.pt,.ckpt`），无 `__pycache__` 与 `bin` 目录；(2) 所有 `.wav` 只能位于 `bundled_models/vevo2-sc-style/`；文本 UTF-8 无 BOM、无 `\ufffd`；所有 `.py` 过 `ast.parse`；(3) 权重闭包计数断言（99 非 runtime = 90 URL + 9 bundled 权重；`bundled_file_sources` 10 项；11 `py-runtime-*`；总 110）；(4) `post_asr/main.go.txt` sha256 精确匹配锁定值；`lab_scripts/` 下 12 个模板 sha256 与 `data/lab_scripts_sha256.json` 一致（**该锁只锁 `lab_scripts/` 目录，不锁顶层编排脚本**，因此顶层脚本 bugfix 不触发 sha 失配）；(5) 仓库 6 个来源脚本与 11 个 worker 源文件存在，`dialect_experiment_ledger.json` 10 条路线 active。加 `--require-guide` 额外要求 `<repo>/src/model_center/docs/dialect/TEN_SCHEMES_TECHNICAL_GUIDE.md` 存在。全过输出 `BUNDLE VERIFY OK (offline, CPU-only): ...` 并返回 `0`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--require-guide` | `action='store_true'` |  | 'also require TEN_SCHEMES_TECHNICAL_GUIDE.md in docs/dialect' |

### 5.3 `init_lab.py`

纯 CPU 初始化 `<lab>` 目录骨架并生成 staged `<lab>/scripts/` 脚本，**不启动中心、不下载权重、不导资产**。执行：`validate_new_lab_root` 与 `--port` `validate_port`；检测 `ffmpeg`/`ffprobe` 目录、`system_python`、Go/Python3.12 等；`--import-from-lab` 只把路径字符串写入 `install_info.json` 的 `import_from_lab`；若传 `--apply-patchset` 且台账缺路线则调用 `patchset.py apply`（**会改 git tracked 文件**，主分支已全含 10 路线时自动跳过，`patchset_action` 记为 `not-requested`/`skipped-already-active`/`applied`）；写 15 个 staged 脚本到 `<lab>/scripts/` 并做 AST 常量残留扫描（含 `W:\\QoderCN\\dialect-lab` / `W:/QoderCN/dialect-lab` 等短字符串字面量残留即抛 `RuntimeError`）；复制 `cues_fixture.json` 到 `<lab>/llm_speedup_prep/cues_fixture.json`、`post_asr/main.go.txt` 到 `<lab>/post-asr/main.go`、bundled `mg_ground_truth.json` 到 `<lab>/inputs/mg_ground_truth.json`；创建各子目录与 `.dialect-lab-root` 标记；写 `<lab>/repro_config.json` 与 `<lab>/state/install_info.json`（内容相同）。成功返回 `0`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--port` | `C.DEFAULT_PORT` | type=int |  |
| `--repo` | `''` |  |  |
| `--ffmpeg-bin` | `''` |  | 'directory containing ffmpeg.exe and ffprobe.exe (or ffmpeg.exe path)' |
| `--system-python` | `''` |  | 'system Python used for orchestrator scripts (default: auto-detect)' |
| `--source-a` | `''` |  |  |
| `--source-b` | `''` |  |  |
| `--source-c` | `''` |  |  |
| `--source-mg` | `''` |  |  |
| `--import-from-lab` | `''` | nargs='?' | 'optional existing lab to record as import source' |
| `--link-mode` | `'hardlink'` | choices=['hardlink', 'copy'] |  |
| `--apply-patchset` | `action='store_true'` |  | 'opt-in: apply repo dialect patchset if ledger lacks the 10 routes (modifies tracked repo files)' |
| `--force` | `action='store_true'` |  | 're-stage scripts into an already initialized (non-sealed) lab root' |

### 5.4 `fetch_weights.py`

下载/导入 99 个非运行时权重文件（不含 11 个 `runtime.json`）。优先级：`already`（dst 已存在且 sha/bytes 匹配）→ `bundled`（`bundled_file_sources` 10 项走包内 `force_copy`）→ `--import-from-lab`（源 lab `assets/models/<rel>` 匹配则 `link_or_copy`，记 `imported`）→ `<cache_dir>/<sha256[:16]>_<filename>`（记 `cache_linked`）→ URL 下载（记 `downloaded`）。`.json` 文件始终强制复制（防硬链接被后续改写波及）。单个文件失败记入 `failures` 不中断整批，最后写 `<lab>/state/fetch_weights_report.json`；有 failures 返回 `1`，否则 `0`。代理：默认 `proxy or C.DEFAULT_PROXY`（`127.0.0.1:7897`）优先，失败后直连回退；`--no-proxy` 只直连。`--offline-check` 只读检查 dst/缓存/bundled 是否已有匹配文件，不调用 `ensure_writable_lab_root`、不写任何文件，全过 `0` 否则 `1`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  | 'target lab root directory' |
| `--cache-dir` | `''` |  | 'download cache dir (default <lab-root>/cache/weights)' |
| `--import-from-lab` | `''` | nargs='?' | 'optional source lab root to link/copy existing weights from before downloading' |
| `--link-mode` | `'hardlink'` | choices=['hardlink', 'copy'] |  |
| `--offline-check` | `action='store_true'` |  | 'read-only check only: verify all target files exist with matching sha256; never writes or downloads' |
| `--proxy` | `''` |  | 'override HTTP/HTTPS proxy URL (default: direct, fallback 127.0.0.1:7897)' |
| `--no-proxy` | `action='store_true'` |  | 'disable proxy fallback entirely' |
| `--only-model-ids` | `''` |  | 'comma-separated model_id subset filter' |

### 5.5 `fetch_vendor_sources.py`

准备 10 个 vendor 源码源（`ORDER` 固定顺序）。落盘位置：7 个普通 GitHub zip → `<lab>/downloads/src/<local_dir_name>`；`amphion` → `<lab>/vendor_src/amphion_vevo2`（另写 `<lab>/vendor_src/Amphion-LICENSE.txt`）；`s3tokenizer_wheel` → `<lab>/downloads/src/s3tokenizer_pkg`；`whisper_pkg_alias` → `<lab>/vendor_src/whisper_pkg`（目录内为 `whisper/` 前缀的 18 个文件）。处理优先级：目标树 `_check_tree` 全文件 sha 校验通过 → `already_present`；否则 `--import-from-lab` 源树**整树全量 `_check_tree` 通过**后才逐文件 link/copy（`.json` force_copy）→ `imported_from_lab`；否则下载并校验（GitHub zip 做 `zf.testzip()` CRC + 逐成员 sha256；wheel 校验 wheel 本身 sha256 + 15 个成员 sha256）。`amphion` 落地时应用本地补丁：写 7 个 `__init__.py` stub（每个 79 B），并把 `models/codec/melvqgan/melspec.py` 中 `import pyworld as pw` 行替换为注释行（锚点找不到抛错）。`whisper_pkg_alias` 优先从已落盘 `whisper_20240930` 源 link/copy 对应文件，缺则从缓存或下载 zip 抽取补齐。`--offline-check` 只查目标树不写盘，全 ok 且数量等于选中数返回 `0` 否则 `1`。写 `state/fetch_vendor_sources_report.json`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--cache-dir` | `''` |  | 'vendor zip/wheel cache dir (default <lab-root>/cache/vendor)' |
| `--import-from-lab` | `''` | nargs='?' | 'reuse already-extracted vendor trees from an existing lab (verified per file before link/copy)' |
| `--link-mode` | `'hardlink'` | choices=['hardlink', 'copy'] |  |
| `--only` | `''` |  | 'comma-separated vendor source keys subset' |
| `--offline-check` | `action='store_true'` |  | 'read-only verification of target vendor trees only' |
| `--proxy` | `''` |  |  |
| `--no-proxy` | `action='store_true'` |  |  |

### 5.6 `import_from_lab.py`

一键从已有实验室导入多类资产（顶层批量包装，不启动中心）。`--what` 选项：`weights`、`clean_refs`、`inputs`、`sources`、`components`、`refs_all`、`all`；`refs_all` 与 `all` 都执行 weights+clean_refs+inputs+sources+components。细节：`import_weights` 只导 `expected` 99 项（**不导 11 个 `runtime.json`**），`.json` `force_copy`；`import_inputs` 在 from_lab 内按 sha 匹配预切文件（`pre_cut_source_on_sealed_lab` 或 `benchmarks` 下 `rglob(out_name)` 首个匹配）；`import_sources` 只导 4 个源 wav 计入 `ok/want`（`want=4`），顺带可 link/copy 源 lab 中 sha 匹配的目标参考 wav；`import_components` 导 11 个方言组件 + 3 个复用组件（`whisper-batch`、`llama-runtime`、`demucs-runner`）共 14 个组件目录（跳过 `__pycache__` 与 `.pyc/.pyo`，**所有 `.json` 一律 `force_copy=True`**），并提醒仍需 `build_components.py`/`build_native.py`/`build_go.py` 刷新以过 `precheck()`。返回码只看 weights/clean_refs/sources 的 `ok==want` 与 inputs 的 `all_ok`（**components 是否完整不影响返回码**）。不导 `venvs/`、vendor 源码树、`native-artifacts` 与 `<lab>/bin/*.exe`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--from-lab` | `str(C.SEALED_LAB)` |  | 'source lab root (READ-ONLY)' |
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  | 'target new lab root (must NOT be sealed lab)' |
| `--what` | `'all'` | choices=['weights', 'clean_refs', 'inputs', 'sources', 'components', 'refs_all', 'all'] | 'what to import; refs_all and all both mean weights+clean_refs+inputs+sources+components' |
| `--link-mode` | `'hardlink'` | choices=['hardlink', 'copy'] |  |

### 5.7 `setup_venvs.py`

用 `uv venv --python 3.12 --seed` 创建 7 个推理 venv（`cosy3,ming3,qwen3,s2s,soulx,vevo2,voxcpm`）与 `freeze-venv`。`uv pip install` 主 index 为 `https://pypi.org/simple`，`cu_tag != cpu` 加 `https://download.pytorch.org/whl/<cu_tag>`；默认先直连（`proxy=args.proxy or None`），失败且未 `--no-proxy` 时回退代理 `args.proxy or C.DEFAULT_PROXY`，timeout 7200。`_verify_lock` 按包名归一化（`[-_.]+`→`-`）核对 `venvs_lock.json` 版本：bootstrap 包（`pip,setuptools,wheel`）不一致只记 `bootstrap_warnings` 不算失败；其余不一致第二轮定点补装 `requirements_<name>_fix.txt` 再验。`freeze-venv` 使用 `freeze_venv_pkgs.json` 的 40 个包 + `torch==2.5.1+cu124`（cu124 extra index）。构建 `cosy3` 时若 `<lab>/pylibs/opencc/__init__.py` 不存在则安装 `opencc-python-reimplemented==0.1.7` 到 `<lab>/pylibs`（`--skip-pylibs` 跳过）。`write_runtime_and_manifest` 按 `py_runtime_to_venv.json` 为 11 个 py-runtime 写 `<lab>/assets/models/<py_runtime_id>/runtime.json`（`{"python": <venv python 绝对路径>, "sha256": <该 python.exe 的 sha256>}`），并扫描 `<lab>/assets/models` 下权重文件生成 `<lab>/state/assets_manifest.json`（110 条 `{role:'weight', model_id, path, bytes}`，按 `(model_id, path)` 排序）。**`--only` 怪癖（重要）**：`--only` 只接受 7 个推理 venv 名子集（传 `freeze-venv` 报错），且传了非空 `--only` 会**强制跳过 `freeze-venv`**，并在末尾用 `allow_missing_weights=True` 允许部分清单（打印提示需跑全量 `fetch_weights` + 全部 7 venv 才有完整 110 条）。完整 110 条清单条件：先跑完 `fetch_weights.py` 并建好全部 7 venv，**不带 `--only`** 运行 `setup_venvs.py`（或 `setup_venvs.py --make-manifest-only`）。`--rebuild` 先 `rmtree` 选中的 venv 重建。写 `state/setup_venvs_report.json`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--only` | `''` |  | 'comma-separated venv names subset (default: all 7 locked venvs)' |
| `--rebuild` | `action='store_true'` |  | 'delete and recreate selected venv directories if they exist' |
| `--skip-freeze-venv` | `action='store_true'` |  | 'skip demucs freeze-venv (needed only for building demucs-runner)' |
| `--skip-pylibs` | `action='store_true'` |  | 'skip installing opencc-python-reimplemented into <lab>/pylibs' |
| `--make-manifest-only` | `action='store_true'` |  | 'only write runtime.json and assets_manifest.json from existing venvs/weights' |
| `--allow-missing-weights` | `action='store_true'` |  | 'with --make-manifest-only, write partial manifest without failing on missing files' |
| `--proxy` | `''` |  |  |
| `--no-proxy` | `action='store_true'` |  |  |

### 5.8 `build_native.py`

编译或导入 4 类 native 资产：`vl`（Vulkan-Loader 证据）、`whisper`（`whisper-batch` Vulkan 版）、`llama`（`llama-runtime`）、`demucs`（`demucs-runner` PyInstaller 冻结）。`--only` 默认 `vl,whisper,llama,demucs`；`--llama-profile` 传 `baseline` 会 `raise`（仅 `avx2` 可用）。`--import-from-lab` 只映射 3 个组件（`whisper→whisper-batch`、`llama→llama-runtime`、`demucs→demucs-runner`，**无 `vl`**）：`shutil.copytree` 完整复制（目标已存在须 `--overwrite` 否则抛错），打印后**直接 `return 0`**（不写 `native-artifacts`、不跑 `place_native_inputs`、不刷新 manifest）。纯从零编译时：6 个 `native_sources` 落 `<lab>/downloads/native`（`json.hpp` 与 `json-LICENSE.MIT` 从包内 `native_deps/` 直接复制；4 个 tar.gz `proxy=args.proxy or None` 直连优先、失败回退代理）；`place_native_inputs` 的 `cache_dir` 形参当前未使用。C++ 构建调官方 `build.ps1`，BuildDirectory 为 `<lab.parent>/<lab.name>_native_build/<step>_<ts>`（脚本故意不预建该目录）。顺序固定 `vl→whisper→llama→demucs`；`whisper` 强制要求 `<lab>/native-artifacts/vulkan-loader/build-evidence.json` 已存在，否则报错提示先 `--only vl`。`demucs` 需要 `freeze-venv`：用 PyInstaller `--noconfirm --clean --onedir --name demucs-runner ... --collect-all demucs --collect-all torch --collect-all torchaudio`（timeout 3600），随后调 staged `build_components_staged.py ... --finalize-demucs --only __demucs_only__` 收尾。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--repo` | `''` |  | 'repo root (default: install_info.json or auto-detect)' |
| `--only` | `'vl,whisper,llama,demucs'` |  | 'comma-separated subset of vl,whisper,llama,demucs' |
| `--vulkan-sdk` | `DEFAULT_VULKAN_SDK` |  |  |
| `--llama-profile` | `'avx2'` | choices=['baseline', 'avx2'] | 'sealed formal baseline uses avx2 (CPU llama); vulkan profile requires SPIRV-Headers and is not part of baseline' |
| `--import-from-lab` | `''` | nargs='?' | 'copy prebuilt native component dirs from this lab instead of compiling (fast CPU-only alternative)' |
| `--overwrite` | `action='store_true'` |  | 'allow replacing existing component dirs inside this lab' |
| `--proxy` | `''` |  |  |
| `--no-proxy` | `action='store_true'` |  |  |

### 5.9 `build_components.py`

薄包装 `<lab>/scripts/build_components_staged.py`（该 staged 脚本由仓库 `src/model_center/external/dialect/build_components.py` 经 `init_lab.py` 改写 `SCRIPT_DIR`/`REPO` 生成）。用于重建/重打包 11 个方言 runner 组件目录（拷贝 worker、vendor 闭包、许可证、模型引用清单并生成新 `manifest.json`），日志写 `<lab>/logs/build_components_staged.log`。通常不需要单独手动跑：`build_go.py` 默认已执行 11 个方言组件 relink（除非 `--skip-component-relink`）。补充：仓库原版 `build_components.py` L389–390 有硬编码 `qvenv = Path(r"W:\QoderCN\dialect-lab\venvs\qwen3\Lib\site-packages")` 用于拷 `licenses/qwen-tts-*` 许可证；实测 `init_lab.py` staged 后该行已被 `generic_replace` 替换为 `<lab_win>\venvs\qwen3\Lib\site-packages`（即**当前新 lab 自己的 qwen3 venv**），不存在跨 lab 偷读旧 venv 的问题。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--only` | `','.join(C.DIALECT_COMPONENT_IDS)` |  | 'comma-separated component IDs (default: all 11 dialect components)' |
| `--finalize-demucs` | `action='store_true'` |  | 'also run --finalize-demucs on the staged script' |
| `--src-root` | `''` |  | 'override --src-root passed to staged script (default <lab>/downloads/src)' |
| `--work` | `''` |  | 'override scratch build dir (default <lab>/component-build-work)' |

### 5.10 `build_go.py`

构建全部 Go 产物与 11 个方言 runner 组件并通过 `precheck()` 自检。流程：(1) 可选 `--apply-patchset`（会改 git tracked 文件，主分支已含全路线时不要传）；(2) 跑 Go 测试（均不带 `-race`，可 `--skip-tests` 跳过）：在 `src/model_center` 跑 `go test -count=1 ./internal/shim ./internal/runtimejobs ./internal/componentprotocol` 和 `go test -count=1 -timeout 10m ./internal/runtimeadapter -run "Dialect|Llama|Rewrite"`；在 `src/engine` 跑 `go test -count=1 ./internal/dialect/...`；(3) `go build -trimpath` 生成 4 个二进制：`<lab>/bin/apexgod-model-center.exe`、`<lab>/bin/apexgod-shim.exe`、`<lab>/bin/dialect-cli.exe`、`<lab>/post-asr/center-asr.exe`（先把包内 `post_asr/main.go.txt` 核对/覆盖到 `<lab>/post-asr/main.go`）；(4) 默认 relink 11 个方言组件（调 staged `build_components_staged.py --only <11 方言>`，日志 `<lab>/logs/build_go_components_relink.log`，timeout 7200，可 `--skip-component-relink` 跳过——但若未 relink，新编译/未同步的 `worker.py` sha 或 exe mtime 会导致后续 `precheck()` 失败）；(5) 默认运行 staged `precheck()`（`--skip-precheck-verify` 可跳过），非空则 exit `1`，否则打印 `BUILD GO OK` exit `0`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--repo` | `''` |  | 'repository root (default: auto-detect from lab_tools location or install_info)' |
| `--apply-patchset` | `action='store_true'` |  | 'opt-in: run patchset.py apply on --repo when ledger does NOT already contain all 10 dialect routes (modifies tracked files!)' |
| `--skip-component-relink` | `action='store_true'` |  | 'only build Go executables; do not rebuild dialect component exes/manifests' |
| `--skip-tests` | `action='store_true'` |  | 'skip CPU Go unit tests before building' |
| `--skip-precheck-verify` | `action='store_true'` |  | 'skip calling staged run_formal_suite.precheck() at the end' |

### 5.11 `prepare_inputs.py`

重建两个字节级确定的方言参考音并准备 4 段输入切片与 MG GT。参考音 `build_references` 强校验目标 sha256/bytes（不一致抛 `RuntimeError`），写 `references/reference_summary.json` 与 provenance JSON（`references/` 和 `references/provenance/` 各一份）。`--cache-dir` 形参在 `main` 中未使用（参考音缓存固定用 `<lab>/cache/ref_src`）。切片优先级：① `<lab>/inputs/<out_name>` 已存在且 sha 匹配 → 复用；② 显式 `--source-X`（CLI 非空时优先于 `--import-from-lab`，文件不存在抛 `RuntimeError`）→ ffmpeg `libx264 -preset veryfast -crf 20 -pix_fmt yuv420p -c:a aac -b:a 192k -movflags +faststart` 现切；③ `from_lab`（`--import-from-lab`）下 6 个固定目录搜 `out_name` 且 sha 匹配 → `link_or_copy(mode=args.link_mode)`；④ `install_info['sources'][ck]` 或 `clips_recipe.json` 的 `default_source` 现切。返回码：全齐 `PREPARE INPUTS OK` 返回 `0`；缺必需项（含 MG）打印 `PREPARE INPUTS INCOMPLETE` 返回 `2`；`--skip-clips` 时只准备参考音打印 `PREPARE INPUTS (refs only) OK` 返回 `0`。写 `<lab>/inputs/clip_inputs_actual.json`、`<lab>/inputs/mg_ground_truth.json`（同时写 `<lab>/benchmarks/mixed_gender_base_gt/mg_ground_truth.json`）。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--source-a` | `''` |  |  |
| `--source-b` | `''` |  |  |
| `--source-c` | `''` |  |  |
| `--source-mg` | `''` |  |  |
| `--import-from-lab` | `''` | nargs='?' |  |
| `--link-mode` | `'hardlink'` | choices=['hardlink', 'copy'] |  |
| `--cache-dir` | `''` |  |  |
| `--skip-clips` | `action='store_true'` |  | 'only rebuild reference WAVs; skip MP4 clips and MG ground truth' |
| `--skip-refs` | `action='store_true'` |  | 'skip reference WAV rebuild' |
| `--strict-clip-sha` | `action='store_true'` |  | 'require cut clips to match sealed sha256 (cross-x264-version cuts may legitimately differ)' |
| `--proxy` | `''` |  |  |
| `--no-proxy` | `action='store_true'` |  |  |

### 5.12 `prepare_clean_refs.py`

准备 8 条音色相似度参考干声 `<lab>/probe-sc/clean_refs/A1.wav..B5.wav` 与 `clean_refs.json`（8 项键 `id, clip, start_ms, end_ms, speaker, wav, target_text, orig_text`），并写 `<lab>/state/prepare_clean_refs_report.json`。来源优先级：目标已 sha/bytes 匹配（`existing_target`）→ `--from-lab` → `--import-from-lab` → **`C.SEALED_LAB`（代码 L62 无条件追加为只读兜底，即使没传 import 参数也会读封板 `probe-sc/clean_refs/`）** → 从 `formal_roots`（`--formal-dir` 逗号分隔项 + `<lab>/benchmarks/` 下 `formal`、`sc_all10_rich_v1`、`sc_all10_rich_v1_clipC`）的 `work/run-*/vocals.wav` 切。vocals 查找先找精确 `source_vocals_group` 组下 sha 匹配的文件；找不到再退同 clip 任意 `*_{clip}*` 组的 vocals（切出后不保证 sha 一致）。ffmpeg 参数 `-ss <start> -t <dur> -i <vocals> -ac 1 -ar 16000 -c:a pcm_s16le`。打印 `PREPARE CLEAN REFS OK: count=8 sha_exact=N/8`，正常完成**始终返回 `0`**（仅当某条 ref 完全无法获得才抛 `RuntimeError`），所以务必确认 `sha_exact=8/8`（若要求与封板完全同参考）。`--link-mode` 参数当前未使用（固定 copy）。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--import-from-lab` | `''` | nargs='?' |  |
| `--from-lab` | `''` |  | 'explicit source lab containing probe-sc/clean_refs/<wav_name>' |
| `--link-mode` | `'copy'` | choices=['hardlink', 'copy'] |  |
| `--formal-dir` | `''` |  | 'comma-separated benchmark dirs containing runs/<group>/work/run-*/vocals.wav for fallback rebuild' |

### 5.13 `run_benchmarks.py`

统一跑批入口（4 种 `--mode`）。默认先跑 staged `run_formal_suite.precheck()`，失败返回 `2`（`--skip-precheck` 只跳过外层这次检查，**不会传 `--skip-precheck` 给 suite 子进程**）。各模式 argv、返回码、日志文件见 §4.1 表格。超时设置：`smoke`/`suite`/`mg` 86400 秒，`formal-seq` 172800 秒，`check=False` 透传子进程 returncode。`routes_to_chunk_plan` 把 `--routes` 逗号列表按每 2 个一组生成 `r1,r2;r3,r4;...`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--mode` | `` | choices=['smoke', 'suite', 'formal-seq', 'mg']; 必填 |  |
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--out-dir` | `''` |  |  |
| `--routes` | `''` |  | 'comma-separated route keys (smoke/suite/mg); converted to --chunk-plan for suite' |
| `--clips-keys` | `''` |  | 'e.g. A,B or C' |
| `--passes` | `'cold,warm'` |  | 'for mg mode (cold,warm or cold)' |
| `--rewrite-variant` | `'rich'` |  |  |
| `--chunk-plan` | `''` |  |  |
| `--group-suffix` | `''` |  |  |
| `--source-mg` | `''` |  | 'MG clip mp4 path (defaults to <lab>/inputs/<MG out_name>)' |
| `--gt` | `''` |  |  |
| `--ba-dir` | `''` |  | 'formal-seq custom BA dir (sets DIALECT_BENCH_BA_DIR)' |
| `--c-dir` | `''` |  | 'formal-seq custom C dir (sets DIALECT_BENCH_C_DIR)' |
| `--run-effect` | `action='store_true'` |  | 'mg mode: run mg_effect_check after conversions' |
| `--allow-during-formal` | `action='store_true'` |  |  |
| `--skip-precheck` | `action='store_true'` |  |  |

### 5.14 `run_eval.py`

统一评测入口（5 种 `--stage`）。`formal-pipeline` 与 `formal-summary` 流程和退出码详见 §4.2；`mg-fixed-gt`/`mg-effect`/`mg-full-dub` 详见 §4.3。所有子进程 argv 均过 `C.assert_forward_argv`（`sys_py` 与 `cosy3_py` 已统一 `norm_fwd`），`cwd` 设为 `<lab>`，env 注入 `NO_PROXY=*`/`no_proxy=*` 与 `PYTHONIOENCODING=utf-8`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--stage` | `` | choices=['formal-pipeline', 'formal-summary', 'mg-fixed-gt', 'mg-effect', 'mg-full-dub']; 必填 |  |
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--ba-dir` | `''` |  | 'BA benchmark dir (default <lab>/benchmarks/sc_all10_rich_v1 or install custom)' |
| `--c-dir` | `''` |  | 'C benchmark dir (default <lab>/benchmarks/sc_all10_rich_v1_clipC)' |
| `--out-dir` | `''` |  | 'output directory (or MG formal dir for mg-* stages)' |
| `--formal` | `''` |  | 'explicit formal dir for mg-* stages (overrides --out-dir)' |
| `--gt` | `''` |  |  |
| `--skip-center-restart` | `action='store_true'` |  |  |
| `--reuse-asr` | `action='store_true'` |  |  |
| `--routes` | `''` |  | 'route filter for post_effect_check in formal-summary' |
| `--item-timeout` | `'300s'` |  |  |

### 5.15 `start_lab.py`

管理 `<lab>` 中心生命周期（内部调 `<lab>/scripts/lab_admin.py` 或直接 PowerShell 查进程）。`--cmd`：`restart`（默认）、`start`、`bind`、`status`、`stop`；`--also-bind` 仅在 `--cmd start` 时追加执行一次 `lab_admin.py bind`。行为细节：(a) `stop`：不调 `lab_admin.py`，直接用 PowerShell 列出 `ExecutablePath` 以 `<lab>` 绝对路径开头的进程，逐个 `taskkill /PID <pid> /T /F`，打印 `STOP LAB DONE: killed N processes under ...` 返回 `0`（只杀 `.exe` 位于 `<lab>` 内的进程）；(b) 端口归属预检（`stop` 以外的所有 cmd）：若 `<lab>` 端口已有监听 PID，其 `ExecutablePath` 不在 `<lab>` 目录内则直接抛 `RuntimeError` 拒绝启动/停止/重启它（防止误碰封板 19531 或正式端口中心）；(c) `restart`/`start` 要求 `<lab>/state/assets_manifest.json` 已存在，否则抛 `RuntimeError`；(d) 调 `sys_py -B <lab>/scripts/lab_admin.py <cmd>`（timeout 900），rc!=0 打印尾部日志提示（`logs/lab-center.err.log`）并返回该 rc；(e) `status`/`restart`/`start`/`bind` 查询 `/api/integration/runtime-capabilities`，核对 `bindings_14.json` 的 14 个场景（11 方言场景 + `dialect.rewrite` + `highlight.transcribe` + `timbre.separate`），写 `<lab>/state/start_verify.json`；`status` 查询异常返回 `1`；存在 unavailable 场景时，`restart`/`bind`/`start --also-bind` 返回 `1`，而 **`status` 查询成功但有场景不可用仍返回 `0`**，`start` 不带 `--also-bind` 不绑场景并打印提示返回 `0`。

| 参数 | 默认值 / 动作 | 可选值 / 必填 / 类型 | 说明（源码 help） |
|---|---|---|---|
| `--lab-root` | `'W:/QoderCN/dialect-repro'` |  |  |
| `--cmd` | `'restart'` | choices=['restart', 'start', 'bind', 'status', 'stop'] |  |
| `--also-bind` | `action='store_true'` |  | 'with --cmd start, run bind right after start (otherwise start does NOT bind scenes)' |

## 6. staged `<lab>/scripts/` 生成规则与脚本参考

`init_lab.py` 从两个来源生成 `<lab>/scripts/` 下共 **15 个** Python 脚本（全部 UTF-8、LF、正斜杠路径字面量）：

1. 包内 `lab_tools/lab_scripts/` 下 **12 个**锁定模板（`C.LAB_SCRIPT_NAMES`）：由 `lab_scripts_sha256.json` 锁定 sha256，`verify_bundle.py` 校验模板未被意外改动；
2. 仓库 `src/model_center/external/dialect/` 下 **3 个**源脚本的运行时改写副本（源文件本身不被修改）：
   - `run_benchmark.py` → `<lab>/scripts/run_benchmark.py`
   - `build_components.py` → `<lab>/scripts/build_components_staged.py`
   - `summarize_benchmark.py` → `<lab>/scripts/summarize_benchmark.py`

### 6.1 `init_lab.py` 的两步改写（`specific_patch` → `generic_replace`）

`specific_patch` 针对特定脚本的结构性补丁（正则或精确锚点替换，找不到锚点抛 `RuntimeError`，防止静默漏改）：

| staged 脚本 | `specific_patch` 关键注入 |
|---|---|
| `lab_admin.py` | 端口/路径与 `stop_lab_processes` 的 lab 范围限定；PowerShell 只杀当前 `<lab_win>` 内进程（`-ne $PID` 排除 PS 自身），避免误杀外层编排进程与无关进程 |
| `run_formal_suite.py` | `precheck()` 的 worker/二进制 mtime 检查路径适配到新 `<lab>` 与 `<repo>`；`--center` 等默认端口由后续 `generic_replace` 统一替换 |
| `run_formal_chunk.py` | `RUN_BENCH = Path("<lab_fwd>/scripts/run_benchmark.py")`（正则替换原指向仓库的 `RUN_BENCH`，确保调用 staged `run_benchmark.py` 而非仓库原版） |
| `run_formal_all_seq.py` | 注入 `import os`；`BA_DIR = Path(os.environ.get("DIALECT_BENCH_BA_DIR", str(BENCH_ROOT / "sc_all10_rich_v1")))`；`C_DIR = Path(os.environ.get("DIALECT_BENCH_C_DIR", str(BENCH_ROOT / "sc_all10_rich_v1_clipC")))` |
| `post_formal_pipeline.py` | 注入 `BA_DIR`（`DIALECT_BENCH_BA_DIR`）、`C_DIR`（`DIALECT_BENCH_C_DIR`）、`LOG_DIR`（`DIALECT_LOG_DIR`）、`eff_dir`（`DIALECT_EFFECT_DIR`）、`out_prefix`（`DIALECT_OUT_PREFIX`）的 `os.environ.get` 默认值表达式；在 `--out-prefix` 参数后追加传 `"--ba-dir", str(BA_DIR)...` 与 `"--c-dir", str(C_DIR)...` 给 `summarize_formal_all.py`。注意 `BENCH = LAB / "benchmarks"` 本身不被 env 覆盖，所以 `formal_60_audit.json` 固定写 `<lab>/benchmarks/` |
| `run_mixed_gender_eval.py` | `RUN_BENCH_PATH = Path("<lab_fwd>/scripts/run_benchmark.py")`（正则替换） |
| `run_benchmark.py` | `DEFAULT_CLIP_C_SRC = os.environ.get("DIALECT_SOURCE_C", <c_def>)`；注入 `CLIP_EXPECTED_SHA` 与 `resolve_clip`；`clip_a`/`clip_b`/`clip_c` 改调 `resolve_clip`（C 额外传 `cli_src=args.clip_c_src`） |
| `build_components_staged.py` | `SCRIPT_DIR = Path("<ed_fwd>")`（指向仓库 `external/dialect`，保证 worker/vendor 相对定位与账本口径一致）和 `REPO = Path("<repo_fwd>")` |

随后 15 个脚本统一经过 `generic_replace`，按固定顺序替换：

1. 先替换字符串字面量内的双反斜杠转义形式（如源码 `"W:\\QoderCN\\dialect-lab"`）为当前 lab/repo/ffmpeg 路径的双反斜杠形式；
2. 再替换单反斜杠原始字符串形式（如 `r"W:\QoderCN\dialect-lab"`）；
3. 替换正斜杠形式 `W:/QoderCN/dialect-lab` → `<lab_fwd>`、`W:/github.com/aura-bootstrap/apexgod` → `<repo_fwd>`、`C:/Users/User/AppData/Local/Programs/ApexgodUser/assets/runtime_bins/ffmpeg` → `<ff_fwd>`、`C:/Python314/python.exe` → `<system_python_fwd>`；
4. 最后把所有字符串字面量 `"19531"` 替换为 `str(port)`（本 lab 端口）。

写入后做 AST 检查：遍历每个 staged 脚本的 `ast.Constant` 字符串常量，长度 `< 300` 且包含 `W:\QoderCN\dialect-lab` / `W:/QoderCN/dialect-lab` / `w:\qodercn\dialect-lab` 的记入 `bad_residuals` 并抛 `RuntimeError`（确保没有残留的封板绝对路径）。

### 6.2 12 个模板脚本与 3 个派生脚本的职责和参数

下表参数直接从 `lab_tools/lab_scripts/*.py`（或仓库对应源脚本）的 AST 提取。模板源码中的 `W:/QoderCN/dialect-lab` 与 `19531` 是**默认值占位符**，staged 后已替换为本 `<lab>` 与 `<port>`。

#### `lab_admin.py`

实验中心管理（start/restart/bind/status/stop），通过中心 HTTP API 绑定 14 个场景，注入 `APEXGOD_ASSETS_MANIFEST` 等环境变量；建议通过 `start_lab.py` 调用以带端口归属保护。

#### `run_formal_suite.py`

按 `--chunk-plan` 逐 chunk 串行调用 `run_formal_chunk.py`，跑前可跑 `precheck()`；`DEFAULT_CHUNK_PLAN` 为 5 组路线；rc=0 全过 / 3 chunk 失败 / 4 内部 precheck 失败。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--out-dir` | `` | 必填 |  |
| `--clips-keys` | `'B,A'` |  |  |
| `--rewrite-variant` | `'rich'` |  |  |
| `--group-suffix` | `''` |  |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--max-attempts` | `2` | type=int |  |
| `--chunk-plan` | `DEFAULT_CHUNK_PLAN` |  |  |
| `--clip-c-start` | `'60.0'` |  |  |
| `--clip-c-duration` | `'24.0'` |  |  |
| `--skip-precheck` | `action='store_true'` |  |  |

#### `run_formal_chunk.py`

串行调 `RUN_BENCH`（staged `run_benchmark.py`）跑本 chunk 的路线子集，带 `--max-attempts` 重试，写 `chunk_status_*.json`（含 `done`、`ok_count`、`want_pairs_count`、`missing`）。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--out-dir` | `` | 必填 |  |
| `--routes` | `` | 必填 | 'comma-separated route keys for this chunk' |
| `--clips-keys` | `'B,A'` |  |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--rewrite-variant` | `'rich'` |  | 'empty string keeps default' |
| `--group-suffix` | `''` |  |  |
| `--max-attempts` | `2` | type=int |  |
| `--clip-c-start` | `'60.0'` |  |  |
| `--clip-c-duration` | `'24.0'` |  |  |

#### `run_formal_all_seq.py`

**无 argparse 参数（无 CLI flags）**，配置全来自 env（`DIALECT_BENCH_BA_DIR`、`DIALECT_BENCH_C_DIR` 及替换后的 `<lab>`/`--port`）。依次跑 BA 与 C 两个 suite，各最多 `max_suite_passes=3` 轮、每轮 `--max-attempts 3`，阶段间 `wait_gpu_quiet`，已 `suite_done` 阶段自动跳过。

（本脚本无 `add_argument` 参数。）

#### `post_formal_pipeline.py`

**无 argparse 参数（无 CLI flags）**，配置来自 env（`DIALECT_BENCH_*`、`DIALECT_LOG_DIR`、`DIALECT_EFFECT_DIR`、`DIALECT_OUT_PREFIX`）与 `init_lab.py` 注入的变量；顶层检查 `sys.argv` 反斜杠。审计 60 组、回填 C fixture、重启中心、warm/cold `post_effect_check`、汇总。

（本脚本无 `add_argument` 参数。）

#### `post_effect_check.py`

跑配音后效果指标：用 CAM++（`cosyvoice3/campplus.onnx`）算声纹余弦、ASR 重识别算 `asr_cer_vs_target` / `asr_cer_vs_orig`、F0 等，按 clean ref by id 匹配。用 `cosy3` venv python 运行（依赖 numpy/soundfile/librosa/onnxruntime/torch 等）。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--formal` | `str(FORMAL)` |  | 'comma-separated benchmark dirs containing benchmark_summary.json' |
| `--runs` | `''` |  | 'comma-separated exact run_name filter' |
| `--routes` | `''` |  | 'comma-separated route filter' |
| `--pass-filter` | `''` |  | 'cold or warm' |
| `--group-contains` | `''` |  |  |
| `--item-timeout` | `'120s'` |  |  |
| `--asr-timeout` | `1800` | type=int |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--out` | `''` |  | 'default <first_formal>/post_effect_check.json' |
| `--no-merge` | `action='store_true'` |  |  |
| `--no-asr` | `action='store_true'` |  |  |
| `--extra-clean-refs` | `''` |  | 'comma-separated extra clean_refs JSON files' |
| `--clean-ref-by-id` | `action='store_true'` |  | "group A_spk_* clean refs by cr['id'] (A1/A2/A3 per-role) instead of cr['speaker']" |

#### `summarize_formal_all.py`

汇总 BA/C 两批 `benchmark_summary.json` 与 warm/cold `post_effect_*.json` 为 `formal_all10_summary.json` 与 `.md`；容忍缺 run（只记录 `missing_runs`/`present_count`）。顶层检查 `sys.argv` 无反斜杠。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--ba-dir` | `'W:/QoderCN/dialect-lab/benchmarks/sc_all10_rich_v1'` |  |  |
| `--c-dir` | `'W:/QoderCN/dialect-lab/benchmarks/sc_all10_rich_v1_clipC'` |  |  |
| `--effect-warm` | `''` |  | 'post_effect_check JSON path with pass=warm items' |
| `--effect-cold` | `''` |  | 'post_effect_check JSON path with pass=cold items' |
| `--out-prefix` | `'W:/QoderCN/dialect-lab/benchmarks/formal_all10_summary'` |  |  |

#### `run_mixed_gender_eval.py`

MG 男女混合对白评测驱动：直接调 staged `run_benchmark.py`（`RUN_BENCH_PATH`）跑 MG 单条视频的多路线多 pass；默认检测到有正式跑批在跑时拒绝并发（除非 `--allow-during-formal`）；`--run-effect` 用 `COSY3_PY` 跑 `<lab>/scripts/mg_effect_check.py`。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--input` | `''` |  |  |
| `--out-dir` | `'W:/QoderCN/dialect-lab/benchmarks/mixed_gender_base'` |  |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--routes` | `','.join(ALL_SC_ROUTES)` |  |  |
| `--passes` | `'cold,warm'` |  | 'cold,warm or cold' |
| `--group-suffix` | `''` |  |  |
| `--rewrite-variant` | `'rich'` |  | "'rich' or empty string for default" |
| `--dialect` | `'sichuan'` |  |  |
| `--run-effect` | `action='store_true'` |  | 'run mg_effect_check.py serially after conversions' |
| `--gt` | `''` |  | 'ground-truth JSON passed to mg_effect_check.py' |
| `--allow-during-formal` | `action='store_true'` |  | 'debug only; never use for real runs' |

#### `mg_effect_check.py`

MG 分段口径效果指标脚本（用 `cosy3` venv python 运行），写 `mg_effect_summary.json`。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--formal` | `` | 必填 |  |
| `--gt` | `''` |  | 'ground truth JSON; defaults to <formal>/mg_ground_truth.json' |
| `--pass-filter` | `''` |  |  |
| `--runs` | `''` |  |  |
| `--routes` | `''` |  |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--out` | `''` |  |  |
| `--item-timeout` | `'300s'` |  |  |
| `--asr-timeout` | `1800` | type=int |  |
| `--skip-asr` | `action='store_true'` |  | 'skip center-asr subprocess and read existing asr_out.json (offline testing only)' |

#### `mg_fixed_gt_eval.py`

MG **固定人工 GT 10 句口径**评测脚本（用 `cosy3` venv python 运行），写 `mg_fixed_gt_summary.json` 与 `MG_FIXED_GT_REPORT.md`。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--formal` | `` | 必填 |  |
| `--gt` | `''` |  |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--out` | `''` |  |  |
| `--reuse-asr` | `action='store_true'` |  |  |

#### `mg_full_dub_asr.py`

MG **整片重识别 ASR** 脚本（用 `cosy3` venv python 运行），写 `mg_full_dub_asr.json`。

#### `rebuild_center_shim.py`

辅助脚本：在组件锁/二进制刷新后重扫重绑 llama shim 相关状态（P1 提速实验链路使用；正式 60 组复现流程默认不调用）。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--skip-tests` | `action='store_true'` |  |  |
| `--full-tests` | `action='store_true'` |  | 'also run full runtimeadapter and integration packages' |
| `--no-restart-center` | `action='store_true'` |  | 'only stop+rebuild binaries, do not start/bind center' |

#### 派生脚本 `run_benchmark.py`（来自仓库 `external/dialect/run_benchmark.py`）

在仓库源参数（下表）基础上，staged 版新增 `resolve_clip` 与 `DIALECT_SOURCE_*` 环境变量规则（见 §3.3），其余 flags 不变。

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--out-dir` | `str(LAB / 'benchmarks' / 'formal')` |  |  |
| `--center` | `'http://127.0.0.1:19531'` |  |  |
| `--only-group` | `''` |  | 'optional comma filter of group names' |
| `--profile` | `'default'` | choices=['default', 'sichuan-sc'] | 'matrix profile: default=all dialects; sichuan-sc=Sichuan baselines + Sichuan timbre-preserving routes on A and B' |
| `--routes` | `''` |  | 'optional comma filter of route keys (e.g. ming3,scclone)' |
| `--skip-completed` | `action='store_true'` |  | 'skip groups whose cold (and warm when mode=both) already have rc==0 in summary' |
| `--group-suffix` | `''` |  | 'suffix appended to group names (for A/B rounds without overwriting baseline)' |
| `--clips-keys` | `''` |  | 'comma subset of A,B,C; default for sichuan-sc is B,A' |
| `--clip-c-src` | `DEFAULT_CLIP_C_SRC` |  |  |
| `--clip-c-start` | `60.0` | type=float |  |
| `--clip-c-duration` | `24.0` | type=float |  |

#### 派生脚本 `build_components_staged.py`（派生自仓库 `external/dialect/build_components.py`，`SCRIPT_DIR` 指向 `<repo>/src/model_center/external/dialect`，`REPO` 指向 `<repo>`）

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--out-components` | `` | 必填 | 'component root directory (e.g. W:/QoderCN/dialect-lab/components)' |
| `--src-root` | `'W:\\QoderCN\\dialect-lab\\downloads\\src'` |  | 'extracted upstream source root for vendor closures' |
| `--work` | `'W:\\QoderCN\\dialect-lab\\component-build-work'` |  | 'scratch build directory' |
| `--finalize-demucs` | `action='store_true'` |  | 'also finalize manifest/startup-report for existing demucs-runner dir' |
| `--only` | `''` |  | 'comma-separated component IDs to build (default: all three dialect components)' |

#### 派生脚本 `summarize_benchmark.py`（派生自仓库 `external/dialect/summarize_benchmark.py`，路径与端口已替换）

| 参数 | 模板/仓库默认 | 约束 | help |
|---|---|---|---|
| `--summary` | `` | 必填 |  |
| `--out` | `` | 必填 |  |
| `--post-check` | `''` |  |  |
| `--metrics-out` | `''` |  |  |

## 7. 随包数据、锁文件、内置模型与结果快照清单

### 7.1 `data/` 目录 JSON 锁与元数据

| 文件 | 顶层结构 / 键数 | 用途 |
|---|---|---|
| `adapter_specs_exact.json` | dict，11 个顶层键 | 11 个音频方言场景的 Go `DialectSceneAdapter` 完整规格快照（`componentID/engine/entryName/protocol/expectedFiles/stageLayout/extraDirs/stageRename/interpreterModel/primaryDir`） |
| `bindings_14.json` | dict，14 个顶层键 | 14 个显式绑定场景 → `{component_id, version, protocol, device, model_ids, file_count}`，`start_lab.py` 与 `lab_admin.py` 核对使用 |
| `clean_refs_meta.json` | list，8 项 | 8 条参考干声元数据（`id/clip/start_ms/end_ms/speaker/wav_name/source_vocals_group/target_text/orig_text/bytes/sha256` 等） |
| `clips_recipe.json` | dict，2 个顶层键 | A/B/C/MG 4 段切片配方：`start_sec/duration_sec/out_name/expected_sha256/default_source` |
| `cues_fixture.json` | dict，6 个顶层键 | A/B/C 三段 cue 文本夹具与 `*_baseline_rich_text`（P1 提速实验基准用；`init_lab.py` 复制到 `<lab>/llm_speedup_prep/`） |
| `freeze_venv_pkgs.json` | dict，3 个顶层键 | demucs PyInstaller 专用 `freeze-venv` 的依赖锁（`torch_ver/cuda/pkgs`） |
| `lab_scripts_sha256.json` | dict，12 个顶层键 | 12 个 `lab_scripts/*.py` 模板的 sha256（只锁 `lab_scripts/`） |
| `mg_ground_truth.json` | dict，12 个顶层键 | MG 第 49 集温泉片段人工标注 10 句 GT（`segments_gt`：`s/e/gender/text_hint/abs_s/abs_e`） |
| `native_sources.json` | dict，1 个顶层键 | 6 个 native 构建源文件（URL/bytes/sha256/是否 bundled） |
| `py_runtime_to_venv.json` | dict，11 个顶层键 | 11 个 `py-runtime-*` model_id 到 7 个物理 venv 目录名的映射 |
| `ref_recipe.json` | dict，5 个顶层键 | 4 个参考源 wav 的来源 URL/bytes/sha256 与 `sichuan_ref`/`cantonese_ref` 重建配方（顺序、采样率 44100、静音间隔、目标 sha256/bytes） |
| `vendor_sources_lock.json` | dict，4 个顶层键 | 10 个 vendor 源锁定（commit/zip URL/逐文件相对路径+sha256/许可证/本地补丁） |
| `venvs_lock.json` | dict，7 个顶层键 | 7 个推理 venv 的完整 pip 包版本锁（含 `pyvenv_cfg`、`torch_version`、`torchaudio_version`、`cu_tag`） |
| `weight_manifest_110.json` | dict，12 个顶层键 | 99 个非 runtime 文件期望 `{sha256, bytes, model_id, role}` + `rel_to_model_id` + `bundled_*` 清单 + 11 `py_runtime_ids` |
| `weights_urls.json` | dict，90 个顶层键 | 90 个 URL 下载权重文件，键为 `dst_rel` 相对路径，值为 `{dst_rel, url, size, sha256, verify}` |

由上述锁文件可确定的精确规模（均由生成脚本读取核对）：

- 权重清单：非运行时文件 **99** 个（URL 下载 **90** 个 + bundled **9** 个），其中 `bundled_file_sources` 强制包内复制的文件 **10** 个；`py-runtime-*` **11** 个；`assets_manifest.json` 总条目 **110** 条。
- 11 个 `py-runtime-*` 与 7 个物理 venv 对应关系（由 `py_runtime_to_venv.json` 反向分组）：`qwen3` ← `py-runtime-qwen3`、`py-runtime-sccosy-src`、`py-runtime-scseed-src`；`cosy3` ← `py-runtime-cosy3`、`py-runtime-sccosy-vc`；`s2s` ← `py-runtime-s2s`、`py-runtime-scseed-vc`；`ming3` ← `py-runtime-ming3`；`soulx` ← `py-runtime-soulx`；`vevo2` ← `py-runtime-vevo2`；`voxcpm` ← `py-runtime-voxcpm`。物理 venv 目录位于 `<lab>/venvs/<name>`，由 `runtime.json` 指向解释器，**不在** `<lab>/assets/models/py-runtime-*` 下建 venv 拷贝（`py-runtime-*` 目录里只有 `runtime.json`）。
- 4 个参考源 wav 与目标参考音：

| 源 wav | 数据集 / 许可 | bytes | sha256（前 16 位） |
|---|---|---|---|
| `sichuan_clip_00.wav` | MagicHub/magicdata-dialect-sichuanese-tts-lite（MagicData dialect Sichuanese TTS Lite non-commercial research use (MagicHub dataset card)） | 1226966 | `100dac834e04b620` |
| `cantonese_clip_11.wav` | ziyou-li/cantonese_daily（cc-by-nc-nd-4.0 (ziyou-li/cantonese_daily HF card)） | 179884 | `8a6dfa3c48e551ea` |
| `cantonese_clip_08.wav` | ziyou-li/cantonese_daily（cc-by-nc-nd-4.0 (ziyou-li/cantonese_daily HF card)） | 157804 | `c5451dbb67875ba9` |
| `cantonese_clip_03.wav` | ziyou-li/cantonese_daily（cc-by-nc-nd-4.0 (ziyou-li/cantonese_daily HF card)） | 135724 | `1b95859f11939db7` |

| 目标参考音 | 采样率 | 拼接顺序 | 静音间隔(s) | 时长(s) | bytes | sha256 |
|---|---|---|---|---|---|---|
| `sichuan_ref.wav` | 44100 | `['sichuan_clip_00.wav']` | 0.0 | 12.719 | 1121842 | `253968262aa6d5de6e05d50326aff4043708afff071dfa369c12b37c8ef2a2e3` |
| `cantonese_ref.wav` | 44100 | `['cantonese_clip_11.wav', 'cantonese_clip_08.wav', 'cantonese_clip_03.wav']` | 0.25 | 15.29 | 1348622 | `58e3210f69ddc1c5910de911dc16295ced43a491a3fc5054e49c9cb177851da6` |

| clip key | start(s) | duration(s) | out_name | 期望 bytes | expected_sha256（前 16 位） |
|---|---|---|---|---|---|
| `A` | 0.0 | 10.03 | `clipA_rebirth_highlight.mp4` | 5749023 | `08d2658c92ed69a7` |
| `B` | 0.0 | 24.0 | `clipB_butcher_24s.mp4` | 6721151 | `8865bc2cc6fe9916` |
| `C` | 60.0 | 24.0 | `clipC_holdout_60s_24s.mp4` | 28679331 | `2c832e27bfb7a3f6` |
| `MG` | 39.2 | 17.65 | `clipMG_ep49_hotspring_39.2s_17.65s.mp4` | 7948230 | `367a0dcdf6e30fbc` |

### 7.2 其它随包资产

- `assets/demucs/`：`htdemucs.yaml` 与 `htdemucs_ft.yaml`（Demucs 模型配置文件，构建 `demucs-runner` 时使用，避开运行时联网拉配置）。
- `bundled_models/seed-vc-v2/`：`vc_wrapper.yaml`（来自 `Plachta/Seed-VC` 上游配置，GPL-3.0，随附 `NOTICE.txt` 声明来源与许可证）——因为 HF 上该文件的裸 URL 返回 404，所以随包附带以保证可复现。`bundled_models/vevo2-sc-style/`：`refs.json` + `sc_ref_00.wav`..`sc_ref_07.wav`（Qwen3-TTS 合成的川话风格参考，`Apache-2.0`，是**唯一**随 git 入库的音频，其余音频一律不入 git）。
- `native_deps/`：`json.hpp`（nlohmann/json v3.12.0 单头文件，MIT）与 `json-LICENSE.MIT`，离线编译 native 时直接复制，避免网络拉取失败。
- `post_asr/main.go.txt`：仓库内规避 `.go` 后缀门禁的纯文本 Go 源码（用于构建 `center-asr.exe` 后处理 ASR 辅助二进制），`verify_bundle.py` 校验其 sha256 固定值。
- `results_snapshot/`（只读历史快照，16 个文件）：含正式 60 组 `sc_all10_rich_v1` 与 `sc_all10_rich_v1_clipC` 的 `benchmark_summary.json`、`formal_all10_summary.json/.md`、`formal_60_audit.json`、`formal_text_stats.json`、`machine_peak_vram_cold_warm.json`、`mixed_gender_base/` 下 MG 汇总/报告、`pre_fix_baseline/` 与 `SNAPSHOT_NOTE.md`。其中出现的 `W:/QoderCN/dialect-lab` 等绝对路径均为**封板历史记录字符串**，不要当作新环境的活路径。工具包**不会自动用快照冒充新跑结果**——快照仅供离线查阅基线指标与技术指南生成数据表用。

## 8. `--import-from-lab` / `--link-mode` / `--cache-dir` / 代理支持矩阵

| 脚本 | `--import-from-lab` | `--link-mode` | `--cache-dir` | 导入 / 缓存行为与限制 |
|---|---|---|---|---|
| `init_lab.py` | 支持（`nargs="?"`，只写旗标时 const=封板路径） | 支持 `hardlink\|copy`（记配置） | 不支持 | **只记路径字符串到 `install_info.json`，不导任何资产** |
| `fetch_weights.py` | 支持（`nargs="?"`） | 支持（默认 `hardlink`；`.json` 强制 copy） | 支持（`<sha16>_<name>`） | 导入源 `<from_lab>/assets/models/<rel>`（须在 from_lab 内且 sha 匹配）；导 99 项不含 `runtime.json`；离线 `--offline-check` 不查 import 源只查本地 dst/cache/bundled |
| `fetch_vendor_sources.py` | 支持（`nargs="?"`） | 支持（默认 `hardlink`；`.json` 强制 copy） | 支持（存下载 zip/wheel） | 源 vendor 树须**整树 sha 校验全部通过**才逐文件 link/copy；`amphion` 从源导入后同样确保本地补丁形态一致（受 `_check_tree` 约束） |
| `import_from_lab.py` | 用 `--from-lab`（默认封板路径） | 支持（`hardlink\|copy`） | 不支持 | 按 `--what` 批量导入；`import_components` 导 14 组件目录（含 11 方言组件，导入后需重跑 `build_go.py`/`build_components.py` 才能过 `precheck`） |
| `build_native.py` | 支持（`nargs="?"`） | 不适用（固定 `shutil.copytree` 复制） | 参数未使用（`place_native_inputs` 不读它） | 只导 3 个组件 `whisper-batch/llama-runtime/demucs-runner`；已存在须 `--overwrite`；导完 `return 0` 不写 `native-artifacts`、不刷 manifest |
| `prepare_inputs.py` | 支持（`nargs="?"`） | 支持（默认 `hardlink`；参考源 wav 固定 copy） | 接受但 `main` 未使用 | 导入 A/B/C/MG 预切 MP4（6 个固定目录 sha 匹配才导）+ 参考源 wav（`references/` 或 `cache/ref_src/`），参考音目标 wav 始终本地重采样拼接 |
| `prepare_clean_refs.py` | 支持（`nargs="?"`） | 接受但代码忽略（固定 copy） | 不支持 | 另支持 `--from-lab`；未传 import 也会无条件只读兜底查 `C.SEALED_LAB/probe-sc/clean_refs` |
| `setup_venvs.py` | **不支持** | 不支持 | 不支持（走 uv/pip 自身缓存） | venv 含绝对路径与 `pyvenv.cfg`，不可跨目录硬链接导入 |
| `build_go.py` / `build_components.py` / `run_benchmarks.py` / `run_eval.py` / `start_lab.py` / `verify_bundle.py` | 不支持 | 不支持 | 不支持 | 均操作当前 `<lab>` 与当前 `<repo>` |

**`nargs="?"` 陷阱提醒**：多个脚本的 `--import-from-lab` 定义为 `nargs="?"`（不带值时 const = 封板路径 `W:/QoderCN/dialect-lab`，显式默认值 `default=""` 表示不导入）。在 Bash 里写 `--import-from-lab` 时，**后面紧跟的下一个 `--flag` 不会被吃掉**（argparse 对 `nargs="?"` 遇到选项前缀会安全用 const）；但若不小心把位置参数或文件名紧跟在它后面，会被当作导入源路径。建议始终显式写 `--import-from-lab W:/QoderCN/dialect-lab`。

**代理策略汇总**：

- `fetch_weights.py`：`--proxy` 未传时用 `C.DEFAULT_PROXY`（`http://127.0.0.1:7897`）优先、失败回退直连；`--no-proxy` 只直连。
- `fetch_vendor_sources.py`：`github_zip` / `amphion` 下载 zip 时用 `args.proxy or DEFAULT_PROXY` 代理优先（`--no-proxy` 直连）；`whisper_pkg_alias` 补抽 base zip 时直连优先。`fetch_vendor_sources.py` 无 `--cache-dir` 代理特殊逻辑，下载缓存存于 `<lab>` 内临时目录。
- `setup_venvs.py`：`uv pip install` **首次直连优先**（`proxy=args.proxy or None`），失败且未 `--no-proxy` 时回退代理 `args.proxy or DEFAULT_PROXY`。
- `build_native.py`：4 个 native tar.gz 下载 `proxy=args.proxy or None` **直连优先**、失败回退代理。
- `prepare_inputs.py` 参考源 wav：查找 HF `/assets/` 签名 URL 与下载时 `proxy or C.DEFAULT_PROXY`（`--no-proxy` 只直连）。
- 本地中心与跑批子进程：`C.base_env()` 设 `NO_PROXY=127.0.0.1,localhost`；`run_benchmarks.py`/`run_eval.py` 把 `NO_PROXY`/`no_proxy` 改为 `*`，避免本地 HTTP 请求被代理截走。

## 9. 常见故障与排查速查表

| 现象 / 报错 | 根因 | 处置 |
|---|---|---|
| `RuntimeError: ... contains backslash` / `assert_forward_argv` 抛错 / staged 脚本 `SystemExit`（argv 含 `\`） | 外层 argv 或脚本路径含反斜杠 | 所有路径参数与 `python -I -B` 后的脚本路径一律写 `W:/...` 正斜杠；检查 `sys.argv[0]` |
| 外层 Python 在跑 `lab_admin` 时被莫名杀掉、终端会话中断 | 外层命令行里含 `<lab_win>`（反斜杠 `<lab>` 路径）且进程名匹配 `python`，被 `stop_lab_processes` 的 CommandLine 匹配命中 | 外层一律用正斜杠路径调用，绝不在命令行里出现 `W:\QoderCN\...` 反斜杠形式 |
| `start_lab.py` 报 `port ... is ALREADY owned by PID ... NOT inside <lab>` | 目标端口被其它实验室（如封板 19531）或正式中心占用 | 用 `netstat -ano` 查对应端口的监听 PID；不要强杀别人的进程，改用 `init_lab.py --lab-root $LAB --port <新空闲端口> --force ...`（带全 `install_info` 参数） |
| `verify_bundle.py` 报 `.wav` 不在允许目录或 `bin`/`__pycache__` 禁用 | 手工往 `lab_tools/` 拷入了测试文件或忘了 `-B` 运行产生了 `__pycache__` | 删除多余文件与 `__pycache__`，所有脚本始终用 `python -I -B` |
| `precheck()` 失败：`worker.py` sha 不匹配 | 组件目录里的 `worker.py` 与当前 repo `external/dialect/<route>/worker.py` sha 不一致（例如导入了封板组件但未 relink，或改了 worker 源码） | 运行 `build_go.py --lab-root $LAB`（默认含 11 方言组件 relink），或 `build_components.py --lab-root $LAB` |
| `precheck()` 失败：`<cid>.exe` 或 `dialect-cli.exe` / `apexgod-model-center.exe` mtime 过旧 | Go 源码比 `<lab>` 里的 exe 新（改过 Go 代码或切了分支） | 重跑 `build_go.py --lab-root $LAB`（重编 Go exe 并刷新组件二进制） |
| `build_native.py --import-from-lab` 报目录已存在 / FileExistsError | 目标组件目录已存在且未传 `--overwrite` | 确认后加 `--overwrite`；或走 `build_go.py` 正常重建（native 组件不会被 `build_go` 覆盖） |
| `build_native.py` 从零编译 `whisper` 时报缺 `vulkan-loader/build-evidence.json` | `vl`（Vulkan-Loader）步骤尚未完成 | 先 `build_native.py --lab-root $LAB --only vl` 或默认全量 `--only vl,whisper,llama,demucs`（顺序内部固定 vl 在前） |
| `build_native.py --llama-profile baseline` 直接 raise | 本工具包仅实现并验证了 `avx2` 构建配置 | 保持默认 `--llama-profile avx2` |
| `setup_venvs.py --only ...` 后 `assets_manifest.json` 条目少于 110 | `--only` 强制跳过 `freeze-venv` 且末尾允许部分清单（`allow_missing_weights=True`） | 跑完全部 7 venv + `fetch_weights.py` 后，**不带 `--only`** 运行 `setup_venvs.py`（或加 `--make-manifest-only` 只重算 runtime.json 与 manifest） |
| `setup_venvs.py --only freeze-venv` 报错 | `--only` 只接受 7 个推理 venv 名 | 不带 `--only` 跑全量（`freeze-venv` 默认会一起建，除非 `--skip-freeze-venv`） |
| `fetch_weights.py` 单文件重试后仍失败、返回 `1` | 网络/代理不通或 HF 裸链接 403（如私有/重定向 asset URL） | 看 `state/fetch_weights_report.json` 的 `failures`；确认 `127.0.0.1:7897` 代理可用（或换 `--proxy`），有封板环境时用 `--import-from-lab` 离线导入 |
| `prepare_inputs.py` 返回 `2` 打印 `PREPARE INPUTS INCOMPLETE` | 某个切片（含 MG）既没有 sha 匹配缓存也没有可用 `--source-*` / `install_info` 源 | 提供存在的 `--source-a/b/c/mg` 原片或 `--import-from-lab` 源 lab；若源是从不同机器现切、x264 版本不同导致 sha 不同，检查是否误传了 `--strict-clip-sha` |
| `prepare_clean_refs.py` 返回 0 但 `sha_exact` 小于 8 | 本地 formal vocals 与封板不是同一批 Demucs 分离结果（GPU Demucs 非逐位确定），或走了同 clip 其它 run 兜底切 | 若要 sha 精确一致，用 `--import-from-lab` 或 `--from-lab` 直接从封板 `probe-sc/clean_refs` 导入；若接受新 vocals 参考，可直接用于后续 `post_effect_check`，但声纹余弦参照物与封板略有差异 |
| `run_benchmarks.py` 立即返回 `2` 打印 `PRECHECK FAILED` | 未过 `run_formal_suite.precheck()` | 按打印的每条错误处理（通常是没跑 `build_go.py` 或之后改了 Go/worker 源码）；`--skip-precheck` 只跳外层检查，suite 内部仍查 |
| `run_benchmarks.py --mode smoke/suite` 里 `suite` rc=4 | suite 子进程内部 `precheck()` 失败 | 同上，重跑 `build_go.py` |
| 自定义源视频已传给 `prepare_inputs.py --source-a`，但跑批仍用封板切片或报 A 缺失 | staged `resolve_clip` 不读 `install_info.json`；且 `run_benchmark.py` L184–191 无条件先解析 A/B | 跑批 shell 里 `export DIALECT_SOURCE_A=... DIALECT_SOURCE_B=... DIALECT_SOURCE_C=...`（MG 用 `--source-mg`），并保证 A/B/C 都能解析 |
| `run_eval.py --stage formal-pipeline` 返回 `3` | 全机器有其它 python 进程命令行匹配 `run_formal_all_seq/run_formal_suite/run_formal_chunk/run_benchmark.py` | 等其它实验（哪怕不是本 lab 的）跑完再执行，不要误杀无关进程 |
| `run_eval.py --stage formal-pipeline` 返回 `2` | 60 组审计有 missing（缺 run、`rc!=0`、缺 `report` 或缺 `dubbed_vocals.wav`/`vocals.wav`） | 查看 `<lab>/benchmarks/formal_60_audit.json` 的 missing 清单；补跑失败 chunk 或直接用 `run_eval.py --stage formal-summary` 容忍缺 run 汇总现有结果 |
| `run_eval.py` 的 `mg-*` stage 返回 `2` | 目标 MG 目录下没有 `benchmark_summary.json` | 检查 `--formal`/`--out-dir` 是否指向 MG 实际输出目录（默认 `<lab>/benchmarks/mixed_gender_repro`，不是 `mixed_gender_base`） |
| `run_benchmarks.py --mode mg` 返回 `0` 但部分路线没出片 | MG 脚本单 run 失败不会令进程非零退出 | 查 `MG_RUNS_DONE ok_records=` 数值与 `benchmark_summary.json` 内各 run 的 `rc` 及 `runs/<run_name>/cli.log` |
| 控制台长时间没有子进程输出 | `run_benchmarks`/`run_eval` 用 `capture_output=True` 跑子进程，跑完才回传 stdout | 用 `tail -f` 看 `<out_dir>` 下实时日志（`suite_*.log`、`chunk_*.log`、`*_outer.log`、`runs/*/cli.log`）与 `*_status_*.json` |
| 中文文件出现乱码 / `\ufffd` | 用 Bash `>` 重定向 cp936 stdout 写文件，或 `-X utf8` 与 locale 混用 | 去掉 `>` 重定向与 `-X utf8`，始终 `python -I -B`；文件读写由脚本内部 `encoding="utf-8"` 完成 |

## 10. 离线自检、worktree 隔离验证与相关文档

- **日常自检**：每次修改 `lab_tools/` 后执行 `python -I -B $LT/verify_bundle.py`；第四批技术指南落盘后执行 `python -I -B $LT/verify_bundle.py --require-guide`。
- **裁剪脚本验证（严禁主工作树直接跑）**：`remove_dialect_routes.py` 与 `verify_dialect_removal.py` 会改动 git tracked 文件并在磁盘删除/验证目录。验证流程：
  1. `git worktree add <W:/QoderCN/临时目录> HEAD`（或基于当前分支临时 commit 建 worktree）；
  2. 只在 worktree 内运行 `verify_dialect_removal.py` / `patchset.py remove`；
  3. 验证完执行 `git worktree remove --force <临时目录>` 与 `git worktree prune`，并用 `git worktree list` 确认无残留。
- **全删特别警告**：全路线删除（`patchset.py remove` 触发 `remove_core=True`）会删除 `src/model_center/docs/dialect/` 整个目录（**包含本技术指南**）并清空 `src/model_center/external/dialect/`（**包含 `lab_tools/`、`patchset.py`、`build_components.py` 与全部 worker 源码**，仅保留审计账本 JSON）。如果拍板后仍需保留本指南或工具包，**必须先把它们复制到仓库外备份**。详见技术指南 §13。
- **相关文档**：
  - 十方案完整技术规格与实测数据手册：`src/model_center/docs/dialect/TEN_SCHEMES_TECHNICAL_GUIDE.md`（本工具包配套主文档，§1–§14）；
  - 第三方模型/代码/数据集许可证与归属：`ATTRIBUTION_AND_LICENSES.md`（同目录）；
  - 既有实验台账（只读参考）：`src/model_center/docs/dialect/MODELS_LEDGER.md`；
  - 60 组机制与缺陷深度分析：`src/model_center/docs/dialect/SICHUAN_TIMBRE_DEEP_DIVE.md`（尤其 §11）。
