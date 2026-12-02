package acphost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// maxSocketPath is the longest unix socket path that works everywhere:
// sun_path is 104 bytes on macOS and the BSDs (108 on Linux), NUL included.
const maxSocketPath = 103

// listen opens the control socket at path, 0600 in a 0700 dir. A socket
// nobody answers on is a stale one from a host that died and is removed;
// one that answers means a host already runs for this agent.
func listen(ctx context.Context, path string) (net.Listener, error) {
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("acp-host: socket path too long (%d bytes, max %d): %s; use a shorter FLEET_HOME", len(path), maxSocketPath, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if c, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, "unix", path); err == nil {
		c.Close()
		return nil, fmt.Errorf("acp-host: %s: a host is already running", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (h *host) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go h.serveConn(c)
	}
}

// serveConn answers request lines until the peer closes or stops the host.
func (h *host) serveConn(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	for {
		_ = c.SetReadDeadline(time.Now().Add(time.Minute))
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var req Request
		resp := Response{}
		if err := json.Unmarshal(line, &req); err != nil {
			resp.Err = "bad request: " + err.Error()
		} else {
			resp = h.handle(req)
		}
		b, _ := json.Marshal(resp)
		_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, werr := c.Write(append(b, '\n'))
		if req.Op == OpStop && resp.OK {
			h.requestStop()
			return
		}
		if werr != nil {
			return
		}
	}
}

// ErrAdmiralAnswer refuses an answer sent to the admiral's host: its
// permission requests are the user's to answer in the pane (ADR-227).
var ErrAdmiralAnswer = errors.New("the admiral's permission requests are answered only in its pane")

// handle runs one control request.
func (h *host) handle(req Request) Response {
	var err error
	var delivery string
	switch req.Op {
	case OpPrompt:
		if req.Text == "" {
			err = errors.New("empty prompt")
		} else {
			delivery, err = h.prompt(req.Text, "")
		}
	case OpAnswer:
		if h.cfg.Admiral {
			err = ErrAdmiralAnswer
		} else {
			err = h.answer(req.Option, req.OptionID, "")
		}
	case OpCancel:
		err = h.cancel("")
	case OpSendNow:
		err = h.sendNow(req.Text, "")
	case OpSteer:
		if req.Text == "" {
			err = errors.New("empty prompt")
		} else {
			delivery, err = h.steer(req.Text, req.Steer)
		}
	case OpState, OpStop, OpTake:
	default:
		err = fmt.Errorf("unknown op %q", req.Op)
	}
	resp := h.snapshot()
	resp.Delivery = delivery
	if h.con != nil {
		resp.Editor, resp.Draft = true, h.con.draft()
	}
	if req.Op == OpTake {
		resp.Queued = h.take()
	}
	if err != nil {
		resp.OK, resp.Err = false, err.Error()
	}
	return resp
}
