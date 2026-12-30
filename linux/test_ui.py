"""Exercise the packaged desktop on Xvfb. No credentials or real hosts."""
import json
import faulthandler
from pathlib import Path
import queue
import subprocess
import sys
import time
import traceback
from types import SimpleNamespace

root, shots = map(Path, sys.argv[1:])
sys.path.insert(0, str(root / "HShell"))
from desktop import HShell
from bridge import Core
from files import Files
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


def in_dialog(title, action):
    # The GTK nested loop is also how a user interacts with these forms.
    def respond():
        for w in Gtk.Window.list_toplevels():
            if isinstance(w, Gtk.Dialog) and w.get_visible() and w.get_title() == title:
                try:
                    action(w)
                except Exception:
                    traceback.print_exc()
                    w.response(Gtk.ResponseType.CANCEL)
                    raise
                return False
        return True
    GLib.timeout_add(90, respond)


def test_idle(app):
    assert app.idle.get_active_id() == "30" and app.max_idle == 10080
    for value in (1, 1441, 10080, 0, -1, 10081):
        assert rpc(app.core, "idle", number=value) == min(max(value, 0), 10080)

    def answer(d, value):
        entry = next(w for w in d.get_content_area().get_children() if isinstance(w, Gtk.Entry))
        entry.set_text(str(value))
        d.response(Gtk.ResponseType.OK)

    for value in (1441, 10080, 1):
        in_dialog("自定义空闲超时", lambda d: answer(d, value))
        app.idle.set_active_id("custom")
        assert app.idle.get_active_id() == str(value) and app.idle_minutes == value
    app.idle.set_active_id("0")
    in_dialog("自定义空闲超时", lambda d: d.response(Gtk.ResponseType.CANCEL))
    app.idle.set_active_id("custom")
    assert app.idle.get_active_id() == "0" and app.idle_minutes == 0
    app.idle.set_active_id("30")
    print("Idle timeout bounds, presets and cancelled custom setting passed", flush=True)


def test_editor_failure(parent, full):
    # Real GTK dialogs and bridge delivery, without stopping the test SSH server.
    core = Core.__new__(Core)
    core.closing = core.failed = False
    core.callbacks, core.serial, core.commands = {}, 0, queue.Queue(1)
    if full:
        core.commands.put_nowait(b"occupied")
    events = []
    app = SimpleNamespace(core=core, win=parent, editors=set(), monitor=SimpleNamespace(stop_timer=lambda: None),
                          quit=lambda: events.append("quit"))
    core.notify = lambda e: HShell.event(app, e)
    files = Files.__new__(Files)
    files.window = None
    files.tab = SimpleNamespace(alive=True, app=app, call=core.send)

    def edit(d):
        view = next(w for w in d.get_content_area().get_children() if isinstance(w, Gtk.ScrolledWindow)).get_child()
        buf = view.get_buffer()
        buf.set_text("保留这份未保存的内容")
        buf.set_modified(True)

        def check():
            if not core.failed:
                if not core.callbacks:
                    return True
                core._deliver({"kind": "fatal", "error": "测试核心退出"})
            try:
                assert not core.callbacks and d.get_sensitive() and not view.get_editable()
                assert not d.get_widget_for_response(Gtk.ResponseType.OK).get_sensitive()
                assert d.get_widget_for_response(Gtk.ResponseType.CANCEL).get_sensitive()
                assert buf.get_text(*buf.get_bounds(), True) == "保留这份未保存的内容"
                assert any(isinstance(w, Gtk.Label) and "保存结果未知" in w.get_text()
                           for w in d.get_content_area().get_children())
                events.append("recovered")
            finally:
                d.response(Gtk.ResponseType.CANCEL)
            return False
        GLib.timeout_add(40, check)
        d.response(Gtk.ResponseType.OK)

    in_dialog("下载.txt", edit)
    files.edit("下载.txt", dict(format="UTF-8", readOnly="", token="fixture", text="initial"), None)
    assert events == ["recovered", "quit"] and not app.editors and core.failed
    print("Editor recovered from", "full command queue" if full else "lost core during save", flush=True)


def test(app, server):
    wait(lambda: app.version, "initialization")
    faulthandler.enable()
    print("Linux desktop started", app.version, "VTE", Vte.get_minor_version(), flush=True)
    assert not app.profiles
    test_idle(app)
    test_editor_failure(app.win, False)
    test_editor_failure(app.win, True)
    assert connections.parse_target("demo@[::1]:2222") == {"host": "::1", "user": "demo", "port": 2222}
    shot("home", app.win)
    app.theme()
    shot("night", app.win)
    app.theme()

    def new_group(d):
        entry = next(w for w in d.get_content_area().get_children() if isinstance(w, Gtk.Entry))
        entry.set_text("本机测试")
        d.response(Gtk.ResponseType.OK)

    in_dialog("新建分组", new_group)
    connections.edit_group(app)
    assert app.groups == ["本机测试"] and app.current_group() == "本机测试" and not app.profiles

    def fill(d):
        grid = next(w for w in d.get_content_area().get_children() if isinstance(w, Gtk.Grid))
        for i, field in ((0, "开发环境 · Linux"), (10, "/home/demo")):
            grid.get_child_at(1, i).set_text(field)
        group = grid.get_child_at(1, 1)
        assert isinstance(group, Gtk.ComboBoxText) and not group.get_has_entry()
        assert group.get_active_text() == "未分组"
        group.set_active(1)
        assert group.get_active_text() == "本机测试"
        assert grid.get_child_at(1, 3).get_text() == "demo"
        shot("connections", d)
        password = grid.get_child_at(1, 6)
        assert not password.get_visibility()
        password.set_text(server["secret"])
        grid.get_child_at(1, 7).set_active(True)
        d.response(2)  # Save without connecting.

    app.target.set_text(f"demo@127.0.0.1:{server['port']}")
    in_dialog("新建连接", fill)
    app.quick()
    app.target.set_text("")
    wait(lambda: app.profiles, "connection list")
    saved, = app.profiles
    assert saved["group"] == "本机测试" and saved["remembered"] and "secret" not in saved and not app.tabs
    assert server["secret"].encode() not in (root / "config/hshell/connections.json").read_bytes()
    assert (root / "data/hshell/profile.key").stat().st_mode & 0o077 == 0

    other = rpc(app.core, "save", draft={"profile": dict(name="备用连接", user="demo",
                host="backup.example.invalid", port=22, auth="password", encoding="utf-8")})
    app.refresh_profiles()
    wait(lambda: len(app.profiles) == 2, "second ungrouped profile")
    assert app.current_group() == "本机测试" and len(app.library.get_children()) == 1

    def change_group(d):
        widgets = d.get_content_area().get_children()
        next(w for w in widgets if isinstance(w, Gtk.Entry)).set_text("研发组")
        tree = next(w for w in widgets if isinstance(w, Gtk.ScrolledWindow)).get_child()
        rows = tree.get_model()
        assert len(rows) == 2 and sum(bool(row[0]) for row in rows) == 1
        index = next(i for i, row in enumerate(rows) if row[4] == other["id"])
        tree.get_column(0).get_cells()[0].emit("toggled", str(index))
        assert all(row[0] for row in rows)
        shot("groups", d)
        d.response(Gtk.ResponseType.OK)

    in_dialog("管理分组", change_group)
    app.manage_group.clicked()
    assert app.groups == ["研发组"] and all(p["group"] == "研发组" for p in app.profiles)
    assert len(app.library.get_children()) == 2
    connections.question = lambda *_: True
    in_dialog("管理分组", lambda d: d.response(2))
    app.manage_group.clicked()
    assert app.groups == [] and app.current_group() == "" and len(app.profiles) == 2
    assert all(not row["group"] for row in app.profiles)
    rpc(app.core, "delete", ref=other["id"])
    app.refresh_profiles()
    wait(lambda: len(app.profiles) == 1, "retain ungrouped login")
    saved, = app.profiles
    assert saved["remembered"] and not saved["group"]
    print("Group creation, selection, multi-profile move and deletion passed", flush=True)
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
    wait(lambda: tab.stats.get("networkReady") and tab.stats["diskIO"]["ready"] and tab.stats["cpu"] >= 0,
         "automatic initial resource rates", timeout=2.5)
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
    Gtk.Clipboard.get(Gdk.SELECTION_CLIPBOARD).set_text("中文粘贴测试", -1)
    tab.paste()
    wait(lambda: "中文粘贴测试" in text(), "GTK clipboard to SSH")
    shot("session", app.win)
    print("VTE input and output passed", flush=True)
    app.monitor.toggle()
    shot("monitor", app.monitor.window)
    tab.files.toggle()
    shot("files", tab.files.window)
    app.monitor.toggle()
    tab.files.toggle()
    assert tab.online and app.active() is tab
    assert app.monitor.scope.get_active() == 0 and not app.monitor.all_tabs
    other = app.reopen(tab)
    wait(lambda: other.online and other.stats.get("networkReady"), "second terminal rates")
    first = tab.stats
    tab.sample_due = 0
    app.monitor.poll()
    assert not tab.sampling
    app.monitor.scope.set_active(1)
    wait(lambda: app.monitor.all_tabs and tab.stats is not first, "background sampling")
    assert app.active() is other and (root / "config/hshell/monitor.json").exists()
    first = tab.stats
    wait(lambda: tab.stats is not first, "periodic background sample")
    app.monitor.scope.set_active(0)
    wait(lambda: not app.monitor.all_tabs, "restore current only")
    tab.sample_due = 0
    app.monitor.poll()
    assert not tab.sampling
    app.close_tab(other, force=True)
    wait(lambda: app.active() is tab, "return after monitoring both terminals")
    print("Monitor scope and periodic background sampling passed", flush=True)
    for i in range(12):
        other = app.reopen(tab)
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
    rejected = []
    tab.call("write", lambda _, err: rejected.append(err), token=doc["token"], text="a" * (2 << 20))
    wait(lambda: rejected, "oversize edit")
    assert rejected[0] and tab.online

    def edit(d):
        pane = next(w for w in d.get_content_area().get_children() if isinstance(w, Gtk.ScrolledWindow))
        view = pane.get_child()
        assert view.get_editable()
        view.get_buffer().set_text("HShell 修改并保存\n")
        shot("edit", d)
        d.response(Gtk.ResponseType.OK)

    before = tab.files.seq
    in_dialog(target.name, edit)
    tab.files.edit(target.name, doc, None)
    wait(lambda: tab.files.seq > before and tab.files.tools.get_sensitive(), "refresh after save")
    changed = next(r[-1] for r in tab.files.model if r[-1]["name"] == target.name)
    after = rpc(app.core, "read", id=tab.id, dir=directory, entry=changed)
    assert after["text"] == "HShell 修改并保存\n" and "CRLF" in after["format"]
    rpc(app.core, "discardEdit", id=tab.id, token=after["token"])
    app.close_tab(tab, force=True)
    assert not app.tabs
    shot("recent", app.win)
    print("SFTP listing, reading, upload, download and editing passed", flush=True)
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
                    if w.props.text in ("确认保存到远程服务器？", "放弃未保存的更改？") and w.props.secondary_text == "下载.txt":
                        w.response(Gtk.ResponseType.OK)
                        continue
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
