//go:build !linux

package linuxui

import (
	"context"
	"fmt"
	"runtime"
)

func startPlatformBrowser(context.Context) (BrowserSession, error) {
	return nil, &PreflightError{
		Code:    ErrCodeBrowserLaunchFailed,
		Message: fmt.Sprintf("Linux browser UI host is not supported on %s", runtime.GOOS),
	}
}
