#!/usr/bin/env python3
"""Remove a deleted project's old S3 versions now, instead of when they expire.

  APP2IT_ENV=prod scripts/purge-project.py prj_1a2b3c4d5e6f7a8b            # show what would go
  APP2IT_ENV=prod scripts/purge-project.py prj_1a2b3c4d5e6f7a8b --confirm  # remove it for good

Deleting a project leaves old versions of its release bundles, page files and
repository backups in S3 for about 30 days. The control plane can't remove them, so that
someone who takes it over can't destroy backups. This script uses your own
access instead:

- `app2it`, signed in as a platform admin, to look the project up;
- AWS credentials with s3:ListBucketVersions and s3:DeleteObjectVersion on the
  installation's bundle, page and repository backup buckets.

It can't touch Aurora's backups, which keep a deleted database for 7 days.
"""
import argparse
import json
import os
import re
import subprocess
import sys
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def fail(message):
    raise SystemExit(f"purge-project: {message}")


def run(*command, stdin=None):
    done = subprocess.run(command, input=stdin, capture_output=True, text=True, cwd=ROOT)
    if done.returncode != 0:
        fail(f"{' '.join(command[:3])} failed: {done.stderr.strip() or done.stdout.strip()}")
    return done.stdout


def when(text):
    """An RFC 3339 time; Go prints up to nine decimals, Python takes six."""
    text = re.sub(r"(\.\d{6})\d+", r"\1", text.replace("Z", "+00:00"))
    return datetime.fromisoformat(text)


def find_project(project_id, deleted, live):
    """The deleted project, or a refusal that says why it can't be purged."""
    if any(p["id"] == project_id for p in live):
        fail(f"{project_id} is not deleted")
    project = next((p for p in deleted if p["id"] == project_id), None)
    if project is None:
        fail(f"no deleted project has the ID {project_id}; see `app2it admin projects --deleted`")
    if not project.get("cleaned_at"):
        fail(f"{project['slug']} is still being cleaned up; try again in about 10 minutes")
    # Repository backups are stored by name. Older versions of app2it let a new
    # project take the name before cleanup ended, so their versions can overlap.
    start, end = when(project["created_at"]), when(project["cleaned_at"])
    for other in [p for p in deleted if p["id"] != project_id] + live:
        if other["slug"] != project["slug"]:
            continue
        other_end = when(other["cleaned_at"]) if other.get("cleaned_at") else None
        if when(other["created_at"]) <= end and (other_end is None or other_end >= start):
            fail(f"{other['id']} had the name {project['slug']} at the same time, so their backups can't be told apart. "
                 "Leave them to expire")
    return project


def versions(bucket, prefix):
    """Every version and delete marker under prefix."""
    page = json.loads(run("aws", "s3api", "list-object-versions", "--bucket", bucket, "--prefix", prefix, "--output", "json") or "{}")
    return page.get("Versions") or [], page.get("DeleteMarkers") or []


def select(project, env):
    """(bucket, versions, delete markers) of this project only."""
    out = []
    prefix = project["id"] + "/"
    for bucket in filter(None, (env["AWS_ARTIFACT_BUCKET"], env.get("AWS_PAGES_BUCKET"))):
        found, markers = versions(bucket, prefix)
        out.append((bucket, [v for v in found if v["Key"].startswith(prefix)], [m for m in markers if m["Key"].startswith(prefix)]))
    backup_bucket = env.get("GIT_BACKUP_BUCKET")
    if backup_bucket:
        key = f"repos/{project['slug']}.tar.gz"
        start, end = when(project["created_at"]), when(project["cleaned_at"])

        def ours(item):
            return item["Key"] == key and start <= when(item["LastModified"]) <= end

        found, markers = versions(backup_bucket, key)
        # Another project had this name before. Without our marker its old
        # backup would be current again, so the marker stays.
        others = any(v["Key"] == key and not ours(v) for v in found)
        out.append((backup_bucket, [v for v in found if ours(v)], [] if others else [m for m in markers if ours(m)]))
    for bucket, found, _ in out:
        if any(v.get("IsLatest") for v in found):
            fail(f"{bucket} still has a current copy, so cleanup did not finish. Nothing was removed")
    return out


def delete(bucket, items):
    for i in range(0, len(items), 1000):  # S3's limit for one request
        batch = {"Quiet": True, "Objects": [{"Key": v["Key"], "VersionId": v["VersionId"]} for v in items[i:i + 1000]]}
        out = run("aws", "s3api", "delete-objects", "--bucket", bucket, "--delete", "file:///dev/stdin", "--output", "json", stdin=json.dumps(batch))
        errors = json.loads(out).get("Errors") if out.strip() else None
        if errors:
            fail(f"{bucket}: {len(errors)} versions were refused, first {errors[0].get('Code')}: {errors[0].get('Message')}")


def tf_output(name):
    return run("bash", "-c", '. scripts/tf-env.sh && require_account && tf_out "$1"', "tf_out", name).strip()


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("project_id")
    parser.add_argument("--confirm", action="store_true", help="remove the versions; without it, only list them")
    args = parser.parse_args()
    if not re.fullmatch(r"prj_[a-z0-9]+", args.project_id):
        fail("give the project's ID, such as prj_1a2b3c4d5e6f7a8b; see `app2it admin projects --deleted`")
    deleted = json.loads(run("app2it", "admin", "projects", "--deleted", "--json"))
    live = json.loads(run("app2it", "admin", "projects", "--json"))
    project = find_project(args.project_id, deleted, live)
    env = dict(line.split("=", 1) for line in tf_output("control_plane_env").splitlines() if "=" in line)
    selected = select(project, env)

    print(f"{project['slug']} ({project['id']}), deleted {project['deleted_at'][:10]}:")
    for bucket, found, markers in selected:
        size = sum(v.get("Size") or 0 for v in found)
        print(f"  {bucket}: {len(found)} old versions ({size / 1e6:.1f} MB), {len(markers)} delete markers")
    if not any(found or markers for _, found, markers in selected):
        print("Nothing is left to remove.")
        return
    if not args.confirm:
        print("Nothing was removed. Run it again with --confirm to remove these versions. That can't be undone.")
        return
    for bucket, found, markers in selected:
        # Versions first: without its marker, a version would be current again.
        delete(bucket, found)
        delete(bucket, markers)
    if any(found or markers for _, found, markers in select(project, env)):
        fail("some versions are still there; run it again")
    print("Removed. Aurora's backups keep a deleted database for up to 7 days after it was destroyed.")


if __name__ == "__main__":
    main()
