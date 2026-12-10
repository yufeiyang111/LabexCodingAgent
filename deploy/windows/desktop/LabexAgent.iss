; Source-only per-user installer. Place the three x64 inputs beside this script.
#ifndef AppVersion
  #define AppVersion "0.0.0-dev"
#endif

[Setup]
AppId={{A4D5F20C-6F33-4B76-9F14-563CE11D2A8B}}
AppName=LabexAgent
AppVersion={#AppVersion}
UninstallDisplayName=LabexAgent
UninstallDisplayIcon={app}\labex-gui.exe
DefaultDirName={localappdata}\Programs\LabexAgent
DefaultGroupName=LabexAgent
DisableDirPage=yes
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
CloseApplications=yes
OutputDir=output
OutputBaseFilename=LabexAgent-Setup-x64
Compression=lzma2
SolidCompression=yes
WizardStyle=modern

[Dirs]
; App binaries live exclusively under {app}. User state (%LOCALAPPDATA%\LabexAgent) and workspaces stay untouched.
Name: "{app}"

[Files]
Source: "labex-daemon.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "labex-gui.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "MicrosoftEdgeWebview2Setup.exe"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userdesktop}\LabexAgent.lnk"; Filename: "{app}\labex-gui.exe"; WorkingDir: "{app}"
Name: "{userprograms}\LabexAgent\LabexAgent.lnk"; Filename: "{app}\labex-gui.exe"; WorkingDir: "{app}"
