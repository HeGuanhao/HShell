"""Connection book and SSH authentication dialogs."""
import getpass
from urllib.parse import urlsplit

from widgets import Gtk, Pango, add, alert, box, button, choose, dialog, label, prompt, question, scroll

AUTH = {"password": "密码", "key": "私钥文件", "agent": "SSH Agent", "interactive": "交互式认证"}


def address(p):
    host = p["host"]
    if ":" in host:
        host = f"[{host}]"
    return f"{p['user']}@{host}:{p['port']}"


def parse_target(value):
    value = value.strip()
    if not value:
        return {}
    if "://" in value or any(c in value for c in "/?#"):
        raise ValueError("请输入主机或 user@host:port，IPv6 带端口时请使用方括号。")
    if value.rsplit("@", 1)[-1].count(":") > 1 and "[" not in value:
        user, _, host = value.rpartition("@")
        value = (user + "@" if user else "") + f"[{host}]"
    target = urlsplit("//" + value)
    if not target.hostname or target.password is not None or target.port == 0:
        raise ValueError("请输入主机地址，密码请在连接窗口填写。")
    return {"host": target.hostname, "user": target.username or getpass.getuser(), "port": target.port or 22}


def group_label(name):
    if name in ("全部连接", "未分组"):
        return name + "（旧分组）"
    return name or "未分组"


def size_group_combo(combo):
    for cell in combo.get_cells():
        cell.set_property("ellipsize", Pango.EllipsizeMode.END)
        cell.set_property("max-width-chars", 18)


def edit_group(app, original=""):
    title = "管理分组" if original else "新建分组"
    d, pane = dialog(app.win, title, "保存" if original else "创建", 640)
    if original:
        d.add_button("删除分组", 2)
    add(pane, label("分组名称"))
    name = add(pane, Gtk.Entry(text=original, placeholder_text="例如 开发环境", activates_default=True))
    selected = {p["id"] for p in app.profiles if original and p["group"] == original}
    tools = add(pane, box(gap=10))
    search = add(tools, Gtk.SearchEntry(placeholder_text="筛选已有连接"), True)
    count = add(tools, label())
    rows = Gtk.ListStore(bool, str, str, str, str)
    table = Gtk.TreeView(model=rows)
    check = Gtk.CellRendererToggle()
    table.append_column(Gtk.TreeViewColumn("选择", check, active=0))
    for i, (header, width) in enumerate((("连接名称", 160), ("登录地址", 220), ("当前分组", 138)), 1):
        column = Gtk.TreeViewColumn(header, Gtk.CellRendererText(ellipsize=Pango.EllipsizeMode.END), text=i)
        column.set_sizing(Gtk.TreeViewColumnSizing.FIXED)
        column.set_fixed_width(width)
        column.set_expand(True)
        table.append_column(column)
    listing = add(pane, scroll(table), True)
    listing.set_min_content_height(245)
    add(pane, label("勾选后移入本组。取消勾选本组的连接后，它会回到「未分组」。" if original else
                    "每条连接只属于一个组。勾选后移入本组，也可以直接创建空组。", "muted"))

    def refresh(*_):
        query = search.get_text().strip().casefold()
        rows.clear()
        for p in app.profiles:
            values = (p["name"], address(p), group_label(p["group"]))
            if query in " ".join(values).casefold():
                rows.append((p["id"] in selected, *values, p["id"]))
        count.set_text(f"已选 {len(selected)} 条")

    def toggle(_, path):
        row = rows[path]
        (selected.discard if row[0] else selected.add)(row[4])
        row[0] = not row[0]
        count.set_text(f"已选 {len(selected)} 条")

    def select_all():
        ids = {row[4] for row in rows}
        if ids <= selected:
            selected.difference_update(ids)
        else:
            selected.update(ids)
        refresh()

    def done(result, error):
        d.set_sensitive(True)
        if error:
            alert(d, error, "未保存分组")
            d.response(4)
            return
        app.profiles = result["profiles"]
        app.set_groups(result["groups"], target)
        d.response(3)

    add(tools, button("全选 / 取消全选", select_all))
    search.connect("changed", refresh)
    check.connect("toggled", toggle)
    refresh()
    d.show_all()
    name.grab_focus()
    while True:
        response = d.run()
        if response == 2 and original:
            if not question(d, "删除分组？", f"「{original}」内的连接会移至「未分组」，保留配置和凭据。", "删除分组", True):
                continue
            op, target = "delete-group", ""
        elif response == Gtk.ResponseType.OK:
            op, target = "save-group", name.get_text().strip()
        else:
            break
        d.set_sensitive(False)
        app.core.send(op, done, ref=original, name=target, members=list(selected))
        if d.run() != 4:
            break
    d.destroy()


def edit_profile(app, original=None):
    p = original or {}
    d, pane = dialog(app.win, "编辑连接" if p.get("id") else "新建连接", "保存并连接", 500)
    d.add_button("仅保存", 2)
    grid = add(pane, Gtk.Grid(column_spacing=16, row_spacing=10))
    row = 0

    def field(title, widget):
        nonlocal row
        grid.attach(label(title), 0, row, 1, 1)
        widget.set_hexpand(True)
        grid.attach(widget, 1, row, 1, 1)
        row += 1
        return widget

    def text(key, title, hint=""):
        return field(title, Gtk.Entry(text=p.get(key, ""), placeholder_text=hint, activates_default=True))

    def options(title, items, default):
        w = field(title, Gtk.ComboBoxText())
        for key, desc in items.items():
            w.append(key, desc)
        w.set_active_id(default)
        return w

    name = text("name", "名称", "默认使用 用户名@主机")
    group_names = [""] + app.groups
    group = field("分组（可选）", Gtk.ComboBoxText())
    size_group_combo(group)
    for value in group_names:
        group.append_text(group_label(value))
    group.set_active(group_names.index(p.get("group", "")))
    group.set_tooltip_text("可在连接管理中新建分组")
    hostrow = field("主机", box(gap=8))
    host = add(hostrow, Gtk.Entry(text=p.get("host", ""), placeholder_text="域名或 IP 地址"), True)
    port = add(hostrow, Gtk.SpinButton.new_with_range(1, 65535, 1))
    port.set_value(p.get("port", 22))
    user = text("user", "用户名", "登录用户名")
    auth = options("认证", AUTH, p.get("auth", "password"))
    keyrow = field("私钥", box(gap=6))
    key = add(keyrow, Gtk.Entry(text=p.get("keyPath", ""), placeholder_text="选择本机私钥"), True)

    def keyfile():
        names = choose(d, "选择私钥", Gtk.FileChooserAction.OPEN)
        if names:
            key.set_text(names[0])

    add(keyrow, button("", keyfile, "document-open-symbolic", "选择本机私钥"))
    secret = field("密码或口令", Gtk.Entry(visibility=False, activates_default=True))
    secret.set_input_purpose(Gtk.InputPurpose.PASSWORD)
    remember = field("", Gtk.CheckButton(label="在本机记住密码或密钥口令"))
    remember.set_active(p.get("remembered", False))
    jump_items = {"-": "直连"}
    jump_items.update({x["id"]: x["name"] for x in app.profiles if x["id"] != p.get("id")})
    jump = options("跳板连接", jump_items, p.get("jumpID") or "-")
    encoding = options("终端编码", {"utf-8": "UTF-8", "gb18030": "GB18030"}, p.get("encoding", "utf-8"))
    start = text("startDir", "初始目录", "SFTP 默认打开主目录")

    def update(_):
        kind = auth.get_active_id()
        keyrow.set_sensitive(kind == "key")
        for w in (secret, remember):
            w.set_sensitive(kind in ("password", "key"))
        hint = "私钥没有口令时留空" if kind == "key" else "也可在连接时填写"
        secret.set_placeholder_text("留空以沿用已保存的凭据" if p.get("remembered") else hint)

    auth.connect("changed", update)
    update(None)
    d.show_all()
    (host if not p.get("host") else secret if secret.get_sensitive() else name).grab_focus()
    connect = None
    while True:
        result = d.run()
        if result not in (2, Gtk.ResponseType.OK):
            break
        kind = auth.get_active_id()
        pw = secret.get_text() if secret.get_sensitive() else ""
        profile = dict(id=p.get("id", ""), name=name.get_text(), group=group_names[group.get_active()],
                       host=host.get_text(), port=port.get_value_as_int(), user=user.get_text(),
                       auth=kind, encoding=encoding.get_active_id(), keyPath=key.get_text(),
                       jumpID="" if jump.get_active_id() == "-" else jump.get_active_id(),
                       startDir=start.get_text())
        if not profile["host"].strip() or not profile["user"].strip():
            alert(d, "请填写主机和用户名。")
            continue
        draft = dict(profile=profile, secret=pw, remember=remember.get_sensitive() and remember.get_active())
        d.set_sensitive(False)

        def saved(row, error):
            nonlocal connect
            d.set_sensitive(True)
            if error:
                alert(d, error, "未保存连接")
                d.response(4)
                return
            if app.current_group() is not None and app.current_group() != row["group"]:
                app.group_filter.set_active(group_names.index(row["group"]) + 1)
            app.refresh_profiles()
            if result == Gtk.ResponseType.OK:
                connect = (row, pw)
            d.response(3)

        app.core.send("save", saved, draft=draft)
        if d.run() == 3:
            break
    secret.set_text("")
    d.destroy()
    if connect:
        app.open_profile(*connect)


def authenticate(tab, kind, event):
    parent = tab.app.win
    data = event["data"]
    if kind == "host":
        changed = bool(data["previous"])
        details = f"{data['address']}\n{data['algorithm']}\n{data['fingerprint']}\n\n"
        if changed:
            details += f"原指纹\n{data['previous']}\n\n主机身份发生变化。"
        details += "请通过可信渠道核实指纹，确认一致后再继续。"
        ok = question(parent, "主机指纹已变化" if changed else "首次连接此主机",
                      details, "信任新指纹" if changed else "信任并继续", changed)
        if tab.alive:
            tab.call("answer", accept=ok)
    elif kind == "question":
        msg = "\n".join(filter(None, [data["Address"], data["Instruction"], data["Prompt"]]))
        value = prompt(parent, "SSH 交互式认证", msg, secret=True)
        if tab.alive:
            tab.call("respond", token=data["Token"], accept=value is not None, secret=value or "")
