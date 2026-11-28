//go:build windows || linux

package device

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
)

func TestSystemCredentialBackendRoundTrip(t *testing.T) {
	if os.Getenv("LABEX_AGENT_TEST_SYSTEM_CREDENTIAL_STORE") != "1" {
		t.Skip("set LABEX_AGENT_TEST_SYSTEM_CREDENTIAL_STORE=1 to exercise the current OS credential store")
	}
	backend := osSecretBackend{}
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	account := "nfr-sec04-test-" + hex.EncodeToString(nonce)
	const secret = "temporary NFR-SEC-04 integration credential"
	if err := backend.Set(DefaultCredentialService, account, secret); err != nil {
		t.Fatalf("system credential store Set: %v", err)
	}
	t.Cleanup(func() { _ = backend.Delete(DefaultCredentialService, account) })
	got, err := backend.Get(DefaultCredentialService, account)
	if err != nil || got != secret {
		t.Fatalf("system credential store Get = %q, %v; want %q", got, err, secret)
	}
	if err := backend.Delete(DefaultCredentialService, account); err != nil {
		t.Fatalf("system credential store Delete: %v", err)
	}
	if _, err := backend.Get(DefaultCredentialService, account); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("deleted credential returned %v, want ErrSecretNotFound", err)
	}
}
