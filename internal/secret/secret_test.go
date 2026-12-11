package secret

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestResolvePlainValue(t *testing.T) {
	got, err := ResolveWithRunner(context.Background(), "  plain-token  ", "linux", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "plain-token" {
		t.Fatalf("expected plain-token, got %q", got)
	}
}

func TestResolveKeychainDefaultAndCustomAccount(t *testing.T) {
	var gotArgs []string
	runner := func(_ context.Context, name string, args ...string) (string, string, error) {
		if name != "/usr/bin/security" {
			t.Fatalf("unexpected command %q", name)
		}
		gotArgs = args
		return "super-secret-token\n", "", nil
	}

	got, err := ResolveWithRunner(context.Background(), "keychain:apple-spyder-discord-bot", "darwin", runner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "super-secret-token" {
		t.Fatalf("expected super-secret-token, got %q", got)
	}
	if strings.Join(gotArgs, " ") != "find-generic-password -s apple-spyder-discord-bot -a apple-spyder -w" {
		t.Fatalf("unexpected args: %v", gotArgs)
	}

	got, err = ResolveWithRunner(context.Background(), "keychain:my-svc/my-user", "darwin", runner)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Join(gotArgs, " ") != "find-generic-password -s my-svc -a my-user -w" {
		t.Fatalf("unexpected args for custom account: %v", gotArgs)
	}
}

func TestResolveKeychainLockedError(t *testing.T) {
	runner := func(_ context.Context, _ string, _ ...string) (string, string, error) {
		return "", "security: SecKeychainSearchCopyNext: User interaction is not allowed.", errors.New("exit status 36")
	}
	_, err := ResolveWithRunner(context.Background(), "keychain:apple-spyder-discord-bot", "darwin", runner)
	if err == nil || !strings.Contains(err.Error(), "keychain is locked") {
		t.Fatalf("expected locked keychain error, got %v", err)
	}
}
