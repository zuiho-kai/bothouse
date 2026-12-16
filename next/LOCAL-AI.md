# 在 Windows 上用本机 AI 聊天和分工

在 Windows x64 电脑上安装 [Node.js 24.5 或更新版本](https://nodejs.org/zh-cn/download/) 的 x64 版。双击下表中的入口，等待浏览器打开小屋。模型在这台电脑的 CPU 上运行，无需账号、API 密钥或显卡。普通 [Start.cmd](Start.cmd) 不会下载模型。

| 双击入口 | 可用模型 | 首次下载 | 建议预留空间 |
| --- | --- | ---: | ---: |
| [Start-Local-AI.cmd](Start-Local-AI.cmd) | Qwen | 约 519 MB | 650 MB |
| [Start-Duo.cmd](Start-Duo.cmd) | Qwen 和 MiniCPM | 约 784 MB | 1 GB |

两个入口共用小屋、资料库和缓存。**从单模型切到双模型，只需再下载约 265 MB 的 MiniCPM。** 切换前请先等后台工作完成，在原窗口按回车停止服务，再双击另一个入口。单模型入口不会下载或运行 MiniCPM。每次启动都会校验所需文件的大小和 SHA-256，缓存完整后可以断网使用。

## 先试一次普通对话

1. 在小屋确认默认模型是 `Qwen-local`。选小雨，发送 `/记住 星海端口=3100`。
2. 问“现在星海端口是多少？只回答数字。”再发送 `/记住 星海端口=4287`，重新问一次。可用 `/查 星海端口` 直接核对当前记录。
3. 保持启动窗口开启。结束时回到这个窗口按回车或 Ctrl+C。本次启动的小屋和模型会一起停止。仅关闭浏览器标签页会保留服务。

## 让两个模型分工

双击 [Start-Duo.cmd](Start-Duo.cmd)。普通对话默认只用 Qwen。要让两个模型分别工作，再由其中一个汇总，可以试试下面的例子。

1. 打开「多模型分工」。在「内容」填写“星海试映时间是周六 19:00，地点在一楼大厅。请按分工提取信息，答一句话。”
2. 在 `Qwen-local` 的分工里填“只写时间”，在 `MiniCPM-local` 的分工里填“只写地点”。「最后由谁汇总」选 `Qwen-local`。
3. 点「开始 · 3 次调用」。两份分工完成后，Qwen 会收到两份结果并汇总。你可以继续聊天，回来后对照两份原始结果和汇总，检查有没有漏掉时间、地点或增加未经证实的内容。

也可以在聊天里发 `/协作 Qwen-local+MiniCPM-local 规划一次周六的小屋读书会`。这个快捷指令让第一位提出方案并在最后汇总，第二位复核。把要用的材料写进共同目标，后台分工不会自动带上聊天记录。

两个模型都只有 0.5B 参数，适合短对话。它们可能多写其他分工的内容、编造待办或漏掉限制条件。汇总可能重复这些错误，请对照原始资料核实。两个模型同时推理会增加 CPU 和内存占用。

## 端口和数据

小屋默认在 [127.0.0.1:4876](http://127.0.0.1:4876/) 打开。每个模型使用系统分配的独立临时端口和访问密钥。所有服务只监听 `127.0.0.1`。如 4876 被占用，启动器会提示并退出，不接管该端口上的服务。

可在仓库根目录运行以下命令启动双模型，让系统分配空闲网页端口。去掉 `--duo` 即为单模型。省略 `--open` 时，按终端显示的网址手动打开。

```powershell
node next/local-ai.mjs --duo --port 0 --open
```

默认使用当前 Windows 用户目录下的 `.bothouse-next\local-ai\house\house.sqlite`。这间小屋与普通预览分开保存。用 `--data "D:\我的小屋"` 可以指定另一处个人数据目录。请勿让两个运行中的小屋共用同一份数据库。此入口不会加载个人配置、其他模型或登录过的 CLI。

## 下载来源与缓存

文件保存在 `%USERPROFILE%\.bothouse-next\local-ai\cache`。更换 `--data` 不影响缓存。

| 官方文件 | 大小 | SHA-256 |
| --- | ---: | --- |
| [llama.cpp b13363 Windows x64 CPU](https://github.com/ggml-org/llama.cpp/releases/download/b13363/llama-b13363-bin-win-cpu-x64.zip) | 27,445,877 字节 | `438b81210d0672c125bbe039350db7fc54b83bdfad95c5579111e29637a20d6b` |
| [Qwen2.5 0.5B Instruct Q4_K_M](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf) | 491,400,032 字节 | `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db` |
| [OpenBMB MiniCPM4 0.5B QAT Int4](https://huggingface.co/openbmb/MiniCPM4-0.5B-QAT-Int4-GGUF/resolve/4d70679dbea99c0dfa7bef0c6fa1bffc25997246/MiniCPM4-0.5B-QAT-Int4_gptq_aware_q4_0.gguf) | 265,307,040 字节 | `fa4ad3f448355578ce5e4021204be319e5a3cb665fb173607f92bc139c96a290` |

下载中断可以重新启动。未完成的 `.part` 文件不会被加载。如果提示缓存校验失败，把提示中指明的文件移到其他位置，再重新启动。也可以在联网电脑上从表中链接下载原文件，保留文件名并复制到缓存目录。启动器用 Windows 自带的 `tar.exe` 从已校验的压缩包还原推理程序。
