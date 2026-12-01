import os
from pathlib import Path

config = Path(os.environ["ADPM_ROOT"]) / "etc/base-system/settings.conf"
config.parent.mkdir(parents=True, exist_ok=True)
try:
    with config.open("x") as output:
        output.write("enabled=true\n")
except FileExistsError:
    pass
