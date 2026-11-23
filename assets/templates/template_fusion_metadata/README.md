# 模板融合资源

模板 PNG 素材与代码分开保存，Git 仅跟踪本说明、构建脚本和 `manifest.json` 校验清单。所有模板文件均由根 `.gitignore` 排除，即使误复制回仓库也不会被普通 `git add` 加入提交。

素材总量为 213,114,775 字节：模式一 55 个，模式二 94 个。默认目录与代码仓库并列：

```text
E:/projects/
├─ fengshen-slicer/                         # 代码仓库
└─ fengshen-slicer-assets/template_fusion/   # 独立素材目录
   ├─ mode1/                               # 纯净无噪点，55 个 PNG
   └─ mode2/                               # 带中间噪点，94 个 PNG
```

每张 PNG 是从原 CSJ 视频模板抽取的代表帧（720x1280，8bit RGBA，保留透明通道）。引擎合成时把静态图实时动画化：正弦摆动加窗口漂移，幅度、周期、相位按版本号确定，模式二再叠时域噪点，因此每个版本的模板运动各不相同。

## 构建

用户版和开发版共用根目录 `cmake/TemplateFusionResources.cmake`，默认读取仓库旁的 `fengshen-slicer-assets/template_fusion`，不固定盘符。其他目录通过当前构建终端的环境变量指定：

```powershell
$env:FENGSHEN_FUSION_RESOURCE_DIR = 'D:\素材库\template_fusion'
# 在 src/user_client 或 src/dev_client 包根目录中执行构建。
flutter build windows --release
```

直接使用 CMake 时也可设置 `-DFUSION_RESOURCE_DIR=...`，优先级高于环境变量。相对路径以仓库根目录为基准。缺少素材或数量不完整时，配置阶段会报出目录、应有数量和实际数量。

发布不含素材的瘦身包时把环境变量设为 `none`：跳过数量校验，安装包只携带本说明与 `manifest.json`。瘦身包内模板融合不可启用（任务会报模板目录无素材），其余功能不受影响。

在新机器上，从已交付的完整便携包 `data/template_fusion` 复制 `mode1`、`mode2` 到独立素材目录，并按本目录 `manifest.json` 核对文件名、大小和 SHA-256。Git 不提供素材下载。

## 交付与运行

构建仍将全部 149 个 PNG 和校验清单打入程序旁的 `data/template_fusion`。用户运行便携包时只读取包内资源，不需要开发机的独立素材目录或环境变量；移动程序时应移动整个便携目录。

模板按模式独立轮换，同一版本号重试时保持同一张模板与同一组动画参数。
