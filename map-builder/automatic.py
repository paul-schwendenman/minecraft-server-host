"""Serialize automatic test runs and compare the latest per-world backups."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
from urllib.request import urlopen

PREFIX = "map-builder-test/automatic"
LOCK = PREFIX + "/owner.json"


def latest(rows, world):
    required = f"/srv/minecraft-server/{world}/world"
    candidates = [row for row in rows if world in (row.get("tags") or [])
                  and required in (row.get("paths") or [])]
    if not candidates:
        raise ValueError(f"No per-world backup for {world}")
    return max(candidates, key=lambda row: (datetime.fromisoformat(
        row["time"].replace("Z", "+00:00")), row["id"]))


def recipe(args):
    return {"image": args.image, "webp": args.webp, "legacy": args.legacy}


def update(run, s3, args, world, snapshot):
    key = f"{PREFIX}/state/{world}.json"
    previous = run.get_object(s3, args.bucket, key)
    state = json.loads(previous) if previous else {}
    comparable = bool(state.get("sha256")) and state.get("recipe") == recipe(args)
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
        plan.update(recipe=recipe(args), inputs=digest, checked=snapshot["id"], snapshot=snapshot["id"])
        print(world, snapshot["id"], len(plan["upload"]), "uploads,", plan["upload_bytes"], "bytes")
        run.publish(s3, args.bucket, PREFIX, output, plan)


def process_worlds(worlds, snapshots, build):
    """Try each snapshot once per pass, including when other worlds fail."""
    attempted, failures = {}, {}
    while True:
        rows = snapshots()
        changed = False
        for world in worlds:
            try:
                snapshot = latest(rows, world)
                if attempted.get(world) == snapshot["id"]:
                    continue
                attempted[world] = snapshot["id"]
                changed = True
                build(world, snapshot)
                failures.pop(world, None)
            except Exception as error:
                failures[world] = str(error)
        if not changed:
            break
    if failures:
        raise RuntimeError("; ".join(f"{world}: {error}" for world, error in failures.items()))


def coordinate(read, swap, stopped, owner, process, request):
    """Only owners running the same recipe and world list can accept a rescan."""
    claim = {"owner": owner, "pending": False, "request": request}
    while True:
        record, version = read()
        active = record.get("owner")
        if active and active != owner and not stopped(active):
            if record.get("request") != request:
                # Includes owners from before request tracking. The workflow
                # timeout bounds the wait if the owner stops making progress.
                time.sleep(15)
                continue
            if swap(version, dict(record, pending=True)):
                print("Requested rescan from", active)
                return
        elif swap(version, claim):
            break

    while True:
        failure = None
        try:
            process()
        except Exception as error:
            # A concurrent stop may have supplied the missing snapshot.
            # Honor an accepted rescan even if this pass failed.
            failure = error
            print("Automatic pass failed:", error)
        while True:
            record, version = read()
            if record.get("owner") != owner:
                raise RuntimeError("Lost publication lock")
            if record["pending"]:
                if swap(version, claim):
                    break
            elif swap(version, {}):
                if failure is not None:
                    raise failure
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

    def snapshots():
        return json.loads(subprocess.check_output(run.restic("snapshots", "--json")))

    def process():
        process_worlds(args.worlds, snapshots,
                       lambda world, snapshot: update(run, s3, args, world, snapshot))

    request = dict(recipe(args), worlds=sorted(set(args.worlds)))
    coordinate(read, swap, stopped, task["TaskARN"], process, request)
