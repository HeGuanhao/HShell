"""Bounded SSH sampling with one shared panel for the active session."""
import math
import time

from widgets import GLib, Gtk, add, box, button, clear, label, scroll, size, styled


MAX_POLLS = 4


def needs_baseline(data, previous):
    # A newly added device or a counter reset can interrupt just one metric.
    # A second consecutive unavailable result returns to the normal cadence.
    if data["cpu"] < 0 and previous.get("cpu", 0) >= 0:
        return True
    if data.get("interfaces") and not data.get("networkReady"):
        if previous.get("networkReady") or not previous.get("interfaces"):
            return True
    if data.get("disks") and not data.get("diskLimited") and not data["diskIO"]["ready"]:
        if not previous.get("disks") or previous.get("diskLimited") or previous["diskIO"]["ready"]:
            return True
    return False


class Monitor:
    def __init__(self, app):
        self.app = app
        self.window = None
        self.all_tabs = False
        self.timer = self.inflight = 0
        self.view = styled(box(True), "monitor")
        self.view.connect("map", lambda *_: self.poll(refresh=True))
        self.view.connect("unmap", self.stop_timer)
        top = add(self.view, box(gap=5, margin=10))
        add(top, label("系统监控", "heading"), True)
        self.detach = add(top, button("", self.toggle, "window-new-symbolic", "独立显示或收回监控栏"))
        body = box(True, 10, 14)
        add(self.view, scroll(body), True)
        row = add(body, box(gap=6))
        add(row, label("监控范围", "muted"))
        self.scope = add(row, Gtk.ComboBoxText(), True)
        self.scope.append_text("仅当前终端")
        self.scope.append_text("所有已连接终端")
        self.scope.set_active(0)
        self.scope.set_sensitive(False)
        self.scope.set_tooltip_text("后台终端可持续采样，面板始终显示当前终端的数据。")
        self.scope.connect("changed", self.change_scope)
        self.title = add(body, label("", "heading", True))
        self.system = add(body, label("", "muted", True))
        self.uptime = add(body, label("", "muted", True))
        self.meters = []
        for name in ("CPU", "内存", "交换区"):
            row = add(body, box())
            add(row, label(name), True)
            value = add(row, label("—", "muted"))
            bar = add(body, Gtk.ProgressBar())
            self.meters.append((value, bar))
        self.values = {}
        for heading, keys in (("网络流量", ("接收", "发送")), ("磁盘 I/O", ("读取", "写入"))):
            add(body, Gtk.Separator())
            add(body, label(heading, "heading"))
            for key in keys:
                row = add(body, box())
                add(row, label(key, "muted"), True)
                self.values[key] = add(row, label("—"))
        add(body, Gtk.Separator())
        add(body, label("磁盘空间", "heading"))
        self.volumes = add(body, box(True, 6))
        add(body, Gtk.Separator())
        add(body, label("进程  ·  CPU", "heading"))
        self.tasks = add(body, box(True, 6))

    def configure(self, all_tabs, error=None):
        self.all_tabs = all_tabs
        self.scope.set_active(int(all_tabs))
        self.scope.set_sensitive(not error)
        if error:
            self.app.notice(error)
        self.poll()

    def change_scope(self, combo):
        selected = combo.get_active() == 1
        if selected == self.all_tabs:
            return
        combo.set_sensitive(False)

        def saved(_, error):
            if error:
                self.app.notice("无法保存监控范围 · " + error)
            self.configure(self.all_tabs if error else selected)
        self.app.core.send("monitor-scope", saved, accept=selected)

    def stop_timer(self, *_):
        if self.timer:
            GLib.source_remove(self.timer)
            self.timer = 0

    def wake(self):
        self.timer = 0
        self.poll()
        return False

    def poll(self, refresh=False):
        self.stop_timer()
        if self.app.closing or not self.app.version or not self.view.get_mapped():
            return
        current = self.app.active()
        if refresh and current and not self.all_tabs:
            current.sample_due = 0
        now = time.monotonic()
        pending = [t for t in self.app.tabs.values() if t.online and not t.sampling
                   and (self.all_tabs or t is current)]
        # Serve a due foreground poll first. Keep its slot free when it is idle.
        pending.sort(key=lambda t: (t is not current or t.sample_due > now, t.sample_due))
        for tab in pending:
            if self.inflight >= MAX_POLLS:
                break  # A completion will wake the scheduler.
            if (tab is not current and self.inflight == MAX_POLLS - 1
                    and current and current.online and not current.sampling):
                continue
            if tab.sample_due > now:
                self.timer = GLib.timeout_add(math.ceil((tab.sample_due - now) * 1000), self.wake)
                break
            self.sample(tab)

    def sample(self, tab):
        self.inflight += 1
        tab.sampling = True

        def received(data, error):
            self.inflight -= 1
            tab.sampling = False
            current = self.app.active() is tab
            if tab.alive and tab.online and self.view.get_mapped() and (current or self.all_tabs):
                warmup = not error and needs_baseline(data, tab.stats)
                tab.monitor_error = error or ""
                if not error:
                    tab.stats = data
                tab.sample_due = time.monotonic() + (0.5 if warmup else 4)
                if current:
                    self.render(tab)
                    self.app.update_status()
            self.poll()
        tab.call("sample", received)

    def toggle(self):
        parent = self.view.get_parent()
        parent.remove(self.view)
        if self.window:
            self.window.destroy()
            self.window = None
            self.app.side.add_named(self.view, "monitor")
            self.app.side.set_visible_child(self.view)
            self.app.side.show()
        else:
            self.app.side.set_visible_child_name("profiles")
            self.window = Gtk.Window(title="HShell · 系统监控", transient_for=self.app.win)
            self.window.set_default_size(310, 710)
            self.window.add(self.view)
            self.window.connect("delete-event", self.dock)
            self.window.show_all()
        self.render(self.app.active())

    def dock(self, *_):
        self.toggle()
        return True

    def render(self, tab):
        info = tab.stats if tab else {}
        name = tab.profile["name"] if tab else "未选择服务器"
        if self.window:
            self.window.set_title(f"{name} · HShell 系统监控")
        self.title.set_text(name)
        self.title.set_tooltip_text(name)
        if tab and tab.monitor_error:
            text = tab.monitor_error
        elif tab and not tab.online:
            text = tab.status
        else:
            text = info.get("os", "等待采样" if tab else "未连接")
        self.system.set_text(text)
        self.system.set_tooltip_text(text)
        seconds = info.get("uptime", 0)
        self.uptime.set_text(f"运行 {seconds // 86400} 天 {seconds // 3600 % 24} 小时  ·  {info['latency']} ms" if info else "")
        for i, (w, bar) in enumerate(self.meters):
            if not info:
                rate, text = 0, "—"
            elif i == 0:
                rate = max(0, info["cpu"]) / 100
                text = f"{rate:.1%}" if info["cpu"] >= 0 else "采样中"
            else:
                total, free = (info["memory"], info["available"]) if i == 1 else (info["swap"], info["swapFree"])
                rate = 1 - free / total if total else 0
                text = f"{size(total - free)} / {size(total)}" if total else "未启用"
            bar.set_fraction(min(1.0, max(0.0, rate)))
            w.set_text(text)
        io = info.get("diskIO", {})
        for key, value in (("接收", info.get("rx")), ("发送", info.get("tx")),
                           ("读取", io.get("readBytesPerSecond")), ("写入", io.get("writeBytesPerSecond"))):
            ready = info.get("networkReady") if key in ("接收", "发送") else io.get("ready")
            self.values[key].set_text(size(value) + "/s" if ready and value is not None and value >= 0 else "—")
        for pane in (self.volumes, self.tasks):
            clear(pane)
        for item in (info.get("volumes") or [])[:10]:
            row = add(self.volumes, box(gap=8))
            title = add(row, label(item["path"], "", True), True)
            title.set_tooltip_text(item["path"])
            add(row, label(f"{size(item['free'])} 可用", "muted"))
        for item in info.get("processes") or []:
            row = add(self.tasks, box(gap=8))
            add(row, label(item["name"], "", True), True)
            add(row, label(f"{item['cpu']:.1f}%", "muted"))
        self.volumes.show_all()
        self.tasks.show_all()
