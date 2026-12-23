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


def hide_chunks(worlds, x, z):
    """Hide a patch in a restored Anvil region, preserving its payload for replay."""
    root = worlds / "default/world"
    regions = list((root / "dimensions/minecraft/overworld/region").glob("r.*.mca"))
    if not regions:
        regions = list((root / "region").glob("r.*.mca"))
    name = f"r.{x // 512}.{z // 512}.mca"
    path = next((p for p in regions if p.name == name), None)
    if path is None:
        raise ValueError(f"Missing region {name}")
    with path.open("r+b") as region:
        header = region.read(8192)
        if len(header) != 8192:
            raise ValueError("Incomplete Anvil header")
        slots = [i for i in range(1024) if any(header[i * 4:i * 4 + 4])]
        if len(slots) < 2:
            raise ValueError("Need multiple generated chunks")
        center = (z // 16 % 32) * 32 + x // 16 % 32
        patch = [i for i in slots if abs(i % 32 - center % 32) <= 3
                 and abs(i // 32 - center // 32) <= 3][:len(slots) - 1]
        if not patch:
            raise ValueError("No chunks in requested patch")
        for i in patch:
            for offset in (0, 4096):
                region.seek(offset + i * 4)
                region.write(bytes(4))
    print("Hidden chunks", len(patch), path.name)
    return path, header


def inspect_differences(left, right, differences):
    reordered = 0
    samples = 0
    for path in sorted(differences):
        a, b = left / path, right / path
        if tile(path):
            continue
        if path.suffix != ".csv":
            print("Other difference", path)
        elif not a.exists() or not b.exists():
            print("Missing CSV", path)
        else:
            x, y = a.read_bytes().splitlines(), b.read_bytes().splitlines()
            if sorted(x) == sorted(y):
                reordered += 1
            elif samples < 2:
                samples += 1
                print("CSV", path, len(x), len(y))
                print("cached only", sorted(set(x) - set(y))[:2])
                print("clean only", sorted(set(y) - set(x))[:2])
    print("CSV differences with identical sorted rows", reordered)
    return reordered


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
        force = args.force_cache and output.name in ("cached", "replay")
        build_flags = [*flags, "--force"] if force else flags
        run("minecraftctl", "map", "build", "now", "default", "--no-lock", *build_flags)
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
    if args.terrain:
        region, header = hide_chunks(worlds, *args.terrain)
    reused = render(worlds, cached)
    print("A to cached B (estimated upload)")
    compare(before, reused)
    fresh = render(worlds, clean)
    print("Cached B to clean B")
    differences = compare(reused, fresh)
    reordered = inspect_differences(cached, clean, differences)
    failed = any(tile(p) or p.name == "unmined.map.properties.js" for p in differences)
    failed |= reordered != sum(p.suffix == ".csv" for p in differences)
    if args.terrain:
        if not any(tile(p) for p in compare(before, fresh)):
            raise ValueError("No visible terrain change")
        with region.open("r+b") as stream:
            stream.write(header)
        replay = scratch / "replay"
        replay.mkdir()
        run("tar", "--format=posix", "-cf", archive, "-C", cached, ".")
        run("tar", "-xf", archive, "-C", replay)
        if inventory(replay) != reused:
            raise ValueError("Refreshed cache changed during archive round trip")
        result = render(worlds, replay)
        baseline = scratch / "baseline"
        reference = render(worlds, baseline)
        print("Restored terrain from refreshed cache vs clean")
        delta = compare(result, reference)
        ordered = inspect_differences(replay, baseline, delta)
        failed |= any(tile(p) or p.name == "unmined.map.properties.js" for p in delta)
        failed |= ordered != sum(p.suffix == ".csv" for p in delta)
    if failed:
        raise SystemExit("Render differences require review")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("first")
    parser.add_argument("second")
    parser.add_argument("config", type=Path)
    parser.add_argument("--scratch", type=Path, required=True)
    parser.add_argument("--terrain", nargs=2, type=int, metavar=("X", "Z"),
                        help="hide then restore chunks in scratch and test both cache generations")
    parser.add_argument("--force-cache", action="store_true",
                        help="force rendering over both unpacked caches")
    options = parser.parse_args()
    with tempfile.TemporaryDirectory(dir=options.scratch.resolve()) as temp:
        benchmark(options, Path(temp))
