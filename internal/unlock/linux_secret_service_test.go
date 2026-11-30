//go:build linux

package unlock

import (
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestLinuxSecretServicePayloadValidation(t *testing.T) {
	if !validLinuxVaultID(strings.Repeat("0", 32)) {
		t.Fatal("valid vault ID rejected")
	}
	for _, id := range []string{"", "not-a-vault-id", strings.Repeat("0", 31), strings.Repeat("g", 32)} {
		if validLinuxVaultID(id) {
			t.Fatalf("invalid vault ID accepted: %q", id)
		}
	}
}

func TestLinuxProviderErrorDoesNotExposeDBusDetail(t *testing.T) {
	err := linuxProviderError(&dbus.Error{
		Name: "org.freedesktop.Secret.Error.IsLocked",
		Body: []any{"synthetic-account-id"},
	})
	kind, ok := ProviderErrorKindOf(err)
	if !ok || kind != ErrorLocked {
		t.Fatalf("error = %v, want locked provider error", err)
	}
	if strings.Contains(err.Error(), "synthetic-account-id") {
		t.Fatalf("error contains dbus detail: %v", err)
	}
}

func TestLinuxSecretServiceNoPromptSentinel(t *testing.T) {
	if err := secretServicePromptResult(dbus.ObjectPath("/")); err != nil {
		t.Fatalf("successful no-prompt sentinel rejected: %v", err)
	}
	for _, prompt := range []dbus.ObjectPath{"", "/org/freedesktop/secrets/prompt/example", "invalid"} {
		err := secretServicePromptResult(prompt)
		kind, ok := ProviderErrorKindOf(err)
		if !ok || (kind != ErrorUnavailable && kind != ErrorCorruptEntry) {
			t.Fatal("a real or malformed prompt was accepted")
		}
	}
}

func TestLinuxSetupReplaceRefusesItemsInAnotherCollection(t *testing.T) {
	current := dbus.ObjectPath("/org/freedesktop/secrets/collection/example")
	inCurrent := dbus.ObjectPath("/org/freedesktop/secrets/collection/example/item1")
	elsewhere := dbus.ObjectPath("/org/freedesktop/secrets/collection/other/item1")
	lookalike := dbus.ObjectPath("/org/freedesktop/secrets/collection/example2/item1")

	if err := linuxSetupConflict(current, nil, false); err != nil {
		t.Fatalf("first setup refused: %v", err)
	}
	if err := linuxSetupConflict(current, []dbus.ObjectPath{inCurrent}, true); err != nil {
		t.Fatalf("replace within the default collection refused: %v", err)
	}
	kind, ok := ProviderErrorKindOf(linuxSetupConflict(current, []dbus.ObjectPath{inCurrent}, false))
	if !ok || kind != ErrorAlreadyConfigured {
		t.Fatal("setup without --replace did not report already-configured")
	}
	for _, items := range [][]dbus.ObjectPath{{elsewhere}, {lookalike}, {inCurrent, elsewhere}} {
		err := linuxSetupConflict(current, items, true)
		kind, ok := ProviderErrorKindOf(err)
		if !ok || kind != ErrorAlreadyConfigured {
			t.Fatalf("replace with an item outside the default collection = %v, want already-configured", err)
		}
		if !strings.Contains(err.Error(), "kinko unlock disable") {
			t.Fatalf("error = %v, want guidance to run unlock disable", err)
		}
		if strings.Contains(err.Error(), "/org/freedesktop") {
			t.Fatalf("error exposes a Secret Service path: %v", err)
		}
	}
}

func TestLinuxSecretServiceObjectPathsRejectEmptySentinels(t *testing.T) {
	for _, path := range []dbus.ObjectPath{"", "/", "invalid", "//", "/invalid-path"} {
		if validSecretObjectPath(path) {
			t.Fatal("invalid session, item, or collection path accepted")
		}
	}
	for _, path := range []dbus.ObjectPath{
		"/org/freedesktop/secrets/session/example",
		"/org/freedesktop/secrets/collection/example",
		"/org/freedesktop/secrets/collection/example/item",
	} {
		if !validSecretObjectPath(path) {
			t.Fatal("valid Secret Service object path rejected")
		}
	}
}
