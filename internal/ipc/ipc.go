// Package ipc is the local JSON-lines protocol between the CLI/MCP server and the daemon.
package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"clipdepot/internal/output"
	"clipdepot/internal/paths"
)

// SocketPath returns the daemon socket path.
func SocketPath() (string, error) {
	dir, err := paths.RuntimeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "clipdepot.sock"), nil
}

type request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *output.Error   `json:"error,omitempty"`
}

// Handler serves one method.
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Server accepts requests on a Unix socket.
type Server struct {
	ln       net.Listener
	handlers map[string]Handler
	log      *slog.Logger
}

// Listen creates the socket (owner-only) at path, replacing a stale one.
func Listen(path string, handlers map[string]Handler, log *slog.Logger) (*Server, error) {
	if len(path) > 100 {
		return nil, fmt.Errorf("socket path too long (%d bytes, Unix limit ~104): %s; set CLIPDEPOT_RUNTIME_DIR to a shorter directory", len(path), path)
	}
	if err := paths.EnsureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	_ = os.Remove(path) // stale socket; the daemon lock guarantees we are the only instance
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			ln.Close()
			return nil, err
		}
	}
	return &Server{ln: ln, handlers: handlers, log: log}, nil
}

// Serve handles connections until ctx is done.
func (s *Server) Serve(ctx context.Context) {
	go func() { <-ctx.Done(); s.ln.Close() }()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Warn("ipc accept", "err", err.Error())
			continue
		}
		go s.handle(ctx, conn)
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	var req request
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	if !sc.Scan() {
		return
	}
	var resp response
	if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
		resp.Error = output.Errorf(output.CodeInvalidArgument, "bad request: %v", err)
	} else if h, ok := s.handlers[req.Method]; !ok {
		resp.Error = output.Errorf(output.CodeInvalidArgument, "unknown method %q", req.Method)
	} else if res, err := h(ctx, req.Params); err != nil {
		resp.Error = output.AsError(err)
	} else if b, err := json.Marshal(res); err != nil {
		resp.Error = output.AsError(err)
	} else {
		resp.Result = b
	}
	b, _ := json.Marshal(resp)
	_, _ = conn.Write(append(b, '\n'))
}

// Close stops listening and removes the socket.
func (s *Server) Close() error {
	addr := s.ln.Addr().String()
	err := s.ln.Close()
	_ = os.Remove(addr)
	return err
}

// Call sends one request to the daemon. It returns a daemon_not_running error if nobody listens.
func Call(ctx context.Context, method string, params any, result any) error {
	path, err := SocketPath()
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return output.Errorf(output.CodeDaemonNotRunning, "daemon not running (start it with: clipdepot start)")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	req := request{Method: method}
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = b
	}
	b, _ := json.Marshal(req)
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	if !sc.Scan() {
		if sc.Err() != nil {
			return sc.Err()
		}
		return errors.New("daemon closed the connection")
	}
	var resp response
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		resp.Error.Exit = output.AsError(output.Errorf(resp.Error.Code, "%s", resp.Error.Message)).Exit
		return resp.Error
	}
	if result != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, result)
	}
	return nil
}
