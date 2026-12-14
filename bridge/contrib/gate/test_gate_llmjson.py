"""gate 侧拿 llmjson 只有一份源（bridge/contrib/wiki/llmwiki/llmjson.py）：python3 -I contrib/gate/test_gate_llmjson.py
不调真模型、不碰线上目录；用临时目录模拟「gate-exp 里有旧副本」。"""
import importlib.util, os, shutil, sys, tempfile, unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
A = HERE.parent / "wiki" / "llmwiki"
NAMES = ("loads", "TRIES", "clip", "ask", "free_send", "http_send", "FREE_PROVIDERS")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


class T(unittest.TestCase):
    def test_source_has_every_name(self):
        m = load(A / "llmjson.py", "llmjson_src")
        for n in NAMES:
            self.assertTrue(hasattr(m, n), n)

    def test_stale_gate_copy_does_not_shadow(self):
        with tempfile.TemporaryDirectory() as t:
            t = Path(t)
            g = t / "gate-exp"
            (t / "wiki" / "llmwiki").mkdir(parents=True)
            g.mkdir()
            for f in ("forum_scores.py",):
                shutil.copy(HERE / f, g / f)
            shutil.copy(A / "forum_rules.py", g / "forum_rules.py")
            shutil.copy(A / "llmjson.py", t / "wiki" / "llmwiki" / "llmjson.py")
            (g / "llmjson.py").write_text("TRIES = 3\ndef ask(*a, **k):\n    pass\n", encoding="utf-8")  # 旧副本：没有 free_send
            os.environ["GATE_WIKI"] = str(t / "nowiki")
            for n in ("llmjson", "forum_rules", "forum_scores_t"):
                sys.modules.pop(n, None)
            fs = load(g / "forum_scores.py", "forum_scores_t")
            m = fs.wiki_module("llmjson")
            self.assertEqual(Path(m.__file__).resolve(), (t / "wiki" / "llmwiki" / "llmjson.py").resolve())
            for n in NAMES:
                self.assertTrue(hasattr(m, n), n)
            sys.modules.pop("llmjson", None)


if __name__ == "__main__":
    unittest.main()
