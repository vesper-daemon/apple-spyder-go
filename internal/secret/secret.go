package secret

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

const (
	KeychainPrefix = "keychain:"
	DefaultAccount = "apple-spyder"
)

// CommandRunner executes an external command and returns combined stdout/stderr.
// Swappable in tests.
type CommandRunner func(ctx context.Context, name string, args ...string) (stdout string, stderr string, err error)

var defaultRunner CommandRunner = func(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// ParseKeychainRef parses a "keychain:<service>" or "keychain:<service>/<account>" reference.
func ParseKeychainRef(val string) (service, account string, ok bool, err error) {
	trimmed := strings.TrimSpace(val)
	if !strings.HasPrefix(trimmed, KeychainPrefix) {
		return "", "", false, nil
	}

	spec := strings.TrimSpace(strings.TrimPrefix(trimmed, KeychainPrefix))
	if spec == "" {
		return "", "", true, fmt.Errorf("empty keychain reference %q (expected keychain:<service> or keychain:<service>/<account>)", val)
	}

	service = spec
	account = DefaultAccount
	if idx := strings.Index(spec, "/"); idx >= 0 {
		service = strings.TrimSpace(spec[:idx])
		account = strings.TrimSpace(spec[idx+1:])
		if service == "" || account == "" {
			return "", "", true, fmt.Errorf("invalid keychain reference %q (expected keychain:<service>/<account>)", val)
		}
	}
	return service, account, true, nil
}

// Resolve resolves a secret value. Plain values are returned as-is.
// Values prefixed with "keychain:" are loaded from the macOS Keychain via the `security` CLI.
func Resolve(ctx context.Context, val string) (string, error) {
	return ResolveWithRunner(ctx, val, runtime.GOOS, defaultRunner)
}

// ResolveWithRunner resolves a secret using an explicit OS name and command runner (used for testing).
func ResolveWithRunner(ctx context.Context, val, goos string, runner CommandRunner) (string, error) {
	service, account, isKeychain, err := ParseKeychainRef(val)
	if err != nil {
		return "", err
	}
	if !isKeychain {
		return strings.TrimSpace(val), nil
	}

	if goos != "darwin" {
		return "", fmt.Errorf("keychain reference %q is only supported on macOS (current OS: %s)", val, goos)
	}

	args := []string{"find-generic-password", "-s", service, "-a", account, "-w"}
	if kcPath := strings.TrimSpace(os.Getenv("APPLE_SPYDER_KEYCHAIN")); kcPath != "" {
		args = append(args, kcPath)
	}

	stdout, stderr, err := runner(ctx, "/usr/bin/security", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if strings.Contains(strings.ToLower(msg), "user interaction is not allowed") {
			return "", fmt.Errorf("keychain is locked while reading %q (service=%q account=%q): unlock login.keychain-db or use an unlocked keychain (detail: %s)", val, service, account, msg)
		}
		if msg != "" {
			return "", fmt.Errorf("read keychain %q (service=%q account=%q): %s (%w)", val, service, account, msg, err)
		}
		return "", fmt.Errorf("read keychain %q (service=%q account=%q): %w", val, service, account, err)
	}

	secretVal := strings.TrimSpace(stdout)
	if secretVal == "" {
		return "", fmt.Errorf("keychain entry %q (service=%q account=%q) is empty", val, service, account)
	}
	return secretVal, nil
}
