# 按需上下文与心跳检查

这三个入口均需显式启用：Codex 技能索引、工具与 hook 的精简规则块、定时心跳检查。部署侧维护具体分类、规则全文和职责检查脚本。

## Codex 技能索引

在角色的 `[projects.agent.options]` 中配置：

```toml
skills_layered = true
skills_layered_index = "/path/to/skills/INDEX.md"
```

新会话读取索引成功后，桥将其加入首轮前言，并通过 `skills.include_instructions=false` 关闭原生完整技能目录注入。索引应提供意图到分类文件的映射；分类文件列出原始 `SKILL.md` 路径。点名技能可直接查原路径，跨类任务可组合多个分类。索引中的相对路径以索引所在目录为基准。

索引未配置、不可读或为空时保留原生目录。索引是否完整由部署侧核对；桥不复制技能、不改变权限。已有会话不迁移。回退时关闭 `skills_layered`，再开新会话。

## 精简生成规则

对已启用工具或 hook 的角色，在各自 setup 命令中加 `--rules-mode compact`：

```sh
bothouse setup tools on --agent codex --work-dir /path/to/role --rules-mode compact
bothouse setup hooks on --cli codex --work-dir /path/to/role --rules-mode compact
```

`on` 会启用所选项目；如需保持已有集合，先查 `status`，用 `--only` 指定原集合。精简模式将工具命令放入 `tool-rules.<lang>.md`，hook 细则沿用 `hook-rules.<lang>.md`；角色规则中保留定位入口、启用项及禁止绕过检查和仅真人可授权开关的约束。

生成块里的模式标记使后续默认 setup 和 hook 刷新保持精简。回退时显式传 `--rules-mode full`。角色自己维护的授权边界、硬约束和项目规则仍须常驻或有明确的必读入口。

## 心跳前置检查

在角色的 `[projects.heartbeat]` 中指定只读检查命令：

```toml
check = "python3 /path/to/check_responsibilities.py"
```

定时心跳在创建会话和写入历史前执行检查：成功且 stdout 为空时跳过；有输出时照常运行，每拍都检查，不对相同输出去重；检查失败或未配置时照常巡检。命令在角色工作目录执行，超时沿用 `timeout_mins`。stdout 只作门控，不进入模型提示。

检查脚本须覆盖该角色的真实职责，包括未完成工作、交回、阻塞、工作区进展及时间到期；不能仅比较任务板是否变化。手动触发和真人消息仍走原入口。回退时移除 `check`；不必删除会话或历史。
