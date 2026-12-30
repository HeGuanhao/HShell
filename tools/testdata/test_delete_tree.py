"""Linux integration tests. Only use fixtures inside a new temporary directory."""
import json
import os
from pathlib import Path
import select
import subprocess
import sys
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "internal/remote/delete_tree.py"


@unittest.skipUnless(sys.platform == "linux" and sys.version_info >= (3, 7),
                     "the directory helper targets Linux with Python >= 3.7")
class DeleteTree(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="hshell-deletion-")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.target = self.root / "parent" / "项目 '$(text)' & ; sample"
        self.target.mkdir(parents=True)
        self.outside = self.root / "other"
        self.outside.mkdir()
        (self.outside / "keep").write_bytes(b"outside")
        (self.target / "keep-until-confirmed").write_bytes(b"inside")

    def tearDown(self):
        self.assertEqual((self.outside / "keep").read_bytes(), b"outside")

    def exercise(self, expected, *, name=None, stale=False, response="correct", change=None,
                 edits=None, change_edit=None):
        target = name or self.target
        self.assertIn(self.root, target.parents)
        stat = target.lstat()
        marker = ".hshell-check-" + os.urandom(12).hex() + ".part"
        request = [str(target), marker, stat.st_size + int(stale),
                   stat.st_mtime_ns // 1000000000, stat.st_mode & 0o777,
                   "%d/%d" % (stat.st_uid, stat.st_gid)]
        with subprocess.Popen([sys.executable, "-I", "-S", "-c", SOURCE.read_text(encoding="utf-8")],
                              cwd=self.root, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as p:
            try:
                p.stdin.write((json.dumps(request, ensure_ascii=False) + "\n").encode("utf-8"))
                p.stdin.flush()
                self.assertTrue(select.select([p.stdout], [], [], 15)[0], "no handshake")
                result = p.stdout.readline()
                if result == b"READY\n":
                    token = (target / marker).read_bytes()
                    self.assertRegex(token, b"^[a-f0-9]{48}$")
                    self.assertTrue((target / "keep-until-confirmed").is_file())
                    if change:
                        change()
                    if response != "disconnect":
                        proof = token if response == "correct" else b"x" * len(token)
                        p.stdin.write(b"DELETE " + proof + b"\n")
                        # Edit confirmation keeps the pipe open for another
                        # message. Deliver the first proof before waiting.
                        p.stdin.flush()
                    if edits is None:
                        p.stdin.close()
                    self.assertTrue(select.select([p.stdout], [], [], 90)[0], "helper timed out")
                    result = p.stdout.readline()
                    if edits is not None:
                        self.assertEqual(result, b"CONFIRM_EDITS\n")
                        self.assertTrue((target / "keep-until-confirmed").is_file())
                        if change_edit:
                            change_edit()
                        if edits != "disconnect":
                            proof = token if edits == "yes" else b"x" * len(token)
                            p.stdin.write(b"INCLUDE_EDITS " + proof + b"\n")
                        p.stdin.close()
                        self.assertTrue(select.select([p.stdout], [], [], 15)[0], "edit confirmation timed out")
                        result = p.stdout.readline()
                self.assertEqual(result, expected + b"\n")
                self.assertEqual(p.wait(timeout=5), 0 if expected == b"REMOVED" else 1)
            finally:
                if p.poll() is None:
                    p.kill()
        self.assertFalse((target / marker).exists())
        if expected in (b"REFUSED", b"RECENT_EDIT") and change is None:
            self.assertEqual((self.target / "keep-until-confirmed").read_bytes(), b"inside")

    def test_nested_and_symlinks(self):
        tree = self.target / ".hidden" / "subdirectory"
        tree.mkdir(parents=True)
        (tree / "external-link").symlink_to(self.outside, target_is_directory=True)
        (tree / "dangling").symlink_to(self.outside / "absent")
        os.link(self.outside / "keep", tree / "hardlink")
        os.mkfifo(str(tree / "fifo"))
        for i in range(2000):
            (tree / ("data-%04d" % i)).touch()
        start = time.monotonic()
        self.exercise(b"REMOVED")
        self.assertFalse(self.target.exists())
        print("2000 files and special entries in %.3fs" % (time.monotonic() - start), flush=True)

    def test_wrong_proof_and_lost_client(self):
        self.exercise(b"REFUSED", response="wrong")
        self.exercise(b"REFUSED", response="disconnect")

    def test_changed_metadata_and_symlink_targets(self):
        self.exercise(b"REFUSED", stale=True)
        link = self.root / "link"
        link.symlink_to(self.target, target_is_directory=True)
        self.exercise(b"REFUSED", name=link)
        parent = self.root / "other-path"
        parent.symlink_to(self.target.parent, target_is_directory=True)
        self.exercise(b"REFUSED", name=parent / self.target.name)

    def test_renamed_target_during_confirmation(self):
        moved = self.root / "moved"
        def change():
            self.target.rename(moved)
            self.target.mkdir()
            (self.target / "replacement").touch()
        self.exercise(b"REFUSED", change=change)
        self.assertTrue((moved / "keep-until-confirmed").is_file())
        self.assertTrue((self.target / "replacement").is_file())
        self.assertEqual(list(moved.glob(".hshell-check-*")), [])

    def test_renamed_parent_during_confirmation(self):
        moved = self.root / "moved"
        self.exercise(b"REFUSED", change=lambda: self.target.parent.rename(moved))
        self.assertTrue((moved / self.target.name / "keep-until-confirmed").is_file())

    def test_partial_upload(self):
        nested = self.target / "nested"
        nested.mkdir()
        staged = nested / ".hshell-recoverable.part"
        staged.write_bytes(b"partial")
        self.exercise(b"REFUSED")
        self.assertEqual(staged.read_bytes(), b"partial")

    def test_interrupted_edit(self):
        nested = self.target / "nested"
        nested.mkdir()
        edit = nested / (".hshell-edit-" + "A2" * 13 + ".part")
        edit.write_bytes(b"recover me")
        self.exercise(b"RECENT_EDIT")
        os.utime(edit, (1, 1))
        self.exercise(b"REFUSED", edits="disconnect")
        self.exercise(b"REFUSED", edits="wrong")
        self.assertEqual(edit.read_bytes(), b"recover me")

        def replace():
            edit.unlink()
            edit.write_bytes(b"replacement")
            os.utime(edit, (1, 1))
        self.exercise(b"REFUSED", edits="yes", change_edit=replace)
        self.assertEqual(edit.read_bytes(), b"replacement")
        upload = nested / (".hshell-" + "Z" * 26 + ".part")
        self.exercise(b"REFUSED", edits="yes", change_edit=upload.touch)
        self.assertTrue(upload.is_file())
        upload.unlink()
        self.exercise(b"REMOVED", edits="yes")
        self.assertFalse(self.target.exists())

    def test_edit_lookalikes_stay_protected(self):
        for suffix in ("Z" * 25, "Z" * 27, "1" * 26, "z" * 26):
            p = self.target / (".hshell-edit-" + suffix + ".part")
            p.touch()
            os.utime(p, (1, 1))
            self.exercise(b"REFUSED")
            p.unlink()
        edit = self.target / (".hshell-edit-" + "Z" * 26 + ".part")
        edit.symlink_to(self.outside / "keep")
        self.exercise(b"REFUSED")
        edit.unlink()
        os.link(self.outside / "keep", edit)
        self.exercise(b"REFUSED")
        edit.unlink()
        edit.mkdir()
        self.exercise(b"REFUSED")

    def test_excess_depth(self):
        (self.target / Path(*(["d"] * 129))).mkdir(parents=True)
        self.exercise(b"REFUSED")

    @unittest.skipUnless(os.environ.get("HSHELL_RAMFS_MOUNTS") == "1" and
                         Path("/.hshell-disposable-ramfs").is_file(),
                         "bind-mount tests are reserved for a disposable Linux VM")
    def test_bind_mounts(self):
        # The RAM-only VM supplies BusyBox. Never use an existing mount as the target.
        for source in (self.outside, self.outside / "keep"):
            dest = self.target / ("mounted-" + source.name)
            if source.is_dir():
                dest.mkdir()
            else:
                dest.touch()
            subprocess.run(["/bin/busybox", "mount", "-o", "bind", str(source), str(dest)], check=True)
            try:
                self.exercise(b"REFUSED")
            finally:
                subprocess.run(["/bin/busybox", "umount", str(dest)], check=True)


if __name__ == "__main__":
    unittest.main(verbosity=2)
