package device

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
)

const credentialLockHelperEnv = "LABEX_CREDENTIAL_LOCK_HELPER"

func TestCredentialStoreLockHelper(t *testing.T) {
	if os.Getenv(credentialLockHelperEnv) != "1" {
		return
	}
	if err := os.Chdir(os.Getenv("LABEX_CREDENTIAL_LOCK_CWD")); err != nil {
		t.Fatal(err)
	}
	store := &CredentialStore{
		Service:    DefaultCredentialService,
		Account:    os.Getenv("LABEX_CREDENTIAL_LOCK_ACCOUNT"),
		LegacyPath: os.Getenv("LABEX_CREDENTIAL_LOCK_LEGACY_PATH"),
	}
	lock, err := store.acquireLock()
	if errors.Is(err, dirlock.ErrDirectoryLocked) {
		fmt.Println("LOCK_BLOCKED")
		return
	}
	if err != nil {
		t.Fatalf("acquireLock: %v", err)
	}
	defer lock.Unlock()
	fmt.Println("LOCK_ACQUIRED")
}

func TestCredentialStoreLockIsStableAcrossWorkingDirectories(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	firstCWD := t.TempDir()
	secondCWD := t.TempDir()
	legacyPath, err := filepath.Abs(filepath.Join(stateDir, "device.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &CredentialStore{LegacyPath: legacyPath}
	lock, err := store.acquireLock()
	if err != nil {
		t.Fatalf("parent acquireLock: %v", err)
	}
	defer lock.Unlock()

	command := exec.Command(os.Args[0], "-test.run=^TestCredentialStoreLockHelper$")
	command.Env = append(os.Environ(),
		credentialLockHelperEnv+"=1",
		"LABEX_CREDENTIAL_LOCK_CWD="+secondCWD,
		"LABEX_CREDENTIAL_LOCK_ACCOUNT="+DefaultCredentialAccount,
		"LABEX_CREDENTIAL_LOCK_LEGACY_PATH="+legacyPath,
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("lock helper: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "LOCK_BLOCKED") {
		t.Fatalf("same OS keyring item was not locked across working directories; cwd1=%s cwd2=%s output:\n%s", firstCWD, secondCWD, output)
	}
}

func TestCredentialStoreLocksDistinctAccountsIndependently(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	legacyPath, err := filepath.Abs(filepath.Join(stateDir, "device.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &CredentialStore{Account: DefaultCredentialAccount, LegacyPath: legacyPath}
	lock, err := store.acquireLock()
	if err != nil {
		t.Fatalf("parent acquireLock: %v", err)
	}
	defer lock.Unlock()

	command := exec.Command(os.Args[0], "-test.run=^TestCredentialStoreLockHelper$")
	command.Env = append(os.Environ(),
		credentialLockHelperEnv+"=1",
		"LABEX_CREDENTIAL_LOCK_CWD="+t.TempDir(),
		"LABEX_CREDENTIAL_LOCK_ACCOUNT=other-account",
		"LABEX_CREDENTIAL_LOCK_LEGACY_PATH="+legacyPath,
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("lock helper: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "LOCK_ACQUIRED") {
		t.Fatalf("different keyring account should have an independent lock; output:\n%s", output)
	}
}
