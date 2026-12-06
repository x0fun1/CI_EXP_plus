Unicode true
SetCompressor /SOLID lzma

!define PRODUCT_EXECUTABLE "CITrainer.exe"
!include /CHARSET=UTF8 "wails_tools.nsh"
!include "MUI2.nsh"

!define RUNTIME_DIR "$%CI_TRAINER_NSIS_RUNTIME_DIR%"
!if "${RUNTIME_DIR}" == ""
    !undef RUNTIME_DIR
    !define RUNTIME_DIR "..\..\bin"
!endif

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"

Name "${INFO_PRODUCTNAME}"
!if "$%CI_TRAINER_NSIS_INSTALLER%" == ""
    OutFile "..\..\bin\CI_EXP_plus-windows-${ARCH}-installer.exe"
!else
    OutFile "$%CI_TRAINER_NSIS_INSTALLER%"
!endif
!if "${REQUEST_EXECUTION_LEVEL}" == "user"
    InstallDir "$LOCALAPPDATA\Programs\${INFO_PRODUCTNAME}"
!else
    InstallDir "$PROGRAMFILES64\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
!endif

ManifestDPIAware true
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion "${INFO_PRODUCTVERSION}.0"
VIAddVersionKey "CompanyName" "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion" "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion" "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright" "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName" "${INFO_PRODUCTNAME}"

Function .onInit
    !insertmacro wails.checkArchitecture
FunctionEnd

Section
    !insertmacro wails.setShellContext
    !insertmacro wails.webview2runtime
    SetOutPath "$INSTDIR"
    !insertmacro wails.files
    File "${RUNTIME_DIR}\sherpa-onnx-c-api.dll"
    File "${RUNTIME_DIR}\onnxruntime.dll"
    CreateShortCut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    !insertmacro wails.writeUninstaller
SectionEnd

Section "Uninstall"
    !insertmacro wails.setShellContext
    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    Delete "$INSTDIR\sherpa-onnx-c-api.dll"
    Delete "$INSTDIR\onnxruntime.dll"
    !insertmacro wails.deleteUninstaller
    RMDir "$INSTDIR"
SectionEnd
