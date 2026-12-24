; Script de Inno Setup para instalar VAIZ, registrar las miniaturas .vaiz
; directamente en el Explorador de Windows y asociar la extensión con vaiz-player.exe.

[Setup]
AppName=VAIZ Video Tools
AppVersion=1.0
DefaultDirName={autopf}\VAIZ
DefaultGroupName=VAIZ
OutputDir=..\bin
OutputBaseFilename=VAIZ_Setup
Compression=lzma
SolidCompression=yes
PrivilegesRequired=admin
ChangesAssociations=yes
ChangesEnvironment=yes
ArchitecturesInstallIn64BitMode=x64compatible

[Files]
Source: "..\bin\vaiz.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\bin\vaiz-encode.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\bin\vaiz-player.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\bin\vaiz-stream.exe"; DestDir: "{app}"; Flags: ignoreversion
; regserver registra automáticamente la DLL COM (DllRegisterServer) sin preguntar
Source: "..\bin\vaiz_thumbnail.dll"; DestDir: "{app}"; Flags: ignoreversion regserver restartreplace uninsrestartdelete

[Registry]
; Asociar archivos .vaiz con VAIZ TV Player
Root: HKCR; Subkey: ".vaiz"; ValueType: string; ValueName: ""; ValueData: "VAIZ.VideoFile"; Flags: uninsdeletevalue
Root: HKCR; Subkey: "VAIZ.VideoFile"; ValueType: string; ValueName: ""; ValueData: "Video Analógico VAIZ"; Flags: uninsdeletekey
Root: HKCR; Subkey: "VAIZ.VideoFile\DefaultIcon"; ValueType: string; ValueName: ""; ValueData: "{app}\vaiz-player.exe,0"
Root: HKCR; Subkey: "VAIZ.VideoFile\shell\open\command"; ValueType: string; ValueName: ""; ValueData: """{app}\vaiz-player.exe"" -in ""%1"""

; Registrar directamente el proveedor de miniaturas (IThumbnailProvider) para .vaiz
Root: HKCR; Subkey: ".vaiz\ShellEx\{{E357FCCD-A995-4576-B01F-234630154E96}}"; ValueType: string; ValueName: ""; ValueData: "{{8F3E1B2A-7C4D-4E91-9A55-2B6D4E8C1A01}}"; Flags: uninsdeletekey

; Agregar carpeta de instalación al PATH del sistema
Root: HKLM; Subkey: "SYSTEM\CurrentControlSet\Control\Session Manager\Environment"; ValueType: expandsz; ValueName: "Path"; ValueData: "{olddata};{app}"; Check: NeedsAddPath(ExpandConstant('{app}'))

[Icons]
Name: "{group}\VAIZ TV Player"; Filename: "{app}\vaiz-player.exe"
Name: "{group}\Desinstalar VAIZ"; Filename: "{uninstallexe}"

[Code]
function NeedsAddPath(Param: string): boolean;
var
  OrigPath: string;
begin
  if not RegQueryStringValue(HKEY_LOCAL_MACHINE,
    'SYSTEM\CurrentControlSet\Control\Session Manager\Environment',
    'Path', OrigPath)
  then begin
    Result := True;
    exit;
  end;
  Result := Pos(';' + Uppercase(Param) + ';', ';' + Uppercase(OrigPath) + ';') = 0;
end;

procedure SHChangeNotify(wEventId: Longint; uFlags: Cardinal; dwItem1, dwItem2: Longint);
external 'SHChangeNotify@shell32.dll stdcall';

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    // Avisar al Explorador de Windows que recargue asociaciones y miniaturas .vaiz
    SHChangeNotify($08000000, 0, 0, 0);
  end;
end;
