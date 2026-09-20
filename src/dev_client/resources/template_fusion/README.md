# 内置模板融合资源

- mode1：模式一，纯净无噪点，55 个 CSJ。
- mode2：模式二，带中间噪点，94 个 CSJ。
- manifest.json：全部文件的名称、大小和 SHA-256。

两类原始 CSJ 都必须保留，合计 23,554,094,858 字节。构建 Windows 开发客户端时，CMake 默认将本目录安装到可执行文件旁的 data/template_fusion。引擎仅从程序包内选定模式的目录读取模板，移动整个包不需要重新设置目录。不要只复制 EXE。

模板按模式独立轮换，保留 CSJ 认证与临时解封；勿将解封文件提交到资源目录。运行时不需要模板来源目录，不下载外部模板。

## 从 Git 源码构建前准备

Git 仓库只保存此说明和 manifest.json，不保存约 23.55 GB 的 CSJ 二进制。构建 Windows 用户版或开发版前，需要从已交付的完整便携包中，将 data/template_fusion/mode1 和 data/template_fusion/mode2 两个目录复制到本目录，分别保留 55 个和 94 个 CSJ，并按 manifest.json 核对文件名、大小和 SHA-256。

两版 Windows 构建共用此资源目录。未准备资源时，CMake 会报告 Missing bundled fusion resources 并停止，不能仅凭 Git 检出生成完整便携包。资源只在构建前补齐，最终交付包仍完整内置两种模板；运行时不依赖外部模板目录。
