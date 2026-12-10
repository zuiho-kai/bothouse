"""facts.py（#2727 拆事实单元 + 核对链接）：假模型走一遍，核对单元行、链接、更正只追加、旧行不动。"""
import json
import tempfile
import unittest
from pathlib import Path

import facts


def fake_ask(prompt):
    if "Content for Analysis" in prompt:
        utt = prompt.rsplit("Content for Analysis: ", 1)[1]
        kw = ["Paris"] if "Paris" in utt else ["Rome"] if "Rome" in utt else []
        return json.dumps({"keywords": kw + ["trip"], "context": utt[:40], "tags": ["travel", "plan", "chat"]})
    if "Proposition" in prompt and "[Dialogue]" in prompt:
        dlg = prompt.split("[Dialogue]:\n", 1)[1].split("\n\n[Entity List]", 1)[0]
        city = "Paris" if "Paris" in dlg else "Rome"
        return json.dumps({"propositions": [{"statement": f"Ann plans a trip to {city}.", "predicates": ["plans"],
                                             "augments": ["Ann", "trip", city]}]})
    if "NEW MEMORIES TO PROCESS" in prompt:
        return json.dumps({"decisions": [{"memory_index": 0, "suggested_connections": [0], "corrects": [0]}]})
    raise AssertionError(prompt[:200])


class FactsTest(unittest.TestCase):
    def test_link_and_correct_append_only(self):
        with tempfile.TemporaryDirectory() as d:
            logs = []
            a = {"id": "aaaaaaaa-1", "date": "2023-05-08", "text": "Ann: I will go on a trip to Paris next month."}
            b = {"id": "bbbbbbbb-2", "date": "2023-06-01", "text": "Ann: Change of plan, my trip is to Rome now."}
            files = facts.run(d, [a], fake_ask, logs.append)
            self.assertEqual(files, ["facts/2023-05.md", "facts/units.jsonl"])
            first = (Path(d) / "facts/2023-05.md").read_text()
            self.assertIn("- 2023-05-08 aaaaaaaa「I will go on a trip to Paris next month.」 [事实 ", first)
            facts.run(d, [b], fake_ask, logs.append)
            self.assertEqual((Path(d) / "facts/2023-05.md").read_text(), first)  # 旧行一个字不动
            new = (Path(d) / "facts/2023-06.md").read_text()
            self.assertIn("〔更正：之前记的「Ann plans a trip to Paris.」〕", new)
            units = [json.loads(x) for x in (Path(d) / "facts/units.jsonl").read_text().splitlines()]
            self.assertEqual(len(units), 2)
            self.assertEqual(units[1]["links"], [units[0]["id"]])
            self.assertEqual(units[0]["links"], [])  # 旧单元不回写


if __name__ == "__main__":
    unittest.main()
