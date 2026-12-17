; J-Box Windows installer — Inno Setup 6
;
; Command-line overrides (all optional):
;   iscc /DMyAppVersion=0.3.0 /DSourceDir=..\..\dist\jbox-windows-0.3.0-amd64 ^
;        /DOutputDir=..\..\dist jbox-setup.iss
;
; {#SourceDir} must point at the portable staging directory produced by the
; build workflow (jbox-desktop.exe, jbox-daemon.exe, bin\sing-box.exe,
; bin\mihomo.exe, bin\rulesets\*); everything under it is installed recursively.

#ifndef MyAppVersion
  #define MyAppVersion "0.3.0"
#endif
#ifndef SourceDir
  #define SourceDir "..\..\dist\stage"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist"
#endif

[Setup]
AppId={{9E1A2C64-3F5D-4B8E-9C7A-2D6F0B4E1A53}
AppName=J-Box
AppVersion={#MyAppVersion}
AppPublisher=J-Box Project
AppPublisherURL=https://github.com/jbox-project
DefaultDirName={autopf}\J-Box
DefaultGroupName=J-Box
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
; Icon source: the same embedded tray icon used by jbox-desktop.exe.
SetupIconFile=..\cmd\jbox-desktop\jbox.ico
UninstallDisplayIcon={app}\jbox.ico
OutputDir={#OutputDir}
OutputBaseFilename=jbox-windows-{#MyAppVersion}-x64-setup
Compression=lzma2
SolidCompression=yes
DisableProgramGroupPage=yes
PrivilegesRequired=admin
CloseApplications=yes
WizardStyle=modern

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务："; Flags: unchecked
Name: "autostart"; Description: "开机自动启动 J-Box"; GroupDescription: "附加任务："; Flags: unchecked

[Files]
Source: "{#SourceDir}\*"; DestDir: "{app}"; Flags: recursesubdirs createallsubdirs ignoreversion
Source: "..\cmd\jbox-desktop\jbox.ico"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\J-Box"; Filename: "{app}\jbox-desktop.exe"; WorkingDir: "{app}"; IconFilename: "{app}\jbox.ico"
Name: "{group}\卸载 J-Box"; Filename: "{uninstallexe}"
Name: "{autodesktop}\J-Box"; Filename: "{app}\jbox-desktop.exe"; WorkingDir: "{app}"; IconFilename: "{app}\jbox.ico"; Tasks: desktopicon
Name: "{userstartup}\J-Box"; Filename: "{app}\jbox-desktop.exe"; WorkingDir: "{app}"; IconFilename: "{app}\jbox.ico"; Tasks: autostart

[Run]
Filename: "{app}\jbox-desktop.exe"; Description: "立即运行 J-Box"; Flags: nowait postinstall

[UninstallRun]
; Kill any running J-Box processes first so files are not locked during removal.
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM jbox-desktop.exe /IM sing-box.exe /IM mihomo.exe"; Flags: runhidden; RunOnceId: "KillJBoxProcesses"
