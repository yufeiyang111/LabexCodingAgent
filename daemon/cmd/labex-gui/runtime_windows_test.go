//go:build windows

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeRuntimePrompt struct {
	attempts    int
	cancelAfter int
}

func (f *fakeRuntimePrompt) RunInstallSession(ctx context.Context, runAttempt func(context.Context) error) error {
	for {
		f.attempts++
		err := runAttempt(ctx)
		if err == nil {
			return nil
		}
		if f.cancelAfter > 0 && f.attempts >= f.cancelAfter {
			return errRuntimeInstallCancelled
		}
		if f.attempts >= 3 {
			return err
		}
	}
}

func TestEnsureWebView2RuntimeSkipsPromptWhenInstalled(t *testing.T) {
	promptCalled := false
	err := ensureWebView2Runtime(context.Background(), runtimeDependencies{
		getInstalledVersion: func() (string, error) { return "158.0.4370.61", nil },
		bootstrapperPath:    func() (string, error) { promptCalled = true; return "", nil },
	}, &fakeRuntimePrompt{})
	if err != nil {
		t.Fatalf("unexpected error when Runtime installed: %v", err)
	}
	if promptCalled {
		t.Fatal("bootstrapper must not be touched when Runtime is already installed")
	}
}

func TestEnsureWebView2RuntimeRetriesOnFailureThenSucceeds(t *testing.T) {
	versions := []string{"", "", "", "158.0.4370.61"}
	runCalls := 0
	var gotArgs []string
	prompt := &fakeRuntimePrompt{}

	err := ensureWebView2Runtime(context.Background(), runtimeDependencies{
		getInstalledVersion: func() (string, error) {
			if len(versions) == 0 {
				return "158.0.4370.61", nil
			}
			v := versions[0]
			versions = versions[1:]
			return v, nil
		},
		bootstrapperPath: func() (string, error) {
			return `C:\Users\alice\AppData\Local\Programs\LabexAgent\MicrosoftEdgeWebview2Setup.exe`, nil
		},
		runBootstrapper: func(_ context.Context, exePath string) error {
			runCalls++
			gotArgs = append(gotArgs, exePath)
			if runCalls == 1 {
				return errors.New("network timeout")
			}
			return nil
		},
	}, prompt)
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if prompt.attempts != 2 || runCalls != 2 {
		t.Fatalf("attempts=%d runCalls=%d, want 2/2", prompt.attempts, runCalls)
	}
}

func TestEnsureWebView2RuntimeReportsMissingBootstrapperAndVerificationFailure(t *testing.T) {
	missingPrompt := &fakeRuntimePrompt{cancelAfter: 1}
	err := ensureWebView2Runtime(context.Background(), runtimeDependencies{
		getInstalledVersion: func() (string, error) { return "", nil },
		bootstrapperPath: func() (string, error) {
			return "", errors.New("未在安装目录找到 MicrosoftEdgeWebview2Setup.exe")
		},
	}, missingPrompt)
	if !errors.Is(err, errRuntimeInstallCancelled) {
		t.Fatalf("expected cancelled after failed missing-bootstrapper attempt, got %v", err)
	}

	// Bootstrapper 退出 0 但系统仍未检测到 Runtime，绝不能伪报成功。
	silentFailPrompt := &fakeRuntimePrompt{cancelAfter: 1}
	deps := runtimeDependencies{
		getInstalledVersion: func() (string, error) { return "", nil },
		bootstrapperPath:    func() (string, error) { return `C:\app\MicrosoftEdgeWebview2Setup.exe`, nil },
		runBootstrapper:     func(context.Context, string) error { return nil },
	}
	attemptErr := runRuntimeInstallAttempt(context.Background(), deps)
	if attemptErr == nil || !strings.Contains(attemptErr.Error(), "仍未检测到 WebView2 Runtime") {
		t.Fatalf("attemptErr = %v, want explicit verification failure", attemptErr)
	}
	if err := ensureWebView2Runtime(context.Background(), deps, silentFailPrompt); err == nil {
		t.Fatal("must not succeed when Runtime remains missing after bootstrapper exit")
	}
}
