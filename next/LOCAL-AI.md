# 在 Windows 上用本机 AI 聊天

在 Windows x64 电脑上安装 [Node.js 24.5 或更新版本](https://nodejs.org/zh-cn/download/) 的 x64 版。双击 [Start-Local-AI.cmd](Start-Local-AI.cmd)，等待浏览器打开小屋。模型在这台电脑的 CPU 上运行，不需要账号、API 密钥或显卡。普通 [Start.cmd](Start.cmd) 不会下载模型。

首次启动会从下方两个官方地址下载约 **519 MB**。请预留至少 650 MB 空间。启动窗口会显示下载进度，每次启动都会校验压缩包和模型的 SHA-256。缓存完整后，可以断网使用。

1. 在小屋确认默认模型是 `Qwen-local`。选小雨，发送 `/记住 星海端口=3100`。
2. 问“现在星海端口是多少？只回答数字。”再发送 `/记住 星海端口=4287`，重新问一次。可用 `/查 星海端口` 直接核对当前记录。
3. 保持启动窗口开启。结束时回到这个窗口按回车或 Ctrl+C。本次启动的小屋和模型会一起停止。仅关闭浏览器标签页会保留服务。

这是一个 0.5B 小模型，适合短对话。复杂推理、长资料或多条相近约定可能出现错误。重要结论请核对原始资料。

## 端口和数据

小屋默认在 [127.0.0.1:4876](http://127.0.0.1:4876/) 打开。模型使用另一个由系统临时分配的本机端口，每次启动生成临时访问密钥。两个服务都只监听 `127.0.0.1`。如 4876 被占用，启动器会提示并退出，不接管该端口上的服务。

可在仓库根目录用以下命令让系统分配空闲网页端口。省略 `--open` 时，按终端显示的网址手动打开。

```powershell
node next/local-ai.mjs --port 0 --open
```

默认使用当前 Windows 用户目录下的 `.bothouse-next\local-ai\house\house.sqlite`。这间小屋与普通预览分开保存。用 `--data "D:\我的小屋"` 可以指定另一处个人数据目录。请勿让两个运行中的小屋共用同一份数据库。此入口不会加载个人配置、其他模型或登录过的 CLI。

## 下载来源与缓存

文件保存在 `%USERPROFILE%\.bothouse-next\local-ai\cache`。更换 `--data` 不影响缓存。

| 官方文件 | 大小 | SHA-256 |
| --- | ---: | --- |
| [llama.cpp b13363 Windows x64 CPU](https://github.com/ggml-org/llama.cpp/releases/download/b13363/llama-b13363-bin-win-cpu-x64.zip) | 27,445,877 字节 | `438b81210d0672c125bbe039350db7fc54b83bdfad95c5579111e29637a20d6b` |
| [Qwen2.5 0.5B Instruct Q4_K_M](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf) | 491,400,032 字节 | `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db` |

下载中断可以重新启动。未完成的 `.part` 文件不会被加载。如果提示缓存校验失败，把提示中指明的文件移到其他位置，再重新启动。也可以在联网电脑上从表中链接下载原文件，保留文件名并复制到缓存目录。启动器用 Windows 自带的 `tar.exe` 从已校验的压缩包还原推理程序。
