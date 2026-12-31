; Installer for Windows 11. Built with:  makensis build/rah.nsi   (Rah.exe and wintun.dll must be in dist/windows)
Unicode true
!include MUI2.nsh
!include LogicLib.nsh
!include FileFunc.nsh
!define NAME "Rah"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Rah"
!ifndef VERSION
  !define VERSION "1.6.0"
!endif
Name "${NAME}"
OutFile "..\dist\Rah-Setup.exe"
InstallDir "$PROGRAMFILES64\Rah"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
BrandingText " "
!define MUI_ICON "..\icons\app.ico"
!define MUI_UNICON "..\icons\app.ico"
!define MUI_ABORTWARNING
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

; The installer runs with administrator rights; the app must not. Explorer starts it as the person who is signed in.
Function OpenApp
  Exec '"$WINDIR\explorer.exe" "$SMPROGRAMS\Rah.lnk"'
FunctionEnd

; Rah starts this itself with /UPDATE when the person has clicked "Update" in it. The window then only shows how far it is, and Rah is opened
; again at the end without a click. Started by hand it is the same installer as ever.
Var Update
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

Function un.onInit
  SetRegView 64
FunctionEnd

Section
  SetShellVarContext current
  ; an update: end the running copy and its helper first. Full paths: a bare name would be looked for beside the installer
  ${If} ${FileExists} "$INSTDIR\Rah.exe"
    nsExec::Exec '"$INSTDIR\Rah.exe" --quit'
    Sleep 4000
    nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM Rah.exe /FI "SESSION ne 0"'
    nsExec::Exec '"$SYSDIR\sc.exe" stop RahHelper'
    Sleep 2500
  ${EndIf}
  CreateDirectory "$APPDATA\Rah"
  ${IfNot} ${FileExists} "$INSTDIR\Rah.exe" ; only a first install starts with the computer by itself
    FileOpen $0 "$APPDATA\Rah\first-run" w
    FileClose $0
  ${EndIf}
  SetOutPath "$INSTDIR"
  File "..\dist\windows\Rah.exe"
  File "..\dist\windows\wintun.dll"
  File "..\dist\windows\wintun-license.txt"
  File "..\THIRD-PARTY-LICENSES.txt"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  ; configs lying next to the installer are taken in at the first start
  ${If} ${FileExists} "$EXEDIR\configs.txt"
    CopyFiles /SILENT "$EXEDIR\configs.txt" "$APPDATA\Rah\configs.txt"
  ${EndIf}
  nsExec::ExecToStack '"$INSTDIR\Rah.exe" install-helper'
  Pop $0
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
