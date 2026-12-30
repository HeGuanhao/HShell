"""SFTP operations and the bounded transfer list for one SSH tab."""
from datetime import datetime
import posixpath

from widgets import (Gtk, Pango, add, alert, box, button, choose, dialog, label,
                     prompt, question, scroll, size, styled)


def table(columns):
    model = Gtk.ListStore(*([str] * len(columns) + [object]))
    view = Gtk.TreeView(model=model, enable_search=True, search_column=0)
    for index, (title, width) in enumerate(columns):
        renderer = Gtk.CellRendererText(ellipsize=Pango.EllipsizeMode.END)
        col = Gtk.TreeViewColumn(title, renderer, text=index)
        col.set_resizable(True)
        col.set_sizing(Gtk.TreeViewColumnSizing.FIXED)
        col.set_fixed_width(width)
        col.set_expand(index == 0)
        view.append_column(col)
    return model, view


def selected(view):
    model, it = view.get_selection().get_selected()
    return model.get_value(it, model.get_n_columns() - 1) if it else None


def modified(ms):
    try:
        return datetime.fromtimestamp(ms / 1000).strftime("%Y-%m-%d %H:%M")
    except (OSError, ValueError, OverflowError):
        return "—"


class Files:
    def __init__(self, tab):
        self.tab = tab
        self.path = ""
        self.listing = {}
        self.seq = 0
        self.jobs = {}
        self.window = None
        self.pane = styled(box(True), "files")
        self.switch = Gtk.Stack()
        bar = add(self.pane, box(gap=4, margin=4))
        add(bar, button("文件", lambda: self.show("files"), "folder-symbolic"))
        self.tasks = add(bar, button("传输列表", lambda: self.show("tasks")))
        self.message = add(bar, label("", "muted", True), True)
        add(bar, button("", self.toggle, "window-new-symbolic", "独立显示或收回文件面板"))
        add(self.pane, self.switch, True)
        browse = box(True)
        self.switch.add_named(browse, "files")
        self.tools = add(browse, box(gap=3, margin=4))
        add(self.tools, button("", lambda: self.load("~"), "go-home-symbolic", "主目录"))
        add(self.tools, button("", lambda: self.load(posixpath.dirname(self.path)), "go-up-symbolic", "上一级"))
        self.location = add(self.tools, Gtk.Entry(width_chars=12, placeholder_text="远程路径"), True)
        self.location.connect("activate", lambda w: self.load(w.get_text()))
        add(self.tools, button("", self.load, "view-refresh-symbolic", "刷新"))
        for name, icon, op in (
            ("上传文件", "go-up-symbolic", lambda: self.upload(False)),
            ("上传文件夹", "folder-open-symbolic", lambda: self.upload(True)),
            ("下载", "go-down-symbolic", self.download),
            ("新建文件夹", "folder-new-symbolic", lambda: self.action("mkdir")),
            ("新建文件", "document-new-symbolic", lambda: self.action("create")),
            ("重命名", "document-edit-symbolic", lambda: self.action("rename")),
            ("修改权限", "changes-prevent-symbolic", lambda: self.action("chmod")),
            ("删除文件或空目录", "user-trash-symbolic", lambda: self.action("remove"))):
            add(self.tools, button("", op, icon, name))
        self.model, self.view = table([("名称", 220), ("大小", 87), ("修改时间", 156), ("权限", 112), ("属主", 100)])
        self.view.connect("row-activated", lambda *_: self.open_item())
        add(browse, scroll(self.view, True), True)
        bottom = add(browse, box(gap=6, margin=4))
        self.query = add(bottom, Gtk.SearchEntry(placeholder_text="按文件名筛选"))
        self.query.connect("search-changed", lambda _: self.page(0))
        self.count = add(bottom, label("", "muted"), True)
        self.back = add(bottom, button("", lambda: self.page(-1), "go-previous-symbolic", "上一页"))
        self.next = add(bottom, button("", lambda: self.page(1), "go-next-symbolic", "下一页"))
        jobs = box(True)
        self.switch.add_named(jobs, "tasks")
        toolbar = add(jobs, box(gap=6, margin=4))
        for title, op in (("暂停", "pause"), ("继续", "resume"), ("取消传输", "cancel"), ("清理断点", "discard")):
            add(toolbar, button(title, lambda op=op: self.control(op)))
        self.jobmodel, self.jobview = table([("任务", 158), ("进度", 210), ("速率", 126), ("状态", 144), ("详情", 212)])
        self.jobview.set_tooltip_column(4)
        add(jobs, scroll(self.jobview, True), True)
        self.switch.set_sensitive(False)

    def parent(self):
        return self.window or self.tab.app.win

    def toggle(self):
        self.pane.get_parent().remove(self.pane)
        if self.window:
            self.window.destroy()
            self.window = None
            self.tab.page.pack2(self.pane, resize=False, shrink=True)
            self.pane.show_all()
        else:
            self.window = Gtk.Window(title=f"{self.tab.profile['name']} · HShell 文件", transient_for=self.tab.app.win)
            self.window.set_default_size(890, 490)
            self.window.connect("delete-event", self.dock)
            self.window.add(self.pane)
            self.window.show_all()
        self.load_if_needed()

    def dock(self, *_):
        self.toggle()
        return True

    def show(self, name):
        self.switch.set_visible_child_name(name)
        self.load_if_needed()

    def load_if_needed(self):
        if self.tab.online and not self.path and not self.seq:
            self.load(self.tab.profile.get("startDir") or "~")

    def display(self, data):
        self.listing = data
        self.path = data["path"]
        self.location.set_text(self.path)
        self.location.set_position(-1)
        self.view.set_model(None)
        self.model.clear()
        for item in data["entries"]:
            kind = item["kind"]
            desc = {"dir": "文件夹", "link": "链接", "special": "特殊文件"}.get(kind, size(item["size"]))
            self.model.append([item["name"] + ("/" if kind == "dir" else ""), desc,
                               modified(item["modified"]), item["mode"], item["owner"], item])
        self.view.set_model(self.model)
        start, end, total = data["start"], data["start"] + len(data["entries"]), data["total"]
        count = f"{start + 1}–{end} / {total} 项" if total else "0 项"
        if data["skipped"]:
            count += f" · 已跳过 {data['skipped']} 项"
        self.count.set_text(count)
        self.back.set_sensitive(start > 0)
        self.next.set_sensitive(end < total)
        self.message.set_text("双击目录进入，双击文件预览或编辑")

    def load(self, path=None, page=None):
        if not self.tab.online:
            return
        self.seq += 1
        action = self.seq
        self.message.set_text("正在读取…")
        target = path if path is not None else self.path
        if page is None and target != self.path:
            self.query.set_text("")
        self.view.set_sensitive(False)
        self.tools.set_sensitive(False)

        def listed(rows, err):
            if not self.tab.alive or action != self.seq:
                return
            self.view.set_sensitive(True)
            self.tools.set_sensitive(True)
            if err:
                self.message.set_text(err)
                self.message.set_tooltip_text(err)
                self.location.set_text(self.path)
            else:
                self.message.set_tooltip_text(None)
                self.display(rows)

        self.tab.call("list" if page is None else "page", listed, dir=target,
                      name=self.query.get_text(), number=page or 0)

    def page(self, delta):
        if self.path and self.tools.get_sensitive():
            offset = self.listing["start"] + delta * self.listing["step"] if delta else 0
            self.load(page=max(0, offset))

    def item(self):
        item = selected(self.view)
        if not item:
            self.message.set_text("请先选择远程文件或目录")
        elif item["kind"] not in ("dir", "file"):
            self.message.set_text("仅支持普通文件或目录")
        else:
            return item

    def done(self, _, err):
        if not self.tab.alive:
            return
        if err:
            alert(self.parent(), err, "文件操作失败")
        else:
            self.load()

    def action(self, op):
        if not self.path:
            return
        params = {"dir": self.path}
        if op in ("mkdir", "create"):
            title = "新建文件夹" if op == "mkdir" else "新建文件"
            params["name"] = prompt(self.parent(), title, "名称")
        else:
            entry = self.item()
            if not entry:
                return
            params["entry"] = entry
            if op == "rename":
                params["name"] = prompt(self.parent(), "重命名", "新名称", entry["name"])
            if op == "chmod":
                mode = prompt(self.parent(), "修改权限", entry["name"] + " · 输入三位八进制权限", f"{entry['perm'] & 511:03o}")
                if mode is None:
                    return
                if len(mode) != 3 or not all(c in "01234567" for c in mode):
                    return alert(self.parent(), "权限范围为 000 至 777")
                params["number"] = int(mode, 8)
            if op == "remove" and not question(self.parent(), "确认删除远程文件或空目录？",
                                                 posixpath.join(self.path, entry["name"]), "删除", True):
                return
        if params.get("name", True):
            self.tab.call(op, self.done, **params)

    def open_item(self):
        item = self.item()
        if not item:
            return
        if item["kind"] == "dir":
            self.load(posixpath.join(self.path, item["name"]))
        else:
            self.tab.call("read", lambda data, err: self.edit(item["name"], data, err), dir=self.path, entry=item)

    def edit(self, name, data, error):
        if not self.tab.alive:
            return
        if error:
            return alert(self.parent(), error)
        d, pane = dialog(self.parent(), name, "保存", 760)
        d.set_default_size(760, 510)
        app = self.tab.app
        status = add(pane, label(data["format"] + "   " + data["readOnly"], "muted"))
        status.set_line_wrap(True)
        status.set_max_width_chars(72)
        text = Gtk.TextView(monospace=True, editable=not data["readOnly"], wrap_mode=Gtk.WrapMode.NONE)
        buf = text.get_buffer()
        buf.set_text(data["text"])
        buf.set_modified(False)
        add(pane, scroll(text, True), True)
        d.set_response_sensitive(Gtk.ResponseType.OK, not data["readOnly"])
        saving = committed = failed = False

        def state(busy, message):
            nonlocal saving
            saving = busy
            status.set_text(message)
            editable = not (busy or failed or data["readOnly"])
            text.set_editable(editable)
            d.set_response_sensitive(Gtk.ResponseType.OK, editable)
            d.set_response_sensitive(Gtk.ResponseType.CANCEL, not busy)

        def core_failed(reason):
            nonlocal failed
            failed = True
            note = "保存结果未知，请重新连接后核对。" if saving else ""
            state(False, f"{reason} {note}请先复制需要保留的内容，关闭编辑器后将退出 HShell。")
            text.grab_focus()

        def saved(_, err):
            nonlocal committed
            if err:
                state(False, "未保存，编辑内容仍保留。 " + err)
            else:
                committed = True
                d.response(Gtk.ResponseType.APPLY)

        app.editors.add(core_failed)
        try:
            d.show_all()
            if app.core.failed or app.core.closing:
                core_failed("核心已停止。")
            while not committed:
                response = d.run()
                if committed or saving:
                    continue
                if response == Gtk.ResponseType.OK:
                    if failed or data["readOnly"] or not question(d, "确认保存到远程服务器？", name, "保存"):
                        continue
                    if failed or app.core.failed or app.core.closing or not self.tab.alive:
                        if not failed:
                            state(False, "会话已关闭，请先复制需要保留的内容。")
                        continue
                    # Keep one interactive dialog. Failure can be synchronous
                    # (a full queue) or arrive later while waiting for a reply.
                    state(True, "正在保存到远程服务器…")
                    self.tab.call("write", saved, token=data["token"], text=buf.get_text(*buf.get_bounds(), True))
                    continue
                if buf.get_modified() and not question(d, "放弃未保存的更改？", name, "放弃", True):
                    continue
                if not failed:
                    self.tab.call("discardEdit", token=data["token"])
                break
            if committed and not failed:
                self.load()
        finally:
            app.editors.discard(core_failed)
            d.destroy()
            if failed and not app.editors:
                app.quit()

    def upload(self, folder):
        if not self.path:
            return
        action = Gtk.FileChooserAction.SELECT_FOLDER if folder else Gtk.FileChooserAction.OPEN
        paths = choose(self.parent(), "上传文件夹" if folder else "上传文件", action, multiple=not folder)
        if not paths:
            return
        if len(paths) > 16:
            return alert(self.parent(), "请分批选择，每次最多 16 个文件。")
        self.show("tasks")
        for local in paths:
            self.tab.call("upload", dir=self.path, local=local)

    def download(self):
        item = self.item()
        if not item:
            return
        isdir = item["kind"] == "dir"
        paths = choose(self.parent(), "选择保存位置", Gtk.FileChooserAction.SELECT_FOLDER if isdir
                       else Gtk.FileChooserAction.SAVE, item["name"])
        if paths:
            self.show("tasks")
            self.tab.call("download", entry=item, local=paths[0], dir=self.path)

    def control(self, op):
        item = selected(self.jobview)
        if not item:
            self.message.set_text("请先选择一项传输")
            return
        if op in ("discard", "cancel") and not question(self.parent(), "确认停止并清理临时内容？",
                                                        item["name"], "确认", True):
            return
        self.tab.call(op, ref=item["id"])

    def transfer(self, task):
        status = {"queued": "排队", "running": "传输中", "paused": "已暂停", "done": "完成", "unknown": "待核对",
                  "cancelled": "已取消", "failed": "失败", "cleanup": "待清理"}.get(task["state"], task["state"])
        up = task["direction"] == "upload"
        checking = task.get("checkTotal", 0) > 0
        done, total = ((task.get("checked", 0), task["checkTotal"]) if checking
                       else (task["completed"], task["total"]))
        fraction = f"{done * 100 // total}%" if total else ("100%" if task["state"] == "done" else "")
        amount = f"{fraction}   {size(done)} / {size(total)}" if fraction else "—"
        rate = task.get("bytesPerSecond", 0)
        speed = size(rate) + "/s" if rate else "—"
        if rate and task["state"] == "done":
            speed = "平均 " + speed
        row = [("↑  " if up else "↓  ") + task["name"], amount, speed,
               task.get("step") or status, task["message"] or task["local"], task]
        ref = task["id"]
        if ref in self.jobs:
            self.jobmodel[self.jobs[ref]] = row
        else:
            self.jobs[ref] = self.jobmodel.prepend(row)
        for key, it in list(self.jobs.items()):
            if len(self.jobs) <= 60:
                break
            if self.jobmodel.get_value(it, 5)["state"] in ("done", "cancelled"):
                self.jobmodel.remove(it)
                del self.jobs[key]
        active = [r for r in self.jobmodel if r[5]["state"] in ("running", "queued")]
        title = f"传输列表  {len(active)}" if active else "传输列表"
        if len(active) == 1:
            item = active[0]
            title += f"   {item[0][0]} {item[3]}  {item[1].split()[0]}  {item[2]}"
        self.tasks.set_label(title)
        if task["state"] == "done" and up and self.path == posixpath.dirname(task["remote"]):
            self.load()

    def busy(self):
        return any(row[5]["state"] in ("running", "queued") for row in self.jobmodel)
