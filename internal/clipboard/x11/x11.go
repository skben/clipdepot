//go:build !windows && !darwin

// Package x11 implements the clipboard provider for X11 (and XWayland) using XFixes events.
package x11

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"

	"clipdepot/internal/clipboard"
)

// Provider watches and serves the CLIPBOARD selection.
type Provider struct {
	conn *xgb.Conn
	win  xproto.Window
	log  *slog.Logger

	atoms     map[string]xproto.Atom
	atomNames sync.Map // xproto.Atom -> string

	changes chan struct{}
	notify  chan xproto.SelectionNotifyEvent
	props   chan xproto.PropertyNotifyEvent

	readMu sync.Mutex // serializes conversions

	ownMu    sync.Mutex
	owned    *clipboard.Item
	ownSince time.Time

	maxReq   int
	closeOne sync.Once
	done     chan struct{}
}

var atomNames = []string{"CLIPBOARD", "TARGETS", "UTF8_STRING", "STRING", "TEXT", "text/plain;charset=utf-8", "text/plain", "INCR", "CLIPDEPOT_SEL", "ATOM", "TIMESTAMP", "x-kde-passwordManagerHint"}

// New connects to the X server named by $DISPLAY.
func New(log *slog.Logger) (*Provider, error) {
	conn, err := xgb.NewConn()
	if err != nil {
		return nil, fmt.Errorf("%w: connect to X server: %v", clipboard.ErrUnsupported, err)
	}
	if err := xfixes.Init(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: XFixes unavailable: %v", clipboard.ErrUnsupported, err)
	}
	if _, err := xfixes.QueryVersion(conn, 5, 0).Reply(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: XFixes version: %v", clipboard.ErrUnsupported, err)
	}
	p := &Provider{conn: conn, log: log, atoms: map[string]xproto.Atom{},
		changes: make(chan struct{}, 1), notify: make(chan xproto.SelectionNotifyEvent, 4),
		props: make(chan xproto.PropertyNotifyEvent, 64), done: make(chan struct{})}
	for _, name := range atomNames {
		r, err := xproto.InternAtom(conn, false, uint16(len(name)), name).Reply()
		if err != nil {
			conn.Close()
			return nil, err
		}
		p.atoms[name] = r.Atom
		p.atomNames.Store(r.Atom, name)
	}
	setup := xproto.Setup(conn)
	screen := setup.DefaultScreen(conn)
	p.maxReq = int(setup.MaximumRequestLength)*4 - 64
	wid, err := xproto.NewWindowId(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	p.win = wid
	if err := xproto.CreateWindowChecked(conn, 0, wid, screen.Root, -10, -10, 1, 1, 0,
		xproto.WindowClassInputOnly, screen.RootVisual, xproto.CwEventMask,
		[]uint32{xproto.EventMaskPropertyChange}).Check(); err != nil {
		conn.Close()
		return nil, err
	}
	mask := uint32(xfixes.SelectionEventMaskSetSelectionOwner | xfixes.SelectionEventMaskSelectionWindowDestroy | xfixes.SelectionEventMaskSelectionClientClose)
	if err := xfixes.SelectSelectionInputChecked(conn, wid, p.atoms["CLIPBOARD"], mask).Check(); err != nil {
		conn.Close()
		return nil, err
	}
	go p.loop()
	return p, nil
}

func (p *Provider) Name() string { return "x11" }

func (p *Provider) Capabilities() clipboard.Capabilities {
	return clipboard.Capabilities{Events: true, Write: true, Formats: []string{"text/plain;charset=utf-8"}}
}

// loop is the single reader of X events.
func (p *Provider) loop() {
	defer close(p.done)
	for {
		ev, err := p.conn.WaitForEvent()
		if ev == nil && err == nil {
			return // connection closed
		}
		if err != nil {
			p.log.Debug("x11 error", "err", err.Error())
			continue
		}
		switch e := ev.(type) {
		case xfixes.SelectionNotifyEvent:
			if e.Owner == p.win || e.Owner == 0 {
				continue
			}
			select {
			case p.changes <- struct{}{}:
			default: // a change is already pending; it will read the latest content
			}
		case xproto.SelectionNotifyEvent:
			select {
			case p.notify <- e:
			default:
			}
		case xproto.PropertyNotifyEvent:
			if e.Window == p.win && e.State == xproto.PropertyNewValue {
				select {
				case p.props <- e:
				default:
				}
			}
		case xproto.SelectionRequestEvent:
			p.serve(e)
		case xproto.SelectionClearEvent:
			p.ownMu.Lock()
			p.owned = nil
			p.ownMu.Unlock()
		}
	}
}

func (p *Provider) Watch(ctx context.Context) (<-chan clipboard.Event, error) {
	out := make(chan clipboard.Event)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.done:
				return
			case <-p.changes:
				formats, err := p.targets(ctx)
				if err != nil {
					p.log.Debug("x11 targets", "err", err.Error())
				}
				select {
				case out <- clipboard.Event{Formats: formats, At: time.Now()}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// convert asks the owner to put the selection in target and returns the raw property.
func (p *Provider) convert(ctx context.Context, target xproto.Atom, maxBytes int) ([]byte, xproto.Atom, error) {
	prop := p.atoms["CLIPDEPOT_SEL"]
	// Drain stale notifications.
	for len(p.notify) > 0 {
		<-p.notify
	}
	xproto.ConvertSelection(p.conn, p.win, p.atoms["CLIPBOARD"], target, prop, xproto.TimeCurrentTime)
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	var ev xproto.SelectionNotifyEvent
	for {
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-timeout.C:
			return nil, 0, errors.New("timeout waiting for clipboard owner")
		case ev = <-p.notify:
		}
		if ev.Target == target {
			break
		}
	}
	if ev.Property == 0 {
		return nil, 0, clipboard.ErrNoData
	}
	for len(p.props) > 0 {
		<-p.props
	}
	r, err := xproto.GetProperty(p.conn, true, p.win, prop, xproto.GetPropertyTypeAny, 0, uint32(maxBytes/4+1)).Reply()
	if err != nil {
		return nil, 0, err
	}
	if r.Type == p.atoms["INCR"] {
		return p.readIncr(ctx, prop, maxBytes)
	}
	if r.BytesAfter > 0 || len(r.Value) > maxBytes {
		return nil, 0, clipboard.ErrTooLarge
	}
	return r.Value, r.Type, nil
}

// readIncr implements the ICCCM INCR protocol for large selections.
func (p *Provider) readIncr(ctx context.Context, prop xproto.Atom, maxBytes int) ([]byte, xproto.Atom, error) {
	var buf []byte
	var typ xproto.Atom
	for {
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(2 * time.Second):
			return nil, 0, errors.New("timeout during INCR transfer")
		case e := <-p.props:
			if e.Atom != prop {
				continue
			}
		}
		r, err := xproto.GetProperty(p.conn, true, p.win, prop, xproto.GetPropertyTypeAny, 0, uint32(maxBytes/4+1)).Reply()
		if err != nil {
			return nil, 0, err
		}
		if len(r.Value) == 0 {
			return buf, typ, nil
		}
		typ = r.Type
		buf = append(buf, r.Value...)
		if len(buf) > maxBytes {
			// Keep consuming chunks so the owner finishes, but report too large.
			for {
				select {
				case <-p.props:
					r, err := xproto.GetProperty(p.conn, true, p.win, prop, xproto.GetPropertyTypeAny, 0, 1<<20).Reply()
					if err != nil || len(r.Value) == 0 {
						return nil, 0, clipboard.ErrTooLarge
					}
				case <-time.After(2 * time.Second):
					return nil, 0, clipboard.ErrTooLarge
				}
			}
		}
	}
}

func (p *Provider) targets(ctx context.Context) ([]string, error) {
	p.readMu.Lock()
	defer p.readMu.Unlock()
	data, _, err := p.convert(ctx, p.atoms["TARGETS"], 64<<10)
	if err != nil {
		return nil, err
	}
	var names []string
	for i := 0; i+4 <= len(data); i += 4 {
		a := xproto.Atom(binary.LittleEndian.Uint32(data[i:]))
		if n := p.atomName(a); n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}

func (p *Provider) atomName(a xproto.Atom) string {
	if v, ok := p.atomNames.Load(a); ok {
		return v.(string)
	}
	r, err := xproto.GetAtomName(p.conn, a).Reply()
	if err != nil {
		return ""
	}
	p.atomNames.Store(a, r.Name)
	return r.Name
}

func (p *Provider) atom(name string) (xproto.Atom, error) {
	if a, ok := p.atoms[name]; ok {
		return a, nil
	}
	r, err := xproto.InternAtom(p.conn, true, uint16(len(name)), name).Reply()
	if err != nil {
		return 0, err
	}
	return r.Atom, nil
}

func (p *Provider) Read(ctx context.Context, preferred []string, maxBytes int) (clipboard.Item, error) {
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	formats, err := p.targets(ctx)
	if err != nil {
		return clipboard.Item{}, err
	}
	have := map[string]bool{}
	for _, f := range formats {
		have[f] = true
	}
	p.readMu.Lock()
	defer p.readMu.Unlock()
	for _, want := range preferred {
		if !have[want] {
			continue
		}
		a, err := p.atom(want)
		if err != nil || a == 0 {
			continue
		}
		data, _, err := p.convert(ctx, a, maxBytes)
		if errors.Is(err, clipboard.ErrNoData) {
			continue
		}
		if err != nil {
			return clipboard.Item{}, err
		}
		return clipboard.Item{MIME: normalizeMIME(want), Data: data}, nil
	}
	return clipboard.Item{}, clipboard.ErrNoData
}

func normalizeMIME(target string) string {
	switch target {
	case "UTF8_STRING", "text/plain;charset=utf-8":
		return "text/plain;charset=utf-8"
	case "STRING", "TEXT", "text/plain":
		return "text/plain"
	}
	return target
}

// Write takes ownership of CLIPBOARD and serves item until another client takes it.
func (p *Provider) Write(_ context.Context, item clipboard.Item) error {
	if !strings.HasPrefix(item.MIME, "text/") {
		return fmt.Errorf("x11: writing %s is not supported yet", item.MIME)
	}
	if len(item.Data) > p.maxReq {
		return fmt.Errorf("x11: item of %d bytes exceeds the %d byte limit for restore (INCR serving not implemented)", len(item.Data), p.maxReq)
	}
	p.ownMu.Lock()
	cp := clipboard.Item{MIME: item.MIME, Data: append([]byte(nil), item.Data...)}
	p.owned = &cp
	p.ownSince = time.Now()
	p.ownMu.Unlock()
	clip := p.atoms["CLIPBOARD"]
	if err := xproto.SetSelectionOwnerChecked(p.conn, p.win, clip, xproto.TimeCurrentTime).Check(); err != nil {
		return err
	}
	r, err := xproto.GetSelectionOwner(p.conn, clip).Reply()
	if err != nil {
		return err
	}
	if r.Owner != p.win {
		return errors.New("x11: failed to acquire clipboard ownership")
	}
	return nil
}

// serve answers another client's request for our selection.
func (p *Provider) serve(e xproto.SelectionRequestEvent) {
	p.ownMu.Lock()
	item := p.owned
	p.ownMu.Unlock()
	prop := e.Property
	if prop == 0 {
		prop = e.Target // obsolete clients
	}
	reply := xproto.SelectionNotifyEvent{Time: e.Time, Requestor: e.Requestor, Selection: e.Selection, Target: e.Target, Property: 0}
	if item != nil && e.Selection == p.atoms["CLIPBOARD"] {
		textTargets := []xproto.Atom{p.atoms["UTF8_STRING"], p.atoms["text/plain;charset=utf-8"], p.atoms["STRING"], p.atoms["TEXT"], p.atoms["text/plain"]}
		switch {
		case e.Target == p.atoms["TARGETS"]:
			list := append([]xproto.Atom{p.atoms["TARGETS"], p.atoms["TIMESTAMP"]}, textTargets...)
			buf := make([]byte, 4*len(list))
			for i, a := range list {
				binary.LittleEndian.PutUint32(buf[i*4:], uint32(a))
			}
			xproto.ChangeProperty(p.conn, xproto.PropModeReplace, e.Requestor, prop, p.atoms["ATOM"], 32, uint32(len(list)), buf)
			reply.Property = prop
		case e.Target == p.atoms["TIMESTAMP"]:
			buf := make([]byte, 4)
			xproto.ChangeProperty(p.conn, xproto.PropModeReplace, e.Requestor, prop, xproto.AtomInteger, 32, 1, buf)
			reply.Property = prop
		default:
			for _, t := range textTargets {
				if e.Target == t {
					typ := t
					if t == p.atoms["TEXT"] {
						typ = p.atoms["UTF8_STRING"]
					}
					xproto.ChangeProperty(p.conn, xproto.PropModeReplace, e.Requestor, prop, typ, 8, uint32(len(item.Data)), item.Data)
					reply.Property = prop
					break
				}
			}
		}
	}
	xproto.SendEvent(p.conn, false, e.Requestor, xproto.EventMaskNoEvent, string(reply.Bytes()))
}

func (p *Provider) Close() error {
	p.closeOne.Do(func() { p.conn.Close() })
	return nil
}
