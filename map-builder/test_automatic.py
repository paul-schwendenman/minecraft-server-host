from argparse import Namespace
import json
from unittest import TestCase
from unittest.mock import Mock, patch

from automatic import coordinate, latest, process_worlds, update


class Selection(TestCase):
    def test_latest_by_tag_and_path(self):
        old = dict(tags=["default"], paths=["/srv/minecraft-server/default/world"],
                   time="2026-01-01T08:30:00Z", id="a")
        new = dict(old, time="2026-01-01T04:00:00-05:00", id="b")
        rows = [dict(old, tags=None), new, old, dict(new, tags=["all"], id="c"), dict(new, paths=["/"], id="d")]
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

    def test_failed_and_missing_worlds_do_not_starve_healthy_worlds(self):
        def row(world, snapshot):
            return dict(tags=[world], paths=[f"/srv/minecraft-server/{world}/world"],
                        time="2026-01-01T08:30:00Z", id=snapshot)

        first = [row("bad", "a"), row("ok", "b")]
        second = [row("bad", "a"), row("ok", "c")]
        snapshots = Mock(side_effect=[first, second, second])
        build = Mock(side_effect=[OSError("restore failed"), None, None])
        with self.assertRaisesRegex(RuntimeError, "missing: .*bad: restore failed"):
            process_worlds(["missing", "bad", "ok"], snapshots, build)
        self.assertEqual([(c.args[0], c.args[1]["id"]) for c in build.call_args_list],
                         [("bad", "a"), ("ok", "b"), ("ok", "c")])

    def test_new_snapshot_can_recover_failed_world(self):
        a = dict(tags=["w"], paths=["/srv/minecraft-server/w/world"],
                 time="2026-01-01T08:30:00Z", id="a")
        b = dict(a, id="b")
        build = Mock(side_effect=[ValueError("bad config"), None])
        process_worlds(["w"], Mock(side_effect=[[a], [a, b], [b]]), build)
        self.assertEqual(build.call_count, 2)


class Coordination(TestCase):
    request = dict(image="v1", webp=True, legacy=None, worlds=["default"])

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
                coordinate(self.read, self.swap, lambda _: False, "second", duplicate, self.request)
            return self.swap(version, replacement)

        coordinate(self.read, race, lambda _: False, "first", process, self.request)
        duplicate.assert_not_called()
        self.assertEqual(process.call_count, 2)
        self.assertEqual(self.record, {})

    def test_stopped_owner_recovered_after_failure(self):
        with self.assertRaises(OSError):
            coordinate(self.read, self.swap, lambda _: False, "first", Mock(side_effect=OSError), self.request)
        self.assertEqual(self.record, {})
        self.record = {"owner": "first", "pending": False}
        process = Mock()
        coordinate(self.read, self.swap, lambda owner: owner == "first", "retry", process, self.request)
        process.assert_called_once()
        self.assertEqual(self.record, {})

    @patch("automatic.time.sleep")
    def test_incompatible_requests_wait_and_run(self, sleep):
        for change in [dict(image="v2"), dict(webp=False), dict(legacy="other"),
                       dict(worlds=["default", "new"]), None]:
            self.record = dict(owner="first", pending=False)
            if change:
                self.record["request"] = dict(self.request, **change)
            sleep.side_effect = lambda _: self.record.clear()
            process = Mock()
            coordinate(self.read, self.swap, lambda _: False, "second", process, self.request)
            process.assert_called_once()
            self.assertEqual(self.record, {})
        self.assertEqual(sleep.call_count, 5)

    def test_pending_rescan_survives_failed_pass(self):
        def fail():
            coordinate(self.read, self.swap, lambda _: False, "second", Mock(), self.request)
            raise ValueError("first pass failed")

        passes = iter([fail, lambda: None])
        coordinate(self.read, self.swap, lambda _: False, "first", lambda: next(passes)(), self.request)
        self.assertEqual(self.record, {})
        self.assertEqual(list(passes), [])
