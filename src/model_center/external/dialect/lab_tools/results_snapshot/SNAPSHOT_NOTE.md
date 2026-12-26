# 封板结果快照说明

本目录收录 `feature/dialect-conversion` 分支 HEAD `3cefac71` 封板时（60/60 正式基准 + MG 男女混合基准）的历史结果 JSON/Markdown 快照，供离线对照与写报告直接引用，不含任何模型权重或音视频媒体。

- 文件内的绝对路径字符串（如 `W:\\QoderCN\\dialect-lab\\...`、`C:\\Users\\...`）是历史运行记录字段，不是复现时使用的活路径。
- 复现产生的新结果由 `init_lab.py` / `run_benchmarks.py` / `run_eval.py` 写入新 lab 根目录（默认 `W:/QoderCN/dialect-repro/benchmarks/`），不会覆盖本快照。
- `pre_fix_baseline/核心结论速览.md` 为男女混合对白修复前（川话保音色优化前封板线）的对照结论。
