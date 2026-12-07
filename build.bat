@echo off
setlocal EnableExtensions

cd /d "%~dp0"

rem ============================================================
rem  版本号：发版时只改这一行（MAJOR.MINOR.PATCH）
rem ============================================================
set "APP_VERSION=0.0.11"

rem 插件构建：1 = 构建并打包 jar，0 = 跳过（缺 JDK 或仓库不可用时可设 0）
if not defined BUILD_PLUGINS set "BUILD_PLUGINS=1"

set "BUILD_DIR=%~dp0build"
for %%I in ("%BUILD_DIR%") do set "BUILD_DIR=%%~fI"

powershell -NoProfile -ExecutionPolicy Bypass -Command "if ('%APP_VERSION%' -notmatch '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$') { exit 1 }"
if errorlevel 1 (
    echo [ERROR] APP_VERSION must be MAJOR.MINOR.PATCH, for example 0.0.11.
    exit /b 2
)

where go >nul 2>nul
if errorlevel 1 (
    echo [ERROR] Go was not found in PATH.
    exit /b 1
)

where npm >nul 2>nul
if errorlevel 1 (
    echo [ERROR] npm was not found in PATH.
    exit /b 1
)

if not exist "%BUILD_DIR%" mkdir "%BUILD_DIR%"

echo.
echo === PrismPanel %APP_VERSION% ===
echo.

rem ------------------------------------------------------------
rem  前端：Web 面板与 Windows App 共用 frontend/dist
rem ------------------------------------------------------------
echo === Building frontend ===
rem esbuild 会在 %TEMP% 下写临时文件，杀毒软件偶尔会锁住它，
rem 导致 "Access is denied"。把临时目录指到项目内。
set "NPM_TEMP_DIR=%~dp0.cache\npm-tmp"
if not exist "%NPM_TEMP_DIR%" mkdir "%NPM_TEMP_DIR%" >nul 2>nul
set "PANEL_PREV_TMP=%TMP%"
set "PANEL_PREV_TEMP=%TEMP%"
set "TMP=%NPM_TEMP_DIR%"
set "TEMP=%NPM_TEMP_DIR%"

pushd "%~dp0frontend"
call npm run build -- --configLoader runner
if errorlevel 1 (
    popd
    echo [ERROR] Frontend build failed.
    exit /b 1
)
popd

set "TMP=%PANEL_PREV_TMP%"
set "TEMP=%PANEL_PREV_TEMP%"

if not exist "%~dp0frontend\dist\index.html" (
    echo [ERROR] Frontend build did not produce dist\index.html.
    exit /b 1
)

rem ------------------------------------------------------------
rem  三个目标平台
rem ------------------------------------------------------------
call :build_target windows amd64 .exe
if errorlevel 1 exit /b 1

call :build_target linux amd64
if errorlevel 1 exit /b 1

call :build_target linux arm64
if errorlevel 1 exit /b 1

if "%BUILD_PLUGINS%"=="1" (
    call :build_plugins
    if errorlevel 1 (
        set "PLUGIN_FAILED=1"
        echo.
        echo [WARN] Prism plugin build failed; continuing with the rest.
    )
) else (
    echo.
    echo [WARN] BUILD_PLUGINS=0, skipping plugin build.
)

call :package_winapp
if errorlevel 1 exit /b 1

echo.
echo [OK] PrismPanel %APP_VERSION% is available in "%BUILD_DIR%".
if defined PLUGIN_FAILED (
    echo [WARN] build\plugin was NOT refreshed; see the Gradle log above.
    echo [WARN] Set BUILD_PLUGINS=0 to skip the plugin step entirely.
)
exit /b 0

rem ------------------------------------------------------------
:build_target
set "TARGET_OS=%~1"
set "TARGET_ARCH=%~2"
set "EXECUTABLE_SUFFIX=%~3"
set "TARGET_DIR=%BUILD_DIR%\%TARGET_OS%-%TARGET_ARCH%"

echo.
echo === PrismPanel ^| %TARGET_OS%/%TARGET_ARCH% ===

if exist "%TARGET_DIR%" rmdir /s /q "%TARGET_DIR%"
mkdir "%TARGET_DIR%\daemon"
mkdir "%TARGET_DIR%\panel"
mkdir "%TARGET_DIR%\sessiond"
mkdir "%TARGET_DIR%\frontend"

call "%~dp0daemon\build.bat" "%TARGET_OS%" "%TARGET_ARCH%" "%TARGET_DIR%\daemon\prism-daemon%EXECUTABLE_SUFFIX%"
if errorlevel 1 exit /b 1

call "%~dp0panel\build.bat" "%TARGET_OS%" "%TARGET_ARCH%" "%TARGET_DIR%\panel\prism-panel%EXECUTABLE_SUFFIX%"
if errorlevel 1 exit /b 1

call "%~dp0sessiond\build.bat" "%TARGET_OS%" "%TARGET_ARCH%" "%TARGET_DIR%\sessiond\prism-sessiond%EXECUTABLE_SUFFIX%"
if errorlevel 1 exit /b 1

xcopy "%~dp0frontend\dist\*" "%TARGET_DIR%\frontend\" /E /I /Y /Q >nul
if errorlevel 1 (
    echo [ERROR] Failed to copy frontend build artifacts for %TARGET_OS%/%TARGET_ARCH%.
    exit /b 1
)

if /I "%TARGET_OS%"=="windows" if /I "%TARGET_ARCH%"=="amd64" (
    if not exist "%TARGET_DIR%\winapp" mkdir "%TARGET_DIR%\winapp"
    call "%~dp0winapp\build.bat" "%TARGET_DIR%\winapp\PrismPanel.exe" --skip-frontend-build
    if errorlevel 1 exit /b 1
)

echo [OK] %TARGET_DIR%
exit /b 0

rem ------------------------------------------------------------
:build_plugins
echo.
echo === Building Prism plugins ===

set "GRADLE_JAVA_HOME=%PRISM_PLUGIN_JAVA_HOME%"
if not defined GRADLE_JAVA_HOME if exist "%ProgramFiles%\Java\jdk-17" set "GRADLE_JAVA_HOME=%ProgramFiles%\Java\jdk-17"
if defined GRADLE_JAVA_HOME if not exist "%GRADLE_JAVA_HOME%\bin\java.exe" (
    echo [ERROR] Plugin Java runtime was not found in "%GRADLE_JAVA_HOME%".
    exit /b 1
)

pushd "%~dp0prism-plugin"
if defined GRADLE_JAVA_HOME (
    call gradlew.bat build "-Dorg.gradle.java.home=%GRADLE_JAVA_HOME%"
) else (
    call gradlew.bat build
)
if errorlevel 1 (
    popd
    echo [ERROR] Prism plugin build failed.
    exit /b 1
)
popd

set "PLUGIN_DIST=%BUILD_DIR%\plugin"
if not exist "%PLUGIN_DIST%" mkdir "%PLUGIN_DIST%"

for %%P in (
    "spigot\build\libs\Prism-Spigot.jar"
    "bungee\build\libs\Prism-Bungee.jar"
    "velocity\build\libs\Prism-Velocity.jar"
) do (
    if not exist "%~dp0prism-plugin\%%~P" (
        echo [ERROR] Plugin build did not produce %%~nxP.
        exit /b 1
    )
    copy /Y "%~dp0prism-plugin\%%~P" "%PLUGIN_DIST%\%%~nxP" >nul
    if errorlevel 1 (
        echo [ERROR] Failed to copy %%~nxP to the build directory.
        exit /b 1
    )
)

echo [OK] Plugins: "%PLUGIN_DIST%"
exit /b 0

rem ------------------------------------------------------------
:package_winapp
echo.
echo === Packaging WinApp ===

powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0winapp\scripts\package-release.ps1" -Version "%APP_VERSION%" -ExecutablePath "%BUILD_DIR%\windows-amd64\winapp\PrismPanel.exe" -OutputDirectory "%BUILD_DIR%"
if errorlevel 1 (
    echo [ERROR] WinApp package failed.
    exit /b 1
)

exit /b 0
