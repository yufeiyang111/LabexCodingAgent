# Windows desktop installer source

`LabexAgent.iss` defines an x64 per-user Inno Setup installer (`PrivilegesRequired=lowest`). It installs into `%LOCALAPPDATA%\Programs\LabexAgent` and creates per-user desktop and Start menu shortcuts. Uninstall removes only the installed application binaries (`labex-daemon.exe`, `labex-gui.exe`, `MicrosoftEdgeWebview2Setup.exe`), install folder (if empty), and shortcuts; it never targets `%LOCALAPPDATA%\LabexAgent` or workspace directories, so user config, credentials, journal, `ui-profile`, and workspaces are preserved.

The installer does not bundle a fixed WebView2 Runtime. It packages Microsoft's Evergreen WebView2 Bootstrapper (`MicrosoftEdgeWebview2Setup.exe`) for `labex-gui.exe` to invoke (`/silent /install`) with visible progress, error reporting, and retry UI if WebView2 Runtime is missing. Obtain the bootstrapper from Microsoft's [official Evergreen Bootstrapper download](https://go.microsoft.com/fwlink/p/?LinkId=2124703).

## Build inputs

Place these Windows x64 binaries beside `LabexAgent.iss`:

- `labex-daemon.exe` — Windows daemon binary.
- `labex-gui.exe` — Windows GUI launcher and WebView2 host binary (`-H=windowsgui`, no console window).
- `MicrosoftEdgeWebview2Setup.exe` — Microsoft's Evergreen Bootstrapper from the official link above (not a fixed Runtime).

Build the Go binaries from the repository root (`daemon/`):

```powershell
Push-Location .\daemon
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
go build -trimpath -ldflags "-s -w" -o ..\deploy\windows\desktop\labex-daemon.exe .\cmd\labex-daemon
go build -trimpath -ldflags "-H=windowsgui -s -w" -o ..\deploy\windows\desktop\labex-gui.exe .\cmd\labex-gui
Pop-Location
```

Windows `arm64` binaries can be built cleanly with `$env:GOARCH = 'arm64'` (`go-webview2` embeds x86/x64/arm64 `WebView2Loader.dll`); `LabexAgent.iss` targets x64 per-user installs.

With Inno Setup 6 installed, compile from this directory:

```powershell
& "C:\Program Files (x86)\Inno Setup 6\ISCC.exe" /DAppVersion=0.0.0-dev .\LabexAgent.iss
```

The output is `output\LabexAgent-Setup-x64.exe`.

The three build inputs (`labex-daemon.exe`, `labex-gui.exe`, `MicrosoftEdgeWebview2Setup.exe`) and `output/` are gitignored; only `LabexAgent.iss` and this README are tracked.

## Verification status (2026-12-09)

Executed on this machine:

- Both Go binaries cross-build for Windows amd64 and arm64 with `CGO_ENABLED=0`.
- `labex-gui --host` opens a real WebView2 window, renders the local status page, survives `activate`, focuses the same HWND on repeated `OpenWindow`, and exits on `shutdown`; closing the window leaves `labex-daemon.exe` running.
- `daemon/cmd/labex-gui` has an opt-in real-GUI smoke test (`LABEX_GUI_HOST_SMOKE=1`) covering that flow.

Not executed locally: `ISCC.exe` is not installed, so `LabexAgent-Setup-x64.exe` has never been compiled or run; per-user install/uninstall (including that uninstall preserves `%LOCALAPPDATA%\LabexAgent` and workspaces) and the Runtime-missing Evergreen install flow have not been exercised on a clean VM or a second Windows user.
