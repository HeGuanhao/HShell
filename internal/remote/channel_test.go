package remote

import (
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
)

func TestLateSFTPReplyKeepsStderrBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app, peer := net.Pipe()
		_ = app.Close() // the caller has already timed out
		stderr, server := io.Pipe()
		defer stderr.Close()
		defer server.Close()
		ch := struct {
			io.ReadCloser
			io.Writer
		}{io.NopCloser(strings.NewReader("late response")), io.Discard}
		done := make(chan struct{})
		go func() {
			bridgeFileStreams(peer, ch, stderr)
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("released a slot with a live stderr reader")
		default:
		}
		// A real peer may send diagnostics before acknowledging CLOSE.
		if _, err := server.Write([]byte("cancelled")); err != nil {
			t.Fatal(err)
		}
		_ = server.Close()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("held a slot after EOF")
		}
	})
}
