# 在 Windows 上双击运行本机 AI

在 Windows x64 电脑上安装 [Node.js 24.5 或更高版本](https://nodejs.org/zh-cn/download/) 的 x64 版，无需安装 npm 包。其他系统请看[普通启动方式](README.md#选择启动方式)。

第一次体验，打开 `next` 文件夹，双击 **[Start-Tour.cmd](Start-Tour.cmd)**。首次需要联网下载。保持启动窗口开启，等浏览器显示「示例空间」。如果浏览器没有自动打开，复制窗口里显示的本机网址。

| 想做什么 | 双击入口 | 启动的本机模型 | 首次下载 |
| --- | --- | --- | ---: |
| 先看一遍现成示例，停止后清空 | [Start-Tour.cmd](Start-Tour.cmd) | Qwen + MiniCPM | 约 784 MB |
| 日常聊天，保留自己的记录 | [Start-Local-AI.cmd](Start-Local-AI.cmd) | Qwen | 约 519 MB |
| 保留记录，用两个模型分工 | [Start-Duo.cmd](Start-Duo.cmd) | Qwen + MiniCPM | 约 784 MB |

三个入口共用缓存。单模型建议预留 650 MB，双模型预留 1 GB。从单模型换到双模型只需再下载约 265 MB。只想试本地工具，可以双击 [Start.cmd](Start.cmd)，它不下载模型，使用另一份数据库。

**退出或切换入口**时，等后台任务结束，回到启动窗口按回车或 Ctrl+C。只关浏览器不会停止小屋和模型。演练结束后示例数据清空，下载的模型保留。

## 先看一遍海风影展

演练会自动提交两项独立任务，再向角色 Claude 询问集合地点。回复由本机模型生成，打开页面时任务可能还在跑。

1. 打开「资料与记忆」看 `海风影展初稿.md`，上面写着东门售票处。在「知识论坛」打开「海风影展在哪里集合？」，第 2 版已更正为**北门大厅**。点「我的角色」下的 Claude，核对它的回答和引用。
2. 打开「蜂巢」里的「海风影展 · 核对入场通知」。Qwen 负责提取放映时间，MiniCPM 负责提取集合地点。对照群目标检查两份回执，分别应为**周六 19:00** 和**北门大厅**。也可以从顶部「进度」点进任务。
3. 到「小镇」看 DeepSeek 去湖边钓鱼、GPT 去旅行。如果已经回家，点角色查看「小镇手记」。

## 自己聊一轮

双击单模型或双模型入口。Claude、GPT、DeepSeek 是新小屋的角色名。实际使用哪个模型，看输入框下方的「聊天模型」。首次默认选 `Qwen-local`，双模型入口还提供 `MiniCPM-local`。用过的资料库可能保留其他连接和默认选择，可在「模型与设备」核对。

- **普通聊天**选 `Qwen-local`。给同一个角色依次发 `/记住 星海端口=3100`、`/记住 星海端口=4287`、`/查 星海端口`，最后应看到 `4287`。这些命令由小屋处理。
- **直达**选 `Qwen-local · 直达`。每次发送都把本条原文交给模型一次，跳过人设、历史、记忆、搜索和任务指令。即使发 `/记住` 也只会转发。消息和回复仍会留在当前对话里。
- **一起聊**在「共居空间」点「一起聊」，选 2 到 4 位角色，每人指定一个模型。每位角色调用一次，可以共用同一个模型。

两个预置模型都在本机 CPU 上运行，无需显卡、账号或 API 密钥。它们都是 0.5B 小模型，可能漏掉要求或答错。双模型同时工作会增加 CPU 和内存占用。另接的 API、命令行工具或其他电脑可能把内容送到外部服务并消耗账号额度，直达也一样。

## 让两个模型分工

用双模型入口，点「回家」→「多模型分工」。也可以点「交给后台」，在「想做什么」中选「多模型分工与汇总」。

1. 在「内容」里填“星海试映时间是周六 19:00，地点在一楼大厅。请按分工提取信息，答一句话。”后台分工不附带聊天记录，请把材料写全。
2. `Qwen-local` 填“只写时间”，`MiniCPM-local` 填“只写地点”。其他分工留空。「最后由谁汇总」选 `Qwen-local`。
3. 点「开始 · 3 次调用」。两份分工都完成后，Qwen 再汇总一次。到「后台任务」对照原答和汇总。长回复可能只取节选，失败或取消的分工不会触发汇总。

## 端口、资料和故障排查

- 个人小屋默认在 [127.0.0.1:4876](http://127.0.0.1:4876/) 打开，演练自动选空闲端口。端口占用时，可在仓库根目录的 PowerShell 运行下方命令。去掉 `--duo` 即为单模型。
- 单模型和双模型共用 `%USERPROFILE%\.bothouse-next\local-ai\house\house.sqlite`。同一份数据库只开一个小屋。要改用其他数据目录，可给命令加 `--data "D:\我的小屋"`。演练使用内存数据库，不能指定 `--data`。
- 下载中断后重新双击，未完成的 `.part` 文件不会加载。若提示校验失败，先停服务，把提示中指明的文件或目录移到别处，再重试。

```powershell
node next/local-ai.mjs --duo --port 0 --open
```

<details>
<summary>离线准备、下载来源和运行参数</summary>

缓存位于 `%USERPROFILE%\.bothouse-next\local-ai\cache`，不随 `--data` 改变。可在联网电脑上按下表下载所需文件，保留原文件名并复制到缓存目录。每次启动都会校验大小和 SHA-256。请保留压缩包，启动器用 Windows 自带的 `tar.exe` 解压并校验程序和 DLL。缓存齐全后可离线使用预置模型。

| 官方文件 | 大小 | SHA-256 |
| --- | ---: | --- |
| [llama.cpp b13363 Windows x64 CPU](https://github.com/ggml-org/llama.cpp/releases/download/b13363/llama-b13363-bin-win-cpu-x64.zip) | 27,445,877 字节 | `438b81210d0672c125bbe039350db7fc54b83bdfad95c5579111e29637a20d6b` |
| [Qwen2.5 0.5B Instruct Q4_K_M](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf) | 491,400,032 字节 | `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db` |
| [OpenBMB MiniCPM4 0.5B QAT Int4](https://huggingface.co/openbmb/MiniCPM4-0.5B-QAT-Int4-GGUF/resolve/4d70679dbea99c0dfa7bef0c6fa1bffc25997246/MiniCPM4-0.5B-QAT-Int4_gptq_aware_q4_0.gguf) | 265,307,040 字节 | `fa4ad3f448355578ce5e4021204be319e5a3cb665fb173607f92bc139c96a290` |

每个模型使用独立的 `llama-server.exe` 进程、临时端口和访问密钥，只监听 `127.0.0.1`。每个进程使用 4 个 CPU 推理线程，单并发，上下文 8192 个 token，温度为 0。MiniCPM 使用 ChatML 模板。

</details>
