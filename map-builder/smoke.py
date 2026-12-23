"""Run inside the image with the repository's test level.dat mounted at /fixture.dat."""
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import zlib


def string(value):
    return struct.pack(">H", len(value)) + value.encode()


def tag(kind, name, data):
    return bytes([kind]) + string(name) + data


def region():
    # One modern Anvil chunk with a single solid stone section and plains biome.
    block = tag(8, "Name", string("minecraft:stone")) + b"\0"
    states = tag(9, "palette", struct.pack(">Bi", 10, 1) + block) + b"\0"
    biomes = tag(9, "palette", struct.pack(">Bi", 8, 1) + string("minecraft:plains")) + b"\0"
    section = tag(1, "Y", b"\x04") + tag(10, "block_states", states) + tag(10, "biomes", biomes) + b"\0"
    fields = {"DataVersion": 3465, "xPos": 0, "zPos": 0, "yPos": -4}
    chunk = b"".join(tag(3, name, struct.pack(">i", value)) for name, value in fields.items())
    chunk += tag(8, "Status", string("minecraft:full"))
    chunk += tag(9, "sections", struct.pack(">Bi", 10, 1) + section)
    compressed = zlib.compress(tag(10, "", chunk + b"\0"))
    header = struct.pack(">I", 513).ljust(4096, b"\0") + struct.pack(">I", 1700000000).ljust(4096, b"\0")
    return header + (struct.pack(">IB", len(compressed) + 1, 2) + compressed).ljust(4096, b"\0")


with tempfile.TemporaryDirectory() as tmp:
    os.environ.update(RESTIC_REPOSITORY=tmp + "/repo", RESTIC_PASSWORD="local-fixture")
    base = Path("/srv/minecraft-server/default")
    folder = base / "world/region"
    folder.mkdir(parents=True)
    shutil.copyfile("/fixture.dat", base / "world/level.dat")
    (folder / "r.0.0.mca").write_bytes(region())
    config = base / "map-config.yml"
    config.write_text("""defaults:
  zoomout: 1
  zoomin: 1
  imageformat: webp
  chunkprocessors: 1
maps:
  - name: overworld
    dimension: overworld
""")
    subprocess.run(["restic", "init", "-q"], check=True)
    subprocess.run(["restic", "backup", "-q", "--tag", "default", base / "world", config], check=True)
    snapshot = json.loads(subprocess.check_output(["restic", "snapshots", "--json"]))[0]["id"]
    base.rename(base.with_name("original"))
    dest = Path(tmp) / "export"
    subprocess.run(["python3", "/opt/map-builder.py", "default", snapshot, "--export", dest], check=True)
    index = json.loads((dest / "maps/world_manifest.json").read_text())
    assert [item["world"] for item in index] == ["default"]
    plan = json.loads((dest / "plan.json").read_text())
    assert plan["snapshot"] == snapshot and "manifest.json" in plan["upload"]
    assert any(name.endswith(".webp") for name in plan["upload"])
    print("Offline restore, render and export passed")

    # Exercise the same two CLI calls used during local idle shutdown.
    base.with_name("original").rename(base)
    with config.open("a") as stream:
        stream.write("""  - name: manual
    dimension: overworld
    schedule: manual
""")
    maps = Path(tmp) / "local"
    flags = ["--worlds-dir", base.parent, "--maps-dir", maps]
    subprocess.run(["minecraftctl", "map", "build", "now", "default", *flags], check=True)
    subprocess.run(["minecraftctl", "map", "manifest", "default", "--update-index", *flags], check=True)
    listing = json.loads((maps / "world_manifest.json").read_text())
    assert [entry["name"] for entry in listing[0]["maps"]] == ["overworld"]
    assert (maps / "default/overworld/index.html").is_file()
    assert not (maps / "default/manual").exists()
    assert "manual" not in (maps / "index.html").read_text()
    print("Local build and manual map exclusion passed")
