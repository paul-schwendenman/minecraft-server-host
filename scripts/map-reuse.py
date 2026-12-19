"""Compare cached and clean renders in disposable scratch. Never publish maps."""
import argparse
from datetime import datetime
import hashlib
import json
from pathlib import Path
import resource
import shutil
import subprocess
import tempfile
import time


def run(*args):
    start = time.monotonic()
    subprocess.run(args, check=True)
    print(*args[:3], f"{time.monotonic() - start:.1f}s",
          "peak child RSS (Linux KiB)", resource.getrusage(resource.RUSAGE_CHILDREN).ru_maxrss,
          flush=True)


def inventory(root):
    files = {}
    for path in root.rglob("*"):
        if path.is_file():
            stat = path.stat()
            files[path.relative_to(root)] = (
                hashlib.sha256(path.read_bytes()).digest(), stat.st_size, stat.st_mtime_ns)
    if not any(tile(p) for p in files):
        raise ValueError("No rendered tiles")
    return files


def tile(p):
    return "tiles" in p.parts and p.suffix.lower() in (".webp", ".jpg", ".jpeg", ".png")


def compare(old, new):
    changed = {p for p in new if p not in old or new[p][0] != old[p][0]}
    removed = old.keys() - new.keys()
    touched = {p for p in (new.keys() & old.keys()) - changed if new[p][2] != old[p][2]}
    print("changed/new files", len(changed), "bytes", sum(new[p][1] for p in changed),
          "removed", len(removed), "unchanged content with new mtime", len(touched))
    differences = changed | removed
    for label, predicate in [
        ("tiles", tile), ("metadata", lambda p: p.suffix == ".csv"),
        ("properties", lambda p: p.name == "unmined.map.properties.js"),
    ]:
        paths = sorted(filter(predicate, differences))
        print(label, len(paths), *paths[:3])
    return differences


def benchmark(args, scratch):
    snapshots = json.loads(subprocess.check_output(
        ["restic", "snapshots", "--json", "--tag", "default"]))
    a, b = ([s for s in snapshots if s["id"].startswith(prefix)]
            for prefix in (args.first, args.second))
    if len(a) != 1 or len(b) != 1:
        raise ValueError("Specify two unique default snapshot IDs")
    first, second = a[0], b[0]
    cutoff = datetime.fromisoformat(first["time"].replace("Z", "+00:00")).timestamp()
    if cutoff >= datetime.fromisoformat(second["time"].replace("Z", "+00:00")).timestamp():
        raise ValueError("Snapshots must be in chronological order")

    def restore(snapshot):
        target = scratch / snapshot["id"]
        run("restic", "restore", snapshot["id"], "--target", target)
        world = target / "srv/minecraft-server/default"
        if not (world / "world/level.dat").is_file():
            raise ValueError("Unexpected restore layout")
        shutil.copyfile(args.config, world / "map-config.yml")
        run("du", "-sh", world)
        return world.parent

    def render(worlds, output):
        output.mkdir(exist_ok=True)
        flags = ["--worlds-dir", worlds, "--maps-dir", output]
        run("minecraftctl", "map", "build", "now", "default", "--no-lock", *flags)
        run("minecraftctl", "map", "manifest", "default", "--update-index", *flags)
        run("du", "-sh", scratch)
        return inventory(output)

    original, cached, clean = (scratch / name for name in ("original", "cached", "clean"))
    before = render(restore(first), original)
    archive = scratch / "cache.tar"
    run("tar", "--format=posix", "-cf", archive, "-C", original, ".")
    cached.mkdir()
    run("tar", "-xf", archive, "-C", cached)
    if before != inventory(cached):
        raise ValueError("Archive round trip changed content or timestamps")
    manifests = list((cached / "default").glob("*/manifest.json"))
    if not manifests:
        raise ValueError("Missing per-map manifests")
    # Replaying old sessions today would otherwise skip all changed regions.
    for path in manifests:
        data = json.loads(path.read_text())
        data["last_rendered_epoch"] = int(cutoff)
        path.write_text(json.dumps(data))
    worlds = restore(second)
    reused = render(worlds, cached)
    print("A to cached B (estimated upload)")
    compare(before, reused)
    fresh = render(worlds, clean)
    print("Cached B to clean B")
    differences = compare(reused, fresh)
    if any(tile(p) or p.name == "unmined.map.properties.js" or p.suffix == ".csv"
           for p in differences):
        raise SystemExit("Render differences require review")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("first")
    parser.add_argument("second")
    parser.add_argument("config", type=Path)
    parser.add_argument("--scratch", type=Path, required=True)
    options = parser.parse_args()
    with tempfile.TemporaryDirectory(dir=options.scratch.resolve()) as temp:
        benchmark(options, Path(temp))
