//go:build windows

package unlock

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"

	"github.com/ishizakahiroshi/kinko/internal/vault"
)

const (
	windowsCredentialPrefix = "kinko/unlock/v1/"
	// windowsMarkerPrefix names the value-less registration marker. Reading a
	// Credential Manager entry returns its value, so the registration check
	// before Hello looks only at this marker, never at the password entry.
	windowsMarkerPrefix = "kinko/unlock-registered/v1/"
)

type windowsConsentVerifierAPI interface {
	supported(context.Context) error
	availability(context.Context) (Availability, error)
	verify(context.Context) error
}

type windowsCredentialStore interface {
	// marked reports whether the value-less registration marker exists.
	// It must not read the password entry.
	marked(Route) (bool, error)
	read(Route) ([]byte, error)
	write(Route, []byte) error
	delete(Route) error
	writeMarker(Route) error
	deleteMarker(Route) error
}

// WindowsProvider はWindows Hello等のOS user presence確認と、
// current userのCredential Managerを組み合わせるadapterである。
//
// Credential Manager単体はuser verificationを強制しないため、Unlockは
// 値を持たない登録の目印だけを先に確かめ、目印があればconsent verifierを呼び、
// 成功した場合だけmaster passwordの入ったcredentialを読む。目印が無ければ
// Helloを出さずにnot-configuredを返す（master passwordへfallbackする）。
// この分離をStatusのapplication-gatedとして明示する。
type WindowsProvider struct {
	verifier windowsConsentVerifierAPI
	store    windowsCredentialStore
}

// NewWindowsProvider はWindows native providerを作る。
func NewWindowsProvider() Provider {
	return &WindowsProvider{
		verifier: windowsConsentVerifier{buildNumber: windowsBuildNumber},
		store:    windowsCredentialManager{},
	}
}

func (p *WindowsProvider) Name() string { return "windows-hello-credential-manager" }

func (p *WindowsProvider) Level() SecurityLevel { return LevelUserVerified }

func (p *WindowsProvider) Setup(ctx context.Context, route Route, vaultID, password string, replace bool) error {
	if err := ctx.Err(); err != nil {
		return providerErrorForContext(err)
	}
	if vaultID == "" || password == "" || !validWindowsVaultID(vaultID) {
		return NewProviderError(ErrorCorruptEntry)
	}
	if err := p.verifier.supported(ctx); err != nil {
		return err
	}
	availability, err := p.verifier.availability(ctx)
	if err != nil {
		return err
	}
	if availability != AvailabilityAvailable {
		return AvailabilityToError(availability)
	}
	if err := ctx.Err(); err != nil {
		return providerErrorForContext(err)
	}
	if !replace {
		marked, err := p.store.marked(route)
		if err != nil {
			return err
		}
		if marked {
			return NewProviderError(ErrorAlreadyConfigured)
		}
		// A registration saved before the marker existed has the password
		// entry but no marker. Keep that entry and add only the marker when it
		// holds this vault and this password; anything else stays as it is and
		// needs --replace.
		existing, err := p.store.read(route)
		switch {
		case err == nil:
			matches := windowsPayloadMatches(existing, vaultID, password)
			zeroBytes(existing)
			if !matches {
				return NewProviderError(ErrorAlreadyConfigured)
			}
			if err := ctx.Err(); err != nil {
				return providerErrorForContext(err)
			}
			return p.store.writeMarker(route)
		case errors.As(err, new(windowsCredentialNotFound)):
		default:
			return err
		}
	}

	payload, err := json.Marshal(credentialPayload{
		VaultID:  vaultID,
		Password: password,
	})
	if err != nil {
		return NewProviderError(ErrorCorruptEntry)
	}
	if err := ctx.Err(); err != nil {
		return providerErrorForContext(err)
	}
	defer zeroBytes(payload)
	// Write the password entry first and the marker last. If the marker write
	// fails, unlock still treats the route as unregistered (master password,
	// no Hello), and running setup again adds the marker.
	if err := p.store.write(route, payload); err != nil {
		return err
	}
	return p.store.writeMarker(route)
}

// windowsPayloadMatches reports whether a stored password entry holds the
// given vault ID and password. A broken entry never matches.
func windowsPayloadMatches(raw []byte, vaultID, password string) bool {
	var stored credentialPayload
	if err := json.Unmarshal(raw, &stored); err != nil {
		return false
	}
	idMatches := subtle.ConstantTimeCompare([]byte(stored.VaultID), []byte(vaultID)) == 1
	passwordMatches := subtle.ConstantTimeCompare([]byte(stored.Password), []byte(password)) == 1
	return idMatches && passwordMatches && stored.Password != ""
}

func (p *WindowsProvider) Unlock(ctx context.Context, route Route) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, providerErrorForContext(err)
	}
	if err := p.verifier.supported(ctx); err != nil {
		return Credential{}, err
	}
	// Look only at the value-less marker before Hello. Without it the route
	// is unregistered: return not-configured so the caller asks for the
	// master password without showing a Hello prompt. The password entry is
	// read only after the verification below succeeds.
	marked, err := p.store.marked(route)
	if err != nil {
		return Credential{}, err
	}
	if !marked {
		return Credential{}, NewProviderError(ErrorNotConfigured)
	}
	if err := ctx.Err(); err != nil {
		return Credential{}, providerErrorForContext(err)
	}
	if err := p.verifier.verify(ctx); err != nil {
		return Credential{}, err
	}

	if err := ctx.Err(); err != nil {
		return Credential{}, providerErrorForContext(err)
	}
	payload, err := p.store.read(route)
	if err != nil {
		// Verification has already happened. Missing/transient/unknown store
		// failures must not trigger a second password prompt in this invocation.
		return Credential{}, NewProviderError(ErrorCredentialReadFailed)
	}
	defer zeroBytes(payload)

	var stored credentialPayload
	if err := json.Unmarshal(payload, &stored); err != nil {
		return Credential{}, NewProviderError(ErrorCorruptEntry)
	}
	if stored.Password == "" || !validWindowsVaultID(stored.VaultID) {
		return Credential{}, NewProviderError(ErrorCorruptEntry)
	}
	return Credential{Password: stored.Password, VaultID: stored.VaultID}, nil
}

func (p *WindowsProvider) Status(ctx context.Context, route Route) Status {
	status := Status{
		Provider:     p.Name(),
		Level:        p.Level(),
		Binding:      BindingApplicationGated,
		Availability: AvailabilityUnavailable,
		Available:    false,
		Configured:   false,
	}
	if err := ctx.Err(); err != nil {
		status.Availability = availabilityForProviderError(providerErrorForContext(err))
		return status
	}
	if err := p.verifier.supported(ctx); err != nil {
		status.Availability = availabilityForProviderError(err)
		return status
	}
	availability, err := p.verifier.availability(ctx)
	if err != nil {
		status.Availability = availabilityForProviderError(err)
	} else {
		status.Availability = availability
		status.Available = availability == AvailabilityAvailable
	}
	// Configured follows the marker, the same check Unlock makes, so status
	// says what unlock will do. The password entry is not read here.
	configured, err := p.store.marked(route)
	if err != nil {
		// A transient Credential Manager read failure must not be reported as
		// "available but not configured" — that reads as an invitation to run
		// unlock setup again over an item that may already exist.
		status.Available = false
		status.Availability = AvailabilityUnavailable
		return status
	}
	status.Configured = configured
	return status
}

func (p *WindowsProvider) Disable(ctx context.Context, route Route) error {
	if err := ctx.Err(); err != nil {
		return providerErrorForContext(err)
	}
	if err := p.verifier.supported(ctx); err != nil {
		return err
	}
	// Remove the marker first so unlock stops using the route even if the
	// password entry cannot be removed. If the marker cannot be removed, keep
	// the password entry too: a marker without it would show Hello and stop.
	markerErr := p.store.deleteMarker(route)
	if markerErr != nil && !isWindowsNotConfigured(markerErr) {
		return markerErr
	}
	entryErr := p.store.delete(route)
	if entryErr != nil && !isWindowsNotConfigured(entryErr) {
		return entryErr
	}
	if markerErr != nil && entryErr != nil {
		return NewProviderError(ErrorNotConfigured)
	}
	return nil
}

func isWindowsNotConfigured(err error) bool {
	kind, ok := ProviderErrorKindOf(err)
	return ok && kind == ErrorNotConfigured
}

func validWindowsVaultID(id string) bool { return vault.ValidID(id) }

func windowsTarget(route Route) string { return windowsCredentialPrefix + route.Key }

func windowsMarkerTarget(route Route) string { return windowsMarkerPrefix + route.Key }
