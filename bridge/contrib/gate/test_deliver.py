"""#1904 成品活「样 → 全量」：没有用户认可进不了全量；认可只追加；记录格式是定死的（桥注入、对照件检查都读它）。
对照件：board compare 起干净模型只喂用户原话、原件或认可样、成品；exit_check 是交给用户的出口共用的判断。模型用假的 claude 顶替。
用户原话（2026-11-23）：「先交一小段让你点头，你认了才铺开整版。……你点过头的东西记下来，新会话也自动带上，不许改动。」
跑：python3 -I test_deliver.py"""
import hashlib, json, os, subprocess, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
TMP = tempfile.mkdtemp(prefix="board-deliver-")
os.environ.update(BOARD_DIR=TMP, GATE_SETUP_DIR=TMP, CC_BIN="/usr/bin/false",  # 隔离：不读写真实数据目录、不调桥
                  CC_CONFIG_PATH=os.path.join(TMP, "config.toml"), GATE_TRIALS_LOG=os.path.join(TMP, "gate-trials.tsv"),
                  GATE_TRIALS_REGISTRY=os.path.join(TMP, "gate-trials.json"), CC_AGENT="claudecode")
sys.path.insert(0, str(HERE))
import board  # noqa: E402
import deliver  # noqa: E402

MAIN, OTHER, WS = "discord:1560508467733860372", "discord:1561556710097952888", "discord:1563964848755314753"
ITEMS = [
    {"id": 1904, "what": "宣传片 v9", "short": "宣传片", "where": "-", "status": "进行中", "who": "工作区1C酱",
     "at": "11-23 10:00", "chat": MAIN, "sk": WS, "ch": WS.split(":")[1], "ws": WS},
    {"id": 1905, "what": "封面图", "short": "封面图", "where": "-", "status": "进行中", "who": "橘", "at": "11-23 10:05",
     "chat": MAIN, "sk": MAIN, "ch": MAIN.split(":")[1]},
]
KEYS = {"id", "title", "chat", "stage", "product", "refs", "approvals", "compares"}
DIFFS = ["片头比原件慢半拍", "字幕颜色原件是白的、成品偏黄", "结尾少了原件最后一个镜头"]
# 假的 claude：记下收到的参数和输入，回一条 stream-json 的 result；旁边有 fail 文件就当模型出错
FAKE_CLAUDE = r'''
import json, sys
from pathlib import Path
d = Path(sys.argv[0]).parent
(d / "argv.json").write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
(d / "stdin.json").write_text(sys.stdin.read(), encoding="utf-8")
if (d / "fail").exists():
    sys.stderr.write("API Error: overloaded\n"); sys.exit(1)
print(json.dumps({"type": "system", "subtype": "init"}))
said = json.loads((d / "said.json").read_text()) if (d / "said.json").exists() else []
print(json.dumps({"type": "result", "result": json.dumps({"diffs": json.loads((d / "diffs.json").read_text()), "said": said}), "total_cost_usd": 0.01}))
'''
BIN = Path(TMP, "bin")


def run(*args, key=MAIN):
    env = dict(os.environ, CC_SESSION_KEY=key, PATH=f"{BIN}:{os.environ.get('PATH', '')}")
    return subprocess.run([sys.executable, "-I", str(HERE / "board.py"), *args], capture_output=True, text=True, env=env, timeout=60)


def record(nid):
    return json.loads(Path(TMP, "deliver", f"{nid}.json").read_text(encoding="utf-8"))


class Deliver(unittest.TestCase):
    def setUp(self):
        for f in Path(TMP, "deliver").glob("*"):
            f.unlink()
        Path(TMP, "board.jsonl").write_text("".join(json.dumps(i, ensure_ascii=False) + "\n" for i in ITEMS), encoding="utf-8")
        self.sample = Path(TMP, "sample.mp4")
        self.sample.write_bytes(b"sample-15s")
        self.ref = Path(TMP, "ref.mp4")
        self.ref.write_bytes(b"original")
        BIN.mkdir(exist_ok=True)
        for f in BIN.glob("*"):
            f.unlink()
        (BIN / "claude").write_text(f"#!{sys.executable}\n" + FAKE_CLAUDE, encoding="utf-8")
        (BIN / "claude").chmod(0o755)
        (BIN / "diffs.json").write_text(json.dumps(DIFFS), encoding="utf-8")
        self.orig = Path(TMP, "orig.md")
        self.orig.write_text("原件正文：开头一句话点题，白色字幕。", encoding="utf-8")
        self.made = Path(TMP, "made.md")
        self.made.write_text("成品正文：开头绕了三句才点题，黄色字幕。", encoding="utf-8")

    def fed(self):
        """假 claude 收到的：(命令行参数, 喂进去的全部文字, 内容块类型列表)。"""
        msg = json.loads((BIN / "stdin.json").read_text(encoding="utf-8"))["message"]["content"]
        return (json.loads((BIN / "argv.json").read_text(encoding="utf-8")),
                "\n".join(c.get("text", "") for c in msg), [c["type"] for c in msg])

    def test_full_refused_without_approval(self):
        r = run("stage", "1904", "全量")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("还不能铺开全量", r.stderr)
        self.assertIn("board approve 1904", r.stderr)  # 拒绝的话里带下一步怎么做
        self.assertFalse(Path(TMP, "deliver", "1904.json").exists())  # 被拒不留记录
        self.assertEqual(run("stage", "1904", "样", "--product", str(self.sample)).returncode, 0)
        r = run("stage", "1904", "全量")  # 登记了样、还没认可：照样拒，阶段不变
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual(record(1904)["stage"], "样")

    def test_full_allowed_after_approval(self):
        run("stage", "1904", "样", "--product", str(self.sample), "--ref", str(self.ref))
        r = run("approve", "1904", "--file", str(self.sample), "--quote", "可以，就照这个铺开", "--locked", "开头三秒", "--locked", "配音")
        self.assertEqual(r.returncode, 0, r.stderr)
        r = run("stage", "1904", "全量", "--product", "https://example.com/full.mp4")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("全量", r.stdout)
        rec = record(1904)
        self.assertEqual((rec["stage"], rec["product"]), ("全量", "https://example.com/full.mp4"))
        self.assertEqual(rec["refs"], [str(self.ref.resolve())])  # 没再给 --ref，原件留着

    def test_record_format(self):
        run("stage", "1904", "样", "--product", str(self.sample), "--ref", str(self.ref), "--ref", "https://example.com/ref")
        run("approve", "1904", "--file", str(self.sample), "--quote", "可以", "--locked", "开头三秒")
        deliver.add_compare(1904, str(self.sample), str(self.ref), ["片头慢半拍", "字幕颜色偏黄", "结尾少一个镜头"])
        rec = record(1904)
        self.assertEqual(set(rec), KEYS)
        self.assertEqual((rec["id"], rec["title"], rec["chat"], rec["stage"]), ("1904", "宣传片", MAIN, "样"))  # chat = 条目所属频道
        self.assertEqual(rec["product"], str(self.sample.resolve()))
        self.assertEqual(rec["refs"], [str(self.ref.resolve()), "https://example.com/ref"])
        a = rec["approvals"][0]
        self.assertEqual(set(a), {"file", "sha256", "quote", "at", "locked"})
        self.assertEqual((a["file"], a["quote"], a["locked"]), (str(self.sample.resolve()), "可以", ["开头三秒"]))
        self.assertEqual(a["sha256"], hashlib.sha256(b"sample-15s").hexdigest())
        c = rec["compares"][0]
        self.assertEqual(set(c), {"product", "sha256", "against", "diffs", "said", "at"})
        self.assertEqual((c["against"], len(c["diffs"]), c["sha256"]), (str(self.ref.resolve()), 3, a["sha256"]))
        from datetime import datetime
        for at in (a["at"], c["at"]):
            self.assertIsNotNone(datetime.fromisoformat(at).tzinfo)  # ISO 时间，带时区
        self.assertEqual(json.loads(run("deliver", "1904").stdout), rec)  # board deliver 打印的就是这份记录
        self.assertEqual(deliver.load(1904), rec)
        self.assertIsNone(deliver.load(1905))

    def test_chat_is_item_owner(self):
        run("stage", "1905", "样")  # 所属频道就是条目的归属 chat（board.channel_of，#2010 起不再退到 sk、ch）
        self.assertEqual(record(1905)["chat"], MAIN)
        self.assertEqual(record(1905)["chat"], board.channel_of(ITEMS[1]))

    def test_approvals_append_only(self):
        run("approve", "1904", "--file", str(self.sample), "--quote", "可以")
        run("approve", "1904", "--file", "https://example.com/sample2", "--quote", "这版也行")
        rec = record(1904)
        self.assertEqual([a["quote"] for a in rec["approvals"]], ["可以", "这版也行"])
        self.assertEqual(rec["approvals"][1]["sha256"], "")  # 链接不记指纹
        self.assertEqual(deliver.latest_approval(1904)["quote"], "这版也行")
        self.assertEqual(deliver.latest_approval(rec), rec["approvals"][-1])
        self.assertIsNone(deliver.latest_approval(1905))
        for bad in ([], [dict(rec["approvals"][0], quote="改过的话"), rec["approvals"][1]]):  # 删、改都不让写
            with self.assertRaises(deliver.Refused):
                deliver.save(dict(rec, approvals=bad))
        self.assertEqual(record(1904), rec)

    def test_approve_needs_real_file_and_quote(self):
        for args in (("--file", str(self.sample)), ("--quote", "可以"), ("--file", str(Path(TMP, "nope.mp4")), "--quote", "可以"),
                     ("--file", str(self.sample), "--quote", "  ")):
            r = run("approve", "1904", *args)
            self.assertNotEqual(r.returncode, 0, args)
            self.assertTrue(r.stderr.strip())
        self.assertFalse(Path(TMP, "deliver", "1904.json").exists())

    def test_unknown_item_and_stage(self):
        self.assertIn("没有 #7", run("stage", "7", "样").stderr)
        self.assertNotEqual(run("stage", "1904", "半成品").returncode, 0)
        self.assertNotEqual(run("deliver", "1905").returncode, 0)  # 没登记过

    def test_other_channel_cannot_write(self):
        r = run("stage", "1905", "样", key=OTHER)  # 别的频道派的活，这里不改（#836）
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("到那边处理", r.stderr)
        self.assertEqual(run("stage", "1904", "样", key=WS).returncode, 0)  # 干这件活的工作区可以

    # ---- 对照件（用户 11-23 认可「交之前，由一个只拿到你原话和原件的新人，把成品和原件并排比一遍，写出最大的三处差别，跟成品一起交给你」）----
    def test_compare_feeds_only_quote_ref_product(self):
        run("stage", "1904", "样", "--product", str(self.made), "--ref", str(self.orig))
        r = run("compare", "1904", "--quote", "照着原件写，一个字都别多")
        self.assertEqual(r.returncode, 0, r.stderr)
        for d in DIFFS:
            self.assertIn(d, r.stdout)  # 三处差别打出来，发成品时带上
        argv, text, kinds = self.fed()
        self.assertEqual(argv[argv.index("--tools") + 1], "")  # 干净模型：不带工具、不读设置
        self.assertEqual(argv[argv.index("--setting-sources") + 1], "")
        self.assertIn("--strict-mcp-config", argv)
        for want in ("照着原件写，一个字都别多", "原件正文：开头一句话点题", "成品正文：开头绕了三句才点题"):
            self.assertIn(want, text)
        self.assertNotIn("宣传片", text)  # 活名、任务板上派活人写的话都不喂
        self.assertEqual(kinds, ["text", "text", "text"])  # 原话、原件、成品，各一块
        c = record(1904)["compares"][-1]
        self.assertEqual(set(c), {"product", "sha256", "against", "diffs", "said", "at"})
        self.assertEqual((c["product"], c["against"], c["diffs"]), (str(self.made.resolve()), str(self.orig.resolve()), DIFFS))
        self.assertEqual(c["sha256"], hashlib.sha256(self.made.read_bytes()).hexdigest())

    def test_compare_quote_from_handoff_and_approval(self):
        notes = Path(TMP, "handoff.md")
        notes.write_text("# 交接\n## 用户原话\n- 「照抄他，学他」\n## 总目标\n派活人自己写的目标\n", encoding="utf-8")
        Path(TMP, "board.jsonl").write_text(json.dumps(dict(ITEMS[0], where=str(notes)), ensure_ascii=False) + "\n", encoding="utf-8")
        run("approve", "1904", "--file", str(self.orig), "--quote", "可以，就照这个铺开")
        run("stage", "1904", "全量", "--product", str(self.made))
        r = run("compare", "1904")  # 不写 --quote：交接「用户原话」节和认可时的原话都算
        self.assertEqual(r.returncode, 0, r.stderr)
        _, text, _ = self.fed()
        self.assertIn("照抄他，学他", text)
        self.assertIn("可以，就照这个铺开", text)
        self.assertNotIn("派活人自己写的目标", text)
        self.assertIn("用户认可过的样品", text)  # 没有原件：对着最新认可的那份比
        self.assertEqual(record(1904)["compares"][-1]["against"], str(self.orig.resolve()))

    def test_compare_image_goes_in_as_image_block(self):
        png = Path(TMP, "cover.png")
        png.write_bytes(b"\x89PNG\r\n\x1a\n-cover")
        blocks = deliver._material("成品", str(png))
        self.assertEqual([b["type"] for b in blocks], ["text", "image"])
        self.assertEqual(blocks[1]["source"]["media_type"], "image/png")
        with self.assertRaises(deliver.Refused):
            deliver._material("原件", "https://example.com/ref.png")  # 干净模型不带工具，打不开链接
        blob = Path(TMP, "deck.pptx")
        blob.write_bytes(b"PK\x03\x04\xff\xfe\x00binary")
        with self.assertRaises(deliver.Refused):
            deliver._material("成品", str(blob))

    def test_compare_refusals_record_nothing(self):
        self.assertIn("还没有交付记录", run("compare", "1904", "--quote", "照原件").stderr)
        run("stage", "1904", "样", "--product", str(self.made))
        r = run("compare", "1904", "--quote", "照原件")  # 没原件、没认可样：没东西可比
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("一句问话", r.stderr)
        run("stage", "1904", "样", "--ref", str(self.orig))
        r = run("compare", "1904")  # 没有用户原话
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("--quote", r.stderr)
        (BIN / "fail").write_text("1")
        r = run("compare", "1904", "--quote", "照原件")  # 模型没比成：不编差别
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("没比成", r.stderr)
        (BIN / "fail").unlink()
        (BIN / "diffs.json").write_text("[]")
        self.assertNotEqual(run("compare", "1904", "--quote", "照原件").returncode, 0)  # 模型没写出差别
        self.assertEqual(record(1904)["compares"], [])
        self.assertNotEqual(run("compare", "1905", "--quote", "照原件", key=OTHER).returncode, 0)  # 别的频道的活不在这里比

    def test_exit_check(self):
        other = Path(TMP, "notes.txt")
        other.write_text("随手发的文件", encoding="utf-8")
        self.assertEqual(deliver.exit_check([str(other)], "看一下"), ([], []))  # 没登记的文件不管
        run("stage", "1904", "样", "--product", str(self.made))
        problems, passed = deliver.exit_check([str(self.made)], "做好了")  # 没原件没认可样：只许带一句问话
        self.assertEqual((len(problems), passed), (1, []))
        self.assertIn("问话", problems[0])
        self.assertEqual(deliver.exit_check([str(self.made)], "先出了开头十秒，是这个感觉吗？"), ([], []))
        run("stage", "1904", "样", "--ref", str(self.orig))
        problems, passed = deliver.exit_check([str(self.made)], "先出了开头十秒，是这个感觉吗？")  # 有原件：问话不顶用，要对照件
        self.assertEqual(passed, [])
        self.assertIn("board compare 1904", problems[0])
        self.assertEqual(run("compare", "1904", "--quote", "照原件").returncode, 0)
        problems, passed = deliver.exit_check([str(self.made)], "做好了")
        self.assertEqual(problems, [])
        self.assertEqual((passed[0]["id"], passed[0]["compare"]["diffs"]), ("1904", DIFFS))
        self.assertFalse(deliver.carried("做好了", passed[0]["compare"]))
        self.assertTrue(deliver.carried("做好了\n" + passed[0]["text"], passed[0]["compare"]))
        self.assertEqual(deliver.exit_check([], "做好了", nid=1904)[1][0]["file"], str(self.made.resolve()))  # ws-pass 按任务号查
        self.assertEqual(deliver.exit_check([], "做好了", nid=1905), ([], []))
        self.made.write_text("成品改过一版", encoding="utf-8")  # 成品换了：旧对照件作废
        problems, passed = deliver.exit_check([str(self.made)], "做好了")
        self.assertEqual(passed, [])
        self.assertIn("没有对照件", problems[0])
        self.assertIn("没有对照件", deliver.exit_check([], "做好了", nid=1904)[0][0])

    def test_hit_diffs_block(self):
        """#2225 用户 12-01「你都知道问题了，你妈还搞」：比出的差别落在用户点名的东西上，出口一律拦，用户认可了这份才放。"""
        run("stage", "1904", "样", "--product", str(self.made), "--ref", str(self.orig))
        (BIN / "said.json").write_text(json.dumps(["", "标题要像贴吧那样", ""]), encoding="utf-8")
        self.assertEqual(run("compare", "1904", "--quote", "标题要像贴吧那样").returncode, 0)
        self.assertEqual(record(1904)["compares"][-1]["said"], ["", "标题要像贴吧那样", ""])
        problems, passed = deliver.exit_check([str(self.made)], "做好了")
        self.assertEqual(passed, [])
        self.assertIn("用户点名", problems[0])
        self.assertIn(DIFFS[1], problems[0])
        self.assertNotIn(DIFFS[0], problems[0])  # 原话没点到的差别不拦
        run("approve", "1904", "--file", str(self.made), "--quote", "就这样，可以")  # 用户看过明说就这样
        self.assertEqual(deliver.exit_check([str(self.made)], "做好了")[0], [])
        self.made.write_text("又改了一版", encoding="utf-8")  # 认的是上一份，这份没认过
        self.assertEqual(run("compare", "1904", "--quote", "标题要像贴吧那样").returncode, 0)
        self.assertIn("用户点名", deliver.exit_check([str(self.made)], "做好了")[0][0])

    def test_sample_ask_reaches_user(self):
        """#2422：样还没认过，拿去问用户认不认（带问话、带全部差别）要能发出去，不然永远等不到 board approve。"""
        run("stage", "1904", "样", "--product", str(self.made), "--ref", str(self.orig))
        (BIN / "said.json").write_text(json.dumps(["", "标题要像贴吧那样", ""]), encoding="utf-8")
        self.assertEqual(run("compare", "1904", "--quote", "标题要像贴吧那样").returncode, 0)
        ask = "设计稿出来了，和原件最大的差别：" + "；".join(DIFFS) + "。这样行吗？"
        problems, passed = deliver.exit_check([str(self.made)], ask)
        self.assertEqual(problems, [])
        self.assertEqual(len(passed), 1)
        self.assertIn("用户点名", deliver.exit_check([str(self.made)], "这样行吗？")[0][0])  # 没带上差别：拦
        self.assertIn("用户点名", deliver.exit_check([str(self.made)], "设计稿：" + "；".join(DIFFS))[0][0])  # 没问话：拦
        self.assertIn("用户点名", deliver.exit_check([str(self.made)], "？", nid=1904)[0][0])  # 工作区交回照旧拦

    def test_old_compare_without_said_is_stale(self):
        """#2225 以前的对照件没有 said，分不出落没落在用户点名的东西上：当没比过，重比。"""
        run("stage", "1904", "样", "--product", str(self.made), "--ref", str(self.orig))
        rec = record(1904)
        rec["compares"] = [{"product": str(self.made.resolve()), "sha256": deliver.sha256_of(str(self.made)),
                            "against": str(self.orig.resolve()), "diffs": DIFFS, "at": "2026-11-30T10:00:00+09:00"}]
        Path(TMP, "deliver", "1904.json").write_text(json.dumps(rec, ensure_ascii=False), encoding="utf-8")
        self.assertIn("没有对照件", deliver.exit_check([str(self.made)], "做好了")[0][0])

    def test_handback_block(self):
        """#2225 工作区交回前就比：没对照件当场比一次，差别落在用户点名的东西上退回；比不出放行。"""
        env = {"PATH": f"{BIN}:{os.environ.get('PATH', '')}"}
        old = os.environ.get("PATH", "")
        os.environ.update(env)
        try:
            self.assertEqual(deliver.handback_block(1904, [str(self.made)]), "")  # 没原件没认可样：不比，放行
            notes = Path(TMP, "handoff.md")
            notes.write_text("# 交接\n## 用户原话\n- 标题要像贴吧那样\n", encoding="utf-8")
            Path(TMP, "board.jsonl").write_text(json.dumps(dict(ITEMS[0], where=str(notes)), ensure_ascii=False) + "\n",
                                                encoding="utf-8")
            run("stage", "1904", "样", "--ref", str(self.orig))  # 像 #2223：只登记了原件，成品随交回带
            (BIN / "said.json").write_text(json.dumps(["标题要像贴吧那样", "", ""]), encoding="utf-8")
            why = deliver.handback_block(1904, [str(self.made)])
            self.assertIn("用户点名", why)
            self.assertIn(DIFFS[0], why)
            self.assertEqual(record(1904)["compares"][-1]["product"], str(self.made.resolve()))  # 当场比过，记下了
            self.made.write_text("成品修过：标题照贴吧写了", encoding="utf-8")
            (BIN / "said.json").write_text(json.dumps(["", "", ""]), encoding="utf-8")
            self.assertEqual(deliver.handback_block(1904, [str(self.made)]), "")  # 修完重比，没落在点名的东西上：放行
            self.made.write_text("再改一版", encoding="utf-8")
            (BIN / "fail").write_text("1")
            self.assertEqual(deliver.handback_block(1904, [str(self.made)]), "")  # 比不出：放行
        finally:
            os.environ["PATH"] = old

    def handoff_item(self, rows):
        """#1906：交接写了「原件」节的活（任务板路径栏是这份交接）。"""
        notes = Path(TMP, "handoff-1906.md")
        notes.write_text("# 秘封小样\n## 用户原话\n- 照原片做开头的手\n## 原件\n" + "".join(f"- {r}\n" for r in rows)
                         + "## 交回骨架\n- 原件=随便写的不算\n", encoding="utf-8")
        items = ITEMS + [{"id": 1906, "what": "秘封小样", "short": "秘封", "where": str(notes), "status": "已交回待验收",
                          "who": "工作区1橘", "at": "11-30 08:00", "chat": MAIN}]
        Path(TMP, "board.jsonl").write_text("".join(json.dumps(i, ensure_ascii=False) + "\n" for i in items), encoding="utf-8")

    def test_exit_check_unregistered_orig_section(self):
        """#2178 用户 11-30「为什么有问题你没发现，还是你没看」：#2172 交接写了原件节、没人登记，exit_check 当没登记放了行。"""
        table = Path(TMP, "手法总表.jpg")
        table.write_bytes(b"jpg")
        self.handoff_item([f"开头手：原件=视频片段（画的手从下方伸入）；我们=视频片段（同）；证据={table}；段=0:00–0:02"])
        problems, _ = deliver.exit_check([str(self.sample)], "第五版", nid=1906)  # 没登记：拦，给下一步
        self.assertEqual(len(problems), 1)
        self.assertIn("有原件没登记", problems[0])
        self.assertIn("board stage 1906", problems[0])
        self.assertEqual(deliver.exit_check([str(self.sample)], "第五版"), ([], []))  # 不知道是哪件活（主会话发附件）照旧不管
        self.assertEqual(deliver.register_handoff_refs(1906), [])  # 原件会动，节里只有一张图：不当原片登记
        run("stage", "1906", "样", "--product", str(self.sample), "--ref", str(table))  # 只登记了图：拦，要原片
        problems, _ = deliver.exit_check([str(self.sample)], "第五版", nid=1906)
        self.assertIn("原件是会动的，没登记原片", problems[0])
        gone = Path(TMP, "gone.mp4")
        run("stage", "1906", "样", "--ref", str(gone))  # 登记的原片不在本机（存储盒卡死）：拦，要先取回
        problems, _ = deliver.exit_check([str(self.sample)], "第五版", nid=1906)
        self.assertIn("原件不在本机", problems[0])
        run("stage", "1906", "样", "--ref", str(self.ref))  # 原片在本机了：还要对照件
        problems, _ = deliver.exit_check([str(self.sample)], "第五版", nid=1906)
        self.assertIn("没有对照件", problems[0])
        deliver.add_compare(1906, str(self.sample), str(self.ref), DIFFS)  # board compare 的结果（假媒体抽不了帧，直接记）
        problems, passed = deliver.exit_check([str(self.sample)], "第五版", nid=1906)  # 对过原片：放行，三处差别跟着走
        self.assertEqual(problems, [])
        self.assertEqual(passed[0]["compare"]["against"], str(self.ref.resolve()))

    def test_exit_check_orig_section_registered_at_handoff(self):
        """交活时按原件节登记（ws-handoff 调 register_handoff_refs）：本机原片登记上，成品没登记时拦着要登记成品。"""
        self.handoff_item([f"开头手：原件=视频片段；我们=视频片段；证据={self.ref}", f"标题：原件=原文；我们=原文；证据={self.orig}"])
        self.assertEqual(deliver.register_handoff_refs(1906), [str(self.ref), str(self.orig)])
        self.assertEqual(record(1906)["refs"], [str(self.ref.resolve()), str(self.orig.resolve())])
        self.assertIn("没登记成品", deliver.exit_check([], "第五版", nid=1906)[0][0])  # 只放行文字、成品没登记
        self.assertIn("没有对照件", deliver.exit_check([str(self.sample)], "第五版", nid=1906)[0][0])

    def test_exit_check_code_job_orig_section_not_gated(self):
        """原件节写的是现成实现（照现成代码改）：不是照原片做的成品活，不拦。"""
        self.handoff_item(["放行检查：原件=现成实现（deliver.py）；我们=现成实现（在它上面改）；证据=/tmp"])
        self.assertEqual(deliver.exit_check([], "改好了", nid=1906), ([], []))
        self.assertEqual(deliver.register_handoff_refs(1906), [])




# ---- #2287 交付前并排对照：默认全查、对照人换别家、只配一家、先只记录 ----
FAKE_CODEX = r"""
import json, sys
from pathlib import Path
d = Path(sys.argv[0]).parent
(d / "codex-argv.json").write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
sys.stdin.read()
out = sys.argv[sys.argv.index("-o") + 1]
Path(out).write_text(json.dumps({"diffs": json.loads((d / "diffs.json").read_text()), "said": ["", "", ""]}), encoding="utf-8")
"""


class ExitDefault(unittest.TestCase):
    def setUp(self):
        Deliver.setUp(self)
        Path(TMP, "config.toml").write_text("[exit_compare]\nenabled = true\n", encoding="utf-8")
        for f in ("gate-trials.tsv", "gate-trials.json"):
            Path(TMP, f).unlink(missing_ok=True)
        (BIN / "codex").write_text(f"#!{sys.executable}\n" + FAKE_CODEX, encoding="utf-8")
        (BIN / "codex").chmod(0o755)

    def tearDown(self):
        Path(TMP, "config.toml").unlink(missing_ok=True)

    def test_judge_scenarios(self):
        """判定模型和回复对账同一套选法（hooks/judge_model.pick）：用户填的优先，没填用 DS。"""
        have = lambda *bins: (lambda b: f"/x/{b}" if b in bins else None)
        ds = {"projects": [{"name": "p", "workspace_ds_provider": "ds",
                            "agent": {"providers": [{"name": "ds", "base_url": "u", "api_key": "k", "model": "guomo/deepseek-v4.1-flash"}]}}]}
        # 什么都没配：DeepSeek 官方
        self.assertEqual(deliver.judge_for("claudecode", {}, have("claude", "codex")), ("api", "deepseek-chat", False))
        # 配了 DS 工作区供应商：用它
        self.assertEqual(deliver.judge_for("claudecode", ds, have()), ("api", "guomo/deepseek-v4.1-flash", False))
        # 用户在本节指定模型：优先
        self.assertEqual(deliver.judge_for("claudecode", dict(ds, exit_compare={"model": "my/m"}), have()), ("api", "my/m", False))
        # 别人只配了一家（DS），干活的也是 DS：同家干净会话，标同家
        self.assertEqual(deliver.judge_for("dsh", ds, have()), ("api", "guomo/deepseek-v4.1-flash", True))
        # 用户指定本机 CLI：用它；没装就没有对照人，不偷换别家
        self.assertEqual(deliver.judge_for("claudecode", {"exit_compare": {"judge": "codex"}}, have("codex")), ("codex", "", False))
        self.assertEqual(deliver.judge_for("claudecode", {"exit_compare": {"judge": "gemini"}}, have("claude", "codex")),
                         (None, "", False))

    def test_same_pick_as_reply_check(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("rc", str(HERE.parent / "hooks" / "reply-check.py"))
        rc = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(rc)
        for cfg in ({}, {"exit_compare": {"model": "a"}, "reply_check": {"model": "a"}}):
            self.assertEqual(rc.settings(cfg)[3], deliver.judge_for("claudecode", cfg, lambda b: None)[1])

    def test_off_by_default(self):
        Path(TMP, "config.toml").write_text("", encoding="utf-8")
        self.assertFalse(deliver.enabled())
        self.assertEqual(deliver.exit_check([str(self.made)], "交了"), ([], []))
        self.assertFalse(Path(TMP, "gate-trials.tsv").exists())

    def test_unregistered_product_observed_not_blocked(self):
        problems, passed = deliver.exit_check([str(self.made)], "交了", 1905)
        self.assertEqual((problems, passed), ([], []))  # 回放达标前只记录
        log = Path(TMP, "gate-trials.tsv").read_text(encoding="utf-8")
        self.assertIn("exit-default", log)
        self.assertIn("observe", log)
        self.assertEqual(deliver.exit_check([str(self.made)], "这样行不行？", 1905), ([], []))  # 小样带问话照旧放行

    def test_unregistered_product_blocked_once_measured(self):
        Path(TMP, "gate-trials.json").write_text(json.dumps({"legacy": [], "checks": {"exit-default": {"replays": [
            {"replayed": 40, "blocked": 10, "wrong": 1}]}}}), encoding="utf-8")
        problems, _ = deliver.exit_check([str(self.made)], "交了", 1905)
        self.assertEqual(len(problems), 1)
        self.assertIn("--skip", problems[0])

    def test_skip_reason_goes_to_user(self):
        r = run("compare", "1905", "--skip", "纯数据表，没有可比的原件", "--product", str(self.made), key=MAIN)
        self.assertEqual(r.returncode, 0, r.stderr)
        problems, passed = deliver.exit_check([str(self.made)], "交了", 1905)
        self.assertEqual(problems, [])
        self.assertIn("【没比过】", passed[0]["text"])
        self.assertIn("纯数据表，没有可比的原件", passed[0]["text"])
        self.assertIn("skip", Path(TMP, "gate-trials.tsv").read_text(encoding="utf-8"))
        self.made.write_text("改过了", encoding="utf-8")  # 成品一改，理由作废
        self.assertEqual(deliver.exit_check([str(self.made)], "交了", 1905)[1], [])

    def _fake_api(self, ok=True):
        import http.server, threading
        got = self.got = []

        class H(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                got.append(json.loads(self.rfile.read(int(self.headers["content-length"]))))
                out = json.dumps({"choices": [{"message": {"content": json.dumps({"diffs": DIFFS, "said": ["", "", ""]})}}]})
                self.send_response(200 if ok else 400)
                self.end_headers()
                self.wfile.write(out.encode())

            def log_message(self, *a):
                pass
        srv = http.server.HTTPServer(("127.0.0.1", 0), H)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.shutdown)
        Path(TMP, "config.toml").write_text(
            f'[exit_compare]\nenabled = true\nmodel = "fake-ds"\nbase_url = "http://127.0.0.1:{srv.server_port}/v1"\napi_key = "k"\n',
            encoding="utf-8")

    def test_compare_uses_shared_judge_with_images(self):
        self._fake_api()
        orig, made = Path(TMP, "orig.png"), Path(TMP, "made.png")
        orig.write_bytes(b"\x89PNG-orig")
        made.write_bytes(b"\x89PNG-made")
        run("stage", "1904", "样", "--product", str(made), "--ref", str(orig))
        r = run("compare", "1904", "--quote", "照着原件写")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse((BIN / "codex-argv.json").exists() or (BIN / "argv.json").exists())  # 没走本机 CLI
        body = self.got[0]
        self.assertEqual(body["model"], "fake-ds")
        kinds = [c["type"] for c in body["messages"][1]["content"]]
        self.assertEqual(kinds.count("image_url"), 2)  # 原件和成品的图都喂了
        c = record(1904)["compares"][-1]
        self.assertEqual((c["judge"], c["same_vendor"], c["diffs"]), ("api", False, DIFFS))

    def test_judge_down_only_logged(self):
        self._fake_api(ok=False)
        run("stage", "1904", "样", "--product", str(self.made), "--ref", str(self.orig))
        r = run("compare", "1904", "--quote", "照着原件写")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("没有能用的对照模型", r.stderr)
        self.assertIn("nojudge", Path(TMP, "gate-trials.tsv").read_text(encoding="utf-8"))
        self.assertEqual(record(1904).get("compares") or [], [])


if __name__ == "__main__":
    unittest.main()
