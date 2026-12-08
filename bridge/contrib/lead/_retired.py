"""停用的旧命令 ws-handoff / ws-up / ws-forward / ws-pass：只说改用 th 的哪条，退出码 2，不转调。"""
import sys

USE = {
    "ws-handoff": 'th give --notes <任务文件> --short <活名> "<一句话任务>"',
    "ws-handoff --resume": 'th again <编号> "<话>"',
    "ws-up": "th back --id <编号> --file <交回文件>",
    "ws-up --ask": "th ask --id <编号> --file <问题文件>",
    "ws-forward": 'th say <编号> "<话>"；打回用 th no <编号> "<哪条没过、要补什么>"',
    "ws-pass": 'th ok <编号> "<逐条：哪条过了、证据是什么>" [<成品路径>…]',
}


def main(name, argv):
    use = next((USE[k] for k in (f"{name} {a}" for a in argv) if k in USE), USE[name])
    print(f"{name} 已停用，改用 {use}", file=sys.stderr)
    sys.exit(2)
