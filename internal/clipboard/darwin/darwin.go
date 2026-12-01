//go:build darwin

// Package darwin implements the macOS clipboard provider on NSPasteboard, called through
// the Objective-C runtime with purego (no cgo, so cross-compilation keeps working).
//
// macOS has no clipboard change notification, so Watch polls NSPasteboard.changeCount.
package darwin

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"clipdepot/internal/clipboard"
)

const (
	utf8TextType       = "public.utf8-plain-text"
	nsUTF8StringEncode = 4 // NSUTF8StringEncoding
	textMIME           = "text/plain;charset=utf-8"
)

var (
	loadOnce sync.Once
	loadErr  error

	clsPasteboard, clsPool, clsString, clsWorkspace objc.ID

	selGeneral, selChangeCount, selTypes, selCount, selObjectAtIndex    objc.SEL
	selStringForType, selUTF8String, selLengthOfBytes, selClear         objc.SEL
	selSetStringForType, selStringWithUTF8, selAlloc, selInit, selDrain objc.SEL
	selInitWithBytes, selRelease, selShared, selFrontmost, selBundleID  objc.SEL
	selLocalizedName                                                    objc.SEL
)

func load() error {
	loadOnce.Do(func() {
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			loadErr = fmt.Errorf("%w: loading AppKit: %v", clipboard.ErrUnsupported, err)
			return
		}
		clsPasteboard = objc.ID(objc.GetClass("NSPasteboard"))
		clsPool = objc.ID(objc.GetClass("NSAutoreleasePool"))
		clsString = objc.ID(objc.GetClass("NSString"))
		clsWorkspace = objc.ID(objc.GetClass("NSWorkspace"))
		if clsPasteboard == 0 || clsPool == 0 || clsString == 0 {
			loadErr = fmt.Errorf("%w: NSPasteboard not available", clipboard.ErrUnsupported)
			return
		}
		r := objc.RegisterName
		selGeneral, selChangeCount, selTypes = r("generalPasteboard"), r("changeCount"), r("types")
		selCount, selObjectAtIndex = r("count"), r("objectAtIndex:")
		selStringForType, selUTF8String, selLengthOfBytes = r("stringForType:"), r("UTF8String"), r("lengthOfBytesUsingEncoding:")
		selClear, selSetStringForType, selStringWithUTF8 = r("clearContents"), r("setString:forType:"), r("stringWithUTF8String:")
		selAlloc, selInit, selDrain = r("alloc"), r("init"), r("drain")
		selInitWithBytes, selRelease = r("initWithBytes:length:encoding:"), r("release")
		selShared, selFrontmost = r("sharedWorkspace"), r("frontmostApplication")
		selBundleID, selLocalizedName = r("bundleIdentifier"), r("localizedName")
	})
	return loadErr
}

// withPool runs fn on a locked OS thread inside an NSAutoreleasePool, so the autoreleased
// objects AppKit returns are freed on every call instead of leaking in the long-running daemon.
func withPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := clsPool.Send(selAlloc).Send(selInit)
	defer pool.Send(selDrain)
	fn()
}

// goString copies an NSString into Go memory.
func goString(s objc.ID) string {
	if s == 0 {
		return ""
	}
	n := objc.Send[uint](s, selLengthOfBytes, uint(nsUTF8StringEncode))
	p := objc.Send[*byte](s, selUTF8String)
	if p == nil || n == 0 {
		return ""
	}
	return string(unsafe.Slice(p, n))
}

func nsString(s string) objc.ID { return clsString.Send(selStringWithUTF8, s) }

// Provider polls the general pasteboard.
type Provider struct {
	log      *slog.Logger
	interval time.Duration
	pb       objc.ID
	ownCount atomic.Int64 // changeCount produced by our own Write; not reported as an event
}

// New opens the general pasteboard; interval is the changeCount polling period.
func New(log *slog.Logger, interval time.Duration) (*Provider, error) {
	if err := load(); err != nil {
		return nil, err
	}
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	p := &Provider{log: log, interval: interval, pb: clsPasteboard.Send(selGeneral)}
	if p.pb == 0 {
		return nil, fmt.Errorf("%w: no general pasteboard (no GUI session?)", clipboard.ErrUnsupported)
	}
	p.ownCount.Store(-1)
	return p, nil
}

func (p *Provider) Name() string { return "darwin" }

func (p *Provider) Capabilities() clipboard.Capabilities {
	return clipboard.Capabilities{Events: false, SourceApp: false, Write: true, Formats: []string{textMIME}}
}

func (p *Provider) changeCount() (n int64) {
	withPool(func() { n = int64(objc.Send[int](p.pb, selChangeCount)) })
	return n
}

// types returns the pasteboard type UTIs; password managers add org.nspasteboard.ConcealedType.
func (p *Provider) types() (out []string) {
	withPool(func() {
		arr := p.pb.Send(selTypes)
		if arr == 0 {
			return
		}
		n := objc.Send[uint](arr, selCount)
		for i := uint(0); i < n; i++ {
			out = append(out, goString(arr.Send(selObjectAtIndex, i)))
		}
	})
	return out
}

// frontmostApp is a heuristic for source_application: the app in front when the change is seen.
func frontmostApp() (name string) {
	if clsWorkspace == 0 {
		return ""
	}
	withPool(func() {
		app := clsWorkspace.Send(selShared).Send(selFrontmost)
		if app == 0 {
			return
		}
		if name = goString(app.Send(selBundleID)); name == "" {
			name = goString(app.Send(selLocalizedName))
		}
	})
	return name
}

func (p *Provider) Watch(ctx context.Context) (<-chan clipboard.Event, error) {
	out := make(chan clipboard.Event)
	last := p.changeCount() // the content present at startup is not a new copy
	go func() {
		defer close(out)
		t := time.NewTicker(p.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			n := p.changeCount()
			if n == last {
				continue
			}
			last = n
			if n == p.ownCount.Load() {
				continue // our own Write (clipdepot copy)
			}
			ev := clipboard.Event{Formats: p.types(), Source: frontmostApp(), At: time.Now()}
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (p *Provider) Read(_ context.Context, _ []string, maxBytes int) (item clipboard.Item, err error) {
	withPool(func() {
		s := p.pb.Send(selStringForType, nsString(utf8TextType))
		if s == 0 {
			err = clipboard.ErrNoData
			return
		}
		if n := objc.Send[uint](s, selLengthOfBytes, uint(nsUTF8StringEncode)); maxBytes > 0 && n > uint(maxBytes) {
			err = clipboard.ErrTooLarge
			return
		}
		item = clipboard.Item{MIME: textMIME, Data: []byte(goString(s))}
	})
	return item, err
}

func (p *Provider) Write(_ context.Context, item clipboard.Item) (err error) {
	withPool(func() {
		var s objc.ID
		if len(item.Data) == 0 {
			s = nsString("")
		} else {
			s = clsString.Send(selAlloc).Send(selInitWithBytes, unsafe.Pointer(&item.Data[0]), uint(len(item.Data)), uint(nsUTF8StringEncode))
			if s == 0 {
				err = fmt.Errorf("clipboard content is not valid UTF-8 text")
				return
			}
			defer s.Send(selRelease)
		}
		p.pb.Send(selClear)
		if !objc.Send[bool](p.pb, selSetStringForType, s, nsString(utf8TextType)) {
			err = fmt.Errorf("NSPasteboard setString:forType: failed")
			return
		}
		p.ownCount.Store(int64(objc.Send[int](p.pb, selChangeCount)))
	})
	return err
}

func (p *Provider) Close() error { return nil }
