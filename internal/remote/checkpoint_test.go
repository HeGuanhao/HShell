package remote

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/HeGuanhao/HShell/internal/profiles"
)

func TestCheckpointConcurrentCapacity(t *testing.T) {
	root := t.TempDir()
	book, err := profiles.Load(filepath.Join(root, "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{book: book}
	if err = os.Mkdir(m.recordDir(), 0700); err != nil {
		t.Fatal(err)
	}
	for i := range maxCheckpoints - 2 {
		if err = os.WriteFile(filepath.Join(m.recordDir(), fmt.Sprintf("held-%d.json", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(filepath.Join(m.recordDir(), ".hshell-config-temporary"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	// One record has been renamed but its creator has not returned yet.
	reserved := rand.Text() + ".json"
	if err = m.reserveRecord(reserved); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(m.recordDir(), reserved), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.reserveRecord(reserved) == nil {
		t.Fatal("failed to protect a committed name")
	}
	var wg sync.WaitGroup
	var jobs [3]*job
	var results [3]error
	for i := range jobs {
		c := &checkpoint{Version: 1, ID: rand.Text(), Owner: transferOwner{Profile: "test", HostKey: "test"}, Direction: "download", Remote: "/test", Local: filepath.Join(root, fmt.Sprint(i))}
		jobs[i] = &job{s: &session{owner: m}, Transfer: Transfer{ID: c.ID}, record: c}
		wg.Go(func() { results[i] = jobs[i].saveRecord() })
	}
	wg.Wait()
	var accepted int
	var retry, stored *job
	for i, j := range jobs {
		if results[i] == nil {
			accepted++
			stored = j
			got, err := m.readRecord(j.ID)
			if err != nil || *got != *j.record {
				t.Fatal("checkpoint round trip", err)
			}
		} else {
			retry = j
		}
	}
	if accepted != 1 || len(m.creating) != 1 || !m.creating[reserved] {
		t.Fatal("bad reservation count", accepted, m.creating, results)
	}
	delete(m.creating, reserved)
	if err = stored.saveRecord(); err != nil {
		t.Fatal("cannot update an existing checkpoint at capacity", err)
	}
	if err = stored.forget(); err != nil {
		t.Fatal(err)
	}
	if err = retry.saveRecord(); err != nil || len(m.creating) != 0 {
		t.Fatal("slot not reusable", err)
	}
	data, err := os.ReadFile(filepath.Join(m.recordDir(), reserved))
	if err != nil || string(data) != "unchanged" {
		t.Fatal("overwrote a pending record", err)
	}
}
