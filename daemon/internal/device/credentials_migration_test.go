package device

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func seedLegacyFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("seed legacy file %s: %v", path, err)
	}
}

func TestMigrateLegacySuccessAndIdempotentRerun(t *testing.T) {
	backend := newFakeSecretBackend()
	store, legacyPath := newTestStore(t, backend)

	const secret = "legacy-secret-token-001"
	payload := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"deviceId":"dev-mig","refreshToken":"`+secret+`","serverUrl":"https://host","deviceName":"OLD-PC"}`)...)
	seedLegacyFile(t, legacyPath, payload)

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("first Load (migration): %v", err)
	}
	if loaded.DeviceID != "dev-mig" || loaded.RefreshToken != secret || loaded.DeviceName != "OLD-PC" {
		t.Fatalf("migrated credentials mismatch: %s", loaded.String())
	}
	if _, statErr := os.Stat(legacyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("legacy file must be deleted after verified migration, stat err=%v", statErr)
	}

	// 幂等重跑：旧文件已不存在，仍应直接从系统凭据库读取成功。
	second, err := store.Load()
	if err != nil {
		t.Fatalf("idempotent second Load: %v", err)
	}
	if second != loaded {
		t.Fatalf("idempotent Load mismatch: got=%s want=%s", second.String(), loaded.String())
	}
}

func TestUnavailableErrorDoesNotLeakBackendSecretText(t *testing.T) {
	backend := newFakeSecretBackend()
	backend.getErr = errors.New("dbus backend echoed secret-looking value: canary-refresh-token-123")
	store, _ := newTestStore(t, backend)

	_, err := store.Load()
	if !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("want unavailable error, got %v", err)
	}
	if strings.Contains(err.Error(), "canary-refresh-token-123") {
		t.Fatalf("backend error leaked secret-like content: %v", err)
	}
}

func TestMigrateLegacyKeyringUnavailableFailsClosedAndPreservesFile(t *testing.T) {
	backend := newFakeSecretBackend()
	backend.getErr = errors.New("org.freedesktop.DBus.Error.ServiceUnknown: org.freedesktop.secrets")
	store, legacyPath := newTestStore(t, backend)

	const secret = "legacy-do-not-use-when-locked"
	raw := []byte(`{"deviceId":"dev-mig-2","refreshToken":"` + secret + `","serverUrl":"https://host"}`)
	seedLegacyFile(t, legacyPath, raw)

	_, err := store.Load()
	if !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("want ErrCredentialStoreUnavailable when keyring unavailable, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error must never leak legacy refresh token: %v", err)
	}
	if !strings.Contains(err.Error(), legacyPath) {
		t.Fatalf("error should warn user that plaintext legacy file %s remains preserved: %v", legacyPath, err)
	}
	if _, statErr := os.Stat(legacyPath); statErr != nil {
		t.Fatalf("legacy file must be preserved when keyring unavailable: %v", statErr)
	}

	// 修复 keyring 可用性后重跑应自动完成迁移。
	backend.getErr = nil
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("retry Load after keyring becomes available: %v", err)
	}
	if loaded.DeviceID != "dev-mig-2" || loaded.RefreshToken != secret {
		t.Fatalf("unexpected migrated credentials: %s", loaded.String())
	}
	if _, statErr := os.Stat(legacyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("legacy file must be removed after retry migration, stat err=%v", statErr)
	}
}

func TestMigrateLegacyWriteOrVerifyFailurePreservesFile(t *testing.T) {
	const secret = "legacy-keep-on-write-fail"
	raw := []byte(`{"deviceId":"dev-mig-3","refreshToken":"` + secret + `","serverUrl":"https://host"}`)

	t.Run("set fails", func(t *testing.T) {
		backend := newFakeSecretBackend()
		backend.setErr = errors.New("secret service write denied")
		store, legacyPath := newTestStore(t, backend)
		seedLegacyFile(t, legacyPath, raw)

		_, err := store.Load()
		if !errors.Is(err, ErrCredentialStoreUnavailable) || strings.Contains(err.Error(), secret) {
			t.Fatalf("want unavailable error without leaking token, got %v", err)
		}
		if _, statErr := os.Stat(legacyPath); statErr != nil {
			t.Fatalf("legacy file must stay intact on write failure: %v", statErr)
		}
	})

	t.Run("read-back verification mismatch", func(t *testing.T) {
		backend := newFakeSecretBackend()
		backend.getHook = func(service, account, val string, exists bool) (string, error) {
			if !exists {
				return "", ErrSecretNotFound
			}
			return `{"deviceId":"dev-tampered","refreshToken":"wrong"}`, nil
		}
		store, legacyPath := newTestStore(t, backend)
		seedLegacyFile(t, legacyPath, raw)

		_, err := store.Load()
		if err == nil || !strings.Contains(err.Error(), "read-back mismatch") || strings.Contains(err.Error(), secret) {
			t.Fatalf("want read-back mismatch error without leaking token, got %v", err)
		}
		if _, statErr := os.Stat(legacyPath); statErr != nil {
			t.Fatalf("legacy file must remain intact on verification failure: %v", statErr)
		}
		if _, exists := backend.entries[backend.key(DefaultCredentialService, DefaultCredentialAccount)]; exists {
			t.Fatal("mismatched entry must be removed from keyring after verification failure")
		}
	})
}

func TestMigrateLegacyDeleteFailureExposesErrorAndCompletesOnRetry(t *testing.T) {
	backend := newFakeSecretBackend()
	store, legacyPath := newTestStore(t, backend)
	store.removeFile = func(string) error {
		return os.ErrPermission
	}

	const secret = "legacy-delete-fail-tok"
	seedLegacyFile(t, legacyPath, []byte(`{"deviceId":"dev-mig-4","refreshToken":"`+secret+`","serverUrl":"https://host"}`))

	_, err := store.Load()
	if err == nil || !strings.Contains(err.Error(), legacyPath) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("delete failure must be explicitly surfaced with path & permission err, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("delete error leaked token: %v", err)
	}
	if _, statErr := os.Stat(legacyPath); statErr != nil {
		t.Fatalf("legacy file still expected on disk when delete failed: %v", statErr)
	}

	// 修复删除能力后重跑 Load，应清理遗留明文文件并成功返回凭据。
	store.removeFile = nil
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("retry Load after fixing delete permissions: %v", err)
	}
	if loaded.DeviceID != "dev-mig-4" || loaded.RefreshToken != secret {
		t.Fatalf("unexpected credentials after cleanup: %s", loaded.String())
	}
	if _, statErr := os.Stat(legacyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("leftover legacy file must be removed on retry, stat err=%v", statErr)
	}
}

func TestClearPreservesKeyringEntryWhenLegacyPlaintextRemovalFails(t *testing.T) {
	backend := newFakeSecretBackend()
	store, legacyPath := newTestStore(t, backend)
	credentials := Credentials{DeviceID: "dev-clear-order", RefreshToken: "tok-clear-order"}
	if err := store.Save(credentials); err != nil {
		t.Fatal(err)
	}
	seedLegacyFile(t, legacyPath, []byte(`{"deviceId":"legacy","refreshToken":"legacy-token"}`))
	store.removeFile = func(string) error { return os.ErrPermission }

	if err := store.Clear(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Clear must report legacy plaintext removal failure, got %v", err)
	}
	if _, err := backend.Get(DefaultCredentialService, DefaultCredentialAccount); err != nil {
		t.Fatalf("keyring entry must remain so legacy plaintext cannot be re-imported: %v", err)
	}
	if _, err := os.Stat(legacyPath); err != nil {
		t.Fatalf("legacy file should remain after denied removal: %v", err)
	}
}

func TestCredentialStoreSaveCleansLegacyFileAndRejectsIncompleteLegacy(t *testing.T) {
	backend := newFakeSecretBackend()
	store, legacyPath := newTestStore(t, backend)

	seedLegacyFile(t, legacyPath, []byte(`{"deviceId":"incomplete"}`))
	if _, err := store.Load(); err == nil || errors.Is(err, ErrNoCredentials) {
		t.Fatalf("incomplete legacy file must fail loudly rather than return ErrNoCredentials, got %v", err)
	}

	// 重新 pair Save 成功后会清掉旧明文残留，且删除失败时同样暴露错误。
	fresh := Credentials{DeviceID: "dev-fresh", RefreshToken: "tok-fresh", ServerURL: "https://host"}
	if err := store.Save(fresh); err != nil {
		t.Fatalf("Save with leftover legacy file: %v", err)
	}
	if _, statErr := os.Stat(legacyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Save must delete obsolete legacy file, stat err=%v", statErr)
	}
}
