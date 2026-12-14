import json, os, subprocess, sys, tempfile, unittest

HERE = os.path.dirname(os.path.abspath(__file__))


class LiveConfigGuard(unittest.TestCase):
    """#2349：在用的 config.toml 只能经 bothouse config apply 改；只读和改副本放行。"""

    def setUp(self):
        self.d = tempfile.mkdtemp()
        self.cfg = os.path.join(self.d, "config.toml")
        open(self.cfg, "w").write("x = 1\n")
        self.env = dict(os.environ, CC_CONFIG_PATH=self.cfg, BOTHOUSE_DATA_DIR=self.d, HOME=self.d)

    def bash(self, cmd):
        p = subprocess.run([sys.executable, os.path.join(HERE, "bash-guard.py")], input=json.dumps(
            {"tool_name": "Bash", "tool_input": {"command": cmd}, "cwd": self.d}), capture_output=True, text=True, env=self.env)
        return "config apply" in p.stdout

    def edit(self, path):
        p = subprocess.run([sys.executable, os.path.join(HERE, "param-source-guard.py")], input=json.dumps(
            {"tool_name": "Edit", "tool_input": {"file_path": path, "old_string": "a", "new_string": "b"}, "cwd": self.d}),
            capture_output=True, text=True, env=self.env)
        return "config apply" in p.stdout

    def test_writes_blocked(self):
        c = self.cfg
        for cmd in [f"sed -i '' 's/1/2/' {c}", f"echo 'y=2' >> {c}", f"cp /tmp/new.toml {c}", f"cat x | tee {c}",
                    "cd ~ && printf 'a' > config.toml",
                    f"python3 - <<'PY'\ns=open('{c}').read()\nopen('{c}','w').write(s+'z')\nPY",
                    f"mv {c}.new {c}"]:
            self.assertTrue(self.bash(cmd), cmd)
        self.assertTrue(self.edit(c))

    def test_reads_and_copies_pass(self):
        c = self.cfg
        for cmd in [f"cat {c}", f"grep model {c}", f"cp {c} /tmp/cand.toml", f"diff {c} {c}.bak",
                    f"sed -i '' 's/1/2/' /tmp/cand.toml", f"bothouse config apply /tmp/cand.toml",
                    f"sed -n 1,5p {c}", f"th back --id 12 --file - <<'EOF'\n实测：echo x >> {c} 被拦\nEOF", f"python3 -c \"print(open('{c}').read())\""]:
            self.assertFalse(self.bash(cmd), cmd)
        self.assertFalse(self.edit("/tmp/cand.toml"))


if __name__ == "__main__":
    unittest.main()
