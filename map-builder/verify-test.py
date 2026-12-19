"""Check a completed manual publish using the AWS CLI and test Terraform output."""
import argparse
import hashlib
import json
from pathlib import PurePosixPath
import subprocess
import sys

from run import component


def verify(bucket, namespace, world):
    prefix = f"map-builder-test/{namespace}/"
    root = f"maps/{world}/"

    def read(key):
        return subprocess.check_output(["aws", "s3", "cp", f"s3://{bucket}/{prefix}{key}",
                                        "-", "--only-show-errors"])

    plan = json.loads(read(f"state/{world}.json"))
    hashes = plan["sha256"]
    if not hashes:
        raise ValueError("Publication incomplete")
    files = json.loads(subprocess.check_output([
        "aws", "s3api", "list-objects-v2", "--bucket", bucket, "--prefix", prefix + root,
        "--query", "Contents[].Key", "--output", "json",
    ]))
    uploaded = {name.removeprefix(prefix + root) for name in files}
    missing = hashes.keys() - uploaded
    if missing:
        raise ValueError(f"Missing {len(missing)} objects including {min(missing)}")

    def checked(key):
        data = read(root + key)
        if hashlib.sha256(data).hexdigest() != hashes[key]:
            raise ValueError(f"Incorrect hash for {key}")
        return data

    index = json.loads(read("maps/world_manifest.json"))
    manifest = json.loads(checked("manifest.json"))
    if manifest not in index or manifest["world"] != world:
        raise ValueError("Aggregate and world manifests disagree")
    html = read("maps/index.html")
    for entry in manifest["maps"]:
        name = component(entry["name"])
        if f"./{world}/{name}/".encode() not in html:
            raise ValueError(f"Missing {name} in HTML index")
        checked(f"{name}/manifest.json")
        checked(f"{name}/preview.png")
        tiles = sorted(key for key in hashes if key.startswith(f"{name}/tiles/")
                       and PurePosixPath(key).suffix in (".webp", ".jpg", ".jpeg", ".png"))
        checked(tiles[len(tiles) // 2])
        print(name, len(tiles), "tiles")
    print(plan["snapshot"], len(hashes), "files,", len(plan["upload"]), "uploads,",
          plan["upload_bytes"], "bytes,", len(uploaded - hashes.keys()), "older objects")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("world", type=component)
    parser.add_argument("namespace", type=component)
    args = parser.parse_args()
    verify(json.load(sys.stdin)["bucket"], args.namespace, args.world)
