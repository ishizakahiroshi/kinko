//go:build windows

package unlock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

type fakeWindowsVerifier struct {
	build             uint32
	availabilityValue Availability
	availabilityErr   error
	verifyErr         error
	availabilityCalls int
	verifyCalls       int
	// events, when set, receives "verify" so a test can check the order of
	// the Hello request against Credential Manager calls.
	events *[]string
}

func (v *fakeWindowsVerifier) supported(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return providerErrorForContext(err)
	}
	return windowsBuildGate(v.build, func() error { return nil })
}

func (v *fakeWindowsVerifier) availability(ctx context.Context) (Availability, error) {
	v.availabilityCalls++
	if err := ctx.Err(); err != nil {
		return AvailabilityTimeout, providerErrorForContext(err)
	}
	if v.availabilityErr != nil {
		return AvailabilityUnavailable, v.availabilityErr
	}
	return v.availabilityValue, nil
}

func (v *fakeWindowsVerifier) verify(ctx context.Context) error {
	v.verifyCalls++
	if v.events != nil {
		*v.events = append(*v.events, "verify")
	}
	if err := ctx.Err(); err != nil {
		return providerErrorForContext(err)
	}
	return v.verifyErr
}

type countingWindowsCredentialStore struct {
	// marker is the value-less registration marker. Only marked() reads it.
	marker            bool
	markedCalls       int
	readCalls         int
	writeCalls        int
	deleteCalls       int
	writeMarkerCalls  int
	deleteMarkerCalls int
}

func (s *countingWindowsCredentialStore) marked(Route) (bool, error) {
	s.markedCalls++
	return s.marker, nil
}

func (s *countingWindowsCredentialStore) read(Route) ([]byte, error) {
	s.readCalls++
	return nil, windowsCredentialNotFound{}
}

func (s *countingWindowsCredentialStore) write(Route, []byte) error {
	s.writeCalls++
	return nil
}

func (s *countingWindowsCredentialStore) delete(Route) error {
	s.deleteCalls++
	return nil
}

func (s *countingWindowsCredentialStore) writeMarker(Route) error {
	s.writeMarkerCalls++
	return nil
}

func (s *countingWindowsCredentialStore) deleteMarker(Route) error {
	s.deleteMarkerCalls++
	return nil
}

func requireWindowsProviderErrorKind(t *testing.T, err error, want ErrorKind) {
	t.Helper()
	kind, ok := ProviderErrorKindOf(err)
	if !ok || kind != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestWindowsBuildBoundary(t *testing.T) {
	if windowsBuildSupported(21999) {
		t.Fatal("build 21999 must be unsupported")
	}
	if !windowsBuildSupported(22000) {
		t.Fatal("build 22000 must continue to later availability judgment")
	}
}

func TestWindowsConsentAvailabilityRejectsOldBuildBeforeNativeCall(t *testing.T) {
	verifier := windowsConsentVerifier{
		buildNumber: func() (uint32, error) { return 21999, nil },
	}
	availability, err := verifier.availability(context.Background())
	if availability != AvailabilityUnsupported {
		t.Fatalf("availability = %q, want unsupported", availability)
	}
	requireWindowsProviderErrorKind(t, err, ErrorUnsupported)
}

func TestWindowsBuild21999DoesNotCallCredentialManager(t *testing.T) {
	verifier := &fakeWindowsVerifier{
		build:             21999,
		availabilityValue: AvailabilityAvailable,
	}
	store := &countingWindowsCredentialStore{}
	provider := &WindowsProvider{verifier: verifier, store: store}
	route := Route{Key: strings.Repeat("a", 32)}

	requireWindowsProviderErrorKind(t,
		provider.Setup(context.Background(), route, strings.Repeat("0", 32), "synthetic-password", false),
		ErrorUnsupported)
	_, err := provider.Unlock(context.Background(), route)
	requireWindowsProviderErrorKind(t, err, ErrorUnsupported)
	status := provider.Status(context.Background(), route)
	if status.Availability != AvailabilityUnsupported || status.Configured || status.Available {
		t.Fatalf("status = %+v, want unsupported and unconfigured", status)
	}
	requireWindowsProviderErrorKind(t, provider.Disable(context.Background(), route), ErrorUnsupported)

	if verifier.availabilityCalls != 0 || verifier.verifyCalls != 0 {
		t.Fatalf("Hello calls = availability:%d verify:%d, want zero", verifier.availabilityCalls, verifier.verifyCalls)
	}
	if store.markedCalls != 0 || store.readCalls != 0 || store.writeCalls != 0 || store.deleteCalls != 0 ||
		store.writeMarkerCalls != 0 || store.deleteMarkerCalls != 0 {
		t.Fatalf("Credential Manager calls = marked:%d read:%d write:%d delete:%d writeMarker:%d deleteMarker:%d, want zero",
			store.markedCalls, store.readCalls, store.writeCalls, store.deleteCalls, store.writeMarkerCalls, store.deleteMarkerCalls)
	}
}

func TestWindowsBuild22000ContinuesToAvailabilityJudgment(t *testing.T) {
	verifier := &fakeWindowsVerifier{
		build:           22000,
		availabilityErr: NewProviderError(ErrorNotConfigured),
	}
	store := &countingWindowsCredentialStore{}
	provider := &WindowsProvider{verifier: verifier, store: store}
	route := Route{Key: strings.Repeat("b", 32)}

	err := provider.Setup(context.Background(), route, strings.Repeat("1", 32), "synthetic-password", false)
	requireWindowsProviderErrorKind(t, err, ErrorNotConfigured)
	if verifier.availabilityCalls != 1 {
		t.Fatalf("availability calls = %d, want 1 after supported build gate", verifier.availabilityCalls)
	}
	if store.markedCalls != 0 || store.readCalls != 0 || store.writeCalls != 0 || store.writeMarkerCalls != 0 {
		t.Fatalf("Credential Manager calls = marked:%d read:%d write:%d writeMarker:%d, want zero before availability succeeds",
			store.markedCalls, store.readCalls, store.writeCalls, store.writeMarkerCalls)
	}
}

type failingWindowsCredentialStore struct {
	countingWindowsCredentialStore
	readErr error
}

func (s *failingWindowsCredentialStore) read(Route) ([]byte, error) {
	s.readCalls++
	return nil, s.readErr
}

func TestWindowsPostVerificationReadFailureNeverFallsBack(t *testing.T) {
	for _, readErr := range []error{
		NewProviderError(ErrorUnavailable),
		NewProviderError(ErrorNotConfigured),
		windowsCredentialNotFound{},
		errors.New("synthetic-private-detail"),
	} {
		verifier := &fakeWindowsVerifier{build: 22000}
		// The marker said registered, then the read after Hello failed.
		store := &failingWindowsCredentialStore{readErr: readErr}
		store.marker = true
		provider := &WindowsProvider{verifier: verifier, store: store}
		readerCalled := false
		result, err := OpenVault(context.Background(), filepath.Join(t.TempDir(), "vault.age"), OpenOptions{
			Provider:    provider,
			Interactive: true,
			ReadPassword: func(string) (string, error) {
				readerCalled = true
				return "synthetic-password", nil
			},
		})
		requireWindowsProviderErrorKind(t, err, ErrorCredentialReadFailed)
		if result != nil || readerCalled || verifier.verifyCalls != 1 || store.readCalls != 1 {
			t.Fatal("post-verification failure crossed the fallback boundary")
		}
		if strings.Contains(err.Error(), "synthetic-private-detail") {
			t.Fatal("native store detail reached diagnostics")
		}
	}
}

func TestWindowsCanceledVerificationNeverReadsCredential(t *testing.T) {
	verifier := &fakeWindowsVerifier{build: 22000, verifyErr: NewProviderError(ErrorCanceled)}
	store := &countingWindowsCredentialStore{marker: true}
	provider := &WindowsProvider{verifier: verifier, store: store}
	_, err := provider.Unlock(context.Background(), Route{Key: strings.Repeat("a", 32)})
	requireWindowsProviderErrorKind(t, err, ErrorCanceled)
	// The marker holds no value; the stored master password (read) must stay
	// untouched when Hello is canceled. The previous form of this check also
	// counted configured(), which read the password entry; that path is gone.
	if store.readCalls != 0 {
		t.Fatal("canceled verification read credential storage")
	}
	if verifier.verifyCalls != 1 {
		t.Fatalf("verify calls = %d, want 1 for a registered route", verifier.verifyCalls)
	}
}

// recordingWindowsCredentialStore is an in-memory store that records the
// order of calls. payload nil means no password entry.
type recordingWindowsCredentialStore struct {
	marker          bool
	payload         []byte
	markedErr       error
	writeMarkerErr  error
	deleteMarkerErr error
	deleteErr       error
	events          *[]string
}

func (s *recordingWindowsCredentialStore) log(event string) {
	if s.events != nil {
		*s.events = append(*s.events, event)
	}
}

func (s *recordingWindowsCredentialStore) marked(Route) (bool, error) {
	s.log("marked")
	if s.markedErr != nil {
		return false, s.markedErr
	}
	return s.marker, nil
}

func (s *recordingWindowsCredentialStore) read(Route) ([]byte, error) {
	s.log("read")
	if s.payload == nil {
		return nil, windowsCredentialNotFound{}
	}
	return append([]byte(nil), s.payload...), nil
}

func (s *recordingWindowsCredentialStore) write(_ Route, payload []byte) error {
	s.log("write")
	s.payload = append([]byte(nil), payload...)
	return nil
}

func (s *recordingWindowsCredentialStore) delete(Route) error {
	s.log("delete")
	if s.deleteErr != nil {
		return s.deleteErr
	}
	if s.payload == nil {
		return NewProviderError(ErrorNotConfigured)
	}
	s.payload = nil
	return nil
}

func (s *recordingWindowsCredentialStore) writeMarker(Route) error {
	s.log("writeMarker")
	if s.writeMarkerErr != nil {
		return s.writeMarkerErr
	}
	s.marker = true
	return nil
}

func (s *recordingWindowsCredentialStore) deleteMarker(Route) error {
	s.log("deleteMarker")
	if s.deleteMarkerErr != nil {
		return s.deleteMarkerErr
	}
	if !s.marker {
		return NewProviderError(ErrorNotConfigured)
	}
	s.marker = false
	return nil
}

func syntheticWindowsPayload(t *testing.T, vaultID, password string) []byte {
	t.Helper()
	payload, err := json.Marshal(credentialPayload{VaultID: vaultID, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func requireWindowsEvents(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestWindowsUnregisteredUnlockFallsBackBeforeHello(t *testing.T) {
	var events []string
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable, events: &events}
	store := &recordingWindowsCredentialStore{events: &events}
	provider := &WindowsProvider{verifier: verifier, store: store}

	readerCalled := false
	_, err := OpenVault(context.Background(), filepath.Join(t.TempDir(), "vault.age"), OpenOptions{
		Provider:    provider,
		Interactive: true,
		ReadPassword: func(string) (string, error) {
			readerCalled = true
			return "", errors.New("synthetic reader stop")
		},
	})
	if !readerCalled {
		t.Fatalf("error = %v, want the master password reader for an unregistered route", err)
	}
	// Only the value-less marker is looked at: no Hello request, no read of
	// the stored master password.
	requireWindowsEvents(t, events, "marked")

	events = nil
	_, err = provider.Unlock(context.Background(), Route{Key: strings.Repeat("c", 32)})
	requireWindowsProviderErrorKind(t, err, ErrorNotConfigured)
	requireWindowsEvents(t, events, "marked")
}

func TestWindowsMarkerCheckFailureStopsBeforeHello(t *testing.T) {
	var events []string
	verifier := &fakeWindowsVerifier{build: 22000, events: &events}
	store := &recordingWindowsCredentialStore{markedErr: NewProviderError(ErrorCorruptEntry), events: &events}
	provider := &WindowsProvider{verifier: verifier, store: store}
	_, err := provider.Unlock(context.Background(), Route{Key: strings.Repeat("d", 32)})
	requireWindowsProviderErrorKind(t, err, ErrorCorruptEntry)
	requireWindowsEvents(t, events, "marked")
}

func TestWindowsRegisteredUnlockReadsPasswordOnlyAfterHello(t *testing.T) {
	var events []string
	vaultID := strings.Repeat("e", 32)
	verifier := &fakeWindowsVerifier{build: 22000, events: &events}
	store := &recordingWindowsCredentialStore{
		marker:  true,
		payload: syntheticWindowsPayload(t, vaultID, "synthetic-password"),
		events:  &events,
	}
	provider := &WindowsProvider{verifier: verifier, store: store}
	credential, err := provider.Unlock(context.Background(), Route{Key: strings.Repeat("e", 32)})
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if credential.VaultID != vaultID || credential.Password != "synthetic-password" {
		t.Fatal("Unlock returned a different credential than the stored one")
	}
	requireWindowsEvents(t, events, "marked", "verify", "read")
}

func TestWindowsSetupWritesPasswordThenMarker(t *testing.T) {
	var events []string
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
	store := &recordingWindowsCredentialStore{events: &events}
	provider := &WindowsProvider{verifier: verifier, store: store}
	vaultID := strings.Repeat("1", 32)
	if err := provider.Setup(context.Background(), Route{Key: strings.Repeat("f", 32)}, vaultID, "synthetic-password", false); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	requireWindowsEvents(t, events, "marked", "read", "write", "writeMarker")
	if !store.marker || store.payload == nil {
		t.Fatal("Setup did not leave both the password entry and the marker")
	}
}

func TestWindowsSetupWithMarkerIsAlreadyConfiguredWithoutReadingPassword(t *testing.T) {
	var events []string
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
	store := &recordingWindowsCredentialStore{
		marker:  true,
		payload: syntheticWindowsPayload(t, strings.Repeat("1", 32), "synthetic-password"),
		events:  &events,
	}
	provider := &WindowsProvider{verifier: verifier, store: store}
	err := provider.Setup(context.Background(), Route{Key: strings.Repeat("f", 32)}, strings.Repeat("1", 32), "synthetic-password", false)
	requireWindowsProviderErrorKind(t, err, ErrorAlreadyConfigured)
	requireWindowsEvents(t, events, "marked")
}

func TestWindowsSetupMovesMatchingRegistrationWithoutMarker(t *testing.T) {
	var events []string
	vaultID := strings.Repeat("2", 32)
	original := syntheticWindowsPayload(t, vaultID, "synthetic-password")
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
	store := &recordingWindowsCredentialStore{payload: append([]byte(nil), original...), events: &events}
	provider := &WindowsProvider{verifier: verifier, store: store}
	if err := provider.Setup(context.Background(), Route{Key: strings.Repeat("f", 32)}, vaultID, "synthetic-password", false); err != nil {
		t.Fatalf("Setup over a registration without a marker: %v", err)
	}
	// The existing entry is kept as it is; only the marker is added.
	requireWindowsEvents(t, events, "marked", "read", "writeMarker")
	if !store.marker || string(store.payload) != string(original) {
		t.Fatal("moving an earlier registration changed the stored password entry or left no marker")
	}
}

func TestWindowsSetupKeepsDifferentRegistrationWithoutMarker(t *testing.T) {
	for name, payload := range map[string][]byte{
		"other vault":    []byte(`{"vault_id":"` + strings.Repeat("3", 32) + `","password":"synthetic-password"}`),
		"other password": []byte(`{"vault_id":"` + strings.Repeat("2", 32) + `","password":"synthetic-other"}`),
		"broken entry":   []byte(`not json`),
	} {
		t.Run(name, func(t *testing.T) {
			var events []string
			verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
			store := &recordingWindowsCredentialStore{payload: append([]byte(nil), payload...), events: &events}
			provider := &WindowsProvider{verifier: verifier, store: store}
			err := provider.Setup(context.Background(), Route{Key: strings.Repeat("f", 32)}, strings.Repeat("2", 32), "synthetic-password", false)
			requireWindowsProviderErrorKind(t, err, ErrorAlreadyConfigured)
			requireWindowsEvents(t, events, "marked", "read")
			if store.marker {
				t.Fatal("a marker was added over an entry for another vault or password")
			}
		})
	}
}

func TestWindowsSetupReplaceWritesPasswordThenMarkerWithoutReading(t *testing.T) {
	var events []string
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
	store := &recordingWindowsCredentialStore{
		marker:  true,
		payload: syntheticWindowsPayload(t, strings.Repeat("3", 32), "synthetic-old"),
		events:  &events,
	}
	provider := &WindowsProvider{verifier: verifier, store: store}
	if err := provider.Setup(context.Background(), Route{Key: strings.Repeat("f", 32)}, strings.Repeat("4", 32), "synthetic-password", true); err != nil {
		t.Fatalf("Setup --replace: %v", err)
	}
	requireWindowsEvents(t, events, "write", "writeMarker")
}

func TestWindowsSetupMarkerWriteFailureIsReported(t *testing.T) {
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
	store := &recordingWindowsCredentialStore{writeMarkerErr: NewProviderError(ErrorUnavailable)}
	provider := &WindowsProvider{verifier: verifier, store: store}
	err := provider.Setup(context.Background(), Route{Key: strings.Repeat("f", 32)}, strings.Repeat("5", 32), "synthetic-password", false)
	requireWindowsProviderErrorKind(t, err, ErrorUnavailable)
	// Without the marker the route stays unregistered for unlock, so the next
	// unlock asks for the master password instead of a Hello prompt.
	_, err = provider.Unlock(context.Background(), Route{Key: strings.Repeat("f", 32)})
	requireWindowsProviderErrorKind(t, err, ErrorNotConfigured)
	if verifier.verifyCalls != 0 {
		t.Fatal("a route without a marker reached the Hello request")
	}
}

func TestWindowsStatusReportsMarkerWithoutReadingPassword(t *testing.T) {
	for _, marker := range []bool{false, true} {
		var events []string
		verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
		store := &recordingWindowsCredentialStore{
			marker:  marker,
			payload: syntheticWindowsPayload(t, strings.Repeat("6", 32), "synthetic-password"),
			events:  &events,
		}
		provider := &WindowsProvider{verifier: verifier, store: store}
		status := provider.Status(context.Background(), Route{Key: strings.Repeat("f", 32)})
		if status.Configured != marker || !status.Available {
			t.Fatalf("status = %+v, want configured=%t", status, marker)
		}
		requireWindowsEvents(t, events, "marked")
	}
}

func TestWindowsStatusMarkerFailureIsNotReportedAsUnconfigured(t *testing.T) {
	verifier := &fakeWindowsVerifier{build: 22000, availabilityValue: AvailabilityAvailable}
	store := &recordingWindowsCredentialStore{markedErr: NewProviderError(ErrorUnavailable)}
	provider := &WindowsProvider{verifier: verifier, store: store}
	status := provider.Status(context.Background(), Route{Key: strings.Repeat("f", 32)})
	if status.Available || status.Availability != AvailabilityUnavailable {
		t.Fatalf("status = %+v, want unavailable when the marker cannot be read", status)
	}
}

func TestWindowsDisableRemovesMarkerThenPassword(t *testing.T) {
	var events []string
	verifier := &fakeWindowsVerifier{build: 22000}
	store := &recordingWindowsCredentialStore{
		marker:  true,
		payload: syntheticWindowsPayload(t, strings.Repeat("7", 32), "synthetic-password"),
		events:  &events,
	}
	provider := &WindowsProvider{verifier: verifier, store: store}
	if err := provider.Disable(context.Background(), Route{Key: strings.Repeat("f", 32)}); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	requireWindowsEvents(t, events, "deleteMarker", "delete")
	if store.marker || store.payload != nil {
		t.Fatal("Disable left the marker or the password entry")
	}
}

func TestWindowsDisableCleansUpHalfRegistrations(t *testing.T) {
	cases := map[string]*recordingWindowsCredentialStore{
		"password only": {payload: []byte(`{}`)},
		"marker only":   {marker: true},
	}
	for name, store := range cases {
		t.Run(name, func(t *testing.T) {
			provider := &WindowsProvider{verifier: &fakeWindowsVerifier{build: 22000}, store: store}
			if err := provider.Disable(context.Background(), Route{Key: strings.Repeat("f", 32)}); err != nil {
				t.Fatalf("Disable: %v", err)
			}
			if store.marker || store.payload != nil {
				t.Fatal("Disable left part of the registration")
			}
		})
	}
	provider := &WindowsProvider{verifier: &fakeWindowsVerifier{build: 22000}, store: &recordingWindowsCredentialStore{}}
	requireWindowsProviderErrorKind(t, provider.Disable(context.Background(), Route{Key: strings.Repeat("f", 32)}), ErrorNotConfigured)
}

func TestWindowsDisableKeepsPasswordWhenMarkerRemovalFails(t *testing.T) {
	var events []string
	store := &recordingWindowsCredentialStore{
		marker:          true,
		payload:         []byte(`{}`),
		deleteMarkerErr: NewProviderError(ErrorUnavailable),
		events:          &events,
	}
	provider := &WindowsProvider{verifier: &fakeWindowsVerifier{build: 22000}, store: store}
	requireWindowsProviderErrorKind(t, provider.Disable(context.Background(), Route{Key: strings.Repeat("f", 32)}), ErrorUnavailable)
	// Removing the password entry while the marker stays would make the next
	// unlock show Hello and then stop; leave both for a retry.
	requireWindowsEvents(t, events, "deleteMarker")
}

// TestWindowsMarkerRealReadOfUnknownRouteIsNotPresent calls CredReadW once on
// a random marker name that cannot exist. It writes and deletes nothing and
// shows no UI; it checks that the real not-found path maps to "not marked".
func TestWindowsMarkerRealReadOfUnknownRouteIsNotPresent(t *testing.T) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	marked, err := windowsCredentialManager{}.marked(Route{Key: "test-" + hex.EncodeToString(random)})
	if err != nil {
		kind, ok := ProviderErrorKindOf(err)
		if !ok {
			t.Fatalf("marked error = %v, want a classified provider error", err)
		}
		t.Logf("Credential Manager not usable on this host: %q", kind)
		return
	}
	if marked {
		t.Fatal("a random route was reported as registered")
	}
}
