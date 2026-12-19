from argparse import Namespace
import json
from unittest import TestCase
from unittest.mock import Mock, patch

from automatic import coordinate, latest, update


class Selection(TestCase):
    def test_latest_by_tag_and_path(self):
        old = dict(tags=["default"], paths=["/srv/minecraft-server/default/world"],
                   time="2026-01-01T08:30:00Z", id="a")
        new = dict(old, time="2026-01-01T04:00:00-05:00", id="b")
        rows = [new, old, dict(new, tags=["all"], id="c"), dict(new, paths=["/"], id="d")]
        self.assertEqual(latest(rows, "default"), new)
        with self.assertRaises(ValueError):
            latest(rows, "absent")

    @patch("automatic.subprocess.check_output", return_value="unchanged")
    def test_skip_and_invalidation(self, command):
        args = Namespace(image="v1", webp=True, legacy=None, bucket="bucket")
        run, s3 = Mock(), Mock()
        state = dict(checked="a", snapshot="a", inputs="unchanged", sha256={"tile": "hash"},
                     recipe=dict(image="v1", webp=True, legacy=None))
        run.get_object.side_effect = lambda _, bucket, key: json.dumps(state).encode() if "/state/" in key else None
        run.restore.return_value = ("/worlds", {"overworld"})
        update(run, s3, args, "default", {"id": "a"})
        run.restore.assert_not_called()
        update(run, s3, args, "default", {"id": "b"})
        run.render.assert_not_called()
        saved = json.loads(s3.put_object.call_args.kwargs["Body"])
        self.assertEqual((saved["checked"], saved["snapshot"]), ("b", "a"))
        run.plan_upload.return_value = dict(upload=[], upload_bytes=0)
        args.image = "v2"
        update(run, s3, args, "default", {"id": "a"})
        run.publish.assert_called_once()


class Coordination(TestCase):
    def setUp(self):
        self.record = {}

    def read(self):
        return self.record, self.record.copy()

    def swap(self, version, replacement):
        if version != self.record:
            return False
        self.record = replacement
        return True

    def test_duplicate_during_release_requests_rescan(self):
        duplicate = Mock()
        process = Mock()

        def race(version, replacement):
            if not replacement and process.call_count == 1 and not self.record["pending"]:
                coordinate(self.read, self.swap, lambda _: False, "second", duplicate)
            return self.swap(version, replacement)

        coordinate(self.read, race, lambda _: False, "first", process)
        duplicate.assert_not_called()
        self.assertEqual(process.call_count, 2)
        self.assertEqual(self.record, {})

    def test_stopped_owner_recovered_after_failure(self):
        with self.assertRaises(OSError):
            coordinate(self.read, self.swap, lambda _: False, "first", Mock(side_effect=OSError))
        process = Mock()
        coordinate(self.read, self.swap, lambda owner: owner == "first", "retry", process)
        process.assert_called_once()
        self.assertEqual(self.record, {})
