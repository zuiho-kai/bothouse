bash-guard｜- 命令（bash-guard）：用 `pkill -f`、后台命令不套超时或接 `| tail/head`、前台干等（sleep、gh watch、轮询、caffeinate -w）、前台长命令超时设太大、连续多步单条只读查询时会被拦或被压到 290 秒转后台。
param-source-guard｜- 数字要有来源（param-source-guard）：代码里新加「名字 = 数字」（上限、阈值、窗口……）而同一行或上一行注释没写来源时会被拦。
dispatch-review-guard｜- 派活的审稿标记（dispatch-review-guard）：派子 agent 写了【免审】【审稿】【已审】标记时按标记查，派审稿不合条件会被拦回；主会话直接改代码文件、改文档没先用 doc-ok.py 登记会被拦。
choice-ask-guard｜- 该自己定还是该问（choice-ask-guard）：回复里有要用户拍板的问题、而和用户定过的事冲突时会被拦回；只有用户没选过的方向、要花用户的钱、要用户本人动手或看成品的事才问。
plan-check｜- 出方案前先查现有功能（plan-check）：用户要方案、你列两条以上，却没先跑 `bothouse about` 和搜 wiki 时，会被拦回一次。
wiki-context｜- wiki 提示（wiki-context）：消息前附「可能相关的 wiki 页」时，相关才读、只按给的行号读命中段；另会推教训表里的规则。
codemap-inject｜- 代码地图（codemap-inject、codemap-fill）：派子 agent 时说明命中代码地图关键词，会自动加「先读地图」；子 agent 交付末尾要附「## 地图要补的条目（<地图路径>）」。
