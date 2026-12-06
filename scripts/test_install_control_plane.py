"""The release unpacking step of scripts/install-control-plane.sh, run from the
script itself so the test can't drift from what hosts execute."""
import hashlib
import io
import re
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("install-control-plane.sh").read_text()
UNPACK = re.search(r'"\$working_dir/release\.tar\.gz".*?<<\'PY\'\n(.*?)\nPY\n', SCRIPT, re.S).group(1)


def release(path, files, sums=None):
    """Write a release tarball of files, with a matching SHA256SUMS by default."""
    if sums is None:
        sums = "".join(f"{hashlib.sha256(body).hexdigest()}  {name}\n" for name, body in files
                       if name in ("control-plane", "git-server", "gitleaks"))
    with tarfile.open(path, "w:gz") as archive:
        for name, body in files + [("SHA256SUMS", sums.encode())]:
            info = tarfile.TarInfo(name)
            info.size = len(body)
            archive.addfile(info, io.BytesIO(body))
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


BASE = [("control-plane", b"cp"), ("git-server", b"git")]
WITH_SCANNER = BASE + [("gitleaks", b"scanner")]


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


if __name__ == "__main__":
    unittest.main()


MOVE = re.search(r"# BEGIN earlier-names move\n(.*?)# END earlier-names move\n", SCRIPT, re.S).group(1)
RUNTIME = __import__("os").environ.get("APP2IT_CONTAINER_RUNTIME") or next(
    (r for r in ("container", "docker", "podman") if __import__("shutil").which(r)), None)

# A host laid out by installers before the rename. systemctl and iptables are
# recorded rather than run: the container has neither systemd nor netfilter.
OLD_HOST = r"""
set -euo pipefail
dnf install -y -q shadow-utils findutils >/dev/null
mkdir -p /fake && export PATH=/fake:$PATH
printf '#!/bin/sh\necho "systemctl $*" >> /calls\n' > /fake/systemctl
printf '#!/bin/sh\necho "iptables $*" >> /calls\ncase "$*" in "-n -L APPIT-BUILD-EGRESS") exit 0;; "-D DOCKER-USER"*) [ -e /deleted ] && exit 1; touch /deleted;; esac\n' > /fake/iptables
chmod +x /fake/*
useradd --system --create-home --home-dir /var/lib/appit --shell /sbin/nologin appit
useradd --system --create-home --home-dir /var/lib/appit-git --shell /sbin/nologin appit-git
install -d -o appit -g appit -m 0700 /var/lib/appit/builds
install -d -o appit-git -g appit-git -m 0700 /var/lib/appit-git/repos/demo.git
echo ref > /var/lib/appit-git/repos/demo.git/HEAD && chown appit-git:appit-git /var/lib/appit-git/repos/demo.git/HEAD
install -d /opt/appit/releases/abc /etc/appit /usr/local/sbin /etc/systemd/system
echo binary > /opt/appit/releases/abc/control-plane && ln -s /opt/appit/releases/abc /opt/appit/current
echo SECRET=1 > /etc/appit/control-plane.env
for u in appit-control-plane.service appit-git-server.service appit-build-network.service appit-os-patch.service appit-os-patch.timer; do touch /etc/systemd/system/$u; done
touch /usr/local/sbin/appit-build-network /usr/local/sbin/appit-os-patch
"""

CHECK = r"""
set -euo pipefail
for u in app2it app2it-git; do id "$u" >/dev/null; getent group "$u" >/dev/null; done
! id appit 2>/dev/null && ! id appit-git 2>/dev/null && ! getent group appit && ! getent group appit-git
test "$(stat -c %U:%G /var/lib/app2it-git/repos/demo.git/HEAD)" = app2it-git:app2it-git
test "$(stat -c %U /var/lib/app2it/builds)" = app2it
test "$(getent passwd app2it | cut -d: -f6)" = /var/lib/app2it
test "$(cat /var/lib/app2it-git/repos/demo.git/HEAD)" = ref
test -f /opt/app2it/releases/abc/control-plane && ! test -e /opt/app2it/current && ! test -e /opt/appit
! test -e /etc/appit && ! test -e /var/lib/appit && ! test -e /var/lib/appit-git
! ls /etc/systemd/system/appit-* /usr/local/sbin/appit-* 2>/dev/null
grep -q 'systemctl disable --now appit-control-plane.service' /calls
grep -q 'iptables -X APPIT-BUILD-EGRESS' /calls
echo moved
"""


@unittest.skipUnless(RUNTIME, "no container runtime (set APP2IT_CONTAINER_RUNTIME)")
class MoveFromEarlierNames(unittest.TestCase):
    """The installer's one-time move, run twice on an Amazon Linux 2023 host
    laid out the old way: the second run must change nothing and fail nothing."""

    def test_moves_users_folders_and_units(self):
        script = OLD_HOST + MOVE + MOVE + CHECK
        result = subprocess.run([RUNTIME, "run", "--rm", "-i", "public.ecr.aws/amazonlinux/amazonlinux:2023", "bash", "-s"],
                                input=script, capture_output=True, text=True, timeout=600)
        if "XPC connection" in result.stderr:
            self.skipTest("container runtime unavailable: " + result.stderr.strip()[:200])
        self.assertEqual(result.returncode, 0, result.stdout[-2000:] + result.stderr[-2000:])
        self.assertIn("moved", result.stdout)
