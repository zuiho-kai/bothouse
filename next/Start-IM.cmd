@echo off
setlocal
chcp 65001 >nul
title BotHouse - 本机模拟 QQ 演练
node -e "const [major,minor]=process.versions.node.split('.').map(Number);process.exit(major>24||major===24&&minor>=5?0:1)" >nul 2>&1
if errorlevel 1 (
  echo 请先安装 Node.js 24.5 或更高版本，再双击 Start-IM.cmd。
  echo https://nodejs.org/zh-cn/download/
  pause
  exit /b 1
)
node --disable-warning=ExperimentalWarning "%~dp0examples\dual-entry.mjs" --open
if errorlevel 1 (
  pause
  exit /b 1
)
