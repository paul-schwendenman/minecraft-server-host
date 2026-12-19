"""Serialize automatic test runs and compare the latest per-world backups."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import tempfile
from urllib.request import urlopen

PREFIX = "map-builder-test/automatic"
LOCK = PREFIX + "/owner.json"


def latest(rows, world):
    required = f"/srv/minecraft-server/{world}/world"
    candidates = [row for row in rows if world in row.get("tags", [])
                  and required in row["paths"]]
    if not candidates:
        raise ValueError(f"No per-world backup for {world}")
    return max(candidates, key=lambda row: (datetime.fromisoformat(
        row["time"].replace("Z", "+00:00")), row["id"]))


def update(run, s3, args, world, snapshot):
    key = f"{PREFIX}/state/{world}.json"
    previous = run.get_object(s3, args.bucket, key)
    state = json.loads(previous) if previous else {}
    recipe = {"image": args.image, "webp": args.webp, "legacy": args.legacy}
    comparable = bool(state.get("sha256")) and state.get("recipe") == recipe
    if comparable and state.get("checked") == snapshot["id"]:
        print(world, "already checked", snapshot["id"])
        return
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        worlds, names = run.restore(work, world, snapshot, args.webp, args.legacy)
        digest = subprocess.check_output(["minecraftctl", "map", "input-hash", world,
                                          "--worlds-dir", worlds], text=True).strip()
        if comparable and state.get("inputs") == digest:
            print(world, "unchanged render inputs", snapshot["id"])
            state["checked"] = snapshot["id"]
            s3.put_object(Bucket=args.bucket, Key=key, Body=json.dumps(state).encode(),
                          ContentType="application/json")
            return
        output = run.render(work, world, snapshot, worlds, names)
        index = run.get_object(s3, args.bucket, f"{PREFIX}/maps/world_manifest.json")
        run.build_index(output, json.loads(index) if index is not None else [])
        baseline = None
        if previous:
            baseline = work / "previous.json"
            baseline.write_bytes(previous)
        plan = run.plan_upload(output, baseline)
        plan.update(recipe=recipe, inputs=digest, checked=snapshot["id"], snapshot=snapshot["id"])
        print(world, snapshot["id"], len(plan["upload"]), "uploads,", plan["upload_bytes"], "bytes")
        run.publish(s3, args.bucket, PREFIX, output, plan)


def coordinate(read, swap, stopped, owner, process):
    """A competing task requests a rescan by conditionally updating the owner's record."""
    while True:
        record, version = read()
        active = record.get("owner")
        if active and active != owner and not stopped(active):
            if swap(version, {"owner": active, "pending": True}):
                print("Requested rescan from", active)
                return
        elif swap(version, {"owner": owner, "pending": False}):
            break

    while True:
        process()
        while True:
            record, version = read()
            if record["owner"] != owner:
                raise RuntimeError("Lost publication lock")
            if record["pending"]:
                if swap(version, {"owner": owner, "pending": False}):
                    break
            elif swap(version, {}):
                return


def main(run, argv):
    import boto3
    from botocore.exceptions import ClientError

    parser = argparse.ArgumentParser()
    parser.add_argument("worlds", nargs="+", type=run.component)
    parser.add_argument("--bucket", required=True)
    parser.add_argument("--image", required=True)
    parser.add_argument("--legacy", help="Pinned all snapshot for legacy test configuration")
    parser.add_argument("--webp", action="store_true")
    args = parser.parse_args(argv)
    with urlopen(os.environ["ECS_CONTAINER_METADATA_URI_V4"] + "/task", timeout=5) as response:
        task = json.load(response)
    s3 = boto3.client("s3")
    ecs = boto3.client("ecs")

    last_write = None

    def read():
        nonlocal last_write
        try:
            result = s3.get_object(Bucket=args.bucket, Key=LOCK)
        except s3.exceptions.NoSuchKey:
            return {}, None
        last_write = result["LastModified"]
        return json.loads(result["Body"].read()), result["ETag"]

    def swap(version, record):
        condition = {"IfMatch": version} if version else {"IfNoneMatch": "*"}
        try:
            s3.put_object(Bucket=args.bucket, Key=LOCK, Body=json.dumps(record).encode(),
                          ContentType="application/json", **condition)
        except ClientError as exc:
            if exc.response["ResponseMetadata"]["HTTPStatusCode"] in (409, 412):
                return False
            raise
        return True

    def stopped(arn):
        result = ecs.describe_tasks(cluster=task["Cluster"], tasks=[arn])
        if result["tasks"]:
            return result["tasks"][0]["lastStatus"] == "STOPPED"
        if result["failures"] and result["failures"][0]["reason"] == "MISSING":
            # ECS discoveries are eventually consistent. Never steal a fresh lock.
            if (datetime.now(timezone.utc) - last_write).total_seconds() > 300:
                return True
        raise RuntimeError("Could not determine owner status")

    def process():
        seen = {}
        while True:
            rows = json.loads(subprocess.check_output(run.restic("snapshots", "--json")))
            selected = {world: latest(rows, world) for world in args.worlds}
            if all(seen.get(world) == s["id"] for world, s in selected.items()):
                return
            for world, snapshot in selected.items():
                if seen.get(world) != snapshot["id"]:
                    update(run, s3, args, world, snapshot)
                    seen[world] = snapshot["id"]

    coordinate(read, swap, stopped, task["TaskARN"], process)
