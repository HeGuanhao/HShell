"""HShell Linux desktop. All GTK and VTE objects belong to this main loop."""
from widgets import Gdk, GLib, Gtk, add, alert, box, button, clear, image, label, prompt, question, scroll, styled
from gi.repository import GdkPixbuf
from bridge import BASE, Core
from connections import address, edit_group, edit_profile, group_label, parse_target, size_group_combo
from monitor import Monitor
from session import Session


IDLE_PRESETS = (0, 1, 5, 10, 15, 30, 60, 120, 240)


class HShell(Gtk.Application):
    def __init__(self):
        super().__init__(application_id="io.github.HeGuanhao.HShell")
        GLib.set_application_name("HShell")
        GLib.set_prgname("hshell")
        self.win = None
        self.core = None
        self.tabs = {}
        self.editors = set()
        self.profiles = []
        self.groups = []
        self.version = ""
        self.notice_timer = 0
        self.closing = self.dark = False
        self.files_visible = True

    def do_activate(self):
        if self.win:
            self.win.present()
            return
        self.win = Gtk.ApplicationWindow(application=self, title="HShell 远程终端")
        self.win.set_default_size(1230, 790)
        self.win.set_icon_from_file(str(BASE / "hshell.png"))
        self.win.connect("delete-event", self.exiting)
        self.win.connect("key-press-event", self.shortcuts)
        css = Gtk.CssProvider()
        css.load_from_path(str(BASE / "style.css"))
        Gtk.StyleContext.add_provider_for_screen(Gdk.Screen.get_default(), css, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
        layout = box(True)
        self.win.add(layout)
        self.tools = add(layout, styled(box(gap=6, margin=7), "tools"))
        add(self.tools, button("新建连接", lambda: edit_profile(self), "list-add-symbolic", "新建连接  Ctrl+Shift+N", True))
        add(self.tools, button("连接管理", self.connections, "folder-symbolic", "连接管理  Ctrl+O"))
        add(self.tools, button("监控", self.toggle_monitor, "computer-symbolic", "切换系统监控"))
        add(self.tools, button("文件", self.toggle_files, "folder-open-symbolic", "切换文件面板"))
        add(self.tools, Gtk.Separator(orientation=Gtk.Orientation.VERTICAL))
        self.duplicate = add(self.tools, button("", self.clone, "tab-new-symbolic", "用当前连接新建标签"))
        self.disconnect = add(self.tools, button("", self.stop, "network-offline-symbolic", "断开当前会话"))
        self.tunnel = add(self.tools, button("", self.forward, "network-transmit-receive-symbolic", "本地端口转发"))
        add(self.tools, label("", "", True), True)
        self.idle = add(self.tools, Gtk.ComboBoxText())
        for minutes in IDLE_PRESETS:
            self.idle.append(str(minutes), f"空闲 {minutes} 分钟断开" if minutes else "不自动断开")
        self.idle.append("custom", "自定义分钟数…")
        self.idle_minutes = 30
        self.idle.set_active_id(str(self.idle_minutes))
        self.idle.set_tooltip_text("所有会话的空闲超时")
        self.idle_handler = self.idle.connect("changed", self.set_idle)
        add(self.tools, button("", self.theme, "weather-clear-night-symbolic", "切换白天与夜间外观"))
        add(self.tools, button("", self.about, "help-about-symbolic", "关于与诊断"))
        main = add(layout, Gtk.Paned(orientation=Gtk.Orientation.HORIZONTAL), True)
        self.side = Gtk.Stack()
        self.side.set_size_request(226, -1)
        main.pack1(self.side, resize=False, shrink=False)
        main.set_position(261)
        library = styled(box(True), "library")
        self.side.add_named(library, "profiles")
        row = add(library, box(gap=4, margin=10))
        add(row, label("我的连接", "heading"), True)
        add(row, button("", lambda: edit_group(self), "folder-new-symbolic", "新建分组"))
        add(row, button("", lambda: edit_profile(self), "list-add-symbolic", "新建连接"))
        grouping = add(library, box(gap=4))
        grouping.set_margin_start(10)
        grouping.set_margin_end(10)
        self.group_filter = add(grouping, Gtk.ComboBoxText(), True)
        size_group_combo(self.group_filter)
        self.manage_group = add(grouping, button("", lambda: edit_group(self, self.current_group()),
                                                  "document-edit-symbolic", "管理分组"))
        self.manage_group.set_sensitive(False)
        self.group_filter.connect("changed", self.group_changed)
        self.search = add(library, Gtk.SearchEntry(placeholder_text="筛选名称、主机或分组", margin_start=10, margin_end=10))
        self.search.connect("search-changed", self.fill_library)
        self.library = box(True, 2, 7)
        add(library, scroll(self.library), True)
        self.monitor = Monitor(self)
        self.side.add_named(self.monitor.view, "monitor")
        self.pages = Gtk.Notebook(scrollable=True, show_border=False)
        main.pack2(self.pages, resize=True, shrink=True)
        self.home = self.home_panel()
        self.pages.append_page(self.home, label("起始页"))
        self.pages.connect("switch-page", self.switched)
        status = add(layout, styled(box(gap=14, margin=6), "status"))
        self.summary = add(status, label("正在启动…", "muted"))
        self.detail = add(status, label("", "muted", True), True)
        self.build = add(status, label("", "muted"))
        self.tools.set_sensitive(False)
        self.home.set_sensitive(False)
        self.win.show_all()
        self.win.present()
        try:
            self.core = Core(self.event)
        except OSError as exc:
            alert(self.win, exc, "无法启动 HShell 核心")
            self.quit()
            return

    def home_panel(self):
        outer = styled(box(True), "home")
        content = add(outer, box(True, 18, 42))
        content.set_halign(Gtk.Align.START)
        brand = add(content, box(gap=13))
        pix = GdkPixbuf.Pixbuf.new_from_file_at_scale(str(BASE / "hshell.png"), 44, 44, True)
        add(brand, Gtk.Image.new_from_pixbuf(pix))
        add(brand, label("HShell", "brand"))
        quick = add(content, box(gap=8))
        self.target = add(quick, Gtk.Entry(placeholder_text="主机地址或 user@host:port", width_chars=31), True)
        self.target.connect("activate", lambda _: self.quick())
        add(quick, button("快速连接", self.quick, "go-next-symbolic", primary=True))
        tools = add(content, box(gap=10))
        add(tools, button("新建连接", lambda: edit_profile(self), "list-add-symbolic"))
        add(tools, button("连接管理", self.connections, "folder-symbolic"))
        add(content, Gtk.Separator())
        add(content, label("最近使用", "heading"))
        self.recent = add(content, box(True, 4))
        return scroll(outer)

    def quick(self):
        try:
            fields = parse_target(self.target.get_text())
        except ValueError as exc:
            return alert(self.win, exc)
        edit_profile(self, fields)

    def refresh_profiles(self):
        def refreshed(rows, error):
            if error:
                self.notice(error)
            else:
                self.profiles = rows
                self.fill_library()
        self.core.send("profiles", refreshed)

    def set_groups(self, names, active=None):
        self.group_filter.remove_all()
        self.groups = names
        self.group_filter.append_text("全部连接")
        self.group_filter.append_text("未分组")
        for name in names:
            self.group_filter.append_text(group_label(name))
        self.group_filter.set_active(names.index(active) + 2 if active in names else 1 if active == "" else 0)

    def current_group(self):
        index = self.group_filter.get_active()
        if index >= 2:
            return self.groups[index - 2]
        return "" if index == 1 else None

    def group_changed(self, widget):
        if widget.get_active() >= 0:
            self.manage_group.set_sensitive(bool(self.current_group()))
            self.search.set_text("")
            self.fill_library()

    def fill_library(self, *_):
        query = self.search.get_text().casefold().strip()
        clear(self.library)
        clear(self.recent)
        recent = 0
        for row in self.profiles:
            if row.get("lastUsed", 0) and recent < 5:
                link = styled(button(row["name"], lambda p=row: self.open_profile(p), "network-server-symbolic",
                                     address(row)), "recent")
                link.get_child().set_halign(Gtk.Align.START)
                add(self.recent, link)
                recent += 1
        if not recent:
            add(self.recent, label("连接成功后，常用主机会显示在这里。", "muted"))
        self.recent.show_all()
        active, last_group = self.current_group(), None
        for row in sorted(self.profiles, key=lambda p: (p["group"].casefold(), p["group"], p["name"].casefold())):
            if active is not None and row["group"] != active:
                continue
            if query and query not in " ".join([address(row), row["name"], group_label(row["group"])]).casefold():
                continue
            if active is None and row["group"] != last_group:
                last_group = row["group"]
                add(self.library, label(group_label(last_group), "group", True))
            item = add(self.library, box(gap=2))
            link = add(item, button("", lambda p=row: self.open_profile(p), tip=address(row)), True)
            block = box(True, 4)
            link.add(block)
            add(block, label(row["name"], "heading", True))
            add(block, label(address(row), "muted", True))
            more = add(item, Gtk.MenuButton())
            more.set_relief(Gtk.ReliefStyle.NONE)
            more.add(image("view-more-symbolic"))
            menu = Gtk.Menu()
            for title, action in (("连接", self.open_profile), ("编辑", lambda p: edit_profile(self, p)),
                                  ("删除连接", self.delete_profile)):
                opt = Gtk.MenuItem(label=title)
                opt.connect("activate", lambda _, fn=action, p=row: fn(p))
                menu.append(opt)
            menu.show_all()
            more.set_popup(menu)
        if not self.library.get_children():
            message = "没有匹配的连接" if query else "还没有保存的连接"
            if active is not None and not query:
                message = "组内暂无连接" if active else "没有未分组的连接"
            add(self.library, label(message, "group"))
            if active:
                add(self.library, button("管理分组", lambda: edit_group(self, active), "folder-symbolic"))
        self.library.show_all()

    def delete_profile(self, profile):
        if question(self.win, "删除已保存的连接？", profile["name"] + "\n" + address(profile), "删除", True):
            self.core.send("delete", lambda _, e: alert(self.win, e) if e else self.refresh_profiles(), ref=profile["id"])

    def open_profile(self, profile, secret=""):
        if not self.version or self.closing:
            return
        if not profile.get("remembered") and profile["auth"] == "password" and not secret:
            secret = prompt(self.win, "登录密码", address(profile), secret=True, ok="连接")
            if not secret:
                return
        tab = Session(self, profile)
        self.tabs[tab.id] = tab
        self.pages.append_page(tab.page, tab.head)
        self.pages.set_tab_reorderable(tab.page, True)
        self.pages.set_current_page(self.pages.page_num(tab.page))
        try:
            tab.connect(secret)
        except (GLib.Error, OSError) as exc:
            tab.offline(f"本机伪终端不可用 · {exc}")
        return tab

    def reopen(self, tab, secret=""):
        row = next((x for x in self.profiles if x["id"] == tab.profile["id"]), None)
        if not row:
            return alert(self.win, "这条连接已删除，请新建连接。")
        if any(tab.profile.get(k) != row.get(k) for k in ("host", "port", "user", "auth", "keyPath", "jumpID")):
            return alert(self.win, "该连接的登录信息已改变，请从连接管理中重新打开。")
        return self.open_profile(row, secret)

    def retry(self, tab, secret=""):
        if self.reopen(tab, secret):
            self.close_tab(tab, force=True)

    def close_tab(self, tab, force=False):
        if not tab.alive:
            return
        if not force and (tab.online or tab.files.busy()):
            detail = "关闭标签会中止正在进行的传输。" if tab.files.busy() else address(tab.profile)
            if not question(self.win, "断开并关闭这个标签？", detail, "关闭"):
                return
        tab.close()
        self.tabs.pop(tab.id, None)
        self.pages.remove_page(self.pages.page_num(tab.page))
        tab.page.destroy()
        self.update_status()

    def active(self):
        page = self.pages.get_nth_page(self.pages.get_current_page())
        return next((t for t in self.tabs.values() if t.page == page), None)

    def switched(self, _, page, index):
        GLib.idle_add(self.activate_page)

    def activate_page(self):
        if self.closing:
            return False
        tab = self.active()
        if not self.monitor.window:
            self.side.set_visible_child_name("monitor" if tab else "profiles")
        if tab:
            tab.vte.grab_focus()
            if not tab.files.window:
                tab.files.pane.set_visible(self.files_visible)
                if self.files_visible:
                    tab.files.load_if_needed()
        else:
            self.target.grab_focus()
        self.monitor.render(tab)
        self.update_status()
        self.monitor.poll(refresh=True)
        return False

    def connections(self):
        self.side.set_visible_child_name("profiles")
        self.side.show()
        self.search.grab_focus()

    def toggle_monitor(self):
        if self.monitor.window:
            self.monitor.window.present()
        elif self.side.get_visible() and self.side.get_visible_child_name() == "monitor":
            self.side.hide()
        else:
            self.side.set_visible_child_name("monitor")
            self.side.show()

    def toggle_files(self):
        tab = self.active()
        if not tab:
            return self.notice("请先切换到 SSH 会话。")
        if tab.files.window:
            tab.files.window.present()
            return
        self.files_visible = not self.files_visible
        tab.files.pane.set_visible(self.files_visible)
        if self.files_visible:
            tab.files.load_if_needed()

    def set_idle(self, combo):
        selected = combo.get_active_id()
        if not selected or not self.version:
            return
        if selected == "custom":
            # Restore the selection before running a modal prompt. Cancelling
            # must not restart the idle clocks of existing sessions.
            with combo.handler_block(self.idle_handler):
                combo.set_active_id(str(self.idle_minutes))
            value = str(self.idle_minutes or 30)
            while True:
                value = prompt(self.win, "自定义空闲超时", f"空闲多少分钟后断开会话（1–{self.max_idle}）", value)
                if value is None:
                    return
                value = value.strip()
                if (len(value) <= len(str(self.max_idle)) and value.isascii() and value.isdecimal()
                        and 1 <= int(value) <= self.max_idle):
                    break
                alert(self.win, f"请输入 1 到 {self.max_idle} 之间的整数。")
            minutes = int(value)
            with combo.handler_block(self.idle_handler):
                if not combo.set_active_id(str(minutes)):
                    if len(combo.get_model()) > len(IDLE_PRESETS) + 1:
                        combo.remove(len(IDLE_PRESETS))
                    combo.insert(len(IDLE_PRESETS), str(minutes), f"空闲 {minutes} 分钟断开")
                    combo.set_active_id(str(minutes))
        else:
            minutes = int(selected)
        if minutes != self.idle_minutes:
            self.idle_minutes = minutes
            self.core.send("idle", number=minutes)

    def update_status(self):
        if self.closing:
            return
        tab = self.active()
        online = bool(tab and tab.online)
        self.duplicate.set_sensitive(bool(tab))
        self.tunnel.set_sensitive(online)
        self.disconnect.set_sensitive(online)
        self.summary.set_text(f"{sum(t.online for t in self.tabs.values())} 个活动会话")
        if not self.notice_timer:
            info = "SSH   ·   SFTP"
            if tab:
                info = f"{address(tab.profile)}   ·   {tab.status}   ·   {tab.profile['encoding'].upper()}"
                if online and tab.stats:
                    info += f"   ·   {tab.stats['latency']} ms"
            self.detail.set_text(info)

    def notice(self, text):
        if self.notice_timer:
            GLib.source_remove(self.notice_timer)
        self.detail.set_text(text)
        self.detail.set_tooltip_text(text)

        def restore():
            self.notice_timer = 0
            self.detail.set_tooltip_text(None)
            self.update_status()
            return False
        self.notice_timer = GLib.timeout_add_seconds(8, restore)

    def event(self, event):
        kind = event["kind"]
        if kind == "init":
            self.profiles, self.version = event["data"], event["version"]
            self.set_groups(event["groups"])
            self.build.set_text(f"Linux x86_64    ·    v{self.version}")
            self.tools.set_sensitive(True)
            self.home.set_sensitive(True)
            self.fill_library()
            self.update_status()
            self.max_idle = event["maxIdleMinutes"]
            self.core.send("idle", number=self.idle_minutes)
            self.monitor.configure(event.get("monitorAll", False), event.get("monitorError"))
            if not self.core.diag:
                self.notice("无法启用崩溃日志，请检查本机状态目录权限。")
        elif kind == "fatal":
            if self.editors:
                self.closing = True
                self.monitor.stop_timer()
                for failed in tuple(self.editors):
                    failed(event["error"])
                return  # Let the user copy their work before the last editor closes.
            alert(self.win, event["error"], "HShell 无法继续运行")
            self.quit()
        elif kind == "reply":
            if event.get("error") and (not event.get("id") or event["id"] in self.tabs):
                alert(self.win, event["error"])
        elif event.get("id") in self.tabs:
            self.tabs[event["id"]].event(event)

    def clone(self):
        if self.active():
            self.reopen(self.active())

    def stop(self):
        tab = self.active()
        if tab and question(self.win, "断开当前会话？", "进行中的传输也会中止。", "断开"):
            tab.call("stop")

    def forward(self):
        if self.active() and self.active().online:
            self.active().forwarding()

    def theme(self):
        self.dark = not self.dark
        Gtk.Settings.get_default().set_property("gtk-application-prefer-dark-theme", self.dark)
        ctx = self.win.get_style_context()
        (ctx.add_class if self.dark else ctx.remove_class)("night")

    def shortcuts(self, _, event):
        if not self.version:
            return False
        key = Gdk.keyval_to_lower(event.keyval)
        mods = event.state & Gtk.accelerator_get_default_mod_mask()
        ctrl, shift = Gdk.ModifierType.CONTROL_MASK, Gdk.ModifierType.SHIFT_MASK
        if mods == ctrl and not self.active() and key in (Gdk.KEY_n, Gdk.KEY_o):
            self.connections() if key == Gdk.KEY_o else edit_profile(self)
        elif mods == ctrl | shift and key == Gdk.KEY_n:
            edit_profile(self)
        elif mods == ctrl | shift and key == Gdk.KEY_t:
            self.clone()
        elif mods == ctrl | shift and key == Gdk.KEY_w and self.active():
            self.close_tab(self.active())
        elif mods == ctrl and key in (Gdk.KEY_Page_Down, Gdk.KEY_Page_Up):
            self.pages.next_page() if key == Gdk.KEY_Page_Down else self.pages.prev_page()
        else:
            return False
        return True

    def about(self):
        d = Gtk.Dialog(title="关于 HShell", transient_for=self.win, modal=True)
        d.add_button("关闭", Gtk.ResponseType.CLOSE)
        pane = d.get_content_area()
        pane.set_spacing(14)
        pane.set_border_width(22)
        add(pane, label(f"HShell  v{self.version}", "brand"))
        add(pane, label("Linux x86_64  ·  GTK 3 / VTE  ·  HeGuanhao", "muted"))
        add(pane, label("Ctrl+Shift+N  新建连接     Ctrl+Shift+T  复制会话\nCtrl+Shift+C / V  复制与粘贴     Ctrl+Shift+W  关闭标签"))
        if self.core.diag:
            add(pane, label(str(self.core.diag.directory), "muted", True))
            add(pane, button("打开崩溃日志目录", lambda: self.browse(self.core.diag.directory.as_uri())))
        add(pane, button("查看版本与下载", lambda: self.browse("https://github.com/HeGuanhao/HShell/releases/latest")))
        add(pane, button("第三方许可", lambda: self.browse((BASE / "THIRD_PARTY_NOTICES.txt").as_uri())))
        d.show_all()
        d.run()
        d.destroy()

    def browse(self, uri):
        try:
            Gtk.show_uri_on_window(self.win, uri, Gdk.CURRENT_TIME)
        except GLib.Error as exc:
            alert(self.win, exc)

    def exiting(self, *_):
        if self.tabs and not question(self.win, "退出 HShell？", "所有标签都会断开，正在进行的传输会中止。", "退出"):
            return True
        self.quit()
        return True

    def do_shutdown(self):
        self.closing = True
        self.monitor.stop_timer()
        for tab in list(self.tabs.values()):
            tab.close()
        if self.monitor.window:
            self.monitor.window.destroy()
        if self.win:
            self.win.destroy()
        if self.core:
            self.core.close()
        Gtk.Application.do_shutdown(self)
