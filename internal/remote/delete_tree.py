"""Fixed SSH exec program. All paths and the one-use challenge travel as data."""
import json
import os
import re
import select
import stat
import sys
import time


class Refused(Exception):
    pass


class RecentEdit(Refused):
    pass


def require(ok):
    if not ok:
        raise Refused()


def mount_id(fd):
    # Also distinguish bind mounts of the same device.
    with open("/proc/self/fdinfo/%d" % fd, "rb") as fields:
        for line in fields:
            if line.startswith(b"mnt_id:"):
                return int(line.split()[1])
    raise Refused()


def open_dir(parent, name):
    flags = os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY
    return os.open(name, flags, dir_fd=parent)


def still_same(parent, name, fd):
    current = os.stat(name, dir_fd=parent, follow_symlinks=False)
    return os.path.samestat(current, os.fstat(fd))


def check_edit(fd, name, edits, apply):
    # Upload checkpoints and challenge files never qualify. Even an exact
    # editor name may contain unsaved work from a different HShell client.
    require(re.fullmatch(r"\.hshell-edit-[A-Z2-7]{26}\.part", name))
    meta = os.stat(name, dir_fd=fd, follow_symlinks=False)
    require(stat.S_ISREG(meta.st_mode) and meta.st_nlink == 1)
    # Remote saves have an 18-second deadline. Allow for clock granularity.
    if time.time() - meta.st_mtime < 60:
        raise RecentEdit()
    identity = (name, meta.st_dev, meta.st_ino, meta.st_size, meta.st_mtime_ns, meta.st_ctime_ns)
    if apply:
        require(identity in edits)
    else:
        require(len(edits) < 1024)
        edits.add(identity)


def sweep(fd, mount, depth, apply, edits):
    require(depth < 128)
    # Use a fresh directory stream for each pass. Never build a list of all
    # names and never resolve a descendant through an absolute path.
    scan = open_dir(fd, ".")
    try:
        with os.scandir(scan) as entries:
            for entry in entries:
                name = entry.name
                if name.startswith(".hshell-") and name.endswith(".part"):
                    check_edit(fd, name, edits, apply)
                if entry.is_dir(follow_symlinks=False):
                    child = open_dir(fd, name)
                    try:
                        require(mount_id(child) == mount and still_same(fd, name, child))
                        sweep(child, mount, depth + 1, apply, edits)
                        if apply:
                            require(still_same(fd, name, child))
                            os.rmdir(name, dir_fd=fd)
                    finally:
                        os.close(child)
                elif not apply:
                    # Bind mounts of individual files are mounts too. O_PATH
                    # does not read file contents or block on FIFOs/devices.
                    item = os.open(name, os.O_PATH | os.O_NOFOLLOW, dir_fd=fd)
                    try:
                        require(mount_id(item) == mount)
                    finally:
                        os.close(item)
                else:
                    # unlink removes a symlink itself, never the referenced file.
                    os.unlink(name, dir_fd=fd)
    finally:
        os.close(scan)


def agree(fd, marker):
    # SFTP has to read this unpredictable value from the very same directory.
    # Never accept another value, terminal echo, or an empty stdin on disconnect.
    token = os.urandom(24).hex().encode("ascii")
    file_fd = os.open(marker, os.O_WRONLY | os.O_EXCL | os.O_CREAT | os.O_NOFOLLOW, 0o600, dir_fd=fd)
    try:
        require(os.write(file_fd, token) == len(token))
        print("READY", flush=True)
        require(select.select([sys.stdin.buffer], [], [], 22)[0])
        require(sys.stdin.buffer.readline(64) == b"DELETE " + token + b"\n")
    finally:
        try:
            if still_same(fd, marker, file_fd):
                os.unlink(marker, dir_fd=fd)
        finally:
            os.close(file_fd)
    return token


def main():
    global applying
    if (sys.platform != "linux" or sys.version_info < (3, 7)
            or not hasattr(os, "O_PATH") or not os.access("/proc/self/fdinfo", os.R_OK)):
        print("UNSUPPORTED", flush=True)
        sys.exit(1)
    path, marker, size, modified, perms, owner = json.loads(sys.stdin.buffer.readline(220000).decode("utf-8"))
    path = os.fsdecode(path.encode("utf-8"))
    parts = path.split("/")
    require(len(parts) >= 2 and parts[0] == "" and all(p not in ("", ".", "..") for p in parts[1:]))
    home = os.path.realpath(os.path.expanduser("~"))
    require(os.path.realpath(path) == path and home != path and not home.startswith(path + "/"))
    require(marker.startswith(".hshell-check-") and marker.endswith(".part") and "/" not in marker)
    parent = open_dir(None, "/")
    try:
        for component in parts[1:-1]:
            new_fd = open_dir(parent, component)
            os.close(parent)
            parent = new_fd
        name = parts[-1]
        fd = open_dir(parent, name)
        try:
            meta = os.fstat(fd)
            require(meta.st_size == size and meta.st_mtime_ns // 1000000000 == modified)
            require(meta.st_mode & 0o777 == perms)
            require(not owner or owner == "%d/%d" % (meta.st_uid, meta.st_gid))
            mount = mount_id(fd)
            require(mount == mount_id(parent) and still_same(parent, name, fd))
            token = agree(fd, marker)
            require(still_same(parent, name, fd) and still_same(None, path, fd))
            # Refuse nested mounts, deep trees and recoverable uploads before
            # deleting any contents. Check again during the modifying pass.
            edits = set()
            sweep(fd, mount, 0, False, edits)
            if edits:
                print("CONFIRM_EDITS", flush=True)
                require(select.select([sys.stdin.buffer], [], [], 120)[0])
                require(sys.stdin.buffer.readline(80) == b"INCLUDE_EDITS " + token + b"\n")
                require(still_same(parent, name, fd) and still_same(None, path, fd))
                # No partial removal if an edit was replaced while the user
                # was deciding, or a new transfer appeared in the meantime.
                current = set()
                sweep(fd, mount, 0, False, current)
                require(current == edits)
            require(still_same(parent, name, fd) and still_same(None, path, fd))
            applying = True
            sweep(fd, mount, 0, True, edits)
            require(still_same(parent, name, fd) and still_same(None, path, fd))
            os.rmdir(name, dir_fd=parent)
        finally:
            os.close(fd)
    finally:
        os.close(parent)


applying = False
try:
    main()
except RecentEdit:
    print("PARTIAL" if applying else "RECENT_EDIT", flush=True)
    sys.exit(1)
except Exception:
    print("PARTIAL" if applying else "REFUSED", flush=True)
    sys.exit(1)
print("REMOVED", flush=True)
