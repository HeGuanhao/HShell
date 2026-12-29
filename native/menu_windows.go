package main

import (
	"slices"
	"strconv"
	"unsafe"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lxn/win"
)

// Commands are bound to the active session at dispatch time. No menu
// closure keeps a previously disconnected tab, terminal or transfer alive.
const (
	cmdNew = 2400 + iota
	cmdManager
	cmdEdit
	cmdSettings
	cmdHide
	cmdQuit
	cmdClone
	cmdDisconnect
	cmdReconnect
	cmdReconnectAll
	cmdNext
	cmdPrevious
	cmdCloseTab
	cmdCopy
	cmdPaste
	cmdPasteSelected
	cmdSelectionToCommand
	cmdSelectScreen
	cmdFind
	cmdFocus
	cmdCopyOnSelect
	cmdClear
	cmdSidebar
	cmdFiles
	cmdNumbers
	cmdBottom
	cmdZoomIn
	cmdZoomOut
	cmdZoomReset
	cmdUpload
	cmdDownload
	cmdPreviewFile
	cmdEditFile
	cmdArchive
	cmdNewFile
	cmdFileMode
	cmdFileProperties
	cmdFileSort
	cmdRenameFile
	cmdDeleteFile
	cmdMakeDir
	cmdRefresh
	cmdCopyPath
	cmdTree
	cmdHidden
	cmdTransfers
	cmdShortcuts
	cmdNotices
	cmdReleaseNotes
	cmdUpdate
	cmdAbout
	cmdTaskManager
	cmdFavorites
	cmdWorkspaces
	cmdImportSSH
	cmdExportSSH
	cmdForward
	cmdOnePane
	cmdTwoPane
	cmdFourPane
	cmdRecording
	cmdReadLog
	cmdKeywords
	cmdAppearance
	cmdComfortable
	cmdCommandColors
	cmdStatusColors
	cmdColorKeywords
	cmdSounds
	cmdMute
	cmdDataDirectory
	cmdErrorGuide
	cmdIdle
	cmdParallel
	cmdDeleteTree
	cmdDirectories
	cmdPanelColors
	cmdPanelsLight
	cmdPanelsDark
	cmdMonitorItems
	cmdFloatMonitor
	cmdFloatFiles
	cmdIdleCustom
	cmdUploadFolder
	cmdGlobalTimeout
	cmdCrashDirectory
)

const cmdSoundBase = 2600
const sysAbout = 0x1ad0
const (
	menuPopup     = 0x10
	menuSeparator = 0x800
	menuRight     = 0x4000
	menuChecked   = 8
	menuGray      = 1
)

type entry struct {
	id    int
	title string
}
type group struct {
	title string
	items []entry
}

var groups = []group{
	{"连接(&C)", []entry{{cmdNew, "新建连接…\tCtrl+Shift+N"}, {cmdManager, "连接管理…\tCtrl+Shift+O"}, {cmdEdit, "编辑当前连接…"}, {}, {cmdSettings, "偏好设置…"}, {cmdGlobalTimeout, "全局会话超时…"}, {}, {cmdHide, "收进系统托盘"}, {cmdQuit, "退出 HShell\tAlt+F4"}}},
	{"会话(&S)", []entry{{cmdClone, "在新标签打开相同连接"}, {cmdDisconnect, "断开连接"}, {cmdReconnect, "重连"}, {cmdReconnectAll, "重连所有…"}, {cmdIdle, "全局会话超时"}, {}, {cmdNext, "下一个标签\tCtrl+Tab"}, {cmdPrevious, "上一个标签\tCtrl+Shift+Tab"}, {cmdCloseTab, "关闭当前标签\tCtrl+Shift+W"}}},
	{"编辑(&E)", []entry{{cmdCopy, "复制选区\tCtrl+Shift+C"}, {cmdPasteSelected, "粘贴选区\t右键"}, {cmdSelectionToCommand, "将选区放入命令栏"}, {cmdPaste, "粘贴剪贴板\tCtrl+V"}, {cmdSelectScreen, "选择当前屏幕"}, {cmdCopyOnSelect, "拖选即复制"}, {}, {cmdFind, "查找终端内容…\tCtrl+Shift+F"}, {cmdFocus, "聚焦命令栏\tCtrl+Shift+L"}, {cmdClear, "清除滚动历史"}}},
	{"视图(&V)", []entry{{cmdSidebar, "监控侧栏"}, {cmdFiles, "文件面板"}, {cmdMonitorItems, "自定义监控项目…"}, {cmdFloatMonitor, "独立监控窗口"}, {cmdFloatFiles, "独立文件窗口"}, {}, {cmdNumbers, "显示行号"}, {cmdBottom, "回到最新输出"}, {}, {cmdOnePane, "单窗口"}, {cmdTwoPane, "左右分屏"}, {cmdFourPane, "四分屏"}, {}, {cmdZoomIn, "放大终端字号\tCtrl++"}, {cmdZoomOut, "缩小终端字号\tCtrl+-"}, {cmdZoomReset, "还原终端字号\tCtrl+0"}}},
	{"外观(&A)", []entry{
		{cmdAppearance, "字体、背景与预览…"}, {cmdPanelColors, "监控与文件面板"}, {cmdComfortable, "舒适阅读预设…"}, {},
		{cmdCommandColors, "命令与参数着色"}, {cmdStatusColors, "日志状态着色"}, {cmdColorKeywords, "当前标签关键字高亮…"},
	}},
	{"文件(&F)", []entry{
		{cmdPreviewFile, "预览文件\tF3"}, {cmdEditFile, "编辑文件…\tF4"}, {cmdFileProperties, "属性…"}, {},
		{cmdUpload, "上传文件…"}, {cmdUploadFolder, "上传文件夹…"}, {cmdDownload, "下载文件或文件夹…"}, {cmdArchive, "打包传输为 ZIP…"}, {cmdTransfers, "传输队列"}, {cmdParallel, "并发传输数"}, {},
		{cmdNewFile, "新建文件…"}, {cmdMakeDir, "新建文件夹…"}, {cmdRenameFile, "重命名…\tF2"}, {cmdFileMode, "文件权限…"}, {cmdDeleteFile, "永久删除文件或空目录\tDel"}, {}, {cmdDeleteTree, "在服务器上永久删除整个目录（含内容）"}, {},
		{cmdRefresh, "刷新远程目录\tF5"}, {cmdDirectories, "常用目录与最近浏览…"}, {cmdCopyPath, "复制当前目录路径"}, {cmdFileSort, "排序方式…"}, {cmdTree, "目录树"}, {cmdHidden, "显示隐藏文件"},
	}},
	{"工具(&T)", []entry{
		{cmdFavorites, "快捷命令与模板…\tCtrl+Shift+K"}, {cmdWorkspaces, "工作区…"}, {},
		{cmdImportSSH, "导入 OpenSSH 配置…"}, {cmdExportSSH, "导出 OpenSSH 配置…"}, {},
		{cmdForward, "本地端口转发…"}, {}, {cmdKeywords, "关键字高亮…"}, {cmdRecording, "记录当前终端输出"}, {cmdReadLog, "查看最近日志…"},
	}},
	soundMenu(),
	{"帮助(&H)", []entry{{cmdShortcuts, "快捷操作"}, {cmdErrorGuide, "错误码查询…"}, {cmdNotices, "第三方许可"}, {cmdDataDirectory, "打开数据目录"}, {cmdCrashDirectory, "打开崩溃日志目录"}, {cmdTaskManager, "打开任务管理器\tCtrl+Shift+Esc"}, {}, {cmdReleaseNotes, "版本日志…"}, {cmdUpdate, "检查更新…"}, {cmdAbout, "关于 HShell"}}},
}
var appendItem = user.NewProc("AppendMenuW")
var checkItem = user.NewProc("CheckMenuItem")

func appendNative(menu win.HMENU, flags, id uintptr, label string) bool {
	ok, _, _ := appendItem.Call(uintptr(menu), flags, id, uintptr(unsafe.Pointer(wide(label))))
	return ok != 0
}

func (a *desktop) installMenu() {
	menu := win.CreateMenu()
	if menu == 0 {
		return
	}
	installed := false
	defer func() {
		if !installed {
			win.DestroyMenu(menu)
		}
	}()
	for _, g := range groups {
		sub := win.CreatePopupMenu()
		if sub == 0 {
			return
		}
		if !appendNative(menu, menuPopup, uintptr(sub), g.title) {
			win.DestroyMenu(sub)
			return
		}
		for _, item := range g.items {
			if options := submenuOptions(item.id); len(options) > 0 {
				if !a.appendOptions(sub, item, options) {
					return
				}
				continue
			}
			flags := uintptr(0)
			if item.id == 0 {
				flags = menuSeparator
			}
			if !appendNative(sub, flags, uintptr(item.id), item.title) {
				return
			}
		}
	}
	if !appendNative(menu, menuRight, cmdAbout, a.versionLabel()) || !win.SetMenu(a.hwnd, menu) {
		return
	}
	installed = true // Windows destroys the menu with its owner window.
	a.menuHandle = menu
	a.refreshIdleLabels()
	if sys := win.GetSystemMenu(a.hwnd, false); sys != 0 {
		appendNative(sys, menuSeparator, 0, "")
		appendNative(sys, 0, sysAbout, "关于 HShell")
	}
}

// Update only the text, retaining the native submenu and its command IDs.
func (a *desktop) refreshIdleLabels() {
	if a.menuHandle == 0 || a.closing {
		return
	}
	value := "永不自动断开"
	if a.prefs.IdleMinutes > 0 {
		value = strconv.Itoa(a.prefs.IdleMinutes) + " 分钟"
	}
	for i, g := range groups {
		for k, v := range g.items {
			if v.id != cmdIdle && v.id != cmdGlobalTimeout {
				continue
			}
			label := "全局会话超时 · " + value
			if v.id == cmdGlobalTimeout {
				label += "…"
			}
			menu := win.GetSubMenu(a.menuHandle, int32(i))
			m := win.MENUITEMINFO{FMask: win.MIIM_STRING, DwTypeData: wide(label)}
			m.CbSize = uint32(unsafe.Sizeof(m))
			win.SetMenuItemInfo(menu, uint32(k), true, &m)
		}
	}
}

func (a *desktop) versionLabel() string {
	if v := a.updates.availableVersion(); v != "" {
		return "发现新版 v" + v + "   ·   关于 HShell"
	} else if a.updates.installOnExit && a.updates.pending != nil {
		return "退出时更新   ·   关于 HShell"
	} else if a.updates.pending != nil {
		return "更新已就绪   ·   关于 HShell"
	}
	return "关于 HShell"
}

func (a *desktop) refreshVersionLabel() {
	if a.menuHandle == 0 || a.closing {
		return
	}
	// Preserve the command and owner-draw data. Resetting the unused bitmap
	// makes Windows discard the cached width of the previous label.
	m := win.MENUITEMINFO{FMask: win.MIIM_STRING | win.MIIM_BITMAP, DwTypeData: wide(a.versionLabel())}
	m.CbSize = uint32(unsafe.Sizeof(m))
	win.SetMenuItemInfo(a.menuHandle, uint32(len(groups)), true, &m)
	win.DrawMenuBar(a.hwnd)
}
func (a *desktop) canRun(id int) bool {
	if a.modal != nil || a.closing || a.exiting {
		return false
	}
	t := a.active
	term := t != nil && t.term != nil && t.state != "opening"
	path := t.online() && a.files.list.Path != "" && !a.files.loading
	switch id {
	case cmdKeywords, cmdColorKeywords:
		return term
	case cmdRecording:
		if a.recording != nil {
			return !a.recording.closed
		}
		return t.online()
	case cmdReadLog:
		return a.recording == nil
	case cmdForward:
		return t.online()
	case cmdOnePane:
		return t != nil
	case cmdTwoPane:
		return t != nil && len(a.tabs) >= 2
	case cmdFourPane:
		return t != nil && len(a.tabs) >= 4
	case cmdExportSSH:
		return len(a.profiles) > 0
	case cmdEdit, cmdClone, cmdReconnect:
		if t == nil {
			return false
		}
		_, ok := a.savedProfile(t)
		return ok
	case cmdDisconnect:
		return t != nil && t.state != "closed"
	case cmdCloseTab:
		return t != nil
	case cmdNext, cmdPrevious, cmdReconnectAll:
		return len(a.tabs) > 0
	case cmdCopy:
		return term && t.selection
	case cmdPasteSelected, cmdSelectionToCommand:
		return t.online() && t.selection
	case cmdPaste, cmdFocus:
		return t.online()
	case cmdFind, cmdSelectScreen:
		return term
	case cmdClear:
		return term && t.term.ScrollbackLen() != 0
	case cmdBottom:
		return term && t.term.ScrollOffset() > 0
	case cmdZoomIn:
		return a.prefs.Font < 25
	case cmdZoomOut:
		return a.prefs.Font > 11
	case cmdPreviewFile, cmdEditFile:
		e, ok := a.selectedTarget()
		return ok && e.Kind == "file"
	case cmdFileProperties, cmdRenameFile:
		_, ok := a.currentFile()
		return path && ok && !a.files.tasks && !a.prefs.Folded
	case cmdUpload, cmdUploadFolder, cmdMakeDir, cmdNewFile, cmdFileSort, cmdCopyPath, cmdDirectories:
		return path
	case cmdDeleteTree:
		e, ok := a.selectedTarget()
		return ok && !t.deleting && e.CanDeleteTree(a.files.list.Path)
	case cmdDeleteFile, cmdFileMode, cmdArchive:
		_, ok := a.selectedTarget()
		return ok && (id != cmdDeleteFile || !t.deleting)
	case cmdDownload:
		e, ok := a.currentFile()
		return path && (len(a.files.multi) > 1 || ok && e.Kind != "special")
	case cmdRefresh:
		return t.online() && !a.files.loading
	case cmdHide:
		return a.tray.Available()
	}
	return true
}

func (a *desktop) checked(id int) bool {
	if n := parallelValue(id); n > 0 {
		return a.prefs.TransferLimit == n
	}
	if n, ok := a.limitValue(id); ok {
		return n == a.prefs.IdleMinutes
	}
	if c := menuCue(id); c != noSound {
		return *a.prefs.Sound.flag(c)
	}
	switch id {
	case cmdMute:
		return a.prefs.Sound.Muted
	case cmdRecording:
		return a.recording != nil && !a.recording.closed
	case cmdIdleCustom:
		return !slices.Contains(idleMinutes, a.prefs.IdleMinutes)
	case cmdFloatMonitor:
		return a.floatMonitor != nil
	case cmdFloatFiles:
		return a.floatFiles != nil
	case cmdPanelsLight:
		return !a.prefs.DarkPanels
	case cmdPanelsDark:
		return a.prefs.DarkPanels
	case cmdCommandColors:
		return a.prefs.CommandColors
	case cmdStatusColors:
		return a.prefs.StatusColors
	case cmdKeywords, cmdColorKeywords:
		return a.active != nil && a.active.keywords != nil
	case cmdOnePane:
		return a.paneCount() == 1
	case cmdTwoPane:
		return a.paneCount() == 2
	case cmdFourPane:
		return a.paneCount() == 4
	case cmdCopyOnSelect:
		return !a.prefs.ManualCopy
	case cmdSidebar:
		return !a.prefs.NoSidebar
	case cmdFiles:
		return !a.prefs.Folded
	case cmdNumbers:
		return a.prefs.LineNumbers
	case cmdTree:
		return !a.prefs.NoTree
	case cmdHidden:
		return a.prefs.ShowHidden
	case cmdTransfers:
		return a.files.tasks && !a.prefs.Folded
	}
	return false
}

func (a *desktop) refreshMenu(sub win.HMENU, index int) {
	if a.menuHandle == 0 || index < 0 || index >= len(groups) || win.GetSubMenu(a.menuHandle, int32(index)) != sub {
		return
	}
	a.mouseLeave()
	for pos, item := range groups[index].items {
		if options := submenuOptions(item.id); len(options) > 0 {
			a.refreshOptions(win.GetSubMenu(sub, int32(pos)), options)
			continue
		}
		if item.id == 0 {
			continue
		}
		if item.id == cmdRecording {
			label := item.title
			if r := a.recording; r != nil {
				label = "停止记录 · " + menuName(r.tab.p.Name)
				if r.closed {
					label = "正在结束记录…"
				}
			}
			user.NewProc("ModifyMenuW").Call(uintptr(sub), uintptr(item.id), 0, uintptr(item.id), uintptr(unsafe.Pointer(wide(label))))
		}
		flags := uint32(0)
		if !a.canRun(item.id) {
			flags = menuGray
		}
		win.EnableMenuItem(sub, uint32(item.id), flags)
		mark := uintptr(0)
		if a.checked(item.id) {
			mark = menuChecked
		}
		checkItem.Call(uintptr(sub), uintptr(item.id), mark)
	}
}

func (a *desktop) clearScrollback() {
	t := a.active
	if t == nil || t.term == nil {
		return
	}
	t.term.ClearScrollback()
	t.invalidateColors()
	t.clearSelection()
	t.search.invalidate()
	a.invalidate()
}
func (a *desktop) toggleSidebar() {
	if a.floatMonitor != nil {
		a.toggleFloating(true)
		return
	}
	a.prefs.NoSidebar = !a.prefs.NoSidebar
	a.prefsChanged()
	a.queueSample(50)
}
func (a *desktop) command(id int) {
	if !a.canRun(id) {
		return
	}
	a.dismissTabMenu()
	if n := parallelValue(id); n > 0 {
		a.prefs.TransferLimit = n
		a.remote.SetTransferLimit(n)
		a.prefsChanged()
		a.toast("并发传输已设为 "+strconv.Itoa(n)+" 个文件，正在传输的任务会继续", false)
		return
	}
	if n, ok := a.limitValue(id); ok {
		a.applyIdle(n)
		return
	}
	if c := menuCue(id); c != noSound {
		p := a.prefs.Sound
		flag := p.flag(c)
		*flag = !*flag
		a.applySounds(p)
		return
	}
	t := a.active
	switch id {
	case cmdMute:
		a.toggleMute()
	case cmdSounds:
		a.soundDialog()
	case cmdAppearance, cmdComfortable:
		a.appearanceDialog(id == cmdComfortable)
	case cmdIdleCustom, cmdGlobalTimeout:
		a.idleDialog()
	case cmdMonitorItems:
		a.monitorItems()
	case cmdFloatMonitor, cmdFloatFiles:
		a.toggleFloating(id == cmdFloatMonitor)
	case cmdPanelsLight, cmdPanelsDark:
		p := a.prefs.appearance
		p.DarkPanels = id == cmdPanelsDark
		a.applyAppearance(p)
	case cmdCommandColors, cmdStatusColors:
		p := a.prefs.appearance
		if id == cmdCommandColors {
			p.CommandColors = !p.CommandColors
		} else {
			p.StatusColors = !p.StatusColors
		}
		a.applyAppearance(p)
	case cmdKeywords, cmdColorKeywords:
		a.keywordDialog()
	case cmdRecording:
		a.toggleRecording()
	case cmdReadLog:
		a.readLog()
	case cmdFavorites:
		a.favoriteMenu()
	case cmdWorkspaces:
		a.workspaceMenu()
	case cmdImportSSH:
		a.importOpenSSH()
	case cmdExportSSH:
		a.exportOpenSSH()
	case cmdForward:
		a.forwardMenu()
	case cmdOnePane:
		a.setLayout(1)
	case cmdTwoPane:
		a.setLayout(2)
	case cmdFourPane:
		a.setLayout(4)
	case cmdNew:
		a.newConnection()
	case cmdManager:
		a.manager()
	case cmdEdit:
		a.reconnect(t, true)
	case cmdSettings:
		a.settings()
	case cmdHide:
		a.hide()
	case cmdQuit:
		a.quit()
	case cmdClone:
		a.reconnectCopy(t)
	case cmdDisconnect:
		a.requestTabAction(t, disconnectTab)
	case cmdReconnect:
		a.requestTabAction(t, reconnectTab)
	case cmdReconnectAll:
		if t == nil {
			t = a.tabs[0]
		}
		a.requestTabAction(t, reconnectAll)
	case cmdNext:
		a.cycleTab(false)
	case cmdPrevious:
		a.cycleTab(true)
	case cmdCloseTab:
		a.closeTab(t, true)
	case cmdCopy:
		a.terminalCopy()
	case cmdPaste:
		a.paste()
	case cmdPasteSelected:
		a.pasteSelected()
	case cmdSelectionToCommand:
		a.selectionToCommand()
	case cmdSelectScreen:
		t.clearSelection()
		offset := t.term.ScrollOffset()
		t.start, t.end = uv.Pos(0, -offset), uv.Pos(t.term.Width()-1, t.term.Height()-1-offset)
		t.selection = true
		a.finishSelection(false)
	case cmdFind:
		a.toggleFind(true)
	case cmdFocus:
		a.focus("command")
	case cmdCopyOnSelect:
		a.prefs.ManualCopy = !a.prefs.ManualCopy
		a.prefsChanged()
	case cmdClear:
		a.clearScrollback()
	case cmdSidebar:
		a.toggleSidebar()
	case cmdFiles:
		a.foldFiles()
	case cmdNumbers:
		a.toggleNumbers()
	case cmdBottom:
		t.term.SetScrollOffset(0)
		a.invalidate()
	case cmdZoomIn:
		a.zoom(1)
	case cmdZoomOut:
		a.zoom(-1)
	case cmdZoomReset:
		a.zoom(0)
	case cmdUploadFolder:
		a.uploadFolder()
	case cmdUpload:
		a.upload(nil)
	case cmdDownload:
		if len(a.files.multi) > 1 {
			a.downloadGroup()
		} else if e, ok := a.currentFile(); ok {
			a.download(e)
		}
	case cmdFileSort:
		a.menu(a.sortChoices()...)
	case cmdNewFile:
		a.newFile()
	case cmdPreviewFile, cmdEditFile, cmdFileProperties, cmdFileMode, cmdArchive, cmdRenameFile:
		if e, ok := a.currentFile(); ok {
			switch id {
			case cmdPreviewFile, cmdEditFile:
				a.openDocument(e, "", id == cmdEditFile, "")
			case cmdFileProperties:
				a.fileProperties(e)
			case cmdFileMode:
				a.permissions(e)
			case cmdArchive:
				a.archive(e)
			case cmdRenameFile:
				a.fileName(e.Name)
			}
		}
	case cmdDeleteFile:
		a.requestDeleteFile()
	case cmdDeleteTree:
		a.requestDeleteTree()
	case cmdDirectories:
		a.directoryMenu()
	case cmdMakeDir:
		a.fileName("")
	case cmdRefresh:
		a.reloadFiles()
	case cmdCopyPath:
		a.copy(a.files.list.Path)
	case cmdTree:
		a.prefs.NoTree = !a.prefs.NoTree
		a.prefsChanged()
	case cmdHidden:
		a.prefs.ShowHidden = !a.prefs.ShowHidden
		a.filterFiles()
		a.prefsChanged()
	case cmdTransfers:
		if a.prefs.Folded {
			a.foldFiles()
		}
		a.files.tasks = true
		a.invalidate()
	case cmdShortcuts:
		a.shortcuts()
	case cmdNotices:
		a.display(&popup{kind: "notices", title: "第三方许可", icon: "FileText"}, "notices")
	case cmdReleaseNotes:
		a.releaseHistory()
	case cmdErrorGuide:
		a.errorGuide()
	case cmdDataDirectory:
		a.openDataDirectory("")
	case cmdCrashDirectory:
		a.openDataDirectory(crashDir)
	case cmdTaskManager:
		a.openTaskManager()
	case cmdAbout:
		a.about()
	case cmdUpdate:
		a.about()
		a.checkUpdate()
	}
}
