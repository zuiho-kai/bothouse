"""#2410：ws-pass 带附件放行时，给用户的话先过 bothouse report check --user-text（和交回给用户那段同一套规则）。
桥是假脚本：退出 0 并改写文件＝已折叠；退出 1＝没过；退出 2＝命令跑不了（不拦）。"""
import importlib.machinery, importlib.util, os, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load():
    tmp = tempfile.mkdtemp(prefix="ws-pass-ut-home-")  # 测试隔离：不碰线上数据目录
    os.environ.update({"HOME": tmp, "GATE_SETUP_DIR": tmp + "/setup", "BOTHOUSE_DATA_DIR": tmp + "/data"})
    for k in ("CC_DATA_DIR", "BOARD_DIR"):
        os.environ.pop(k, None)
    os.makedirs(tmp + "/setup/team", exist_ok=True)
    sys.path.insert(0, str(HERE))
    loader = importlib.machinery.SourceFileLoader("ws_pass_mod", str(HERE / "ws-pass"))
    spec = importlib.util.spec_from_loader("ws_pass_mod", loader)
    m = importlib.util.module_from_spec(spec)
    loader.exec_module(m)
    return m


class UserTextTest(unittest.TestCase):
    def fake(self, body):
        d = Path(tempfile.mkdtemp(prefix="ws-pass-ut-"))
        f = d / "cc"
        f.write_text(f"#!{sys.executable}\n{body}\n")
        f.chmod(0o755)
        os.environ["CC_BIN"] = str(f)
        return load()

    def test_folded_text_is_what_gets_sent(self):
        m = self.fake("import sys\np=sys.argv[-1]\nopen(p,'w').write('一。二。\\n细节：\\n三。')\nprint('程序已处理：折叠')")
        self.assertEqual(m.user_text("一。二。三。"), "一。二。\n细节：\n三。")

    def test_problems_stop_the_send(self):
        m = self.fake("print('不通过，桥会退回：')\nprint('- 给用户的那段写了编号（#1）')\nraise SystemExit(1)")
        with self.assertRaises(SystemExit) as e:
            m.user_text("见 #1")
        self.assertIn("写了编号", str(e.exception))

    def test_broken_command_does_not_block(self):
        m = self.fake("raise SystemExit(2)")
        self.assertEqual(m.user_text("原话"), "原话")


if __name__ == "__main__":
    unittest.main()
