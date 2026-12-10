//go:build !windows

package main

import (
	"fmt"
	"os"
	"runtime"
)

func runGUIMode(guiMode) error {
	return fmt.Errorf("labex-gui is only supported on Windows (current OS: %s)", runtime.GOOS)
}

func reportFatalStartupError(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
	}
}
