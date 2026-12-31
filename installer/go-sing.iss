; go-sing's installer, for Inno Setup 6.7.
;
; installer/stage.py fills a folder with sing-box.exe, the licences and NOTICE.txt; go-sing.exe goes into the same
; folder. Then:
;
;   ISCC /DAppVersion=1.3.0 /DStage=C:\path\to\that\folder installer\go-sing.iss
;
; /DOutput=<folder> says where the installer goes (default: the stage), and /DFast leaves the files unpacked, which
; the tests do to save time.

; An earlier Inno Setup hands its guard against folders that lead elsewhere, which is meant for Setup alone, on to
; the go-sing that it starts when it is done. installer/inno-setup.env names the one that makes the releases.
#if Ver < EncodeVer(6, 7, 4)
  #error go-sing's installer is for Inno Setup 6.7.4 or later
#endif

#ifndef AppVersion
  #error Give the version of go-sing: /DAppVersion=1.3.0
#endif
#ifndef Stage
  #error Give the folder that installer/stage.py filled: /DStage=...
#endif
#ifndef Output
  #define Output Stage
#endif

[Setup]
; The same for every version of go-sing, so that a newer installer replaces the go-sing that an older one put in place.
AppId={{7F5C555D-2132-417E-ACF0-FCD24FAD1E64}
AppName=go-sing
AppVersion={#AppVersion}
AppVerName=go-sing {#AppVersion}
AppPublisher=pekashy
AppPublisherURL=https://github.com/pekashy/go-sing
AppSupportURL=https://github.com/pekashy/go-sing/issues
VersionInfoVersion={#AppVersion}
UninstallDisplayName=go-sing
UninstallDisplayIcon={app}\go-sing.exe

; Only an administrator can change what is in Program Files, and so what go-sing runs with administrator rights.
; The folder is not the user's to choose: go-sing tells its place by the file installed.txt in it, and the installer
; finds the go-sing that it replaces there.
PrivilegesRequired=admin
DefaultDirName={autopf}\go-sing
DisableDirPage=yes
UsePreviousAppDir=no
DisableProgramGroupPage=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0

; go-sing stops itself, see PrepareToInstall: Windows cannot ask a window in the notification area to close, and
; sing-box has to shut down in order.
CloseApplications=no
RestartApplications=no

InfoBeforeFile={#Stage}\NOTICE.txt
WizardStyle=modern
OutputDir={#Output}
OutputBaseFilename=go-sing-{#AppVersion}-setup
#ifdef Fast
Compression=none
#else
Compression=lzma2/max
SolidCompression=yes
#endif

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Files]
; go-sing.exe comes first: Setup unpacks it before all others to let it stop the go-sing that runs.
Source: "{#Stage}\go-sing.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Stage}\sing-box.exe"; DestDir: "{app}"; Flags: ignoreversion
; The file that tells go-sing that it was installed.
Source: "installed.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Stage}\NOTICE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Stage}\LICENSE.txt"; DestDir: "{app}\licenses"; DestName: "go-sing-LICENSE.txt"; Flags: ignoreversion
Source: "{#Stage}\sing-box-LICENSE.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "licenses\GPL-3.0.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\go-sing"; Filename: "{app}\go-sing.exe"; WorkingDir: "{app}"
Name: "{autodesktop}\go-sing"; Filename: "{app}\go-sing.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
; Started as the user who started Setup, without the administrator rights that Setup has.
Filename: "{app}\go-sing.exe"; Description: "{cm:LaunchProgram,go-sing}"; Flags: nowait postinstall skipifsilent runasoriginaluser

[Code]
const
  // Two of the exit codes of "go-sing.exe setup ...", see internal/setup/setup.go.
  SetupNoFolder = 4;
  SetupStillRunning = 5;

var
  // What go-sing.exe said last about what kept it from doing its part, a line for each thing.
  Said: String;
  // True once the uninstaller found no go-sing.exe to run.
  WithoutGoSing: Boolean;

procedure Hear(const S: String; const Error, FirstLine: Boolean);
begin
  Log('go-sing.exe: ' + S);
  if Error or (Trim(S) = '') then
    exit;
  if Said <> '' then
    Said := Said + #13#10;
  Said := Said + Trim(S);
end;

// RunGoSing runs "go-sing.exe setup ..." and keeps what it says, for the user and for the log. It returns False, with
// Windows' error as the code, if the program could not be started.
function RunGoSing(const Filename, Command: String; var ResultCode: Integer): Boolean;
begin
  Said := '';
  try
    Result := ExecAndLogOutput(Filename, 'setup ' + Command, '', SW_HIDE, ewWaitUntilTerminated, ResultCode, @Hear);
  except
    // The program was not started. Without its words, it still tells by its exit code.
    Log('What go-sing.exe says cannot be read: ' + GetExceptionMessage);
    Result := Exec(Filename, 'setup ' + Command, '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  end;
end;

// Why is what go-sing.exe said, below a message that says what to do about it.
function Why: String;
begin
  Result := '';
  if Said <> '' then
    Result := #13#10#13#10 + Said;
end;

// Before any file is copied, the go-sing in this installer stops every go-sing that runs, and notes for its window
// which of them no installer had put in place. It runs from Setup's own temporary folder, which only administrators
// can write to.
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  ResultCode: Integer;
begin
  Result := '';
  // /DIR= on Setup's command line names another folder, which users without administrator rights may be able to
  // write to: there they could replace what go-sing runs with those rights.
  if CompareText(RemoveBackslashUnlessRoot(ExpandConstant('{app}')), ExpandConstant('{autopf}\go-sing')) <> 0 then
  begin
    Result := 'go-sing is installed into ' + ExpandConstant('{autopf}\go-sing') + ' and into no other folder: only an administrator can change what is there. Run this installer without /DIR.';
    Log(Result);
    exit;
  end;
  try
    ExtractTemporaryFile('go-sing.exe');
  except
    Result := 'Setup could not unpack go-sing.exe: ' + GetExceptionMessage;
    exit;
  end;
  if not RunGoSing(ExpandConstant('{tmp}\go-sing.exe'), 'prepare', ResultCode) then
    Result := 'Setup could not start go-sing.exe to stop the go-sing that is running: ' + SysErrorMessage(ResultCode)
  else if ResultCode = SetupStillRunning then
    Result := 'go-sing is still running and could not be stopped. Quit go-sing from its icon in the notification area, or restart Windows, and run this installer again.' + Why
  else if ResultCode = SetupNoFolder then
    Result := 'Setup could not make the folder ' + ExpandConstant('{commonappdata}\go-sing') + ' its own. Remove that folder, or close the program that has a file of it open, and run this installer again.' + Why
  else if ResultCode <> 0 then
    Result := 'go-sing.exe could not prepare the installation (code ' + IntToStr(ResultCode) + ').' + Why;
  if Result <> '' then
    Log(Result);
end;

// Before any file is removed, go-sing stops itself, and removes what it made while it ran: its folder in
// ProgramData, and the settings of the user who uninstalls.
procedure StopAndCleanUp;
var
  ResultCode: Integer;
begin
  if not RunGoSing(ExpandConstant('{app}\go-sing.exe'), 'uninstall', ResultCode) then
  begin
    // Without go-sing.exe there is no go-sing to stop.
    Log('go-sing.exe could not be started: ' + SysErrorMessage(ResultCode));
    WithoutGoSing := True;
    exit;
  end;
  Log('go-sing.exe setup uninstall ended with ' + IntToStr(ResultCode));
  if ResultCode = SetupStillRunning then
  begin
    SuppressibleMsgBox('go-sing is still running and could not be stopped. Quit go-sing from its icon in the notification area, or restart Windows, and uninstall it again.' + Why, mbError, MB_OK, IDOK);
    Abort;
  end;
end;

// Only go-sing.exe removes go-sing's folder in ProgramData, which it does only if nobody but an administrator can
// have put anything there. A virus scanner may have taken go-sing.exe away; then the user is told what stays.
procedure TellWhatStays;
var
  Stays: String;
begin
  Stays := '';
  if DirExists(ExpandConstant('{commonappdata}\go-sing')) then
    Stays := Stays + #13#10 + ExpandConstant('{commonappdata}\go-sing') + ', with sing-box''s logs';
  if DirExists(ExpandConstant('{localappdata}\go-sing')) then
    Stays := Stays + #13#10 + ExpandConstant('{localappdata}\go-sing') + ', with your subscription';
  if Stays <> '' then
    SuppressibleMsgBox('go-sing.exe was missing, so what go-sing made while it ran could not be removed. Remove it yourself if you want it gone:' + #13#10 + Stays, mbInformation, MB_OK, IDOK);
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then
    StopAndCleanUp
  else if (CurUninstallStep = usPostUninstall) and WithoutGoSing then
    TellWhatStays;
end;
