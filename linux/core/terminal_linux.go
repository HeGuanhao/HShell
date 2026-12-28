package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HeGuanhao/HShell/internal/guard"
	"github.com/HeGuanhao/HShell/internal/remote"
)

type terminal struct {
	input      chan request
	confirm    chan request
	done       chan struct{}
	editor     sync.Mutex
	doc        remote.Document
	dir, token string
	files      sync.Mutex
	listing    remote.Listing
}

func newTerminal() *terminal {
	return &terminal{input: make(chan request, 64), confirm: make(chan request, 1), done: make(chan struct{})}
}

// Bound the number of rows and the amount of metadata decoded in a single
// GTK callback. Page through the same immutable SFTP snapshot.
func (t *terminal) page(m *remote.Manager, r request) (any, error) {
	t.files.Lock()
	defer t.files.Unlock()
	if r.Op == "list" {
		rows, err := m.List(r.ID, r.Dir)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(rows.Entries, func(a, b remote.Entry) int {
			if (a.Kind == "dir") != (b.Kind == "dir") {
				if a.Kind == "dir" {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
		t.listing = rows
	} else if t.listing.Path != r.Dir {
		return nil, errors.New("目录已改变，请刷新")
	}
	const length = 300
	query := strings.ToLower(r.Name)
	start := min(200000, max(0, r.Number))
	count := 0
	page := make([]remote.Entry, 0, length)
	for _, e := range t.listing.Entries {
		if query != "" && !strings.Contains(strings.ToLower(e.Name), query) {
			continue
		}
		if count >= start && len(page) < length {
			page = append(page, e)
		}
		count++
	}
	return map[string]any{"entries": page, "path": t.listing.Path, "total": count, "skipped": t.listing.Skipped,
		"start": start, "step": length}, nil
}

func (t *terminal) enqueue(r request) bool {
	if len(r.Input) > 32<<10 {
		return false
	}
	q := t.input
	if r.Op == "confirm" {
		q = t.confirm
	}
	select {
	case q <- r:
		return true
	default:
		return false
	}
}

// Keep input and resize messages in order per tab. A stalled transport must
// not hold up the other sessions or prevent the user from closing this tab.
func (t *terminal) sendInput(b *bridge, id string) {
	var pending guard.Pending
	defer pending.Clear()
	for {
		select {
		case <-t.done:
			return
		case r := <-t.input:
			if r.Op == "resize" {
				if err := b.m.Resize(id, r.Cols, r.Rows); err != nil {
					b.reply(r, nil, err)
				}
				continue
			}
			text := string(r.Input)
			if bytes.ContainsAny(r.Input, "\r\n") && pending.Check("", text) != "" {
				token := rand.Text()
				b.write(map[string]any{"kind": "confirm", "id": id, "token": token})
				select {
				case <-t.done:
					return
				case <-time.After(2 * time.Minute):
					text = "\x03"
				case a := <-t.confirm:
					if a.Token != token || !a.Accept {
						text = "\x03"
					}
				}
			}
			pending.Add(text)
			if err := b.m.Input(id, text); err != nil {
				b.m.AbortInput(id)
				return
			}
		}
	}
}

// Keep the original file digest in Go. A stale editor cannot overwrite a
// different file or reuse an edit after reconnecting.
func (t *terminal) edit(m *remote.Manager, r request) (any, error) {
	t.editor.Lock()
	defer t.editor.Unlock()
	if r.Op == "read" {
		if t.token != "" {
			return nil, errors.New("请先关闭当前会话的文件编辑器")
		}
		d, err := m.ReadDocument(r.ID, r.Dir, r.Entry, "")
		if err != nil {
			return nil, err
		}
		t.doc, t.dir, t.token = d, r.Dir, rand.Text()
		return map[string]string{"text": d.Text, "format": d.Format(), "readOnly": d.ReadOnly, "token": t.token}, nil
	}
	if t.token == "" || r.Token != t.token {
		return nil, errors.New("原文件已失效，请重新打开")
	}
	if r.Op == "write" {
		if err := m.SaveDocument(r.ID, t.dir, t.doc, r.Text); err != nil {
			return nil, err
		}
	}
	t.doc, t.dir, t.token = remote.Document{}, "", ""
	return nil, nil
}
