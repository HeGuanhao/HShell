"""Small native GTK widgets shared by the application and its panels."""
import gi
gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
gi.require_version("Vte", "2.91")
from gi.repository import Gdk, GLib, Gtk, Pango, Vte


def box(vertical=False, gap=0, margin=0):
    return Gtk.Box(orientation=Gtk.Orientation.VERTICAL if vertical else Gtk.Orientation.HORIZONTAL,
                   spacing=gap, margin=margin)


def add(parent, widget, expand=False):
    parent.pack_start(widget, expand, expand, 0)
    return widget


def styled(widget, *classes):
    for name in classes:
        widget.get_style_context().add_class(name)
    return widget


def label(text="", css="", ellipsis=False):
    w = Gtk.Label(label=str(text), xalign=0)
    if ellipsis:
        w.set_ellipsize(Pango.EllipsizeMode.END)
        w.set_max_width_chars(40)
    return styled(w, css) if css else w


def image(name, size=Gtk.IconSize.BUTTON):
    return Gtk.Image.new_from_icon_name(name, size)


def button(text, callback, icon=None, tip=None, primary=False):
    w = Gtk.Button()
    if text:
        w.set_label(text)
    if icon:
        w.set_image(image(icon))
        w.set_always_show_image(True)
    if tip:
        w.set_tooltip_text(tip)
        w.get_accessible().set_name(tip)
    if primary:
        styled(w, "suggested-action")
    elif not text:
        w.set_relief(Gtk.ReliefStyle.NONE)
    w.connect("clicked", lambda _: callback())
    return w


def scroll(child, horizontal=False):
    w = Gtk.ScrolledWindow()
    w.set_policy(Gtk.PolicyType.AUTOMATIC if horizontal else Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
    w.add(child)
    return w


def question(parent, title, details="", yes="确定", destructive=False):
    d = Gtk.MessageDialog(transient_for=parent, modal=True, destroy_with_parent=True,
                          message_type=Gtk.MessageType.WARNING if destructive else Gtk.MessageType.QUESTION,
                          text=title)
    if details:
        d.format_secondary_text(str(details))
    d.add_button("取消", Gtk.ResponseType.CANCEL)
    ok = d.add_button(yes, Gtk.ResponseType.OK)
    styled(ok, "destructive-action" if destructive else "suggested-action")
    d.set_default_response(Gtk.ResponseType.CANCEL)
    try:
        return d.run() == Gtk.ResponseType.OK
    finally:
        d.destroy()


def alert(parent, message, title="HShell"):
    d = Gtk.MessageDialog(transient_for=parent, modal=True, destroy_with_parent=True,
                          message_type=Gtk.MessageType.ERROR, buttons=Gtk.ButtonsType.CLOSE, text=title)
    d.format_secondary_text(str(message))
    d.run()
    d.destroy()


def dialog(parent, title, ok="确定", width=400):
    d = Gtk.Dialog(title=title, transient_for=parent, modal=True, destroy_with_parent=True)
    d.set_default_size(width, -1)
    d.add_button("取消", Gtk.ResponseType.CANCEL)
    styled(d.add_button(ok, Gtk.ResponseType.OK), "suggested-action")
    d.set_default_response(Gtk.ResponseType.OK)
    pane = d.get_content_area()
    pane.set_spacing(12)
    pane.set_border_width(18)
    return d, pane


def prompt(parent, title, message, value="", secret=False, ok="确定"):
    d, pane = dialog(parent, title, ok)
    info = add(pane, label(message))
    info.set_line_wrap(True)
    info.set_max_width_chars(54)
    entry = add(pane, Gtk.Entry(text=value, visibility=not secret, activates_default=True))
    if secret:
        entry.set_input_purpose(Gtk.InputPurpose.PASSWORD)
    d.show_all()
    entry.grab_focus()
    result = entry.get_text() if d.run() == Gtk.ResponseType.OK else None
    entry.set_text("")
    d.destroy()
    return result


def choose(parent, title, action, name="", multiple=False):
    save = action == Gtk.FileChooserAction.SAVE
    d = Gtk.FileChooserNative.new(title, parent, action, "保存" if save else "选择", "取消")
    d.set_local_only(True)
    d.set_select_multiple(multiple)
    if save:
        d.set_do_overwrite_confirmation(True)
        d.set_current_name(name)
    paths = d.get_filenames() if d.run() == Gtk.ResponseType.ACCEPT else []
    d.destroy()
    return paths


def size(n):
    if n is None or n < 0:
        return "—"
    for unit in ("B", "KiB", "MiB", "GiB", "TiB"):
        if n < 1024 or unit == "TiB":
            return f"{n:.0f} {unit}" if unit == "B" else f"{n:.1f} {unit}"
        n /= 1024


def color(s):
    c = Gdk.RGBA()
    c.parse(s)
    return c


def clear(box_widget):
    for w in box_widget.get_children():
        w.destroy()
