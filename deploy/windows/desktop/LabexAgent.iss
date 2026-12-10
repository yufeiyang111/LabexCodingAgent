; Source-only per-user installer. Place the three x64 inputs beside this script.
;
; 用户可选：程序安装位置、数据存储位置、开机自启、桌面快捷方式。
;
; 数据存储位置存注册表（HKCU\Software\LabexAgent\StateDir）而不是文件：
; Inno Setup 6 的 Pascal 脚本没有 UTF-8 写文件 API，SaveStringToFile 用 ANSI
; 代码页写、Go 按 UTF-8 读，中文路径会变成乱码目录。注册表是 Unicode，
; 不受代码页影响（已实测中文路径往返完整）。
#ifndef AppVersion
  #define AppVersion "0.0.0-dev"
#endif

[Setup]
AppId={{A4D5F20C-6F33-4B76-9F14-563CE11D2A8B}}
AppName=LabexAgent
AppVersion={#AppVersion}
AppVerName=LabexAgent {#AppVersion}
UninstallDisplayName=LabexAgent
DefaultDirName={localappdata}\Programs\LabexAgent
DefaultGroupName=LabexAgent
DisableDirPage=no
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
UsePreviousAppDir=yes
; 安装程序自身的图标。图标文件由 scripts/build-desktop-icon.py 生成。
SetupIconFile=icon\labex.ico
UninstallDisplayIcon={app}\labex-gui.exe

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加选项："; Flags: checkedonce
Name: "autostart"; Description: "开机时自动启动后台同步（登录后无窗口运行）"; GroupDescription: "附加选项："; Flags: unchecked

[Dirs]
; 应用文件只在 {app} 下。用户数据目录由用户选择，卸载不碰。
Name: "{app}"

[Files]
Source: "labex-daemon.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "labex-gui.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "MicrosoftEdgeWebview2Setup.exe"; DestDir: "{app}"; Flags: ignoreversion
; 快捷方式与卸载项直接指向这个文件：labex-gui.exe 本身没有内嵌 PE 图标资源
; （窗口图标是运行时用 WM_SETICON 设的，只影响运行中的窗口），
; 所以桌面快捷方式和未运行时的任务栏固定项必须从独立 .ico 取图标。
Source: "icon\labex.ico"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
; Setup appends ".lnk" itself; naming these "LabexAgent.lnk" produces "LabexAgent.lnk.lnk".
Name: "{userdesktop}\LabexAgent"; Filename: "{app}\labex-gui.exe"; WorkingDir: "{app}"; \
    IconFilename: "{app}\labex.ico"; Tasks: desktopicon
Name: "{userprograms}\LabexAgent\LabexAgent"; Filename: "{app}\labex-gui.exe"; WorkingDir: "{app}"; \
    IconFilename: "{app}\labex.ico"
; 给用户一个正常的卸载入口，不必去双击 unins000.exe。
Name: "{userprograms}\LabexAgent\卸载 LabexAgent"; Filename: "{uninstallexe}"; \
    IconFilename: "{app}\labex.ico"

[Registry]
; 开机自启用 HKCU Run，值为 labex-daemon desktop-service 而不是 GUI：
; 登录后只起后台同步，用户点快捷方式时才开窗口。
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; \
    ValueName: "LabexAgent"; Flags: uninsdeletevalue; Tasks: autostart; \
    ValueData: """{app}\labex-daemon.exe"" desktop-service"
; 数据存储位置。用注册表而不是文件，因为 Inno 的 Pascal 脚本无法写 UTF-8 文件。
; 故意不带 uninsdeletevalue：这是用户偏好，卸载后保留，重装时沿用上次的选择。
; 本节在安装阶段执行（早于 ssPostInstall），值由 PrepareToInstall 提前定好。
Root: HKCU; Subkey: "Software\LabexAgent"; ValueType: string; ValueName: "StateDir"; \
    ValueData: "{code:GetStateDir}"

[Run]
Filename: "{app}\labex-gui.exe"; Description: "启动 LabexAgent"; Flags: nowait postinstall skipifsilent

[Code]
var
  DataDirPage: TInputDirWizardPage;
  StateDirValue: String;

{ 默认数据目录与 daemon 的 DefaultStateDir 保持一致。 }
function DefaultDataDir(Param: string): string;
begin
  Result := ExpandConstant('{localappdata}\LabexAgent');
end;

{ 供 [Registry] 的 code 常量取值。 }
function GetStateDir(Param: string): string;
begin
  Result := StateDirValue;
end;

{ 解析最终数据目录：命令行 /DATADIR=... 优先（静默安装用），
  否则用向导页的选择，再否则用默认值。 }
function ResolveDataDir: string;
var
  FromParam: string;
begin
  FromParam := Trim(ExpandConstant('{param:DATADIR|}'));
  if FromParam <> '' then
    Result := FromParam
  else if Assigned(DataDirPage) and (Trim(DataDirPage.Values[0]) <> '') then
    Result := Trim(DataDirPage.Values[0])
  else
    Result := DefaultDataDir('');
end;

procedure InitializeWizard;
var
  Existing: String;
begin
  DataDirPage := CreateInputDirPage(wpSelectDir,
    '选择数据存储位置', 'config、journal、同步日志与浏览器缓存放在哪里？',
    'LabexAgent 会把配置、同步记录与界面缓存保存在下面的目录。' + #13#10 +
    '设备配对凭据存在 Windows 凭据管理器里，不受这个位置影响。',
    False, '');
  DataDirPage.Add('');

  { 重装时沿用上次选择的位置。 }
  Existing := '';
  if RegQueryStringValue(HKCU, 'Software\LabexAgent', 'StateDir', Existing) and (Existing <> '') then
    DataDirPage.Values[0] := Existing
  else
    DataDirPage.Values[0] := DefaultDataDir('');
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if CurPageID = DataDirPage.ID then
  begin
    if Trim(DataDirPage.Values[0]) = '' then
    begin
      MsgBox('请选择数据存储位置。', mbError, MB_OK);
      Result := False;
    end;
  end;
end;

{ 安装开始前定下 StateDirValue：此时向导已结束，页面值与命令行参数都可用。
  注册表段随后执行时通过 GetStateDir 取到这个值。 }
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StateDirValue := ResolveDataDir;
  Result := '';
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    if StateDirValue = '' then
      StateDirValue := ResolveDataDir;
    ForceDirectories(StateDirValue);
  end;
end;
