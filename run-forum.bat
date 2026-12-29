@echo off
rem Local start without OAuth/SMTP: plain HTTP on http://localhost:4000
cd /d "%~dp0"
set FORUM_HTTP=1
set PUBLIC_BASE_URL=http://localhost:4000
set FORUM_DEV_MAIL=1
start "" http://localhost:4000
forum.exe
pause
