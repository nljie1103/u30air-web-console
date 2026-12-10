package main

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

// Every open browser polls the screen, and each capture spawns Android's
// screencap tool to encode a full-size PNG. Concurrent viewers therefore share
// one capture, and a very fresh frame is reused instead of captured again.
const screenReuse = 300 * time.Millisecond

type screenCall struct {
	done chan struct{}
	png  []byte
	err  error
}

type screenCache struct {
	mu       sync.Mutex
	png      []byte
	at       time.Time
	inflight *screenCall
}

// invalidate drops the cached frame. It is used after an input action, so the
// next frame shows the effect of the tap rather than the moment before it.
func (c *screenCache) invalidate() {
	c.mu.Lock()
	c.png = nil
	c.mu.Unlock()
}

func (c *screenCache) get(ctx context.Context, capture func(context.Context) ([]byte, error), now func() time.Time) ([]byte, error) {
	c.mu.Lock()
	if c.png != nil && now().Sub(c.at) < screenReuse {
		b := c.png
		c.mu.Unlock()
		return b, nil
	}
	call := c.inflight
	if call == nil {
		call = &screenCall{done: make(chan struct{})}
		c.inflight = call
		go func() {
			// Detached from any single client: if the first viewer goes away,
			// the others still receive this frame.
			cctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
			defer cancel()
			call.png, call.err = capture(cctx)
			c.mu.Lock()
			if call.err == nil {
				c.png, c.at = call.png, now()
			}
			c.inflight = nil
			c.mu.Unlock()
			close(call.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-call.done:
		return call.png, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// captureScreen runs screencap and keeps at most maxScreenSize bytes of output,
// instead of buffering an arbitrarily large result before checking its size.
func captureScreen(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/system/bin/screencap", "-p")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	b, readErr := io.ReadAll(io.LimitReader(stdout, maxScreenSize+1))
	oversized := len(b) > maxScreenSize
	if oversized {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	switch {
	case oversized:
		return nil, errors.New("screenshot exceeds size limit")
	case readErr != nil:
		return nil, readErr
	case waitErr != nil:
		return nil, waitErr
	case len(b) < 24 || !isPNG(b):
		return nil, errors.New("invalid screenshot data")
	}
	return b, nil
}

func isPNG(b []byte) bool {
	return len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n"
}
