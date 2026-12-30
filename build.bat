@echo off
REM 双击即可一键测试并打包喵递
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0build.ps1" %*
pause
