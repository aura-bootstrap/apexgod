import inspect
from pathlib import Path
import sys
import types

_SOURCES = {
    "torch.fx.experimental._config": "0.txt",
    "torch.compiler.config": "1.txt",
    "torch._dynamo.config": "2.txt",
    "torch._inductor.config": "3.txt",
    "torch._functorch.config": "4.txt",
    "torch.utils.serialization.config": "5.txt",
}
_original_getsource = inspect.getsource


def _getsource(value):
    if isinstance(value, types.ModuleType) and value.__name__ in _SOURCES:
        root = Path(sys._MEIPASS) / "pytorch-config-sources"
        return (root / _SOURCES[value.__name__]).read_text(encoding="utf-8")
    return _original_getsource(value)


inspect.getsource = _getsource
