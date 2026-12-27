package remote

import (
	"context"
	"slices"
	"sync"
	"time"
)

// A terminal, monitor and file browser also need SSH sessions. Multiplex
// independent file handles on a few concurrent-safe SFTP clients instead of
// opening one subsystem per file. No client crosses a tab or a reconnect.
const maxTransferChannels = 4

type transferChannels struct {
	mu      sync.Mutex
	streams []*transferStream
	limited bool // an extra subsystem was refused during this batch
}

type transferStream struct {
	ctx   context.Context
	stop  context.CancelFunc
	ready chan struct{}
	fc    *fileChannel
	err   error
	// Under transferChannels.mu. True once a cancelled job's grace expires.
	users map[*job]bool
}

// Each worker retains its share only between consecutive successful jobs on
// the same session. The worker releases it when it runs out of work.
type transferLink struct {
	pool   *transferChannels
	job    *job
	stream *transferStream
}

func (l *transferLink) acquire(ctx context.Context, j *job, deleteOnly bool) (*fileChannel, func() bool, error) {
	p, limit := &j.s.transfers, maxTransferChannels
	if deleteOnly {
		// Upload cancellation has its own deadline and restricted writer.
		// Never give a cleanup request a general-purpose SFTP client.
		p, limit = &j.s.cleanups, 1
	}
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		p.mu.Lock()
		c := l.stream
		if c != nil && c.ctx.Err() != nil {
			p.mu.Unlock()
			l.close()
			continue
		}
		if c != nil {
			delete(c.users, l.job)
		} else if lastErr != nil || p.limited || len(p.streams) >= limit {
			for _, candidate := range p.streams {
				if candidate.ctx.Err() == nil && (c == nil || len(candidate.users) < len(c.users)) {
					c = candidate
				}
			}
		}
		open, first := c == nil, len(p.streams) == 0
		if open {
			if lastErr != nil {
				p.mu.Unlock()
				return nil, nil, lastErr
			}
			ctx, stop := context.WithCancel(j.s.ctx)
			c = &transferStream{ctx: ctx, stop: stop, ready: make(chan struct{}), users: make(map[*job]bool)}
			p.streams = append(p.streams, c)
		}
		c.users[j] = false
		*l = transferLink{p, j, c}
		p.mu.Unlock()

		// Give the file a chance to send CLOSE. Interrupt a stalled pipe
		// only after every remaining user has cancelled. A late timer cannot
		// affect a worker's next file, which has a different job identity.
		grace := context.AfterFunc(ctx, func() {
			time.AfterFunc(300*time.Millisecond, func() {
				p.mu.Lock()
				if _, ok := c.users[j]; ok {
					c.users[j] = true
					c.stopIfUnused()
				}
				p.mu.Unlock()
			})
		})
		if open {
			p.open(c, j.s, deleteOnly, first)
		}
		select {
		case <-ctx.Done():
			return nil, grace, ctx.Err()
		case <-c.ready:
			if c.err == nil {
				return c.fc, grace, ctx.Err()
			}
		}
		// A server can permit fewer channels than our local limit. Only
		// fall back during setup, before any file operation has been sent.
		grace()
		lastErr = c.err
		l.close()
	}
}

func (p *transferChannels) open(c *transferStream, s *session, deleteOnly, first bool) {
	defer close(c.ready)
	c.err = errClosed
	if first {
		c.fc, c.err = s.openFiles(c.ctx, deleteOnly)
	} else {
		// Additional channels can fall back to an existing stream immediately.
		c.fc, c.err = s.openFilesOnce(c.ctx, deleteOnly)
	}
	if c.err != nil {
		p.mu.Lock()
		c.stop()
		p.limited = true
		p.mu.Unlock()
		return
	}
	// A peer may close one subsystem without closing the SSH connection.
	// Keep workers from handing a broken client to the next file.
	go func() {
		_ = c.fc.Wait()
		c.stop()
	}()
}

func (c *transferStream) stopIfUnused() {
	for _, overdue := range c.users {
		if !overdue {
			return
		}
	}
	c.stop()
}

func (l *transferLink) close() {
	if l.stream == nil {
		return
	}
	p, c := l.pool, l.stream
	p.mu.Lock()
	delete(c.users, l.job)
	c.stopIfUnused()
	last := len(c.users) == 0
	if last {
		i := slices.Index(p.streams, c)
		p.streams = slices.Delete(p.streams, i, i+1)
		if len(p.streams) == 0 {
			p.limited = false
		}
	}
	p.mu.Unlock()
	if last && c.fc != nil {
		_ = c.fc.Close()
	}
	*l = transferLink{}
}
