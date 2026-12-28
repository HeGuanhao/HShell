"""Exercise the packaged desktop on Xvfb. No credentials or real hosts."""
import json
import faulthandler
from pathlib import Path
import subprocess
import sys
import time
import traceback

root, shots = map(Path, sys.argv[1:])
sys.path.insert(0, str(root / "HShell"))
from desktop import HShell
from widgets import Gtk, GLib, Gdk, Vte
import connections


def wait(predicate, label, timeout=12):
    deadline = time.monotonic() + timeout
    context = GLib.MainContext.default()
    while not predicate():
        assert time.monotonic() < deadline, "timeout: " + label
        context.iteration(False)
        time.sleep(.003)


def settle(delay=.3):
    end = time.monotonic() + delay
    wait(lambda: time.monotonic() >= end, "GTK")


def shot(name, win):
    settle()
    assert win.get_realized()
    w = win.get_window()
    pix = Gdk.pixbuf_get_from_window(w, 0, 0, w.get_width(), w.get_height())
    assert pix and pix.get_width() >= 220
    pix.savev(str(shots / (name + ".png")), "png", [], [])


def rpc(core, op, **args):
    result = []
    core.send(op, lambda data, err: result.append((data, err)), **args)
    wait(lambda: result, op)
    value, err = result[0]
    assert not err, (op, err)
    return value


def test(app, server):
    wait(lambda: app.version, "initialization")
    faulthandler.enable()
    print("Linux desktop started", app.version, "VTE", Vte.get_minor_version(), flush=True)
    assert not app.profiles
    assert connections.parse_target("demo@[::1]:2222") == {"host": "::1", "user": "demo", "port": 2222}
    shot("home", app.win)
    app.theme()
    shot("night", app.win)
    app.theme()
    profile = dict(name="开发环境 · Linux", host="127.0.0.1", port=server["port"], user="demo",
                   auth="password", encoding="utf-8", group="本机测试", startDir="/home/demo")
    saved = rpc(app.core, "save", draft=dict(profile=profile, secret=server["secret"], remember=True))
    assert saved["remembered"] and "secret" not in saved
    app.refresh_profiles()
    wait(lambda: app.profiles, "connection list")
    assert server["secret"].encode() not in (root / "config/hshell/connections.json").read_bytes()
    assert (root / "data/hshell/profile.key").stat().st_mode & 0o077 == 0
    checks = []

    def trust(parent, title, details, *args):
        assert server["fingerprint"] in details
        checks.append(title)
        return True

    connections.question = trust
    tab = app.open_profile(saved)
    wait(lambda: tab.online, "SSH connection")
    assert len(checks) == 1
    print("Profile encryption, host key verification and SSH login passed", flush=True)
    wait(lambda: tab.files.path and tab.stats, "SFTP and monitoring")
    assert tab.stats["memory"] > 0 and tab.stats["os"].startswith("Linux")
    assert tab.files.path == "/home/demo"
    items = {r[-1]["name"]: r[-1] for r in tab.files.model}
    assert "readme.txt" in items and "配置示例.yaml" in items

    def text():
        if hasattr(tab.vte, "get_text_format"):
            return tab.vte.get_text_format(Vte.Format.TEXT) or ""
        return tab.vte.get_text(None, None)[0] or ""

    wait(lambda: "终端已就绪" in text(), "VTE rendering UTF-8 split across SSH packets")
    tab.vte.feed_child(b"echo hshell-linux-ok\r")
    wait(lambda: "hshell-linux-ok" in text(), "VTE -> pty -> SSH -> VTE")
    tab.sample()
    wait(lambda: not tab.sampling, "second resource sample")
    shot("session", app.win)
    print("VTE input and output passed", flush=True)
    app.monitor.toggle()
    shot("monitor", app.monitor.window)
    tab.files.toggle()
    shot("files", tab.files.window)
    app.monitor.toggle()
    tab.files.toggle()
    assert tab.online and app.active() is tab
    for i in range(12):
        other = app.open_profile(saved)
        wait(lambda: other.online, "second session")
        if i % 2:
            other.call("stop")
            wait(lambda: not other.online, "remote disconnect")
        app.close_tab(other, force=True)
        wait(lambda: app.active() is tab, "return to first tab")
        assert other.slave is None and not other.watch
        settle(.08)
    assert len(checks) == 1
    print("Detached monitor, files and multi-tab switching passed", flush=True)

    directory = tab.files.path
    entry = items["readme.txt"]
    doc = rpc(app.core, "read", id=tab.id, dir=directory, entry=entry)
    assert "测试文件" in doc["text"]
    rpc(app.core, "discardEdit", id=tab.id, token=doc["token"])
    target = root / "tmp/下载.txt"
    rpc(app.core, "download", id=tab.id, dir=directory, entry=entry, local=str(target))
    wait(lambda: target.exists() and not tab.files.busy(), "download")
    assert target.read_bytes() == "HShell 测试文件\r\n".encode()
    rpc(app.core, "upload", id=tab.id, dir=directory, local=str(target))
    wait(lambda: len(tab.files.jobs) >= 2 and not tab.files.busy(), "upload")
    rows = rpc(app.core, "list", id=tab.id, dir=directory)
    new_file = next(x for x in rows["entries"] if x["name"] == target.name)
    doc = rpc(app.core, "read", id=tab.id, dir=directory, entry=new_file)
    assert "测试文件" in doc["text"]
    rpc(app.core, "discardEdit", id=tab.id, token=doc["token"])
    app.close_tab(tab, force=True)
    assert not app.tabs
    shot("recent", app.win)
    print("SFTP listing, reading, upload and download passed", flush=True)
    assert not app.core.diag.failed


def run():
    app = HShell()
    success = []
    with subprocess.Popen([root / "server"], stdin=subprocess.PIPE, stdout=subprocess.PIPE) as fixture:
        server = json.loads(fixture.stdout.readline())

        def check():
            try:
                test(app, server)
                success.append(True)
            except Exception:
                traceback.print_exc()
            finally:
                app.quit()
            return False

        def close_dialog():
            for w in Gtk.Window.list_toplevels():
                if isinstance(w, Gtk.MessageDialog) and w.get_visible():
                    print("unexpected dialog:", w.props.text, w.props.secondary_text, flush=True)
                    w.response(Gtk.ResponseType.CLOSE)
            return True

        GLib.timeout_add(100, check)
        GLib.timeout_add(300, close_dialog)
        app.run(["hshell"])
        fixture.stdin.close()
        if app.core and app.core.diag and app.core.diag.path.exists():
            # Only the synthetic test fixture's local diagnostics are read.
            print(app.core.diag.path.read_text(errors="replace")[:3000].replace(server["secret"], "<test>"))
        assert success and app.core.proc.returncode == 0
        assert not app.core.diag.path.exists(), "normal exit retained crash log"


if __name__ == "__main__":
    run()
