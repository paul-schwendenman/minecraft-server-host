"""Render a pinned world backup in fresh scratch. Publication is opt-in."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import mimetypes
from pathlib import Path
import re
import shutil
import subprocess
import tempfile


def component(value):
    if not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]*", value):
        raise ValueError(f"Invalid path component {value!r}")
    return value


def restic(*args):
    return ["restic", "--retry-lock", "1m", *args]


def select_snapshot(world, prefix):
    snapshots = json.loads(subprocess.check_output(restic("snapshots", "--json", "--tag", world)))
    matches = [s for s in snapshots if s["id"].startswith(prefix)]
    if len(matches) != 1:
        raise ValueError("Specify a unique snapshot ID for this world")
    return matches[0]


def restore_command(snapshot, world, target):
    source = f"/srv/minecraft-server/{component(world)}"
    return restic("restore", snapshot["id"], "--target", target,
                  "--include", f"{source}/world", "--include", f"{source}/map-config.yml")


def restore(work, world, snapshot, webp=False, legacy=None):
    import yaml

    target = work / "restore"
    subprocess.run(restore_command(snapshot, world, target), check=True)
    worlds = target / "srv/minecraft-server"
    source = worlds / world
    config = source / "map-config.yml"
    if legacy and not config.exists() and not config.is_symlink():
        print("Using pinned test config from", legacy)
        data = subprocess.check_output(restic("dump", legacy, f"/srv/minecraft-server/{world}/map-config.yml"))
        config.write_bytes(data)
    if not config.is_file() or config.is_symlink():
        raise ValueError("Snapshot lacks a regular map-config.yml")
    settings = yaml.safe_load(config.read_text())
    if webp:
        print("Overriding restored image format to webp in scratch")
        settings.setdefault("defaults", {})["imageformat"] = "webp"
        config.write_text(yaml.safe_dump(settings, sort_keys=False))
    definitions = settings["maps"]
    names = set()
    for entry in definitions:
        name = component(entry["name"])
        if name in names or entry.get("output_subdir", name) != name:
            raise ValueError("Expected distinct map names matching output directories")
        names.add(name)
        if entry.get("schedule") == "manual":
            raise ValueError("Manual maps require a separate publication policy")
    return worlds, names


def render(work, world, snapshot, worlds, names):
    maps = work / "maps"
    output = maps / world
    flags = ["--worlds-dir", worlds, "--maps-dir", maps]
    subprocess.run(["minecraftctl", "map", "build", "now", world, "--no-lock",
                    "--snapshot-time", snapshot["time"], *flags], check=True)
    rendered = {p.name for p in output.iterdir() if p.is_dir()}
    if not rendered or not rendered <= names:
        raise ValueError("Missing or unexpected map output")
    subprocess.run(["minecraftctl", "map", "manifest", world, *flags], check=True)
    manifest = json.loads((output / "manifest.json").read_text())
    if {m["name"] for m in manifest["maps"]} != rendered:
        raise ValueError("World manifest and rendered maps disagree")
    for name in rendered:
        path = output / name
        info = json.loads((path / "manifest.json").read_text())
        if not info.get("snapshot_epoch") or info.get("path") != f"{world}/{name}":
            raise ValueError(f"Incomplete map manifest for {name}")
        for filename in ("index.html", "unmined.map.properties.js", "preview.png"):
            if not (path / filename).is_file():
                raise ValueError(f"Missing {name}/{filename}")
        if not any(p.suffix.lower() in (".png", ".jpg", ".jpeg", ".webp")
                   for p in (path / "tiles").rglob("*")):
            raise ValueError(f"No tiles for {name}")
    return output


def plan_upload(output, previous):
    cmd = ["minecraftctl", "map", "publish-plan", output]
    if previous:
        cmd.extend(["--previous", previous])
    return json.loads(subprocess.check_output(cmd))


def build_index(output, previous):
    """Reconstruct sibling listings without fetching their tiles."""
    maps = output.parent
    expected = {output.name}
    for manifest in previous:
        name = component(manifest["world"])
        if name == output.name:
            continue
        expected.add(name)
        sibling = maps / name
        sibling.mkdir()
        (sibling / "manifest.json").write_text(json.dumps(manifest))
        for entry in manifest["maps"]:
            (sibling / component(entry["name"])).mkdir()
    subprocess.run(["minecraftctl", "map", "index", "--maps-dir", maps], check=True)
    index = json.loads((maps / "world_manifest.json").read_text())
    if {item["world"] for item in index} != expected:
        raise ValueError("Incomplete aggregate map index")


def get_object(s3, bucket, key):
    try:
        response = s3.get_object(Bucket=bucket, Key=key)
    except s3.exceptions.NoSuchKey:
        return None
    return response["Body"].read()


def publish(s3, bucket, prefix, output, plan):
    world = output.name

    def upload(key):
        content_type = mimetypes.guess_type(key)[0] or "application/octet-stream"
        with (output / key).open("rb") as data:
            s3.put_object(Bucket=bucket, Key=f"{prefix}/maps/{world}/{key}",
                          Body=data, ContentType=content_type)

    # Invalidate the previous inventory before mutating any objects. If a
    # later attempt restores different inputs it must repair partial writes.
    state_key = f"{prefix}/state/{world}.json"
    s3.put_object(Bucket=bucket, Key=state_key, Body=b'{"sha256":{}}',
                  ContentType="application/json")
    payload = [k for k in plan["upload"] if Path(k).name != "manifest.json"]
    with ThreadPoolExecutor(max_workers=8) as pool:
        list(pool.map(upload, payload))
    for key in plan["upload"]:
        if key.endswith("/manifest.json"):
            upload(key)
    if "manifest.json" in plan["upload"]:
        upload("manifest.json")
    for name in ("index.html", "world_manifest.json"):
        s3.put_object(Bucket=bucket, Key=f"{prefix}/maps/{name}",
                      Body=(output.parent / name).read_bytes(), ContentType=mimetypes.guess_type(name)[0])
    s3.put_object(Bucket=bucket, Key=state_key,
                  Body=json.dumps(plan).encode(), ContentType="application/json")


def main():
    import sys
    if sys.argv[1:2] == ["--automatic"]:
        import automatic
        automatic.main(sys.modules[__name__], sys.argv[2:])
        return
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("world", type=component)
    parser.add_argument("snapshot", help="unique restic ID or prefix")
    parser.add_argument("--all-snapshot", action="store_true",
                        help="select a snapshot tagged all and restore only this world's inputs")
    parser.add_argument("--webp", action="store_true",
                        help="override imageformat in the scratch copy for legacy JPEG snapshots")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--export", type=Path, help="save local output in a new directory")
    mode.add_argument("--publish", metavar="BUCKET", help="publish to an isolated S3 test prefix")
    parser.add_argument("--run", type=component, help="persistent test namespace under map-builder-test/")
    parser.add_argument("--previous", type=Path, help="previous local plan for comparison")
    args = parser.parse_args()
    if bool(args.publish) != bool(args.run) or (args.publish and args.previous):
        parser.error("--publish requires --run and uses its own previous plan")
    if args.run == "automatic":
        parser.error("automatic is reserved for coordinated runs")
    snapshot = select_snapshot("all" if args.all_snapshot else args.world, args.snapshot)
    print("Rendering", args.world, snapshot["id"], snapshot["time"])
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        output = render(work, args.world, snapshot, *restore(work, args.world, snapshot, args.webp))
        previous = args.previous
        siblings = []
        if args.publish:
            import boto3
            s3 = boto3.client("s3")
            prefix = f"map-builder-test/{args.run}"
            state = get_object(s3, args.publish, f"{prefix}/state/{args.world}.json")
            if state is not None:
                previous = work / "previous.json"
                previous.write_bytes(state)
            index = get_object(s3, args.publish, f"{prefix}/maps/world_manifest.json")
            if index is not None:
                siblings = json.loads(index)
        build_index(output, siblings)
        plan = plan_upload(output, previous)
        plan["snapshot"] = snapshot["id"]
        if args.webp:
            plan["imageformat_override"] = "webp"
        print(len(plan["upload"]), "uploads,", plan["upload_bytes"], "bytes")
        if args.export:
            args.export.mkdir()
            shutil.copytree(output.parent, args.export / "maps")
            (args.export / "plan.json").write_text(json.dumps(plan))
        elif args.publish:
            publish(s3, args.publish, prefix, output, plan)


if __name__ == "__main__":
    main()
