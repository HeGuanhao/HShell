"""One GTK terminal, its SFTP pane and its lifetime-bound SSH events."""
import base64
import os
import pty
import tty
import uuid

from connections import address, authenticate
from files import Files
from widgets import (Gdk, GLib, Gtk, Pango, Vte, add, alert, box, button, color, dialog, label, prompt, question)


class Session:
    def __init__(self, app, profile):
        self.app = app
        self.profile = profile
        self.id = uuid.uuid4().hex
        self.alive = True
        self.online = self.sampling = False
        self.status = "正在连接…"
        self.stats = {}
        self.monitor_error = ""
        self.size = None
        self.watch = self.resize_timer = 0
        self.slave = None
        self.page = Gtk.Paned(orientation=Gtk.Orientation.VERTICAL)
        self.head = box(gap=6)
        self.dot = add(self.head, label("●", "muted"))
        title = add(self.head, label(profile["name"], "", True))
        title.set_width_chars(13)
        title.set_max_width_chars(20)
        self.head.set_tooltip_text(address(profile))
        add(self.head, button("", lambda: app.close_tab(self), "window-close-symbolic", "关闭标签"))
        top = box(True)
        self.page.pack1(top, resize=True, shrink=True)
        self.bar = add(top, box(gap=6, margin=5))
        self.info = add(self.bar, label("", "muted", True), True)
        self.reconnect = add(self.bar, button("重新连接", lambda: app.retry(self), "view-refresh-symbolic"))
        terminal = add(top, box(), True)
        terminal.get_style_context().add_class("terminal")
        self.vte = add(terminal, Vte.Terminal(), True)
        self.vte.set_margin_start(10)
        self.vte.set_margin_top(8)
        self.vte.set_margin_bottom(5)
        self.vte.set_scrollback_lines(3000)
        self.vte.set_size(80, 24)
        self.vte.set_audible_bell(False)
        self.vte.set_allow_hyperlink(False)
        self.vte.set_bold_is_bright(True)
        self.vte.set_font(Pango.FontDescription.from_string("Monospace 11"))
        self.vte.set_color_foreground(color("#dfebff"))
        self.vte.set_color_background(color("#111d30"))
        self.vte.set_color_cursor(color("#83c5ff"))
        self.vte.set_color_highlight(color("#285891"))
        self.vte.set_input_enabled(False)
        add(terminal, Gtk.Scrollbar(orientation=Gtk.Orientation.VERTICAL, adjustment=self.vte.get_vadjustment()))
        self.vte.connect("size-allocate", self.resized)
        self.vte.connect("key-press-event", self.key)
        self.vte.connect("button-press-event", self.mouse)
        self.files = Files(self)
        self.page.pack2(self.files.pane, resize=False, shrink=True)
        self.page.set_position(max(200, app.win.get_size()[1] - 390))
        self.page.show_all()
        self.head.show_all()
        self.files.pane.set_visible(app.files_visible)
        self.reconnect.hide()
        self.info.set_text(self.status)

    def call(self, op, callback=None, **kw):
        if self.alive:
            self.app.core.send(op, callback, id=self.id, **kw)

    def connect(self, secret):
        # VTE owns only the master. The slave is raw and is never passed to
        # a local shell. This preserves control keys, mouse reports and paste.
        master, self.slave = pty.openpty()
        tty.setraw(self.slave)
        os.set_blocking(self.slave, False)
        self.vte.set_pty(Vte.Pty.new_foreign_sync(master, None))
        self.watch = GLib.io_add_watch(self.slave, GLib.PRIORITY_DEFAULT,
                                       GLib.IO_IN | GLib.IO_HUP | GLib.IO_ERR, self.on_input)

        def opened(_, error):
            if error and self.alive:
                self.offline(error)

        self.call("open", opened, ref=self.profile["id"], secret=secret,
                  cols=max(80, self.vte.get_column_count()), rows=max(24, self.vte.get_row_count()))

    def on_input(self, fd, condition):
        try:
            data = os.read(fd, 16384)
        except BlockingIOError:
            return True
        except OSError:
            data = b""
        if not data:
            self.watch = 0
            if self.alive:
                self.call("stop")
                self.offline("本机终端已断开")
            return False
        if self.online:
            self.call("input", input=base64.b64encode(data).decode("ascii"))
        return True

    def resized(self, *_):
        if self.online and not self.resize_timer:
            self.resize_timer = GLib.timeout_add(60, self.send_size)

    def send_size(self):
        self.resize_timer = 0
        dims = self.vte.get_column_count(), self.vte.get_row_count()
        if self.online and dims != self.size and min(dims) > 1:
            self.size = dims
            self.call("resize", cols=dims[0], rows=dims[1])
        return False

    def copy(self):
        self.vte.copy_clipboard_format(Vte.Format.TEXT)

    def paste(self):
        def received(_, text, *args):
            if not text or not self.online:
                return
            if len(text.encode()) > 256 * 1024:
                return alert(self.app.win, "请将粘贴内容分成小于 256 KiB 的片段。")
            if any(c in text for c in "\r\n") and not question(
                    self.app.win, "粘贴多行文本？", "换行可能在远程主机上直接执行命令。", "粘贴"):
                return
            if self.online:
                self.call("activity")
                self.vte.paste_text(text)
        Gtk.Clipboard.get(Gdk.SELECTION_CLIPBOARD).request_text(received, None)

    def key(self, _, event):
        mods = event.state & Gtk.accelerator_get_default_mod_mask()
        ctrl = Gdk.ModifierType.CONTROL_MASK
        shift = Gdk.ModifierType.SHIFT_MASK
        key = Gdk.keyval_to_lower(event.keyval)
        if self.online:
            self.call("activity")
        if mods == ctrl | shift and key == Gdk.KEY_c:
            self.copy()
        elif (mods == ctrl | shift and key == Gdk.KEY_v) or (mods == shift and key == Gdk.KEY_Insert):
            self.paste()
        elif mods & ctrl and key in (Gdk.KEY_plus, Gdk.KEY_equal, Gdk.KEY_minus, Gdk.KEY_0):
            factor = self.vte.get_font_scale()
            self.vte.set_font_scale(1 if key == Gdk.KEY_0 else min(2.5, max(.6, factor + (-.1 if key == Gdk.KEY_minus else .1))))
        else:
            return False
        return True

    def mouse(self, _, event):
        if self.online:
            self.call("activity")
        if event.button != 3:
            return False
        menu = Gtk.Menu()
        for text, cb in (("复制", self.copy), ("粘贴", self.paste), ("清屏", lambda: self.vte.reset(True, True)),
                         ("复制会话", lambda: self.app.reopen(self)),
                         ("断开连接", lambda: self.call("stop"))):
            item = Gtk.MenuItem(label=text)
            item.connect("activate", lambda _, f=cb: f())
            menu.append(item)
        menu.show_all()
        menu.popup_at_pointer(event)
        return True

    def release_pty(self):
        if self.resize_timer:
            GLib.source_remove(self.resize_timer)
            self.resize_timer = 0
        if self.watch:
            GLib.source_remove(self.watch)
            self.watch = 0
        if self.slave is not None:
            # VTE owns the master. Closing our raw slave sends EOF. Explicit
            # set_pty(None) can crash libvte 0.76 during widget teardown.
            os.close(self.slave)
            self.slave = None

    def offline(self, reason):
        self.online = False
        self.status = reason
        self.dot.set_text("○")
        self.dot.get_style_context().remove_class("online")
        self.vte.set_input_enabled(False)
        self.release_pty()
        self.files.switch.set_sensitive(False)
        self.bar.show_all()
        self.info.set_text(reason)
        self.info.set_tooltip_text(reason)
        self.app.update_status()

    def event(self, event):
        kind, data = event["kind"], event.get("data")
        if kind == "output":
            self.vte.feed(base64.b64decode(data))
            self.call("ack")
        elif kind == "ready":
            self.online = True
            self.status = "已连接"
            self.bar.hide()
            self.dot.get_style_context().add_class("online")
            self.vte.set_input_enabled(True)
            self.resized()
            self.files.switch.set_sensitive(True)
            if self.files.pane.get_visible() or self.files.window:
                self.files.load_if_needed()
            self.call("recover", self.recovered)
            self.app.refresh_profiles()
            self.app.update_status()
            if self.app.active() is self:
                self.vte.grab_focus()
                self.app.poll()
        elif kind in ("host", "question"):
            authenticate(self, kind, event)
        elif kind == "confirm":
            ok = question(self.app.win, "确认发送此输入？", "操作可能删除根目录或根目录下的一级目录。", "仍然发送", True)
            self.call("confirm", token=event["token"], accept=ok)
        elif kind == "passphrase":
            self.offline(data)
            pw = prompt(self.app.win, "私钥口令", address(self.profile), secret=True)
            if pw is not None and self.alive:
                self.app.retry(self, pw)
        elif kind == "closed":
            self.offline(data)
        elif kind == "transfer":
            self.files.transfer(data)
        elif kind == "warning":
            self.app.notice(data)

    def recovered(self, items, error):
        if not self.alive:
            return
        if error:
            self.app.notice(error)
        for item in items or []:
            if item["id"] not in self.files.jobs:
                self.files.transfer(item)

    def sample(self):
        if not self.online or self.sampling:
            return
        self.sampling = True

        def received(data, error):
            self.sampling = False
            if self.alive and self.online:
                first = not self.stats
                self.stats = {} if error else data
                self.monitor_error = error or ""
                if self.app.active() is self:
                    self.app.monitor.render(self)
                    self.app.update_status()
                    if first and not error and data["cpu"] < 0:
                        GLib.timeout_add(500, self.first_rates, data)
        self.call("sample", received)

    def first_rates(self, baseline):
        # A regular poll or a tab switch may have superseded the baseline.
        if self.alive and self.online and self.stats is baseline and self.app.active() is self:
            self.app.poll()
        return False

    def forwarding(self):
        d, pane = dialog(self.app.win, "本地端口转发", "添加转发", 480)
        add(pane, label("仅监听 127.0.0.1，断开连接后自动停止。", "muted"))
        row = add(pane, box(gap=8))
        local = add(row, Gtk.SpinButton.new_with_range(0, 65535, 1))
        local.set_tooltip_text("本地端口，0 为自动分配")
        add(row, label("→"))
        host = add(row, Gtk.Entry(placeholder_text="目标主机", text="127.0.0.1"), True)
        port = add(row, Gtk.SpinButton.new_with_range(1, 65535, 1))
        port.set_value(8080)
        items = add(pane, box(True, 6))
        active = True

        def refresh(*_):
            if not active:
                return
            for w in items.get_children():
                w.destroy()
            self.call("forwards", show)

        def show(data, error):
            if not active:
                return
            if error:
                return alert(d, error)
            for item in data or []:
                line = add(items, box(gap=8))
                add(line, label(f"{item['Local']}  →  {item['Target']}", "", True), True)
                add(line, button("停止", lambda x=item["Local"]: self.call("unforward", refresh, local=x)))
            items.show_all()

        def added(_, error):
            if active:
                if error:
                    alert(d, error)
                else:
                    refresh()

        refresh()
        d.show_all()
        while d.run() == Gtk.ResponseType.OK and self.alive:
            self.call("forward", added, number=local.get_value_as_int(), name=host.get_text(), port=port.get_value_as_int())
        active = False
        d.destroy()

    def close(self):
        self.call("stop")
        self.online = self.alive = False
        self.release_pty()
        if self.files.window:
            self.files.window.destroy()
