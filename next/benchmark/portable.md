# 本机 Chat Completions 与直达对照

需要 Windows x64、Node.js 24.5 或更新版本，以及已准备好的 [本机 AI 缓存](../LOCAL-AI.md)。脚本读取缓存中的 Qwen2.5-0.5B-Instruct Q4_K_M 和 llama.cpp b13363 CPU 版。它会校验权重、`llama-server.exe` 和同目录的 DLL。缺文件或校验失败会退出，不下载或解压。

在仓库根目录的 PowerShell 窗口中执行。每次指定一个新的输出文件，省略 `--out` 只显示汇总。

```powershell
$out = Join-Path $env:TEMP ("bothouse-api-" + [guid]::NewGuid() + ".json")
node .\next\benchmark\portable.mjs --out $out
```

也可以分别指定待测源码、独立解压的 CPU 程序目录和本机模型文件。下面假设程序目录为 `D:\bench\cpu`，权重放在 `D:\bench`。

```powershell
node .\next\benchmark\portable.mjs --next .\next --cpu D:\bench\cpu --qwen D:\bench\qwen2.5-0.5b-instruct-q4_k_m.gguf
```

脚本用随机本地端口和内存数据库启动独立服务，结束时关闭本次启动的进程。每条输入必须只有一次模型请求。计时从客户端发起请求到收到并解析回复，不含加载模型和创建住户。

- `api` 直接调用本机 Chat Completions。`direct` 经小屋的 `/api/chat` 直达相同模型。三题各测三轮，每对交替先后顺序。
- `position1` 和 `position2` 把这 18 次请求按先后重新分组。第二次通常复用同题前缀，先后次数也不完全相等。耗时中位数受缓存影响，不能据此判定哪条路径更快。
- `ordinary2` 和 `ordinary100` 各测三题，每次都是新小屋里小夏的第一轮普通聊天。固定先测 2 人，仅比较调用数和输入。
- `pairs` 逐对核对模型请求 JSON、模型原文、输入 token 数和客户端收到的文本。完整记录在 `rows`，其中 `usage` 直接来自 llama.cpp，`modules` 记录待测代码的 SHA-256。

相同输出也可能同样答错。此测试只覆盖本机 HTTP 接口和三条短指令，不能推断原生 CLI 成本、其他模型速度或任务质量。
