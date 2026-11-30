//go:build !windows && !darwin

// Package wayland implements the clipboard provider for Wayland compositors with the
// data-control protocol (ext-data-control-v1 / wlr-data-control), via wl-clipboard.
package wayland

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"

	"clipdepot/internal/clipboard"
)

// Provider wraps `wl-paste --watch` for events and wl-paste / wl-copy for I/O.
type Provider struct {
	log    *slog.Logger
	cmd    *exec.Cmd
	lines  chan struct{}
	cancel context.CancelFunc
	once   sync.Once
}

// New starts the watcher and fails fast if the compositor lacks data-control.
func New(log *slog.Logger) (*Provider, error) {
	for _, bin := range []string{"wl-paste", "wl-copy"} {
		if _, err := exec.LookPath(bin); err != nil {
			return nil, fmt.Errorf("%w: %s not found (install wl-clipboard)", clipboard.ErrUnsupported, bin)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	// The watch command prints one line per change; content is read separately.
	cmd := exec.CommandContext(ctx, "wl-paste", "--watch", "echo", "changed")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	p := &Provider{log: log, cmd: cmd, lines: make(chan struct{}, 1), cancel: cancel}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	go func() {
		// wl-paste may also fire once at startup for the current content; deduplication absorbs it.
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			select {
			case p.lines <- struct{}{}:
			default:
			}
		}
	}()
	select {
	case err := <-exited:
		cancel()
		msg := strings.TrimSpace(stderr.String())
		return nil, fmt.Errorf("%w: wl-paste --watch exited (%v): %s", clipboard.ErrUnsupported, err, msg)
	case <-time.After(400 * time.Millisecond):
	}
	return p, nil
}

func (p *Provider) Name() string { return "wayland" }

func (p *Provider) Capabilities() clipboard.Capabilities {
	return clipboard.Capabilities{Events: true, Write: true, Formats: []string{"text/plain;charset=utf-8"}}
}

func (p *Provider) Watch(ctx context.Context) (<-chan clipboard.Event, error) {
	out := make(chan clipboard.Event)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.lines:
				types, err := p.listTypes(ctx)
				if err != nil {
					p.log.Debug("wl-paste list-types", "err", err.Error())
				}
				select {
				case out <- clipboard.Event{Formats: types, At: time.Now()}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (p *Provider) listTypes(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, "wl-paste", "--list-types").Output()
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (p *Provider) Read(ctx context.Context, preferred []string, maxBytes int) (clipboard.Item, error) {
	types, err := p.listTypes(ctx)
	if err != nil {
		return clipboard.Item{}, clipboard.ErrNoData
	}
	have := map[string]bool{}
	for _, t := range types {
		have[t] = true
	}
	for _, want := range preferred {
		if !have[want] {
			continue
		}
		cmd := exec.CommandContext(ctx, "wl-paste", "--no-newline", "--type", want)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return clipboard.Item{}, err
		}
		if err := cmd.Start(); err != nil {
			return clipboard.Item{}, err
		}
		data, err := io.ReadAll(io.LimitReader(stdout, int64(maxBytes)+1))
		if len(data) > maxBytes {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return clipboard.Item{}, clipboard.ErrTooLarge
		}
		if werr := cmd.Wait(); err == nil && werr != nil {
			err = werr
		}
		if err != nil {
			return clipboard.Item{}, err
		}
		mime := want
		if want == "UTF8_STRING" || want == "text/plain;charset=utf-8" {
			mime = "text/plain;charset=utf-8"
		}
		return clipboard.Item{MIME: mime, Data: data}, nil
	}
	return clipboard.Item{}, clipboard.ErrNoData
}

// Write uses wl-copy, which forks a background process that serves the selection.
func (p *Provider) Write(ctx context.Context, item clipboard.Item) error {
	cmd := exec.CommandContext(ctx, "wl-copy", "--type", item.MIME)
	cmd.Stdin = bytes.NewReader(item.Data)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New("wl-copy: " + strings.TrimSpace(string(out)) + ": " + err.Error())
	}
	return nil
}

func (p *Provider) Close() error {
	p.once.Do(p.cancel)
	return nil
}
