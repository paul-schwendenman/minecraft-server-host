import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import run


class Store:
    def __init__(self, fail=None):
        self.keys = []
        self.data = {}
        self.fail = fail

    def put_object(self, Bucket, Key, Body, ContentType):
        if Key == self.fail:
            raise OSError("upload interrupted")
        self.keys.append(Key)
        self.data[Key] = Body if isinstance(Body, bytes) else Body.read()


class BuilderTest(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.output = Path(temp.name) / "default"
        (self.output / "base").mkdir(parents=True)
        self.plan = {"upload": ["manifest.json", "base/manifest.json", "base/tile.webp"],
                     "sha256": {"base/tile.webp": "digest"}}
        for name in self.plan["upload"]:
            (self.output / name).write_bytes(b"data")
        for name in ("index.html", "world_manifest.json"):
            (self.output.parent / name).write_bytes(b"index")

    def test_publish_order(self):
        store = Store()
        run.publish(store, "test", "isolated", self.output, self.plan)
        self.assertEqual(store.keys, [
            "isolated/state/default.json",
            "isolated/maps/default/base/tile.webp",
            "isolated/maps/default/base/manifest.json",
            "isolated/maps/default/manifest.json",
            "isolated/maps/index.html",
            "isolated/maps/world_manifest.json",
            "isolated/state/default.json",
        ])
        self.assertEqual(json.loads(store.data[store.keys[-1]]), self.plan)

    def test_interrupted_upload_invalidates_previous_inventory(self):
        store = Store("isolated/maps/default/base/tile.webp")
        with self.assertRaises(OSError):
            run.publish(store, "test", "isolated", self.output, self.plan)
        self.assertEqual(store.keys, ["isolated/state/default.json"])
        self.assertEqual(json.loads(store.data[store.keys[0]]), {"sha256": {}})

    def test_interrupted_index_upload_retries_before_committing_state(self):
        store = Store("isolated/maps/world_manifest.json")
        state = "isolated/state/default.json"
        with self.assertRaises(OSError):
            run.publish(store, "test", "isolated", self.output, self.plan)
        self.assertEqual(json.loads(store.data[state]), {"sha256": {}})
        self.assertEqual(store.keys[-1], "isolated/maps/index.html")
        store.fail = None
        run.publish(store, "test", "isolated", self.output, self.plan)
        self.assertEqual(store.keys[-2:], ["isolated/maps/world_manifest.json", state])
        self.assertEqual(json.loads(store.data[state]), self.plan)

    @patch("run.subprocess.run")
    def test_sibling_preserved_and_incomplete_index_rejected(self, command):
        previous = [{"world": "other", "maps": [{"name": "overworld"}]}, {"world": "default"}]
        (self.output.parent / "world_manifest.json").write_text('[{"world":"default"}]')
        with self.assertRaisesRegex(ValueError, "Incomplete"):
            run.build_index(self.output, previous)
        self.assertTrue((self.output.parent / "other/overworld").is_dir())
        self.assertEqual((self.output / "manifest.json").read_bytes(), b"data")
        command.assert_called_once()

    @patch("run.subprocess.check_output")
    def test_pin_snapshot(self, command):
        command.return_value = b'[{"id":"abc"},{"id":"abd"}]'
        with self.assertRaises(ValueError):
            run.select_snapshot("default", "ab")
        self.assertEqual(run.select_snapshot("default", "abc"), {"id": "abc"})

    def test_restore_selects_only_requested_world_and_config(self):
        cmd = run.restore_command({"id": "abc"}, "default", "/restore")
        self.assertEqual(cmd[3:], [
            "restore", "abc", "--target", "/restore",
            "--include", "/srv/minecraft-server/default/world",
            "--include", "/srv/minecraft-server/default/map-config.yml",
        ])

    def test_invalid_names(self):
        for name in ("", "..", "../other", "bad/path", "*"):
            with self.assertRaises(ValueError):
                run.component(name)
