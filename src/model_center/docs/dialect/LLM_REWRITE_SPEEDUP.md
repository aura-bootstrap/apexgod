# 川话 `dialect.rewrite` LLM 改写提速（115–200s → 几十秒）

> 分支：`feature/dialect-conversion`（未合 `r4`，未发布，未改线上）。
> 本文只覆盖 `dialect.rewrite` 川话改写提速，不改变 `TEN_SCHEMES_TECHNICAL_GUIDE.md` 记录的十方案选型基线。

## 1. 实测根因

测试环境：CPU 版 llama 组件 `llama-runtime`（`b12182-apexgod2-cpu-avx2`，内嵌 `internal/llama-server.exe`）+ `qwen2.5-7b-instruct-q4_k_m` 两片 GGUF，宿主 Intel Core i9-14900T（8P+16E，共 24 物理核）。

`dialect.rewrite` 的真实执行链：模型中心 `runtimeadapter.dialectRewrite` → 拉起 `<center目录>/apexgod-shim.exe`（Go `internal/shim/llama.go`）→ `shim` 启动 `llama-runtime/internal/llama-server.exe` → `shim` 的 `/v1/chat/completions` 代理转发。慢在四个叠加因素：

1. **CPU 二进制忽略 `--n-gpu-layers 999` 并以 4 线程运行**
   - `startLlama` 首次固定调 `launchLlama(req, 999)`。CPU 版 `llama-server` stderr 明确输出 `warning: no usable GPU found, --gpu-layers option will be ignored` 与 `compiled without GPU support`，但仍正常健康启动。
   - 因为它“启动成功”，原有 `!errors.Is(err, errLlamaPort)` 回退分支不会触发，进程一直带着 GPU 预算的 `llamaThreads(true) == 4` 线程跑（实测 `llama-server` 日志 `n_threads = 4`）。
2. **重型 GBNF + `plan` 字段导致输出 token 膨胀且解码慢**
   - 旧 `rich` 提示词要求每条先输出 `plan` 再输出 `text`，旧 GBNF 同时约束 `plan`（`char{2,120}`）和 `text`（`char{1,2048}`）。
   - 7 句 B 组每次生成 **389–396 token**，CPU 4 线程解码仅 **6.14 tok/s**，单解码就 60.3s；16 线程 + 固定槽位后解码也只有 **~7.1 tok/s**、生成 389 token 仍需 ~54s。
3. **LRU 槽位选择导致全量重算 prefill**
   - 默认 `id_slot=None` 由 llama-server LRU 挑槽；冷 B prefill 约 2000+ token，4 线程下 82.5s（25 tok/s），跨切片切回也频繁冷 prefill。
4. **直接换简单 GBNF / JSON object 的三个坑（Stage 1 实测踩出）**
   - 去掉 `char{2,120}` 下限后，模型爱写 `"plan":"无"`（长度 1），被 `plan` 最少 2 字的解码校验拒绝，整批 `decode_ok=False`。
   - `id` 用自由 `string` 后，短句批（A 组 3 句）里模型把 `"seg-0003"` 简写成 `"0003"`，`id` 不匹配导致整批失败（该臂离线 28 次中踩中 3 次）。
   - `space ::= [ \t\n\r]*` 允许模型输出带缩进换行的 JSON（实测 **190 个空白字符 ≈ 75 个输出 token**），白烧 30% 解码预算。

## 2. 最终落地方案

### 2.1 代码改动位置

| 文件 | 改动方式 | 内容 |
|---|---|---|
| `src/model_center/external/dialect/patchset.py` | `HOOKS.extend([...7 个字面量 core hook...])`（自包含，无外部 import） | 作用于 `src/model_center/internal/shim/llama.go` |
| `src/model_center/external/dialect/dialect_experiment_ledger.json` | `patchset.py apply` 自动登记 | 仅 `core.hooks` 增加上述 7 条，其余键零变化 |
| `src/model_center/internal/shim/llama.go` | 由 `patchset.py apply` 写入（带 `dialect-hook:` 标记，可逆） | 见下方 7 个 hook |
| `src/model_center/internal/runtimeadapter/dialect_rewrite_qwen3tts.go` | 直接编辑（`qwen3tts` 路线新文件） | 仅改 `rich` 变体；非 rich 提示词/文法/严格解码完全不动 |

### 2.2 `shim/llama.go` 的 7 个 core hook（`route: "core"`，随裁剪完整回收）

1. `dialect-llama-cpu-tap-helpers`（`insert_before` 锚 `var errLlamaPort`）：
   - `const dialectLlamaCPUPreferredThreads = 16`。
   - `dialectLlamaStderrTap`（带 `sync.Mutex` 的环形 stderr 镜像缓冲，保留尾部 16KB/8KB，检测 `--gpu-layers option will be ignored` 或 `compiled without GPU support` 置 `gpuIgnored=true`）。
   - `dialectLlamaTaps sync.Map` 按 `*Server` 存 tap；`launchLlamaThreadCount(gpuLayers)`：GPU 层数 `>0` 时仍返回 `llamaThreads(true)=4`（不动 GPU 路径）；CPU（`gpuLayers<=0`）返回 16。
2. `dialect-llama-cpu-tap-create`：`newLlamaLogWriter` 后创建 tap 并存入 `sync.Map`。
3. `dialect-llama-cpu-tap-stderr-copy`：`io.Copy(logWriter, child.Stderr())` 改为 `io.Copy(io.MultiWriter(logWriter, dialectTap), child.Stderr())`（原日志落盘行为不变）。
4. `dialect-llama-cpu-threads-arg`：`--threads` 改为 `strconv.Itoa(launchLlamaThreadCount(gpuLayers))`。
5. `dialect-llama-cpu-relaunch`：在 `startLlama` 原有 GPU→CPU 回退之后，若 `err == nil && dialectLlamaGPUOffloadIgnored(s)`（即 CPU 版二进制忽略了 999 层 GPU 请求、以 4 线程启动成功），主动取消并关闭该进程、排空 `s.llamaLogDone` 后置 nil、删 tap，然后**仅一次**调用 `s.launchLlama(req, 0)` 以 `--n-gpu-layers 0 --threads 16` 重启。全程在 `s.llamaMu` 锁内完成，无并发竞争、无循环重启。
6. `dialect-llama-tap-cleanup-on-close`：`closeLlama` 清理尾部 `dialectLlamaTaps.Delete(s)`，防泄漏。
7. `dialect-llama-rewrite-slot0`：在 `llamaProxyChat` 读出请求体后，**仅当请求体包含 `"dialect_rewrite/v1"` 时**（只有方言改写 user prompt 含此串，`highlight.score` 打分提示词不含）把 JSON `id_slot` 设为 `0`，再原样转发（`grammar` / `messages` 用 `json.RawMessage` 保留原值）。

### 2.3 `dialect_rewrite_qwen3tts.go`（仅 `PromptVariant == "rich"`）

- **提示词**：去掉 `plan`，采用「全量 `sichuanRichGuide` + `sichuanRichExamples` 全 10 条 + 剧名保护示例 `("这部改嫁屠夫后我把日子过红火了真好看", "这部改嫁屠夫后我把日子过红火了好看得很")`」。`rule3` 保留原 rich 文案。user prompt 统一为非 plan 形式（首行仍为 `协议：dialect_rewrite/v1`），`maxTokens` 改用非 plan 公式 `256 + len(cues)*20 + sum(runeLen(text)*2+8)`（clamp 512..8192）。
- **文法（与离线最优臂逐字节一致）**：
  - `id` 按位置绑死字面量（沿用 `literal()`），零 ID 漂移。
  - 用 `sp ::= [ ]?` 替代 `space ::= [ \t\n\r]*`，禁止换行和缩进空白，强制紧凑单行 JSON。
  - `text` 仍用 `char{1,2048}` 非空约束；不含 `plan`。
- **解码**：`decodeDialectRewriteContent` rich 分支把 `plan` 改为**可选兼容**（空或缺省合法；若非空仍校验 `2..130` 字、禁 `\r\n\x00`）。`id` 顺序、`text` 非空与干净度（`DialectRewriteResultValid`）、0.72–1.35 字数比超界回退原文、`啥子时候没`→`好久没` 纠错全部保留。非 rich 仍走 `DecodeDialectRewriteResult` 严格解码（多 `plan` 字段直接拒）。

## 3. 离线 llama-server A/B 实测数据

### 3.1 Stage 1（基线 vs 初版方向，`B冷→B暖→A`）

同一 `llama-server.exe`、同一 fixture（B=7 句 120 字，A=3 句含繁体 `老二跟你說話呢` / `聾了`）。

| 测试臂 | 线程 | 文法 | 冷 B s | 暖 B s | A s | decode_ok (冷/暖/A) | 说明 |
|---|---:|---|---:|---:|---:|---|---|
| `base_t4_ngl999_rich_plan_oldgbnf` | 4 | old_gbnf + plan | 142.8 | 64.5 | — | T/T | 现状基线（prefill 82.5s / decode 60.3s @6.1 tok/s） |
| `t16_plan_oldgbnf_slot0` | 16 | old_gbnf + plan | 113.1 | 56.6 | 19.7 | T/T/T | 保留 plan，解码仍瓶颈 |
| `t16_plan_simplegbnf_slot0` | 16 | simple + plan | 126.2 | 78.3 | 19.9 | F/F/F | `plan:"无"` 长度 1 校验失败 |
| `t16_plan_jsonobj_slot0` | 16 | json_object + plan | 103.8 | 49.9 | 20.6 | F/F/F | 同上 `plan:"无"` |
| `t16_noplan_simplegbnf_slot0` | 16 | simple noplan | 99.8 | 36.5 | 8.8 | T/T/F | A 组 `"seg-0003"` 被写成 `"0003"` |
| `t16_noplan_jsonobj_slot0` | 16 | json_object noplan | 89.3 | 34.5 | 9.0 | T/T/F | 同上 ID 漂移 |
| `t16_compact7_simplegbnf_slot0` | 16 | simple noplan | 83.6 | 35.3 | 9.6 | T/T/T | 精简示例，剧名仍 Y/Y |
| `t16_compactguide_simplegbnf_slot0` | 16 | simple noplan | 63.9 | 27.0 | 9.7 | T/T/T | A 组 `聾了` 繁体未转简体 |
| `t16_noplan_title_simplegbnf_slot0` | 16 | simple noplan | 92.1 | 36.6 | 9.1 | T/T/T | 全量 rich+剧名例，lex 9/9/2 |
| `t16_default_nonrich_simplegbnf_slot0` | 16 | simple 非 rich | 52.9 | 22.2 | 8.6 | T/T/T | 非 rich 本身已是几十秒内 |

### 3.2 Stage 2（紧凑禁换行 GBNF + 字面量 ID + 去 plan × 8/16/24 线程）

文法固定为最终落地的 `compact_id`（`sp ::= [ ]?`、字面量 `id`、`text char{1,2048}`、无 `plan`），序列扩为 `B冷 → B暖 → A → C`（C=6 句混合繁简文本）。

| 测试臂 | 冷 B s | 暖 B s | A s | C s | decode_ok (B冷/B暖/A/C) | lex (B冷/B暖/A/C) | guard_fb / bad | 剧名保留(冷/暖) | A 组「聾了」处理 |
|---|---:|---:|---:|---:|---|---|---|---|---|
| `t8_title_compactid` | 94.4 | 27.5 | 10.0 | 20.5 | T/T/T/T | 9/9/2/0 | 0/0 | Y/Y | 转简体「聋了」 |
| `t8_compactguide_compactid` | 69.3 | 24.7 | 9.2 | 19.8 | T/T/T/T | 9/9/2/0 | 0/0 | Y/Y | 原样漏「聾了」 |
| `t16_title_compactid`（**选定**） | **81.2** | **25.5** | **9.5** | **18.9** | **T/T/T/T** | **9/9/2/0** | **0/0** | **Y/Y** | **稳定转简体「聋了」** |
| `t16_compactguide_compactid` | 60.0 | 25.0 | 8.3 | 16.5 | T/T/T/T | 9/8/2/0 | 0/0 | Y/Y（暖丢“好看得很”） | 原样漏「聾了」 |
| `t24_title_compactid` | 75.8 | 27.0 | 9.2 | 18.4 | T/T/T/T | 9/9/2/0 | 0/0 | Y/Y | 转简体「聋了」 |
| `t24_compactguide_compactid` | 57.2 | 25.0 | 8.4 | 17.3 | T/T/T/T | 9/9/2/0 | 0/0 | Y/Y | 原样漏「聾了」 |
| `t16_nonrich_compactid` | 53.7 | 25.3 | 8.9 | 18.6 | T/T/T/T | 5/5/1/0 | 0/0 | Y/Y | 转简体「聋了」 |

选定 `title_compactid`（全量 rich + 剧名例）的理由：
- 28 次调用（Stage 2 全表合计）`decode_ok` **全部 True**、`guard_fb=0`、`bad=0`。
- `title` 提示词在 8/16/24 三个线程下 B 组输出**逐字一致**，剧名「好看得很」冷热都保留，繁体「聾了」稳定转简体「聋了」，A 组 `老二跟你說話呢` 被实质改写为「老二跟你摆龙门阵呢」；而 `compactguide` 暖 B 会丢「好看得很」且把「聾了」漏成繁体。
- 线程对比：16 线程综合最优（`title` 暖 B 25.5s vs 8 线程 27.5s、24 线程 27.0s；`compactguide` 暖 B 三者同为 ~24.7–25.0s），故 `dialectLlamaCPUPreferredThreads` 定为 **16**。

## 4. 真实隔离模型中心端到端对照

### 4.1 实验方法

在仓库外的 `W:/QoderCN/llm-speedup-live/{base,patched}` 下各搭一套完全独立的模型中心运行目录（各自复制 `llama-runtime` CPU 组件与 `qwen2.5-7b-instruct-q4_k_m` 模型，各自放对应编译的 `apexgod-model-center.exe` 与 `apexgod-shim.exe`），固定独立端口 `19541`（实验前已 `netstat` 核实空闲），两侧**串行**执行同一组 8 个真实 `dialect.rewrite` 任务序列：

`B:rich → B:rich → A:rich → C:rich → B:rich → B:rich → B:default → B:default`

- 基线二进制：HEAD 未改动代码编译（`go build -trimpath`）。
- 补丁二进制：当前 P1 改动编译（同一命令，shim 包含 7 个 core hook，runtimeadapter 包含新 rich 提示词/文法）。
- 通过标准模型中心 HTTP 接口提交任务（`POST /api/runtime/jobs` + 轮询终态），计时为任务提交到终态的端到端 `job_wall_s`。两侧 `setup/up/bench/down` 返回码均为 0，每侧跑完 `down` 后 `netstat` 确认 `19541` 已释放、无 `llama-server.exe` 残留；封板实验中心 `19531` 与 `18120–18122`、`18220–18222` 全程未触碰。

### 4.2 端到端实测对照

| 序号 / 任务 | 基线 wall s | 补丁 wall s | 加速比 | 基线 lex/unch/bad | 补丁 lex/unch/bad | 基线状态 | 补丁状态 |
|---|---:|---:|---:|---|---|---|---|
| `00_B_rich`（冷，含首次拉进程） | 143.33 | 89.74 | 1.60x（-37.4%） | 7 / 2 / 0 | 9 / 1 / 0 | succeeded | succeeded |
| `01_B_rich`（暖） | 62.20 | 24.51 | 2.54x（-60.6%） | 7 / 2 / 0 | 9 / 1 / 0 | succeeded | succeeded |
| `02_A_rich`（跨切片 A，3 句） | 24.65 | 9.20 | 2.68x（-62.7%） | 3 / 0 / 0 | 2 / 0 / 0 | succeeded | succeeded |
| `03_C_rich`（跨切片 C，6 句） | 48.23 | 18.40 | 2.62x（-61.8%） | 1 / 1 / 0 | 0 / 2 / 0 | succeeded | succeeded |
| `04_B_rich`（切回 B） | 66.96 | 33.08 | 2.02x（-50.6%） | 7 / 2 / 0 | 9 / 1 / 0 | succeeded | succeeded |
| `05_B_rich`（再次 B） | 59.46 | 26.00 | 2.29x（-56.3%） | 7 / 3 / 0 | 9 / 1 / 0 | succeeded | succeeded |
| `06_B_default`（非 rich 切默认） | 69.64 | 54.04 | 1.29x（-22.4%） | 5 / 4 / 0 | 5 / 4 / 0 | succeeded | succeeded |
| `07_B_default`（非 rich 暖） | 27.37 | 21.54 | 1.27x（-21.3%） | 4 / 5 / 0 | 5 / 4 / 0 | succeeded | succeeded |

汇总：
- 暖 `B:rich` 平均（01/04/05）：**62.87s → 27.86s（2.26x，进入几十秒区间）**；连续同提示词暖 B（01、05）为 **24.51s / 26.00s**。6 个 rich 任务合计 **404.83s → 200.93s（2.01x）**，8 个任务总耗时 **501.83s → 276.51s（1.81x）**。
- 非 rich 默认变体：提示词、GBNF、解码器一行未改，仅靠 16 线程 + slot 0 前缀复用从暖 27.37s 降到 **21.54s**、冷 69.64s 降到 **54.04s**。

### 4.3 运行时内部证据（两侧 `llama-server.log`）

- **16 线程一次性重启生效**：补丁侧日志依次出现 `init: llama threadpool init, n_threads = 4` 和紧接着的 `n_threads = 16`（全日志仅这一次切换）；基线侧全程只有 `n_threads = 4`。
- **slot 0 固定与缓存复用**：基线请求按提示词分散到 slot 0 / slot 1；补丁侧 8 个请求**全部在 `id 0`**。补丁侧暖 B（`01`、`05`）`prompt eval time = 273.71 ms / 1 tokens` 与 `128.54 ms / 1 tokens`（历史缓存全命中）；`04` 在跑完 A、C 后切回 B，尾部增量重算 159 tokens 也仅 5.19s。对比基线 `06` 切非 rich 后回不到原槽前缀、`07` 虽 1 token prefill 但仍需 26.75s 解码。
- **解码量与速率**：B rich 输出 token 从基线 **389 / 396 / 395** 降到补丁 **181**（**-54%**，省去 `plan` 字段与格式化空白）；解码速度从基线 **6.40–6.68 tok/s** 提升到 **7.20–8.30 tok/s**。单看解码阶段耗时：补丁 B rich **23.2–25.0s** vs 基线 **58.9–61.7s**。
- **冷 B 的剩余开销说明**：补丁冷 `00` 的 llama 计时为 prefill `51.79s / 2016 tokens`（38.9 tok/s，基线 26.8 tok/s）+ decode `24.71s / 181 tokens` ≈ 76.5s；job wall 89.74s 与 llama 计时之间约 13s 的差额是**首次**「按 `gpuLayers=999` 拉起 → 加载模型 → stderr 捕获 GPU 忽略警告 → 关闭并按 16 线程重启 → 再次加载模型」的一次性双次加载成本（进程内后续任务不再发生）。

### 4.4 端到端质量核对

- 16/16 任务 `terminal_state=succeeded`、`ids_match=True`、`digit_lost=0`、`bad_chars=0`，无任何整批解码失败或崩溃。
- **剧名保护更好**：补丁 5 次 B rich 全部输出「这部改嫁屠夫后我把日子过红火了**好看得很**就是我导演的」，完整保留剧名主干与川话后缀「好看得很」，rich 词汇命中 `lexical_hits` 从基线 7 提升到 **9**，原句未改条数 `unchanged` 从 2–3 降到 **1**（基线 5 次里有 4 次丢「好看得很」、1 次还丢「改嫁屠夫后」主干，剩 1 次省略「却被」的「却」字）。5 次输出逐字完全一致，波动为零。
- **繁简归一与 A/C 短句**：A 组「聾了」补丁稳定转为简体「聋了」（基线意译成「听不见」）；「老二跟你摆龙门阵呢」与基线「二娃儿跟你摆龙门阵呢」均为地道川话。A `lex` 3→2 是因为基线把「聋了」改成了词表内的「听不见」，补丁按原意保留；C 组补丁未命中固定词表（`lex=0`，与离线 Stage 2 所有 compactid 臂一致，C 原句「你送我到这儿了嘛 / 你走嘛」本就偏口语轻语气词），补丁 `unchanged=2`、`particle_hits=3`、无数字丢失，句意完整（基线出现把「你送我到这儿了嘛」截成「你送我到嘛」的语义受损改写）。所有 B/C 句均未出现「啥子时候没」等已知坏句式。

## 5. 单元测试、可逆性与安全边界

- 单元测试（无 `-race`，`GOTOOLCHAIN=go1.25.5`、`GOPROXY=https://goproxy.cn,direct`、`GOFLAGS=-mod=readonly`）：
  - `src/model_center`：`go test -count=1 ./internal/shim/... ./internal/runtimejobs/... ./internal/runtimeadapter/...` 全绿。
  - `src/engine`：`go test -count=1 ./internal/dialect/...` 全绿。
- 可逆性往返校验（内存中执行）：对 `llama.go` 原文件依次 apply 7 个 hook 再逆序 remove，结果与原文件字节级一致；对 apply 后文件 remove 同样字节级还原原文件；`gofmt` 后与工作区当前文件字节级一致。
- **全量裁剪可逆性验证 `verify_dialect_removal.py`（VDR）通过**：在临时 detached worktree（HEAD `3f666d49` + 拷入 5 个 P1 改动文件，跑完已 `git worktree remove --force` 清理）执行，耗时 347.69s，`rc=0`，输出 `REMOVAL VERIFICATION ALL PASS ->`：
  - 10 条路线按拓扑叶序逐条移除（`ming3 → scclone → sccosyvc → cosy3 → scseedvc → s2s → soulx → vevo2 → voxcpm → qwen3tts`），每步存活代码编译与受影响单测（含 `TestDialectLedgerMatchesCompiledRegistries`）全过，`code_removal=PASS`。
  - 负向依赖检查通过（移除仍被 `ming3` 依赖的 `qwen3tts` 被拒且文件零改动）；合成磁盘清理与保护路径检查 `disk_cleanup=PASS`。
  - 最后移除 `core` 后，`touched_preexisting_files_checked = 24`（较基线 23 新增 `src/model_center/internal/shim/llama.go`）与 `BASE_REF a959a183` **逐字节一致**；`full_removal_byte_identical_go_files_checked = 1065`；`new_files_absence_checked = 114`（含 `dialect_rewrite_qwen3tts.go` 及其 `_test.go`）全部无残留。
  - 主工作树 `dialect_removal_verification.json` sha256 前后均为 `48105703fe14b70c5ed59c31bb487f7150c2f087449a44bad6a8227dab354e53`（未污染、不入库改动）。
- **L2 轻量安全扫描**：`qodersec review --layer=l2` 通过，`findings_count=0`。
- 影响面边界：
  - 非 rich `dialect.rewrite`：提示词、旧 GBNF、严格解码（拒绝 `plan` 字段）完全不变；仅因含 `协议：dialect_rewrite/v1` 自动获得 `id_slot=0` 前缀复用与 16 线程 CPU 运行。
  - `highlight.score` 等其他 llama 调用：提示词不含 `dialect_rewrite/v1`，不注入 `id_slot`，共享进程行为仅受益于 CPU 16 线程（若有方言改写先跑）；GPU/Vulkan 路径 `gpuLayers>0` 保持 4 线程不动。
  - 不改端口 `18120–18122`、`18220–18222`、封板实验中心 `19531` 的配置或进程；所有隔离 E2E 均在 `W:/QoderCN/llm-speedup-live/` 下独立目录与端口 `19541` 进行。

## 6. 复现与回滚

### 6.1 离线复现参数

离线最优臂等价于直连 `llama-server` 提交（对照 `dialect-lab/scripts/bench_llama_rewrite_speedup.py` 的 `build_messages(cues, "rich_noplan_title")`）：
- `threads=16, ngl=0, parallel=4, ctx-size=65536, payload.id_slot=0, temperature=0, n=1`。
- `max_tokens = max(512, min(8192, 256 + len(cues)*20 + sum(2*len(c["text"])+8 for c in cues)))`。
- 文法模板（N=len(cues)，`"seg-0001"` 等替换为第 i 个 cue id 的 GBNF 转义字面量）：

```gbnf
root ::= "{" sp "\"items\"" sp ":" sp "[" sp item0 "," sp item1 ... itemN-1 "]" sp "}" sp
item0 ::= "{" sp "\"id\"" sp ":" sp "\"seg-0001\"" sp "," sp "\"text\"" sp ":" sp text "}" sp
sp ::= [ ]?
text ::= "\"" char{1,2048} "\"" sp
char ::= [^"\\\x7F\x00-\x1F] | [\\] (["\\bfnrt] | "u" [0-9a-fA-F]{4})
```

### 6.2 回滚

- 仅回滚 shim 的 7 个 hook：调用 `patchset.py` 内部 `remove_hook_from_text`（或从 `HOOKS` 移除这 7 个条目后执行 `patchset.py` 对应的 remove/ledger 重建流程），`shim/llama.go` 恢复字节级原状。
- `dialect_rewrite_qwen3tts.go` 与其 `_test.go` 直接 `git revert` 对应提交即可恢复带 `plan` 的旧 rich 行为。
