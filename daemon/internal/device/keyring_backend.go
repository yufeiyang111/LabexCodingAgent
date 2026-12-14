//go:build windows || linux

package device

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/zalando/go-keyring"
)

type osSecretBackend struct{}

// DefaultSecretBackend 返回当前平台的系统凭据库后端。
func DefaultSecretBackend() SecretBackend {
	return osSecretBackend{}
}

func (osSecretBackend) Get(service, account string) (string, error) {
	secret, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrSecretNotFound
	}
	return secret, err
}

func (osSecretBackend) Set(service, account, secret string) error {
	if len(secret) > maxCredentialBlobBytes {
		return fmt.Errorf("%w: got %d bytes", errCredentialTooBig, len(secret))
	}
	if err := keyring.Set(service, account, secret); errors.Is(err, keyring.ErrSetDataTooBig) {
		return errCredentialTooBig
	} else {
		return err
	}
}

func (osSecretBackend) Delete(service, account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrSecretNotFound
	}
	return err
}

func (backend osSecretBackend) Probe(service, account string) error {
	_, err := backend.Get(service, account)
	return credentialProbeResult(err)
}

func (osSecretBackend) Location(service, account string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("Windows Credential Manager (%s:%s)", service, account)
	}
	return fmt.Sprintf("Linux Secret Service (%s/%s)", service, account)
}
