import importlib.util
import os
from pathlib import Path
import shutil
import tempfile
from PyInstaller.utils.hooks import collect_all, copy_metadata

root = Path(SPECPATH).resolve()
vsr = Path(os.environ["FENGSHEN_VSR_SOURCE"]).resolve()

datas = [
    (str(vsr / "backend/interface"), "backend/interface"),
    (str(vsr / "backend/ffmpeg/win_x64/ffmpeg.exe"), "backend/ffmpeg/win_x64"),
]
binaries = []
hiddenimports = []
for package in ("paddle", "paddleocr", "paddlex", "pypdfium2", "pyclipper"):
    package_datas, package_binaries, package_hiddenimports = collect_all(package, include_py_files=False)
    datas += package_datas
    binaries += package_binaries
    hiddenimports += package_hiddenimports
for distribution in ("opencv-contrib-python", "opencv-python", "pypdfium2", "pyclipper"):
    try:
        datas += copy_metadata(distribution)
    except Exception:
        pass

torch_root = Path(importlib.util.find_spec("torch").origin).parent
source_staging = Path(tempfile.mkdtemp(prefix="fengshen-vsr-pytorch-sources-"))
for index, relative in enumerate((
    "torch/fx/experimental/_config.py",
    "torch/compiler/config.py",
    "torch/_dynamo/config.py",
    "torch/_inductor/config.py",
    "torch/_functorch/config.py",
    "torch/utils/serialization/config.py",
)):
    source = (torch_root / Path(relative).relative_to("torch")).resolve()
    staged = source_staging / f"{index}.txt"
    shutil.copyfile(source, staged)
    datas.append((str(staged), "pytorch-config-sources"))

opencv_bootstrap_sources = {
    "cv2/__init__.py",
    "cv2/config.py",
    "cv2/config-3.py",
    "cv2/load_config_py3.py",
    "cv2/version.py",
}

def keep_runtime_file(item):
    if not item[0].lower().endswith((".py", ".pyc")):
        return True
    return item[0].replace("\\", "/") in opencv_bootstrap_sources

datas = [item for item in datas if keep_runtime_file(item)]

analysis = Analysis(
    [str(root / "model_center_frozen_runner.py")],
    pathex=[str(vsr)],
    binaries=binaries,
    datas=datas,
    hiddenimports=hiddenimports,
    hookspath=[],
    hooksconfig={},
    runtime_hooks=[str(root / "pytorch_config_runtime_hook.py")],
    excludes=["pytest"],
    noarchive=False,
    optimize=0,
)
analysis.datas = [item for item in analysis.datas if keep_runtime_file(item)]
pyz = PYZ(analysis.pure)
exe = EXE(
    pyz,
    analysis.scripts,
    [],
    exclude_binaries=True,
    name="vsr-runner",
    debug=False,
    bootloader_ignore_signals=False,
    strip=False,
    upx=False,
    console=True,
    disable_windowed_traceback=False,
    argv_emulation=False,
    target_arch=None,
    codesign_identity=None,
    entitlements_file=None,
)
collection = COLLECT(
    exe,
    analysis.binaries,
    analysis.datas,
    strip=False,
    upx=False,
    upx_exclude=[],
    name="vsr-runner",
)
