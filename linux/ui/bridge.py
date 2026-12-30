"""Bounded, private standard-I/O transport for the GTK main loop."""
import datetime
import faulthandler
import json
import os
from pathlib import Path
import queue
import re
import stat
import subprocess
import sys
import threading
import traceback

from gi.repository import GLib

BASE = Path(__file__).resolve().parent


class Diagnostics:
    def __init__(self):
        root = Path(os.environ.get("XDG_STATE_HOME") or Path.home() / ".local/state")
        if not root.is_absolute():
            raise OSError("请为 XDG_STATE_HOME 使用绝对路径")
        self.directory = root / "hshell/crashes"
        self.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
        st = self.directory.lstat()
        if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.geteuid() or st.st_mode & 0o077:
            raise OSError("日志目录权限异常")
        entries = []
        for p in self.directory.iterdir():
            if re.fullmatch(r"crash-\d{8}-\d{6}-\d+\.log", p.name) and not p.is_symlink() and p.is_file():
                with p.open("rb") as f:
                    if f.readline(64) == b"HShell Linux diagnostic report v1\n":
                        entries.append(p)
        for p in sorted(entries)[:-5]:
            p.unlink()
        now = datetime.datetime.now().astimezone()
        pid = os.getpid()
        self.path = self.directory / f"crash-{now:%Y%m%d-%H%M%S}-{pid}.log"
        self.log = self.path.open("x", encoding="utf-8", buffering=1)
        print("HShell Linux diagnostic report v1", file=self.log)
        print(f"{now.isoformat()} pid={pid} python={sys.version.split()[0]}", file=self.log)
        self.failed = False
        self.original = sys.excepthook
        sys.excepthook = self.exception
        faulthandler.enable(self.log)

    def exception(self, kind, value, tb):
        self.failed = True
        print(kind.__name__, file=self.log)
        traceback.print_tb(tb, file=self.log)

    def close(self, clean):
        sys.excepthook = self.original
        faulthandler.disable()
        self.log.close()
        if clean and not self.failed:
            self.path.unlink(missing_ok=True)


class Core:
    def __init__(self, notify):
        self.notify = notify
        self.callbacks = {}
        self.serial = 0
        self.closing = False
        self.failed = False
        self.inflight = threading.BoundedSemaphore(64)
        self.commands = queue.Queue(256)
        try:
            self.diag = Diagnostics()
        except OSError:
            self.diag = None
        self.proc = subprocess.Popen(
            [str(BASE / "hshell-core")], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            stderr=self.diag.log if self.diag else subprocess.DEVNULL, close_fds=True)
        threading.Thread(target=self._writer, daemon=True).start()
        threading.Thread(target=self._reader, daemon=True).start()

    def send(self, op, callback=None, **parameters):
        if self.closing or self.failed:
            return
        if callback:
            self.serial += 1
            self.callbacks[self.serial] = callback
            parameters["serial"] = self.serial
        data = json.dumps(dict(op=op, **parameters), ensure_ascii=False).encode() + b"\n"
        # The Go scanner accepts at most 2 MiB including the newline. An
        # oversized paste in the editor must not kill unrelated SSH tabs.
        if len(data) > 2 << 20:
            GLib.idle_add(self._deliver, {"kind": "reply", "id": parameters.get("id"),
                                         "serial": parameters.get("serial"),
                                         "error": "内容过长，未发送。远程编辑最多支持 256 KiB。"})
            return
        try:
            self.commands.put_nowait(data)
        except queue.Full:
            # Do not silently drop an input fragment and keep sending commands.
            self._deliver({"kind": "fatal", "error": "本机输入积压，已停止通信，请重新启动 HShell。"})

    def _writer(self):
        try:
            with self.proc.stdin as f:
                while True:
                    line = self.commands.get()
                    if line is None:
                        return
                    f.write(line)
                    f.flush()
                    del line
        except (OSError, ValueError):
            pass  # The reader reports process termination once.

    def _reader(self):
        try:
            for line in self.proc.stdout:
                if self.closing:
                    continue
                event = json.loads(line)
                self.inflight.acquire()
                GLib.idle_add(self._deliver, event, True)
        except (OSError, ValueError):
            pass
        finally:
            self.proc.stdout.close()
            if not self.closing:
                GLib.idle_add(self._deliver, {"kind": "fatal", "error": "SSH 核心意外退出，请重新启动 HShell。"})

    def _deliver(self, event, release=False):
        if release:
            self.inflight.release()
        if self.closing or self.failed:
            return False
        if event["kind"] == "fatal":
            self.failed = True
            # There will be no more replies. The desktop notifies open
            # editors directly, without running unrelated success callbacks.
            self.callbacks.clear()
        if event["kind"] == "init" and self.diag:
            print("HShell", event["version"], "core_pid", self.proc.pid, file=self.diag.log)
        cb = self.callbacks.pop(event.get("serial"), None)
        if cb:
            cb(event.get("data"), event.get("error"))
        else:
            self.notify(event)
        return False

    def close(self):
        if self.closing:
            return
        self.closing = True
        self.callbacks.clear()
        try:
            self.commands.put_nowait(None)
            self.proc.wait(timeout=5)
        except (queue.Full, subprocess.TimeoutExpired):
            self.proc.kill()
            self.proc.wait()
        if self.diag:
            self.diag.close(not self.failed and self.proc.returncode == 0)
