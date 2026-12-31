"""scripts/purge-project.py with a fake S3; run with python3 -m unittest discover -s scripts."""
import importlib.util
import io
import json
import sys
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest import mock

spec = importlib.util.spec_from_file_location("purge_project", Path(__file__).with_name("purge-project.py"))
purge = importlib.util.module_from_spec(spec)
spec.loader.exec_module(purge)


def project(pid="prj_a", created="2026-12-01T10:00:00.123456789Z", cleaned="2026-12-10T10:00:00Z", slug="shop"):
    out = {"id": pid, "slug": slug, "created_at": created, "deleted_at": "2026-12-10T09:50:00Z"}
    if cleaned:
        out["cleaned_at"] = cleaned
    return out


class FakeS3:
    """Two versioned buckets, with S3's rule for which version is current."""

    def __init__(self, deleted, live=()):
        self.deleted, self.live, self.items, self.requests = list(deleted), list(live), [], []

    def put(self, bucket, key, day, marker=False):
        self.items.append({"Bucket": bucket, "Key": key, "VersionId": f"v{len(self.items)}", "Marker": marker,
                           "LastModified": f"2026-{day}+00:00", "Size": 10})

    def current(self, bucket, key):
        """The version ID a reader gets, or None behind a delete marker."""
        found = sorted((i for i in self.items if (i["Bucket"], i["Key"]) == (bucket, key)), key=lambda i: i["LastModified"])
        return found[-1]["VersionId"] if found and not found[-1]["Marker"] else None

    def run(self, *command, stdin=None):
        if command[0] == "app2it":
            return json.dumps(self.deleted if "--deleted" in command else self.live)
        if command[0] == "bash":
            return "AWS_ARTIFACT_BUCKET=bundles\nAWS_PAGES_BUCKET=pages\nGIT_BACKUP_BUCKET=backups\n"
        bucket = command[command.index("--bucket") + 1]
        if command[2] == "list-object-versions":
            prefix = command[command.index("--prefix") + 1]
            found = [dict(i, IsLatest=self.current(bucket, i["Key"]) == i["VersionId"]) for i in self.items
                     if i["Bucket"] == bucket and i["Key"].startswith(prefix)]
            return json.dumps({"Versions": [i for i in found if not i["Marker"]], "DeleteMarkers": [i for i in found if i["Marker"]]})
        assert command[2] == "delete-objects", command
        gone = {(o["Key"], o["VersionId"]) for o in json.loads(stdin)["Objects"]}
        self.requests.append(gone)
        self.items = [i for i in self.items if i["Bucket"] != bucket or (i["Key"], i["VersionId"]) not in gone]
        return ""

    def purge(self, *args):
        out = io.StringIO()
        with mock.patch.object(purge, "run", self.run), mock.patch.object(sys, "argv", ["purge-project.py", *args]), redirect_stdout(out):
            purge.main()
        return out.getvalue()


KEY = "repos/shop.tar.gz"


class PurgeProject(unittest.TestCase):
    def s3(self, *others, live=()):
        s3 = FakeS3([project(), *others], live)
        s3.put("bundles", "prj_a/dep_1.zip", "12-02T10:00:00")
        s3.put("bundles", "prj_a/dep_1.zip", "12-10T09:55:00", marker=True)
        s3.put("bundles", "prj_ab/dep_9.zip", "12-02T10:00:00")
        s3.put("pages", "prj_a/live.html", "12-02T10:00:00")
        s3.put("pages", "prj_a/live.html", "12-10T09:55:00", marker=True)
        s3.put("backups", KEY, "12-02T10:00:00")
        s3.put("backups", KEY, "12-03T10:00:00")
        s3.put("backups", KEY, "12-10T09:55:00", marker=True)
        s3.put("backups", "repos/shop.tar.gz.other", "12-02T10:00:00")
        return s3

    def left(self, s3):
        return sorted((i["Key"], i["LastModified"][5:10]) for i in s3.items)

    def test_lists_first_and_removes_only_with_confirm(self):
        s3 = self.s3()
        out = s3.purge("prj_a")
        self.assertIn("backups: 2 old versions", out)
        self.assertIn("pages: 1 old versions", out)
        self.assertIn("Nothing was removed", out)
        self.assertEqual(s3.requests, [])
        self.assertIn("Removed.", s3.purge("prj_a", "--confirm"))
        self.assertEqual(self.left(s3), [("prj_ab/dep_9.zip", "12-02"), ("repos/shop.tar.gz.other", "12-02")])
        self.assertIn("Nothing is left", s3.purge("prj_a", "--confirm"))

    def test_keeps_a_later_project_with_the_same_name(self):
        s3 = self.s3(live=[project("prj_b", created="2026-12-11T10:00:00Z", cleaned=None)])
        s3.put("backups", KEY, "12-12T10:00:00")
        s3.purge("prj_a", "--confirm")
        self.assertIn((KEY, "12-12"), self.left(s3))
        self.assertIsNotNone(s3.current("backups", KEY))

    def test_never_revives_an_earlier_project_with_the_same_name(self):
        s3 = self.s3(project("prj_0", created="2026-11-01T10:00:00Z", cleaned="2026-11-20T10:00:00Z"))
        s3.put("backups", KEY, "11-02T10:00:00")
        s3.purge("prj_a", "--confirm")
        self.assertIsNone(s3.current("backups", KEY))
        self.assertEqual([k for k in self.left(s3) if k[0] == KEY], [(KEY, "11-02"), (KEY, "12-10")])
        self.assertIn("Nothing is left", s3.purge("prj_a", "--confirm"))

    def refused(self, s3, *args):
        with self.assertRaises(SystemExit) as stop:
            s3.purge(*args)
        self.assertEqual(s3.requests, [])
        return str(stop.exception)

    def test_refuses(self):
        self.assertIn("is not deleted", self.refused(FakeS3([], [project()]), "prj_a", "--confirm"))
        self.assertIn("no deleted project", self.refused(FakeS3([]), "prj_a", "--confirm"))
        self.assertIn("still being cleaned up", self.refused(FakeS3([project(cleaned=None)]), "prj_a", "--confirm"))
        self.assertIn("give the project's ID", self.refused(self.s3(), "shop", "--confirm"))
        overlap = project("prj_b", created="2026-12-10T09:58:00Z", cleaned=None)
        self.assertIn("at the same time", self.refused(self.s3(live=[overlap]), "prj_a", "--confirm"))
        unfinished = self.s3()
        unfinished.put("bundles", "prj_a/dep_2.zip", "12-05T10:00:00")
        self.assertIn("still has a current copy", self.refused(unfinished, "prj_a", "--confirm"))


if __name__ == "__main__":
    unittest.main()
