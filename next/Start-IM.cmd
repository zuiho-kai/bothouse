@echo off
setlocal
chcp 65001 >nul
title BotHouse - Local QQ demo
node -e "const [major,minor]=process.versions.node.split('.').map(Number);process.exit(major>24||major===24&&minor>=5?0:1)" >nul 2>&1
if errorlevel 1 (
  echo Please install Node.js 24.5 or newer. Then open Start-IM.cmd.
  echo https://nodejs.org/zh-cn/download/
  pause
  exit /b 1
)
node --disable-warning=ExperimentalWarning "%~dp0examples\dual-entry.mjs" --open
if errorlevel 1 (
  pause
  exit /b 1
)
