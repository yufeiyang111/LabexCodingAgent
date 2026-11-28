//go:build !windows && !linux

package device

import (
	"fmt"
	"runtime"
)

type osSecretBackend struct{}

func (osSecretBackend) Get(string, string) (string, error) {
	return "", unsupportedCredentialStoreError()
}
func (osSecretBackend) Set(string, string, string) error { return unsupportedCredentialStoreError() }
func (osSecretBackend) Delete(string, string) error      { return unsupportedCredentialStoreError() }
func (osSecretBackend) Probe(string, string) error       { return unsupportedCredentialStoreError() }
func (osSecretBackend) Location(string, string) string   { return "unsupported OS credential store" }

func unsupportedCredentialStoreError() error {
	return fmt.Errorf("system credential store is not supported on %s; only Windows Credential Manager and Linux Secret Service are supported (macOS support is deferred)", runtime.GOOS)
}
