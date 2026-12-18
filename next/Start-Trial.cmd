@echo off
setlocal
chcp 65001 >nul
title BotHouse - Import trial
node -e "const [major,minor]=process.versions.node.split('.').map(Number);process.exit(major>24||major===24&&minor>=5?0:1)" >nul 2>&1
if errorlevel 1 (
  echo Please install Node.js 24.5 or newer.
  echo https://nodejs.org/zh-cn/download/
  pause
  exit /b 1
)
pushd "%~dp0examples" || exit /b 1
type try-import.txt
echo.
node --disable-warning=ExperimentalWarning ..\start.mjs --config try-import.json --data "%USERPROFILE%\.bothouse-next\try-import" --port 0 --open
if errorlevel 1 (
  pause
  exit /b 1
)
popd
