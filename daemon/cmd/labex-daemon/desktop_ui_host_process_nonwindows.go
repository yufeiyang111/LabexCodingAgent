//go:build !windows && !linux

package main

func newPlatformUIHostProcessFactory() uiHostProcessFactory {
	return nil
}

func uiHostBinaryAvailable() bool {
	return false
}
