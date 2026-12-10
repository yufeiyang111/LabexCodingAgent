package main

import "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/desktop"

func classifyUIHostNavigation(rawURI, uiOrigin string, allowInitialBlank bool) desktop.UINavigationAction {
	return desktop.ClassifyUINavigation(rawURI, uiOrigin, allowInitialBlank)
}

func classifyUIHostNewWindow(rawURI, uiOrigin string, userInitiated bool) desktop.UINewWindowAction {
	return desktop.ClassifyUINewWindow(rawURI, uiOrigin, userInitiated)
}
