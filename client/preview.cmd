@echo off
cd /d "%~dp0"
set "ZR_DATA=%~dp0preview"
if not exist "%ZR_DATA%\config.json" zrweb-preview.exe init
zrweb-preview.exe links
echo Use admin.secret inside preview for the admin login. Ctrl+C to stop.
zrweb-preview.exe serve
pause
