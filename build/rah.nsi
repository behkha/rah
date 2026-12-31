; Installer for Windows 11. Built with:  makensis build/rah.nsi   (Rah.exe and wintun.dll must be in dist/windows)
; With -DFROM and -DTO it packs another program into another file, which is how build/test tries one that does not start.
Unicode true
!include MUI2.nsh
!include LogicLib.nsh
!include FileFunc.nsh
!define NAME "Rah"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Rah"
!ifndef VERSION
  !define VERSION "1.6.0"
!endif
!ifndef FROM
  !define FROM "..\dist\windows"
!endif
!ifndef TO
  !define TO "..\dist\Rah-Setup.exe"
!endif
Name "${NAME}"
OutFile "${TO}"
InstallDir "$PROGRAMFILES64\Rah"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
BrandingText " "
!define MUI_ICON "..\icons\app.ico"
!define MUI_UNICON "..\icons\app.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_NOREBOOTSUPPORT ; what is left of the old version can wait for the next start
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "Open Rah"
!define MUI_FINISHPAGE_RUN_FUNCTION OpenApp
!insertmacro MUI_PAGE_INSTFILES
!define MUI_PAGE_CUSTOMFUNCTION_PRE NoClickForUpdate
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "Rah"
VIAddVersionKey "FileDescription" "Rah setup"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" ""

; The installer runs with administrator rights; the app must not. Explorer starts it as the person who is signed in. By its own place and not
; by the shortcut, which is another person's when an administrator's password was typed.
Function OpenApp
  Exec '"$WINDIR\explorer.exe" "$INSTDIR\Rah.exe"'
FunctionEnd

; Rah starts this itself with /UPDATE when the person has clicked "Update" in it. The window then only shows how far it is, and Rah is opened
; again at the end without a click. Started by hand it is the same installer as ever.
Var Update
Var Ended ; the running copy was ended
Function .onInit
  SetRegView 64
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "/UPDATE" $1
  ${IfNot} ${Errors}
    StrCpy $Update 1
  ${EndIf}
FunctionEnd

Function NoClickForUpdate
  ${If} $Update == 1
    Abort ; skips the last page
  ${EndIf}
FunctionEnd

Function .onInstSuccess
  ${If} $Update == 1
    Call OpenApp
  ${EndIf}
FunctionEnd

Function .onInstFailed
  ${If} $Ended == 1 ; nobody is left without a connection because of an update
    nsExec::Exec '"$SYSDIR\sc.exe" start RahHelper'
    Call OpenApp
  ${EndIf}
FunctionEnd

Function un.onInit
  SetRegView 64
FunctionEnd

Section
  SetShellVarContext current
  SetOutPath "$INSTDIR"
  ; The new program has to be here whole and to start on this computer before the one that works makes way for it.
  File "/oname=Rah-new.exe" "${FROM}\Rah.exe"
  nsExec::ExecToStack /TIMEOUT=60000 '"$INSTDIR\Rah-new.exe" version'
  Pop $0
  Pop $1
  StrLen $2 "${VERSION}"
  StrCpy $1 $1 $2
  ${If} $1 != "${VERSION}"
    Delete "$INSTDIR\Rah-new.exe"
    MessageBox MB_OK|MB_ICONEXCLAMATION "Rah ${VERSION} does not start on this computer. Nothing was changed." /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
  CreateDirectory "$APPDATA\Rah"
  ${If} ${FileExists} "$INSTDIR\Rah.exe"
    ; an update: end the running copy and its helper first. Full paths: a bare name would be looked for beside the installer
    StrCpy $Ended 1
    nsExec::Exec '"$INSTDIR\Rah.exe" --quit'
    Sleep 4000
    nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM Rah.exe /FI "SESSION ne 0"'
    nsExec::Exec '"$SYSDIR\sc.exe" stop RahHelper'
    Sleep 2500
    Delete "$INSTDIR\Rah-old.exe"
    Rename "$INSTDIR\Rah.exe" "$INSTDIR\Rah-old.exe"
  ${Else} ; only a first install starts with the computer by itself
    FileOpen $0 "$APPDATA\Rah\first-run" w
    FileClose $0
  ${EndIf}
  ClearErrors
  Rename "$INSTDIR\Rah-new.exe" "$INSTDIR\Rah.exe"
  ${If} ${Errors}
    Rename "$INSTDIR\Rah-old.exe" "$INSTDIR\Rah.exe" ; does nothing where it is still in its place
    Delete "$INSTDIR\Rah-new.exe"
    Call .onInstFailed
    MessageBox MB_OK|MB_ICONEXCLAMATION "Windows does not let Rah ${VERSION} take its place. The one before stays." /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
  File "${FROM}\wintun.dll"
  File "${FROM}\wintun-license.txt"
  File "..\THIRD-PARTY-LICENSES.txt"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  ; configs lying next to the installer are taken in at the first start
  ${If} ${FileExists} "$EXEDIR\configs.txt"
    CopyFiles /SILENT "$EXEDIR\configs.txt" "$APPDATA\Rah\configs.txt"
  ${EndIf}
  nsExec::ExecToStack '"$INSTDIR\Rah.exe" install-helper' ; without it Rah asks for the rights when it needs them
  Pop $0
  Pop $1
  Delete /REBOOTOK "$INSTDIR\Rah-old.exe" ; what still runs of it can hold it for a moment
  CreateShortcut "$SMPROGRAMS\Rah.lnk" "$INSTDIR\Rah.exe"
  CreateShortcut "$DESKTOP\Rah.lnk" "$INSTDIR\Rah.exe"
  WriteRegStr HKLM "${UNKEY}" "DisplayName" "Rah"
  WriteRegStr HKLM "${UNKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNKEY}" "DisplayIcon" "$INSTDIR\Rah.exe"
  WriteRegStr HKLM "${UNKEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKLM "${UNKEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNKEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNKEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  nsExec::Exec '"$INSTDIR\Rah.exe" --quit'
  Sleep 4000
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM Rah.exe /FI "SESSION ne 0"'
  nsExec::Exec '"$INSTDIR\Rah.exe" clean-up'
  nsExec::Exec '"$INSTDIR\Rah.exe" remove-helper'
  Sleep 1500
  Delete "$SMPROGRAMS\Rah.lnk"
  Delete "$DESKTOP\Rah.lnk"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "rah"
  RMDir /r "$INSTDIR"
  DeleteRegKey HKLM "${UNKEY}"
SectionEnd
