; Installer for Windows 11. Built with:  makensis build/rah.nsi   (Rah.exe and wintun.dll must be in dist/windows)
; With -DFROM and -DTO it packs another program into another file, which is how build/test tries one that does not start.
Unicode true
!include MUI2.nsh
!include LogicLib.nsh
!include FileFunc.nsh
!define NAME "Rah"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Rah"
!ifndef VERSION
  !define VERSION "1.7.1"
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
Var Was   ; the version of it

; Gives a file another name, for up to ten seconds: a virus scanner can hold a new program that long. $9 is 1 when it worked.
!macro Move FROM TO
  StrCpy $9 0
  ${For} $8 1 20
    ClearErrors
    Rename "${FROM}" "${TO}"
    ${IfNot} ${Errors}
      StrCpy $9 1
      ${ExitFor}
    ${EndIf}
    Sleep 500
  ${Next}
!macroend

; $0 is 1 when a program of Rah that fits the filter runs.
!macro Runs FILTER
  nsExec::ExecToStack '"$SYSDIR\tasklist.exe" /FI "${FILTER}" /FO CSV /NH'
  Pop $0
  Pop $0
  StrCpy $0 $0 8
  ${If} $0 == '"Rah.exe'
    StrCpy $0 1
  ${Else}
    StrCpy $0 0
  ${EndIf}
!macroend

!macro EndRah ; full paths: a bare name would be looked for beside the installer
  nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM Rah.exe /FI "SESSION ne 0"'
  nsExec::Exec '"$SYSDIR\sc.exe" stop RahHelper'
  Sleep 2500
!macroend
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

; After an update it stays, out of sight, until the new version has shown that it runs. That one finds the mark when it starts and writes its
; process number there. It takes the mark away once it has run for a while, or when it is quit (engine/update_windows.go). Where it falls
; over before that, or never shows, the one before gets its place back.
Function .onInstSuccess
  ${If} $Update != 1
    Return
  ${EndIf}
  ${IfNot} ${FileExists} "$INSTDIR\Rah-old.exe"
    Call OpenApp
    Return
  ${EndIf}
  HideWindow
  FileOpen $0 "$APPDATA\Rah\updating" w
  FileClose $0
  Call OpenApp
  ${For} $2 1 40
    Sleep 1000
    ${IfNot} ${FileExists} "$APPDATA\Rah\updating"
      Goto stays
    ${EndIf}
    StrCpy $1 ""
    FileOpen $0 "$APPDATA\Rah\updating" r
    FileRead $0 $1
    FileClose $0
    ${If} $1 != ""
      !insertmacro Runs "PID eq $1"
      ${If} $0 != 1
        Goto back
      ${EndIf}
    ${ElseIf} $2 > 25
      ; With the rights of another account this looks for the mark in that one's folder, and the new version has never seen it.
      !insertmacro Runs "IMAGENAME eq Rah.exe"
      ${If} $0 != 1
        Goto back
      ${EndIf}
      Goto stays
    ${EndIf}
  ${Next}
stays:
  Delete "$APPDATA\Rah\updating"
  Delete /REBOOTOK "$INSTDIR\Rah-old.exe"
  Return
back:
  !insertmacro EndRah
  ${If} ${FileExists} "$INSTDIR\Rah.exe"
    !insertmacro Move "$INSTDIR\Rah.exe" "$INSTDIR\Rah-new.exe"
  ${EndIf}
  !insertmacro Move "$INSTDIR\Rah-old.exe" "$INSTDIR\Rah.exe"
  nsExec::Exec '"$INSTDIR\Rah.exe" install-helper'
  WriteRegStr HKLM "${UNKEY}" "DisplayVersion" $Was
  FileOpen $0 "$APPDATA\Rah\updating" w
  FileWrite $0 "back ${VERSION}"
  FileClose $0
  Delete /REBOOTOK "$INSTDIR\Rah-new.exe"
  Call OpenApp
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
    ; an update: end the running copy and its helper first. The new program passes the word on: up to 1.5.0 Rah also did what variables of the
    ; person said, and here it would have an administrator's rights (see main.go)
    StrCpy $Ended 1
    ReadRegStr $Was HKLM "${UNKEY}" "DisplayVersion"
    nsExec::Exec '"$INSTDIR\Rah-new.exe" --quit'
    Sleep 4000
    !insertmacro EndRah
    Delete "$INSTDIR\Rah-old.exe"
    !insertmacro Move "$INSTDIR\Rah.exe" "$INSTDIR\Rah-old.exe"
  ${Else} ; only a first install starts with the computer by itself
    FileOpen $0 "$APPDATA\Rah\first-run" w
    FileClose $0
  ${EndIf}
  ${IfNot} ${FileExists} "$INSTDIR\Rah.exe"
    !insertmacro Move "$INSTDIR\Rah-new.exe" "$INSTDIR\Rah.exe"
  ${Else}
    StrCpy $9 0
  ${EndIf}
  ${If} $9 != 1
    ${IfNot} ${FileExists} "$INSTDIR\Rah.exe"
      !insertmacro Move "$INSTDIR\Rah-old.exe" "$INSTDIR\Rah.exe"
    ${EndIf}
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
  ${If} $Update != 1 ; else .onInstSuccess does it
    Delete /REBOOTOK "$INSTDIR\Rah-old.exe"
  ${EndIf}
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
