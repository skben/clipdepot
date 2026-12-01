// Package daemon runs the clipboard monitor and serves IPC requests.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"clipdepot/internal/app"
	"clipdepot/internal/clipboard"
	"clipdepot/internal/clipboard/detect"
	"clipdepot/internal/config"
	"clipdepot/internal/ipc"
	"clipdepot/internal/output"
	"clipdepot/internal/paths"
	"clipdepot/internal/privacy"
	"clipdepot/internal/storage"
)

// Status is returned by the "status" IPC method.
type Status struct {
	Running      bool                    `json:"running"`
	PID          int                     `json:"pid"`
	Version      string                  `json:"version"`
	StartedAt    time.Time               `json:"started_at"`
	Provider     string                  `json:"provider,omitempty"`
	Capabilities *clipboard.Capabilities `json:"capabilities,omitempty"`
	ProviderErr  string                  `json:"provider_error,omitempty"`
	Monitoring   bool                    `json:"monitoring"`
	Paused       bool                    `json:"paused"`
	Captured     int64                   `json:"captured_since_start"`
	Skipped      int64                   `json:"skipped_since_start"`
	LastCapture  *time.Time              `json:"last_capture_at"`
	DBPath       string                  `json:"db_path"`
	Items        int                     `json:"items"`
}

// IDParams addresses one clip.
type IDParams struct {
	ID int64 `json:"id"`
}

// DeleteParams addresses several clips.
type DeleteParams struct {
	IDs []int64 `json:"ids"`
}

// FavoriteParams sets the favorite flag.
type FavoriteParams struct {
	ID       int64 `json:"id"`
	Favorite bool  `json:"favorite"`
}

// ClearParams controls clear.
type ClearParams struct {
	IncludeFavorites bool `json:"include_favorites"`
}

// CountResult reports affected rows.
type CountResult struct {
	Count int `json:"count"`
}

// Options are runtime settings for Run.
type Options struct {
	Config   config.Config
	Version  string
	Log      *slog.Logger
	Provider clipboard.Provider // optional; detected when nil
}

// Run blocks until ctx is cancelled or a shutdown request arrives.
func Run(ctx context.Context, o Options) error {
	cfg := o.Config
	log := o.Log
	rdir, err := paths.RuntimeDir()
	if err != nil {
		return err
	}
	if err := paths.EnsureDir(rdir); err != nil {
		return err
	}
	unlock, err := acquireLock(filepath.Join(rdir, "daemon.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	dbPath, err := cfg.DBPath()
	if err != nil {
		return err
	}
	store, err := storage.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	policy, err := privacy.NewPolicy(cfg.Privacy.ExcludeApps, cfg.Privacy.ExcludePatterns, cfg.Privacy.DetectSensitive, cfg.Privacy.StoreSensitive)
	if err != nil {
		return err
	}

	prov := o.Provider
	var provErr error
	if prov == nil {
		prov, provErr = detect.Open(cfg.Monitor.Provider, detect.Options{Log: log, PollInterval: time.Duration(cfg.Monitor.PollingIntervalMS) * time.Millisecond})
	}
	if provErr != nil {
		if cfg.Monitor.Enabled {
			return output.Errorf(output.CodeUnsupported, "no usable clipboard provider: %v", provErr)
		}
		log.Warn("no clipboard provider; copy unavailable", "err", provErr.Error())
	} else {
		defer prov.Close()
		log.Info("clipboard provider ready", "provider", prov.Name())
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	capt := &app.Capturer{Store: store, Provider: prov, Policy: policy, Dedup: cfg.Monitor.Deduplicate,
		MaxItems: cfg.Storage.MaxItems, MaxItemBytes: cfg.Storage.MaxItemBytes, Log: log}

	started := time.Now()
	var copyMu sync.Mutex
	handlers := map[string]ipc.Handler{
		"status": func(ctx context.Context, _ json.RawMessage) (any, error) {
			st := Status{Running: true, PID: os.Getpid(), Version: o.Version, StartedAt: started.UTC(),
				Monitoring: cfg.Monitor.Enabled && prov != nil, Paused: capt.Paused(), Captured: capt.Captured(),
				Skipped: capt.Skipped(), DBPath: dbPath}
			if prov != nil {
				c := prov.Capabilities()
				st.Provider, st.Capabilities = prov.Name(), &c
			} else if provErr != nil {
				st.ProviderErr = provErr.Error()
			}
			if t := capt.LastCapture(); !t.IsZero() {
				u := t.UTC()
				st.LastCapture = &u
			}
			if s, err := store.Stats(ctx); err == nil {
				st.Items = s.Items
			}
			return st, nil
		},
		"copy": func(ctx context.Context, raw json.RawMessage) (any, error) {
			var p IDParams
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, output.Errorf(output.CodeInvalidArgument, "%v", err)
			}
			if prov == nil {
				return nil, output.Errorf(output.CodeUnsupported, "no clipboard provider available")
			}
			clip, err := store.Get(ctx, p.ID, true)
			if errors.Is(err, storage.ErrNotFound) {
				return nil, output.Errorf(output.CodeNotFound, "clip %d not found", p.ID)
			}
			if err != nil {
				return nil, err
			}
			copyMu.Lock()
			defer copyMu.Unlock()
			if err := prov.Write(ctx, clipboard.Item{MIME: clip.MIME, Data: clip.Content}); err != nil {
				return nil, err
			}
			if err := store.Touch(ctx, clip.ID); err != nil {
				return nil, err
			}
			log.Info("clip restored to clipboard", "id", clip.ID)
			return IDParams{ID: clip.ID}, nil
		},
		"delete": func(ctx context.Context, raw json.RawMessage) (any, error) {
			var p DeleteParams
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, output.Errorf(output.CodeInvalidArgument, "%v", err)
			}
			n, err := store.Delete(ctx, p.IDs...)
			return CountResult{Count: n}, err
		},
		"favorite": func(ctx context.Context, raw json.RawMessage) (any, error) {
			var p FavoriteParams
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, output.Errorf(output.CodeInvalidArgument, "%v", err)
			}
			if err := store.SetFavorite(ctx, p.ID, p.Favorite); errors.Is(err, storage.ErrNotFound) {
				return nil, output.Errorf(output.CodeNotFound, "clip %d not found", p.ID)
			} else if err != nil {
				return nil, err
			}
			return p, nil
		},
		"clear": func(ctx context.Context, raw json.RawMessage) (any, error) {
			var p ClearParams
			_ = json.Unmarshal(raw, &p)
			n, err := store.Clear(ctx, p.IncludeFavorites)
			return CountResult{Count: n}, err
		},
		"pause": func(context.Context, json.RawMessage) (any, error) {
			capt.Pause()
			return map[string]bool{"paused": true}, nil
		},
		"resume": func(context.Context, json.RawMessage) (any, error) {
			capt.Resume()
			return map[string]bool{"paused": false}, nil
		},
		"shutdown": func(context.Context, json.RawMessage) (any, error) {
			go func() { time.Sleep(50 * time.Millisecond); cancel() }()
			return map[string]bool{"stopping": true}, nil
		},
	}
	sock, err := ipc.SocketPath()
	if err != nil {
		return err
	}
	srv, err := ipc.Listen(sock, handlers, log)
	if err != nil {
		return fmt.Errorf("ipc listen: %w", err)
	}
	defer srv.Close()
	go srv.Serve(ctx)

	retention := time.Duration(cfg.Storage.RetentionDays) * 24 * time.Hour
	prune := func() {
		if n, err := store.Prune(ctx, cfg.Storage.MaxItems, retention); err != nil {
			log.Warn("retention failed", "err", err.Error())
		} else if n > 0 {
			log.Info("retention removed clips", "count", n)
		}
	}
	prune()
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				prune()
			}
		}
	}()

	log.Info("daemon started", "pid", os.Getpid(), "db", dbPath, "socket", sock, "monitoring", cfg.Monitor.Enabled && prov != nil)
	if cfg.Monitor.Enabled && prov != nil {
		go func() {
			if err := capt.Run(ctx); err != nil && ctx.Err() == nil {
				log.Error("monitor stopped", "err", err.Error())
				cancel()
			}
		}()
	}
	<-ctx.Done()
	log.Info("daemon stopping")
	return nil
}
