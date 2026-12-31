"""Collect dependency license and notice files from pinned Go modules."""
import json
import pathlib
import shutil
import subprocess
import sys

target = pathlib.Path(sys.argv[1])
target.mkdir(parents=True, exist_ok=True)
mods = subprocess.check_output(["go", "list", "-m", "-json", "all"], text=True)
decoder = json.JSONDecoder()
while mods.strip():
    mod, offset = decoder.raw_decode(mods.lstrip())
    mods = mods.lstrip()[offset:]
    if mod.get("Main"):
        continue
    root = pathlib.Path(mod["Dir"])
    dest = target / mod["Path"].replace("/", "_")
    dest.mkdir(exist_ok=True)
    for path in root.iterdir():
        if path.is_file() and path.name.upper().startswith(("LICENSE", "COPYING", "NOTICE", "PATENTS")):
            shutil.copy2(path, dest / path.name)
