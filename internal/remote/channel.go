package remote

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HeGuanhao/HShell/internal/diag"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// File operations and transfer groups own independent SFTP subsystems.
// Closing only an ssh.Channel does not unblock Read until the peer replies.
// A local pipe lets cancellation interrupt both directions immediately. The
// bridge limit also bounds peers that ignore CHANNEL_OPEN or CHANNEL_CLOSE.
type fileChannel struct {
	*sftp.Client
	stop func() bool
}

func (f *fileChannel) Close() error {
	f.stop()
	return f.Client.Close()
}

var ErrOutcomeUnknown = diag.New(diag.UnknownResult, "服务器未确认操作结果，请刷新核对，勿重复提交")
var ErrFileTimeout = diag.New(diag.FileTimeout, "SFTP 请求超时，请稍后刷新")

type requestState struct{ sent atomic.Bool }
type requestKey struct{}

type packetStream struct {
	net.Conn
	state *requestState
}

// The local file may need minutes for hashing or flushing. Only time out
// when we are actually waiting for a server reply, not while the pipe is idle.
func (p packetStream) SFTPPending(count int) {
	var until time.Time
	if count > 0 {
		until = time.Now().Add(60 * time.Second)
	}
	_ = p.SetDeadline(until)
}

func (p packetStream) Write(data []byte) (int, error) {
	if len(data) >= 5 && p.state != nil {
		switch data[4] {
		case 3: // OPEN(path, pflags, attrs), exclude read-only previews
			if len(data) >= 17 {
				n := binary.BigEndian.Uint32(data[9:13])
				if n <= uint32(len(data)-17) && binary.BigEndian.Uint32(data[13+n:])&0x3e != 0 {
					p.state.sent.Store(true)
				}
			}
		case 6, 9, 10, 13, 14, 15, 18: // WRITE, SETSTAT, FSETSTAT, REMOVE, MKDIR, RMDIR, RENAME
			p.state.sent.Store(true)
		}
	}
	return p.Conn.Write(data)
}

func channelUnavailable(err error) bool {
	var refusal *ssh.OpenChannelError
	return errors.As(err, &refusal) && (refusal.Reason == ssh.ResourceShortage || refusal.Reason == ssh.ConnectionFailed)
}

func (s *session) openFiles(ctx context.Context, deleteOnly bool) (*fileChannel, error) {
	// Local close and the server releasing an SSH session are asynchronous.
	// Retry only an explicit channel refusal, before the subsystem starts.
	// Never replay an SFTP operation or retry a denied subsystem.
	fc, err := s.openFilesOnce(ctx, deleteOnly)
	for _, delay := range [...]time.Duration{40 * time.Millisecond, 120 * time.Millisecond} {
		if diag.Of(err, diag.SFTP) != diag.ChannelLimit {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		fc, err = s.openFilesOnce(ctx, deleteOnly)
	}
	return fc, err
}

func (s *session) openFilesOnce(ctx context.Context, deleteOnly bool) (*fileChannel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case s.streamSlots <- struct{}{}:
	default:
		return nil, diag.New(diag.Busy, "SFTP 通道繁忙，请稍后重试")
	}
	app, bridge := net.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = app.Close() })
	timer := time.AfterFunc(18*time.Second, func() { _ = app.Close() })
	defer timer.Stop()
	refused := make(chan error, 1)
	go s.serveFiles(ctx, bridge, refused)
	state, _ := ctx.Value(requestKey{}).(*requestState)
	stream := packetStream{app, state}
	var w io.WriteCloser = stream
	if deleteOnly {
		w = fileDeleteWriter{w}
	}
	client, err := sftp.NewClientPipe(stream, w, sftp.MaxConcurrentRequestsPerFile(transferWindow/(32<<10)), sftp.UseConcurrentWrites(true))
	if err != nil {
		stop()
		app.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		select {
		case reason := <-refused:
			if channelUnavailable(reason) {
				return nil, diag.New(diag.ChannelLimit, "服务器未接受新的文件通道，请等待其他操作结束后重试")
			}
			return nil, diag.Errorf(diag.SFTP, "服务器未接受新的文件通道，请稍后重试: %w", reason)
		default:
		}
		return nil, diag.Errorf(diag.SFTP, "无法打开 SFTP 通道，请确认服务器已开启 SFTP: %w", err)
	}
	return &fileChannel{client, stop}, nil
}

func (s *session) serveFiles(ctx context.Context, peer net.Conn, refused chan<- error) {
	defer func() { <-s.streamSlots }()
	defer peer.Close()
	ch, requests, err := s.client.OpenChannel("session", nil)
	if err != nil {
		refused <- err
		return
	}
	defer ch.Close()
	// A rejected subsystem may not send a matching CHANNEL_CLOSE. Do not
	// leave a discard goroutine waiting on that peer after our slot returns.
	doneRequests := make(chan struct{})
	defer close(doneRequests)
	go func() {
		for {
			select {
			case <-doneRequests:
				return
			case req, ok := <-requests:
				if !ok {
					return
				}
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
			}
		}
	}()
	if ctx.Err() != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	timer := time.AfterFunc(18*time.Second, func() { ch.Close() })
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Subsystem string }{"sftp"}))
	timer.Stop()
	if err != nil || !ok {
		return
	}
	bridgeFileStreams(peer, ch, ch.Stderr())
}

// A late response can fail to write to the cancelled pipe before the peer
// sends SSH EOF. Keep the stderr reader inside the same bounded bridge slot
// until it also returns. This never holds the file operation or worker slot.
func bridgeFileStreams(peer net.Conn, ch io.ReadWriteCloser, stderr io.Reader) {
	var streams sync.WaitGroup
	streams.Go(func() { _, _ = io.Copy(io.Discard, stderr) })
	streams.Go(func() {
		_, _ = io.Copy(ch, peer)
		_ = ch.Close()
	})
	_, _ = io.Copy(peer, ch)
	_ = peer.Close()
	streams.Wait()
}

func operationError(ctx context.Context, state *requestState, err error) error {
	if err == nil {
		return nil
	}
	var status *sftp.StatusError
	if state.sent.Load() && !errors.Is(err, net.ErrClosed) && errors.As(err, &status) && status.Code != 6 && status.Code != 7 {
		return err
	}
	if state.sent.Load() && (ctx.Err() != nil || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection)) {
		return fmt.Errorf("%w (%v)", ErrOutcomeUnknown, err)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrFileTimeout
	}
	if ctx.Err() != nil {
		return diag.Errorf(diag.FileIO, "文件操作已取消: %w", ctx.Err())
	}
	return err
}
