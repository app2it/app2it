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

