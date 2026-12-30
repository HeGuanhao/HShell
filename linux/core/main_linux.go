// The GTK application owns this process and both ends of its parent-side
// pipes. No local service, shell, command-line credentials or TCP API.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/HeGuanhao/HShell/internal/profiles"
	"github.com/HeGuanhao/HShell/internal/remote"
	"github.com/HeGuanhao/HShell/internal/update"
)

type request struct {
	Op, ID, Ref, Dir, Name, Local, Secret, Token, Text string
	Serial, Cols, Rows, Number, Port                   int
	Accept                                             bool
	Input                                              []byte
	Members                                            []string
	Draft                                              profiles.Draft
	Entry                                              remote.Entry
}

type bridge struct {
	monitorErr error
	book       *profiles.Store
	m          *remote.Manager
	writer     sync.Mutex
	out        *json.Encoder
	slots      chan struct{}
	wg         sync.WaitGroup
	tabs       sync.Map // unique session ID -> *terminal
}

type monitorSettings struct {
	All bool `json:"all"`
}

func (b *bridge) monitorFile() string {
	return filepath.Join(b.book.Directory(), "monitor.json")
}

func (b *bridge) write(v any) {
	b.writer.Lock()
	defer b.writer.Unlock()
	if err := b.out.Encode(v); err != nil {
		// A destroyed parent cannot consume session output or authenticate.
		os.Exit(1)
	}
}

func (b *bridge) event(e remote.Event) {
	if e.Kind == "closed" || e.Kind == "passphrase" {
		b.retire(e.ID)
	}
	b.write(e)
}

func (b *bridge) retire(id string) {
	if t, ok := b.tabs.LoadAndDelete(id); ok {
		close(t.(*terminal).done)
	}
}

func (b *bridge) reply(r request, data any, err error) {
	if r.Serial == 0 && err == nil {
		return
	}
	msg := map[string]any{"kind": "reply", "id": r.ID, "serial": r.Serial, "data": data}
	if err != nil {
		msg["error"] = err.Error()
	}
	b.write(msg)
}

func (b *bridge) run(reader io.Reader) error {
	b.m = remote.New(b.book, b.event)
	b.slots = make(chan struct{}, 24)
	defer func() {
		b.tabs.Range(func(k, _ any) bool { b.retire(k.(string)); return true })
		b.m.Shutdown()
		b.wg.Wait()
	}()
	init := map[string]any{"kind": "init", "version": update.History()[0].Version, "data": b.book.List(), "groups": b.book.Groups()}
	init["maxIdleMinutes"] = remote.MaxIdleMinutes
	var scope monitorSettings
	legacy, err := profiles.ReadConfig(b.monitorFile(), &scope)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// First launch defaults to monitoring just the current terminal.
	case err != nil || legacy:
		b.monitorErr = errors.New("无法读取监控范围，已保留原文件，本次仅监控当前终端")
		init["monitorError"] = b.monitorErr.Error()
	default:
		init["monitorAll"] = scope.All
	}
	b.write(init)
	in := bufio.NewScanner(reader)
	in.Buffer(nil, 2<<20)
	for in.Scan() {
		var r request
		if json.Unmarshal(in.Bytes(), &r) != nil {
			return errors.New("桌面通信格式错误")
		}
		if r.Op == "quit" {
			return nil
		}
		if b.control(r) {
			continue
		}
		// Directory reads, transfers, monitoring and editing must not block
		// host verification, terminal flow control or disconnect requests.
		select {
		case b.slots <- struct{}{}:
			b.wg.Add(1)
			go func() {
				defer b.wg.Done()
				defer func() { <-b.slots }()
				data, err := b.operation(r)
				b.reply(r, data, err)
			}()
		default:
			b.reply(r, nil, errors.New("当前操作过多，请稍后重试"))
		}
	}
	return in.Err()
}

func (b *bridge) control(r request) bool {
	var data any
	var err error
	switch r.Op {
	case "profiles":
		data = b.book.List()
	case "save-group", "delete-group":
		if r.Op == "delete-group" {
			err = b.book.DeleteGroup(r.Ref)
		} else {
			err = b.book.SaveGroup(r.Ref, r.Name, r.Members)
		}
		if err == nil {
			data = map[string]any{"profiles": b.book.List(), "groups": b.book.Groups()}
		}
	case "save":
		data, err = b.book.Save(r.Draft)
	case "delete":
		err = b.book.Delete(r.Ref)
	case "open":
		if r.ID == "" || len(r.ID) > 128 {
			err = errSession
			break
		}
		t := newTerminal()
		if _, loaded := b.tabs.LoadOrStore(r.ID, t); loaded {
			err = errSession
			break
		}
		if err = b.m.Open(r.ID, r.Ref, r.Secret, r.Cols, r.Rows); err != nil {
			b.retire(r.ID)
			break
		}
		go t.sendInput(b, r.ID)
	case "stop":
		b.m.Stop(r.ID)
		b.retire(r.ID)
	case "answer":
		err = b.m.Answer(r.ID, r.Accept)
	case "respond":
		err = b.m.Respond(r.ID, r.Token, r.Secret, r.Accept)
	case "input", "resize", "confirm":
		if v, ok := b.tabs.Load(r.ID); ok {
			t := v.(*terminal)
			if !t.enqueue(r) {
				b.m.AbortInput(r.ID)
				err = errors.New("终端输入队列已满，已停止该会话以避免遗漏按键")
			}
		}
	case "ack":
		b.m.Ack(r.ID)
	case "activity":
		b.m.Activity(r.ID)
	case "idle":
		minutes := min(max(r.Number, 0), remote.MaxIdleMinutes)
		b.m.SetIdleTimeout(time.Duration(minutes) * time.Minute)
		data = minutes
	case "monitor-scope":
		if err = b.monitorErr; err == nil {
			err = profiles.WriteConfig(b.monitorFile(), monitorSettings{All: r.Accept})
		}
	case "pause":
		b.m.Pause(r.ID, r.Ref)
	case "cancel":
		b.m.Cancel(r.ID, r.Ref)
	default:
		return false
	}
	b.reply(r, data, err)
	return true
}

var errSession = errors.New("会话已结束或标识无效，请重新连接")

func (b *bridge) operation(r request) (any, error) {
	v, ok := b.tabs.Load(r.ID)
	if !ok {
		return nil, errSession
	}
	t := v.(*terminal)
	m, id := b.m, r.ID
	switch r.Op {
	case "sample":
		return m.Sample(id)
	case "list", "page":
		return t.page(m, r)
	case "mkdir":
		return nil, m.Mkdir(id, r.Dir, r.Name)
	case "create":
		return nil, m.CreateFile(id, r.Dir, r.Name)
	case "rename":
		return nil, m.Rename(id, r.Dir, r.Entry.Name, r.Name)
	case "chmod":
		return nil, m.Chmod(id, r.Dir, r.Entry, uint32(r.Number))
	case "remove":
		if r.Entry.Kind == "dir" {
			return nil, m.DeleteEmptyDir(id, r.Dir, r.Entry)
		}
		return nil, m.DeleteFile(id, r.Dir, r.Entry)
	case "read", "write", "discardEdit":
		return t.edit(m, r)
	case "upload":
		return nil, m.Upload(id, r.Dir, r.Local)
	case "download":
		if r.Entry.Kind == "dir" {
			return nil, m.DownloadFolder(id, r.Dir, r.Entry, r.Local)
		}
		if !r.Entry.RegularFile(r.Dir) {
			return nil, errors.New("只支持下载普通文件或目录")
		}
		return nil, m.Download(id, path.Join(r.Dir, r.Entry.Name), r.Local)
	case "recover":
		return m.Recover(id)
	case "resume", "discard":
		items, err := m.Recover(id)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.ID == r.Ref {
				if r.Op == "discard" {
					return nil, m.Discard(id, item)
				}
				return nil, m.Resume(id, item)
			}
		}
		return nil, errors.New("找不到与此会话匹配的传输断点")
	case "forward":
		return m.ForwardLocal(id, r.Number, r.Name, r.Port)
	case "forwards":
		return m.Forwards(id), nil
	case "unforward":
		m.StopForward(id, r.Local)
		return nil, nil
	}
	return nil, errors.New("未知的桌面请求")
}

func start() error {
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir, err := profiles.LinuxDirectory(base)
	if err != nil {
		return err
	}
	// Keep two unpacked/installed copies from updating the same data.
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("无法锁定 HShell 配置目录，请确认其他 HShell 实例已关闭")
	}
	book, err := profiles.Load(filepath.Join(dir, "connections.json"))
	if err != nil {
		return err
	}
	b := bridge{book: book, out: json.NewEncoder(os.Stdout)}
	return b.run(os.Stdin)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(update.History()[0].Version)
		return
	}
	if err := start(); err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"kind": "fatal", "error": err.Error()})
		os.Exit(1)
	}
}
