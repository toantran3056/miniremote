; MiniRemote Host Installer (Inno Setup 6)
; Build via: ISCC.exe /DAppVersion=1.0.1 installer\mrhost.iss

#ifndef AppVersion
  #define AppVersion "1.0.1"
#endif

[Setup]
AppId={{8D7F4B1E-3C2A-4F8A-9B6E-1A2B3C4D5E6F}
AppName=MiniRemote
AppVersion={#AppVersion}
AppVerName=MiniRemote {#AppVersion}
AppPublisher=MiniRemote (personal)
AppPublisherURL=https://github.com/toantran3056/miniremote
DefaultDirName={autopf}\MiniRemote
DisableDirPage=yes
DisableProgramGroupPage=yes
OutputDir=..\dist
OutputBaseFilename=MiniRemote-Setup-{#AppVersion}
SetupIconFile=miniremote.ico
UninstallDisplayIcon={app}\mrhost.exe
UninstallDisplayName=MiniRemote Host ({#AppVersion})
Compression=lzma2/max
SolidCompression=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=admin
WizardStyle=modern
CloseApplications=no
RestartApplications=no
SetupLogging=yes
VersionInfoVersion={#AppVersion}.0
VersionInfoCompany=MiniRemote (personal)
VersionInfoProductName=MiniRemote
VersionInfoDescription=MiniRemote Host Setup

[Languages]
Name: "vietnamese"; MessagesFile: "Vietnamese.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[CustomMessages]
vietnamese.PageNameTitle=Đặt tên cho máy tính này
vietnamese.PageNameSub=Tên này sẽ hiển thị trên điện thoại khi bạn chọn máy để điều khiển.
vietnamese.PageNameLabel=Tên máy tính:
vietnamese.PageOptsTitle=Tuỳ chọn hoạt động
vietnamese.PageOptsSub=Bạn có thể giữ nguyên thiết lập mặc định khuyến nghị bên dưới.
vietnamese.OptNoSleep=Không cho máy ngủ khi đang cắm sạc (để luôn điều khiển được)
vietnamese.OptAutoUpdate=Tự động cập nhật khi có phiên bản mới (đã ký xác thực)
vietnamese.TaskDesktop=Tạo biểu tượng MiniRemote ngoài màn hình Desktop
vietnamese.InstallSvcMsg=Đang cài đặt dịch vụ MiniRemote, tường lửa và tải codec video...
vietnamese.OpenQRDesc=Mở trang quản lý MiniRemote để quét mã QR ghép nối điện thoại
vietnamese.KeepDataPrompt=Bạn có muốn GIỮ LẠI dữ liệu ghép nối và danh sách thiết bị tin cậy không?%n%n• Chọn CÓ (khuyến nghị): cài lại sau này không cần ghép nối lại điện thoại.%n• Chọn KHÔNG: xoá sạch toàn bộ cấu hình và khoá tại %ProgramData%\MiniRemote.
vietnamese.SvcFailedTitle=Cài đặt dịch vụ MiniRemote thất bại
vietnamese.SvcFailedBody=Không thể khởi động dịch vụ MiniRemote (mã lỗi %1). Trình cài đặt đã cố khôi phục bản cũ (nếu có).%n%nVui lòng kiểm tra nhật ký tại:%n• C:\ProgramData\MiniRemote\logs\install.log%n• C:\ProgramData\MiniRemote\logs\setup.log

english.PageNameTitle=Computer Name
english.PageNameSub=This name will appear on your phone when selecting which computer to control.
english.PageNameLabel=Computer name:
english.PageOptsTitle=Installation Options
english.PageOptsSub=Recommended defaults are pre-selected below.
english.OptNoSleep=Prevent sleep while plugged in (keeps PC reachable remotely)
english.OptAutoUpdate=Automatic signed updates
english.TaskDesktop=Create a MiniRemote Desktop icon
english.InstallSvcMsg=Installing MiniRemote service, firewall rule, and video codec...
english.OpenQRDesc=Open MiniRemote local management page to scan QR pairing code
english.KeepDataPrompt=Keep your pairing data and trusted devices?%n%n• YES (recommended): reinstalling later will not require re-pairing.%n• NO: permanently delete all configuration and keys in %ProgramData%\MiniRemote.
english.SvcFailedTitle=MiniRemote service installation failed
english.SvcFailedBody=Could not start the MiniRemote service (exit code %1). Setup attempted to restore the previous version if present.%n%nPlease check the logs at:%n• C:\ProgramData\MiniRemote\logs\install.log%n• C:\ProgramData\MiniRemote\logs\setup.log

[Tasks]
Name: "desktopicon"; Description: "{cm:TaskDesktop}"; Flags: unchecked

[Files]
; IMPORTANT: Do NOT bundle OpenH264 DLL here (Cisco binary license).
; mrhost.exe install downloads and SHA-256 verifies it directly from ciscobinary.openh264.org.
Source: "..\bin\mrhost.exe"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{commonprograms}\MiniRemote"; Filename: "{app}\mrhost.exe"; IconFilename: "{app}\mrhost.exe"
Name: "{commonprograms}\MiniRemote – Điều khiển máy khác"; Filename: "{app}\mrhost.exe"; Parameters: "open-controller"; IconFilename: "{app}\mrhost.exe"
Name: "{commondesktop}\MiniRemote"; Filename: "{app}\mrhost.exe"; IconFilename: "{app}\mrhost.exe"; Tasks: desktopicon
Name: "{commondesktop}\MiniRemote – Điều khiển máy khác"; Filename: "{app}\mrhost.exe"; Parameters: "open-controller"; IconFilename: "{app}\mrhost.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\mrhost.exe"; Parameters: "open-ui --pair --wait 15"; Description: "{cm:OpenQRDesc}"; Flags: runhidden nowait postinstall runasoriginaluser; Check: ShouldOpenLocalUI

[UninstallRun]
Filename: "{app}\mrhost.exe"; Parameters: "{code:GetUninstallArgs}"; RunOnceId: "MiniRemoteUninstallSvc"; Flags: runhidden waituntilterminated

[Code]
var
  NamePage: TInputQueryWizardPage;
  OptsPage: TInputOptionWizardPage;
  PurgeOnUninstall: Boolean;
  InstallFailed: Boolean;
  InstallFailCode: Integer;

function HasCmdSwitch(const SwitchName: String): Boolean;
var
  I: Integer;
begin
  Result := False;
  for I := 1 to ParamCount do
  begin
    if CompareText(ParamStr(I), SwitchName) = 0 then
    begin
      Result := True;
      Exit;
    end;
  end;
end;

function GetCmdParamValue(const Prefix, DefaultVal: String): String;
var
  I: Integer;
  P: String;
begin
  Result := DefaultVal;
  for I := 1 to ParamCount do
  begin
    P := ParamStr(I);
    if CompareText(Copy(P, 1, Length(Prefix)), Prefix) = 0 then
    begin
      Result := Copy(P, Length(Prefix) + 1, MaxInt);
      Exit;
    end;
  end;
end;

function IsUpgradeMode(): Boolean;
begin
  Result := HasCmdSwitch('/UPGRADE');
end;

function ShouldOpenLocalUI(): Boolean;
begin
  Result := (not WizardSilent) and (not IsUpgradeMode) and (not InstallFailed);
end;

procedure InitializeWizard();
var
  DefaultName: String;
begin
  InstallFailed := False;
  InstallFailCode := 0;
  DefaultName := GetCmdParamValue('/NAME=', GetComputerNameString());

  NamePage := CreateInputQueryPage(
    wpWelcome,
    ExpandConstant('{cm:PageNameTitle}'),
    ExpandConstant('{cm:PageNameSub}'),
    ''
  );
  NamePage.Add(ExpandConstant('{cm:PageNameLabel}'), False);
  NamePage.Values[0] := DefaultName;

  OptsPage := CreateInputOptionPage(
    NamePage.ID,
    ExpandConstant('{cm:PageOptsTitle}'),
    ExpandConstant('{cm:PageOptsSub}'),
    '',
    False,
    False
  );
  OptsPage.Add(ExpandConstant('{cm:OptNoSleep}'));
  OptsPage.Add(ExpandConstant('{cm:OptAutoUpdate}'));
  OptsPage.Values[0] := True;  // Default ON
  OptsPage.Values[1] := True;  // Default ON
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := False;
  if IsUpgradeMode and ((PageID = NamePage.ID) or (PageID = OptsPage.ID)) then
    Result := True;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  ResultCode: Integer;
  OldExe, CurExe: String;
begin
  Result := '';
  CurExe := ExpandConstant('{app}\mrhost.exe');
  OldExe := CurExe + '.old';
  if FileExists(CurExe) then
  begin
    Log('Stopping existing MiniRemote service before replacing mrhost.exe...');
    Exec(ExpandConstant('{sys}\sc.exe'), 'stop MiniRemote', '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
    Sleep(1500);
    // Rename old binary as rollback backup (Windows allows renaming even if a tray handle just closed)
    DeleteFile(OldExe);
    if RenameFile(CurExe, OldExe) then
      Log('Backed up previous mrhost.exe to mrhost.exe.old')
    else
      Log('Warning: could not rename existing mrhost.exe to .old');
  end;
end;

function GetInstallArgs(): String;
var
  HostName: String;
begin
  Result := 'install --from-setup';
  if IsUpgradeMode then
  begin
    Result := Result + ' --upgrade';
    Exit;
  end;

  HostName := Trim(NamePage.Values[0]);
  if HostName <> '' then
  begin
    StringChangeEx(HostName, '"', '', True);
    Result := Result + ' --name "' + HostName + '"';
  end;

  if OptsPage.Values[0] then
    Result := Result + ' --no-sleep-on-ac';

  if OptsPage.Values[1] then
    Result := Result + ' --autoupdate'
  else
    Result := Result + ' --no-autoupdate';
end;

procedure CopySetupLogToProgramData();
var
  SrcLog, DstDir, DstLog: String;
begin
  SrcLog := ExpandConstant('{log}');
  if (SrcLog <> '') and FileExists(SrcLog) then
  begin
    DstDir := ExpandConstant('{commonappdata}\MiniRemote\logs');
    ForceDirectories(DstDir);
    DstLog := DstDir + '\setup.log';
    FileCopy(SrcLog, DstLog, False);
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  ExePath, Args, OldExe, Msg: String;
  ResultCode, VerifyCode, DummyCode: Integer;
begin
  if CurStep = ssPostInstall then
  begin
    ExePath := ExpandConstant('{app}\mrhost.exe');
    OldExe := ExePath + '.old';
    Args := GetInstallArgs();
    WizardForm.StatusLabel.Caption := ExpandConstant('{cm:InstallSvcMsg}');
    Log('Running: ' + ExePath + ' ' + Args);

    if not Exec(ExePath, Args, '', SW_HIDE, ewWaitUntilTerminated, ResultCode) then
    begin
      ResultCode := -1;
    end;
    Log('mrhost.exe install exited with code: ' + IntToStr(ResultCode));

    VerifyCode := -1;
    if ResultCode = 0 then
    begin
      Log('Verifying MiniRemote service is RUNNING...');
      if not Exec(ExePath, 'wait-running --timeout 20', '', SW_HIDE, ewWaitUntilTerminated, VerifyCode) then
        VerifyCode := -1;
      Log('mrhost.exe wait-running exited with code: ' + IntToStr(VerifyCode));
    end;

    if (ResultCode <> 0) or (VerifyCode <> 0) then
    begin
      InstallFailed := True;
      if ResultCode <> 0 then
        InstallFailCode := ResultCode
      else
        InstallFailCode := VerifyCode;

      // Attempt rollback to previous mrhost.exe.old if install did not already restore it
      if FileExists(OldExe) then
      begin
        Log('Attempting rollback to ' + OldExe);
        Exec(ExpandConstant('{sys}\sc.exe'), 'stop MiniRemote', '', SW_HIDE, ewWaitUntilTerminated, DummyCode);
        Sleep(1000);
        DeleteFile(ExePath);
        if RenameFile(OldExe, ExePath) then
        begin
          Exec(ExpandConstant('{sys}\sc.exe'), 'config MiniRemote start= auto', '', SW_HIDE, ewWaitUntilTerminated, DummyCode);
          Exec(ExpandConstant('{sys}\sc.exe'), 'start MiniRemote', '', SW_HIDE, ewWaitUntilTerminated, DummyCode);
        end;
      end;

      CopySetupLogToProgramData();
      Msg := FmtMessage(ExpandConstant('{cm:SvcFailedBody}'), [IntToStr(InstallFailCode)]);
      Log('ERROR: ' + Msg);
      if not WizardSilent then
        MsgBox(Msg, mbCriticalError, MB_OK);
    end
    else
    begin
      Log('MiniRemote service verified RUNNING.');
      CopySetupLogToProgramData();
    end;
  end;
end;

procedure CurPageChanged(CurPageID: Integer);
begin
  if (CurPageID = wpFinished) and InstallFailed then
  begin
    WizardForm.FinishedHeadingLabel.Caption := ExpandConstant('{cm:SvcFailedTitle}');
    WizardForm.FinishedLabel.Caption := FmtMessage(ExpandConstant('{cm:SvcFailedBody}'), [IntToStr(InstallFailCode)]);
  end;
end;

procedure DeinitializeSetup();
begin
  CopySetupLogToProgramData();
end;

function InitializeUninstall(): Boolean;
var
  Res: Integer;
begin
  Result := True;
  PurgeOnUninstall := False;
  if not UninstallSilent then
  begin
    Res := MsgBox(ExpandConstant('{cm:KeepDataPrompt}'), mbConfirmation, MB_YESNO or MB_DEFBUTTON1);
    if Res = IDNO then
      PurgeOnUninstall := True;
  end
  else if HasCmdSwitch('/PURGE') then
  begin
    PurgeOnUninstall := True;
  end;
end;

function GetUninstallArgs(Param: String): String;
begin
  if PurgeOnUninstall then
    Result := 'uninstall --purge'
  else
    Result := 'uninstall';
end;
