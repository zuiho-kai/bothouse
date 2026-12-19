# 本机 Chat Completions 与直达对照

需要 Windows x64、Node.js 24.5 或更新版本，以及已准备好的 [本机 AI 缓存](../LOCAL-AI.md)。脚本读取缓存中的 Qwen2.5-0.5B-Instruct Q4_K_M 和 llama.cpp b13363 CPU 版。它会校验权重、`llama-server.exe` 和同目录的 DLL。缺文件或校验失败会退出，不下载或解压。

在仓库根目录的 PowerShell 窗口中执行。每次指定一个新的输出文件，省略 `--out` 只显示汇总和配对结果。

```powershell
$out = Join-Path $env:TEMP ("bothouse-api-" + [guid]::NewGuid() + ".json")
node .\next\benchmark\portable.mjs --out $out
```

也可以分别指定待测源码、独立解压的 CPU 程序目录和本机模型文件。下面假设程序目录为 `D:\bench\cpu`，权重放在 `D:\bench`。

```powershell
node .\next\benchmark\portable.mjs --next .\next --cpu D:\bench\cpu --qwen D:\bench\qwen2.5-0.5b-instruct-q4_k_m.gguf
```

脚本用随机本地端口和内存数据库启动独立服务，结束时关闭本次启动的进程。全程共 24 次模型请求，脚本逐条检查每次输入只调用一次模型。计时从客户端发起请求到收到并解析回复，不含加载模型和创建住户。

- `api` 直接调用本机 Chat Completions，`direct` 经小屋的 `/api/chat` 直达同一模型。三题各测三轮，共 9 对，交替先后顺序。
- `position1` 和 `position2` 按先后顺序重分上述 18 次请求，不能重复计数。第二次可能复用同题前缀，且 `api` 先测 5 次、`direct` 先测 4 次，不能凭耗时中位数（`p50ms`）判定哪条路径更快。
- `ordinary3` 和 `ordinary100` 各测三题。每题先测 3 人小屋，再测 100 人小屋。每次都在新小屋里与角色 Claude（`claude`）进行首轮普通聊天，模型仍为本机 Qwen。只比较调用数和输入。
- `pairs` 逐对比较请求 JSON、模型原文、输入 token 数和客户端收到的文本。前 9 对比较 API 与直达，后 3 对比较 3 人与 100 人小屋。完整记录在 `rows`，其中 `usage` 来自 llama.cpp。`modules` 记录待测代码的 SHA-256。

此测试只覆盖本机 HTTP 接口和三条短指令，不能推断原生 CLI 的耗时或费用。两边输出相同也不能证明回答正确。

## 2026 年 12 月 18 日样本

在 Windows x64、Node.js 24.5.0 下，用 [`e4ad25f`](https://github.com/zuiho-kai/bothouse/commit/e4ad25fe0fbf3bf952c79fa9917ce517fd821789) 的脚本运行。模型是本机 CPU 上的 Qwen2.5 0.5B。[配对结果与原始用量](local-2026-12-18.json)只使用脚本内的三条短题。

| 路径 | 请求数 | 输入 token 合计 | 输出 token 合计 |
| --- | ---: | ---: | ---: |
| 直接请求本机 API | 9 | 372 | 33 |
| 通过小屋直达 | 9 | 372 | 33 |
| 普通聊天，3 位住户 | 3 | 289 | 16 |
| 普通聊天，100 位住户 | 3 | 289 | 16 |

9 对直达和直接请求的模型输入、用量与输出逐对相同。普通聊天带人设，同题输入更多。把住户从 3 人加到 100 人，没有让三题的模型输入继续增长。各组每题只发出一次生成请求。

在本次样本里，直接请求与直达的中位耗时分别为 555 和 569 毫秒，但同一题先测与后测的中位耗时分别为 952 和 250 毫秒，受顺序和缓存影响较大。不能从这两个中位数推断服务的额外耗时。

**模型确实出错了。** 第一道题要求把 `abc` 转成大写，两条直达路径都返回了小写 `abc`。普通聊天返回代码片段，也没有满足只输出结果的要求。流程开销和答案质量需分别判断。
