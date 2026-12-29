"""The release unpacking step of scripts/install-control-plane.sh, run from the
script itself so the test can't drift from what hosts execute."""
import hashlib
import io
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("install-control-plane.sh").read_text()
UNPACK = re.search(r'"\$working_dir/release\.tar\.gz".*?<<\'PY\'\n(.*?)\nPY\n', SCRIPT, re.S).group(1)
CONFIGURE = re.search(r'python3 - "\$config_secret" .*?<<\'PY\'\n(.*?)\nPY\n', SCRIPT, re.S).group(1)


def release(path, files, sums=None):
    """Write a release tarball of files, with a matching SHA256SUMS by default."""
    if sums is None:
        sums = "".join(f"{hashlib.sha256(body).hexdigest()}  {name}\n" for name, body in files
                       if name in ("control-plane", "git-server", "gitleaks", "build-agent", "osv-scanner"))
    with tarfile.open(path, "w:gz") as archive:
        for name, body in files + [("SHA256SUMS", sums.encode())]:
            info = tarfile.TarInfo(name)
            info.size = len(body)
            archive.addfile(info, io.BytesIO(body))
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


BASE = [("control-plane", b"cp"), ("git-server", b"git")]
WITH_SCANNER = BASE + [("gitleaks", b"scanner")]
WITH_AGENT = WITH_SCANNER + [("build-agent", b"agent")]
WITH_OSV = WITH_AGENT + [("osv-scanner", b"osv")]


class UnpackRelease(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        self.artifact = self.tmp / "release.tar.gz"
        self.dest = self.tmp / "release"

    def unpack(self, digest):
        return subprocess.run([sys.executable, "-I", "-c", UNPACK, str(self.artifact), digest, str(self.dest)],
                              capture_output=True, text=True)

    def test_release_with_scanner(self):
        result = self.unpack(release(self.artifact, WITH_SCANNER))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.dest / "gitleaks").read_bytes(), b"scanner")
        self.assertTrue((self.dest / "gitleaks").stat().st_mode & 0o111)

    def test_release_with_build_agent(self):
        result = self.unpack(release(self.artifact, WITH_AGENT))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.dest / "build-agent").read_bytes(), b"agent")
        self.assertTrue((self.dest / "build-agent").stat().st_mode & 0o055 == 0o055)

    def test_release_with_dependency_scanner(self):
        result = self.unpack(release(self.artifact, WITH_OSV))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.dest / "osv-scanner").read_bytes(), b"osv")
        self.assertTrue((self.dest / "osv-scanner").stat().st_mode & 0o055 == 0o055)

    def test_rejects_tampered_dependency_scanner(self):
        sums = "".join(f"{hashlib.sha256(b).hexdigest()}  {n}\n" for n, b in WITH_AGENT) + "0" * 64 + "  osv-scanner\n"
        self.assertIn("Binary checksum mismatch", self.unpack(release(self.artifact, WITH_OSV, sums)).stderr)

    def test_rejects_tampered_build_agent(self):
        sums = "".join(f"{hashlib.sha256(b).hexdigest()}  {n}\n" for n, b in WITH_SCANNER) + "0" * 64 + "  build-agent\n"
        self.assertIn("Binary checksum mismatch", self.unpack(release(self.artifact, WITH_AGENT, sums)).stderr)

    def test_older_release_without_scanner_for_rollback(self):
        result = self.unpack(release(self.artifact, BASE))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse((self.dest / "gitleaks").exists())

    def test_rejects_unknown_member(self):
        result = self.unpack(release(self.artifact, WITH_SCANNER + [("extra", b"x")]))
        self.assertIn("Unexpected release members", result.stderr)
        self.assertFalse(self.dest.exists())

    def test_rejects_duplicate_member(self):
        result = self.unpack(release(self.artifact, BASE + [("git-server", b"other")]))
        self.assertIn("Unexpected release members", result.stderr)

    def test_rejects_wrong_release_checksum(self):
        release(self.artifact, WITH_SCANNER)
        self.assertIn("checksum mismatch", self.unpack("0" * 64).stderr)

    def test_rejects_tampered_scanner(self):
        sums = "".join(f"{hashlib.sha256(b).hexdigest()}  {n}\n" for n, b in BASE) + "0" * 64 + "  gitleaks\n"
        result = self.unpack(release(self.artifact, WITH_SCANNER, sums))
        self.assertIn("Binary checksum mismatch", result.stderr)


class HostConfiguration(unittest.TestCase):
    """The step that checks the configuration secret, with a stand-in aws command."""

    CODEBUILD = {"BUILD_EXECUTOR": "codebuild", "BUILD_CONCURRENCY": "4", "BUILD_CODEBUILD_PROJECT": "app2it-test-builds",
                 "BUILD_CODEBUILD_BUCKET": "app2it-test-builds-x",
                 "BUILD_CODEBUILD_TRANSFER_ROLE_ARN": "arn:aws:iam::123456789012:role/app2it-test-build-transfer"}

    def configure(self, agent=True, **changes):
        with tempfile.TemporaryDirectory() as directory:
            tmp = Path(directory)
            for name in ("bin", "etc", "release"):
                (tmp / name).mkdir()
            if agent:
                (tmp / "release/build-agent").write_bytes(b"agent")
            token = {"APP2IT_INTERNAL_TOKEN": "t" * 32, "APP_ENV": "production"}
            plane = dict(token, STORE_DRIVER="postgres", DEPLOYER="lambdaweb", ARTIFACT_STORE="s3", BUILD_EXECUTOR="container",
                         BUILD_CONCURRENCY="1", DATABASE_URL="x", SECRETS_KMS_KEY_ID="x", AWS_APPS_KMS_KEY_ARN="x", AWS_EXECUTION_ROLE_ARN="x",
                         AWS_ARTIFACT_BUCKET="x", AURORA_MASTER_SECRET_ARN="x", TENANT_DB_HOST="x")
            plane.update(changes)
            git = dict(token, GIT_BACKUP_BUCKET="x", AWS_REGION="x", GIT_REPOS_ROOT="/var/lib/app2it-git/repos")
            (tmp / "config.json").write_text(json.dumps({"control-plane": plane, "git-server": git}))
            (tmp / "bin/aws").write_text(f"#!/bin/sh\ncat '{tmp}/config.json'\n")
            (tmp / "bin/aws").chmod(0o755)
            code = CONFIGURE.replace("/etc/app2it/", f"{tmp}/etc/")
            self.assertNotEqual(code, CONFIGURE)
            result = subprocess.run([sys.executable, "-I", "-c", code, "secret", str(tmp / "release")], capture_output=True,
                                    text=True, env=dict(os.environ, PATH=f"{tmp}/bin:{os.environ['PATH']}"))
            written = tmp / "etc/control-plane.env"
            return result, written.read_text() if written.exists() else ""

    def test_container_builds_run_one_at_a_time(self):
        result, written = self.configure()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('BUILD_EXECUTOR="container"', written)
        self.assertIn("unsafe defaults", self.configure(BUILD_CONCURRENCY="2")[0].stderr)

    def test_apps_need_a_role(self):
        own = {"AWS_EXECUTION_ROLE_ARN": "", "PROJECT_EXECUTION_ROLE_PREFIX": "app2it-test-runtime-",
               "PROJECT_EXECUTION_BOUNDARY_ARN": "arn:aws:iam::123456789012:policy/runtime"}
        result, written = self.configure(**own)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(written)
        for missing in ("PROJECT_EXECUTION_ROLE_PREFIX", "PROJECT_EXECUTION_BOUNDARY_ARN"):
            with self.subTest(missing=missing):
                self.assertNotEqual(self.configure(**dict(own, **{missing: ""}))[0].returncode, 0)

    def test_codebuild(self):
        result, written = self.configure(**self.CODEBUILD)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('BUILD_CODEBUILD_PROJECT="app2it-test-builds"', written)

    def test_codebuild_needs_its_settings(self):
        for key in ("BUILD_CODEBUILD_PROJECT", "BUILD_CODEBUILD_BUCKET", "BUILD_CODEBUILD_TRANSFER_ROLE_ARN"):
            with self.subTest(key):
                result, written = self.configure(**dict(self.CODEBUILD, **{key: ""}))
                self.assertIn("incomplete", result.stderr)
                self.assertEqual(written, "")
        for value in ("0", "11", "x", ""):
            with self.subTest(concurrency=value):
                self.assertIn("BUILD_CONCURRENCY", self.configure(**dict(self.CODEBUILD, BUILD_CONCURRENCY=value))[0].stderr)

    def test_codebuild_needs_a_release_with_the_agent(self):
        result, written = self.configure(agent=False, **self.CODEBUILD)
        self.assertIn("no build agent", result.stderr)
        self.assertEqual(written, "")

    def test_rejects_unknown_executor(self):
        self.assertIn("container, codebuild or ec2", self.configure(BUILD_EXECUTOR="local")[0].stderr)


if __name__ == "__main__":
    unittest.main()

