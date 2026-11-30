// Package paths resolves platform-specific locations for clipdepot files.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

const appName = "clipdepot"

// DataDir returns the directory holding the database and logs.
func DataDir() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return appSupport()
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, appName), nil
		}
		return os.UserCacheDir() // falls back to %LocalAppData%
	default:
		if d := os.Getenv("XDG_DATA_HOME"); d != "" {
			return filepath.Join(d, appName), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", appName), nil
	}
}

// ConfigFile returns the default configuration file path.
func ConfigFile() (string, error) {
	var dir string
	switch runtime.GOOS {
	case "darwin":
		d, err := appSupport()
		if err != nil {
			return "", err
		}
		dir = d
	default:
		d, err := os.UserConfigDir() // XDG_CONFIG_HOME or ~/.config; %AppData% on Windows
		if err != nil {
			return "", err
		}
		dir = filepath.Join(d, appName)
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// RuntimeDir returns the directory for the IPC socket and lock file.
func RuntimeDir() (string, error) {
	if d := os.Getenv("CLIPDEPOT_RUNTIME_DIR"); d != "" {
		return d, nil
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
			return filepath.Join(d, appName), nil
		}
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, appName, "run"), nil
}

// EnsureDir creates dir with owner-only permissions and tightens them if it exists.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

func appSupport() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", appName), nil
}
