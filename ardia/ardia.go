// Package ardia reads browser cookies with sweetcookie and adds the Ardia
// browser, which sweetcookie does not know.
//
// Ardia keeps a Chromium cookie database in its own data directory, encrypted
// with its own Keychain item, so it is read as Chromium with that profile
// directory and Safe Storage password, read with macOS security(1). Ardia is
// supported on macOS only.
package ardia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/steipete/sweetcookie"
)

// Browser selects Ardia in sweetcookie.Options. Its profile override is a
// profile directory name such as "Default" (the default) or an absolute path.
const Browser sweetcookie.Browser = "ardia"

const (
	userDataDir         = "Library/Application Support/com.ardia.browser/Chromium"
	safeStorageService  = "Ardia Safe Storage"
	safeStorageAccount  = "Ardia"
	chromiumPasswordEnv = "GOOKIE_CHROMIUM_SAFE_STORAGE_PASSWORD"
)

// chromiumPasswordMu serializes reads because sweetcookie accepts the Safe
// Storage password only through a process environment variable.
var chromiumPasswordMu sync.Mutex

// Get is sweetcookie.Get with Ardia support. Ardia cannot be combined with
// other browsers in one call.
func Get(ctx context.Context, opts sweetcookie.Options) (sweetcookie.Result, error) {
	if !slices.Contains(opts.Browsers, Browser) {
		return sweetcookie.Get(ctx, opts)
	}
	if len(opts.Browsers) != 1 {
		return sweetcookie.Result{}, errors.New("ardia cannot be combined with other browsers")
	}
	profile, err := resolveProfile(opts.Profiles[Browser])
	if err != nil {
		return sweetcookie.Result{}, err
	}
	keyCtx := ctx
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		keyCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	out, err := exec.CommandContext(keyCtx, "security", "find-generic-password", "-w",
		"-s", safeStorageService, "-a", safeStorageAccount).Output()
	password := strings.TrimSpace(string(out))
	if err == nil && password == "" {
		err = errors.New("empty password")
	}
	if err != nil {
		return sweetcookie.Result{}, fmt.Errorf("read %q from the macOS Keychain: %w", safeStorageService, err)
	}
	chromiumPasswordMu.Lock()
	defer chromiumPasswordMu.Unlock()
	// sweetcookie accepts Safe Storage passwords only through the environment.
	previous, hadPrevious := os.LookupEnv(chromiumPasswordEnv)
	if err := os.Setenv(chromiumPasswordEnv, password); err != nil {
		return sweetcookie.Result{}, err
	}
	defer func() {
		if hadPrevious {
			_ = os.Setenv(chromiumPasswordEnv, previous)
		} else {
			_ = os.Unsetenv(chromiumPasswordEnv)
		}
	}()
	opts.Browsers = []sweetcookie.Browser{sweetcookie.BrowserChromium}
	opts.Profiles = map[sweetcookie.Browser]string{sweetcookie.BrowserChromium: profile}
	return sweetcookie.Get(ctx, opts)
}

// resolveProfile maps a profile name or absolute path to the Ardia profile
// directory or Cookies database passed to sweetcookie.
func resolveProfile(profile string) (string, error) {
	if profile == "" {
		profile = "Default"
	}
	if !filepath.IsAbs(profile) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		profile = filepath.Join(home, userDataDir, profile)
	}
	if _, err := os.Stat(profile); err != nil {
		return "", fmt.Errorf("ardia profile %q: %w", profile, err)
	}
	return profile, nil
}
