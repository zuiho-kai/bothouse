@echo off
setlocal
chcp 65001 >nul
title BotHouse - 迁入演练
node -e "const [major,minor]=process.versions.node.split('.').map(Number);process.exit(major>24||major===24&&minor>=5?0:1)" >nul 2>&1
if errorlevel 1 (
  echo 请先安装 Node.js 24.5 或更高版本。
  echo https://nodejs.org/zh-cn/download/
  pause
  exit /b 1
)
pushd "%~dp0examples" || exit /b 1
echo 在共居空间导入「旧版晓树.md」，再从「资料与记忆」导入「茶单.md」。
echo 进入晓树的对话，发送 /后台 茶单筛选 茶
echo 应收到「共 2 项：绿茶、乌龙茶」。打开任务核对后再通过。
echo 这是固定茶单查询。无需模型和账号。按 Ctrl+C 结束，演练资料保留。
node --disable-warning=ExperimentalWarning ..\start.mjs --config try-import.json --data "%USERPROFILE%\.bothouse-next\try-import" --port 0 --open
if errorlevel 1 pause
popd
