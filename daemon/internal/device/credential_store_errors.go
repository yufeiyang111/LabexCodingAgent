package device

import (
	"fmt"
	"runtime"
)

func wrapUnavailableError(legacyPath string, legacyExists bool, cause error) error {
	var guidance string
	switch runtime.GOOS {
	case "linux":
		guidance = "Linux Secret Service is unavailable; ensure a user D-Bus session and an unlocked Secret Service collection are running"
	case "windows":
		guidance = "Windows Credential Manager is unavailable; check the current user's logon session and credential manager policy"
	default:
		guidance = fmt.Sprintf("system credential storage is unsupported on %s; macOS support is deferred", runtime.GOOS)
	}
	message := fmt.Sprintf("%s; plaintext fallback is disabled", guidance)
	if cause != nil {
		message += "; system credential backend operation failed"
	}
	if legacyExists {
		message += fmt.Sprintf("; legacy plaintext credentials remain at %s and were not read; restore keyring access to migrate them", legacyPath)
	}
	return fmt.Errorf("%w: %s", ErrCredentialStoreUnavailable, message)
}
