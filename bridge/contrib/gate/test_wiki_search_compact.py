"""Tests for compact Index storage and weakref vector-sync tracking."""
import array
import gc
import math
import pathlib
import sys
import tempfile
import unittest
from unittest import mock
import weakref

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import vector_search
import wiki_search


def _reference_bm25_scores(docs_tokens, query_tokens, k1=1.2, b=0.75):
    """Reference BM25 calculation mirroring the pre-compaction list-of-tuples layout."""
    n = max(len(docs_tokens), 1)
    avg = sum(len(t) for t in docs_tokens) / n or 1.0
    inv = {}
    for i, toks in enumerate(docs_tokens):
        counts = {}
        for t in toks:
            counts[t] = counts.get(t, 0) + 1
        for t, tf in counts.items():
            inv.setdefault(t, []).append((i, tf))
    scores = {}
    for t in set(query_tokens):
        postings = inv.get(t)
        if not postings:
            continue
        idf = math.log((n - len(postings) + 0.5) / (len(postings) + 0.5) + 1)
        for i, tf in postings:
            dl = len(docs_tokens[i])
            scores[i] = scores.get(i, 0.0) + idf * tf * (k1 + 1) / (tf + k1 * (1 - b + b * dl / avg))
    return scores


class TestCompactWikiIndex(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self._tmp.name)
        infra = self.root / "infra"
        infra.mkdir()
        (infra / "README.md").write_text("# Infra\n", encoding="utf-8")
        (infra / "guide.md").write_text(
            "---\n"
            "description: Bridge memory profiling and diagnostics\n"
            "---\n"
            "# Bridge Memory\n\n"
            "## Session Storage\n"
            "- 2026-12-20: Session history streams from JSONL files without holding full bodies in RAM.\n"
            "- 2026-12-25: Compact inverted indexes pack posting lists into unsigned int arrays.\n\n"
            "## Usage Import\n"
            "- 2026-12-28: Incremental zstd frame reading avoids full-file decompression.\n",
            encoding="utf-8",
        )
        (infra / "ops.md").write_text(
            "---\n"
            "description: Operations and testing rules\n"
            "---\n"
            "# Operations\n\n"
            "## Testing\n"
            "- 2026-12-27: Isolated tests must never touch live production data directories.\n"
            "- 2026-12-28: Memory profiling uses loopback pprof endpoints.\n",
            encoding="utf-8",
        )
        self.idx = wiki_search.Index(self.root)

    def tearDown(self):
        self._tmp.cleanup()

    def test_compact_internal_representations(self):
        self.assertGreater(len(self.idx.lines), 0)
        # Lines must be 3-tuples (rel, ln, text); token lists are no longer retained per line.
        for row in self.idx.lines:
            self.assertEqual(len(row), 3)
        self.assertIsInstance(self.idx._line_lens, array.array)
        self.assertEqual(len(self.idx._line_lens), len(self.idx.lines))
        # Inverted postings are packed array('I') [doc_id, tf, ...].
        self.assertGreater(len(self.idx.inv), 0)
        for postings in self.idx.inv.values():
            self.assertIsInstance(postings, array.array)
            self.assertEqual(postings.typecode, "I")
            self.assertEqual(len(postings) % 2, 0)
        for postings in self.idx.tinv.values():
            self.assertIsInstance(postings, array.array)
            self.assertEqual(postings.typecode, "I")
            self.assertEqual(len(postings) % 2, 0)
        for fl in self.idx.floors.values():
            self.assertIsInstance(fl, array.array)
            self.assertEqual(fl.typecode, "I")

    def test_bm25_scores_match_reference(self):
        docs_by_key = {str(i): wiki_search.toks(r[2]) for i, r in enumerate(self.idx.lines)}
        docs_toks = [docs_by_key[str(i)] for i in range(len(self.idx.lines))]
        bdata = wiki_search._bm25_index(docs_by_key)
        for query in ("memory profiling pprof", "zstd incremental frame", "isolated tests"):
            qt = wiki_search.toks(query)
            expected = _reference_bm25_scores(docs_toks, qt)
            got = wiki_search._bm25_scores(bdata, set(qt))
            self.assertEqual(set(got.keys()), {str(i) for i in expected})
            for doc_id, exp_val in expected.items():
                self.assertAlmostEqual(got[str(doc_id)], exp_val, places=12)

    def test_search_page_reps_and_subset_work(self):
        hits = self.idx.search("memory profiling pprof", k=5)
        self.assertGreater(len(hits), 0)
        for h in hits:
            self.assertEqual(len(h), 3)
        reps = self.idx.page_reps("memory profiling")
        self.assertIsInstance(reps, list)

        keep = {(h[0], h[1]) for h in hits[:2]}
        sub = self.idx.subset(keep)
        self.assertEqual(len(sub.lines), len(keep))
        sub_hits = sub.search("memory profiling", k=5)
        self.assertGreater(len(sub_hits), 0)

    def test_vector_search_sent_uses_weakref_and_allows_gc(self):
        idx = wiki_search.Index(self.root)
        ref = weakref.ref(idx)
        name = vector_search.table(self.root)
        posted = []

        def fake_post(path, body, timeout):
            posted.append((path, body["table"], len(body["rows"])))
            return {"ok": True}

        try:
            with mock.patch.object(vector_search, "_post", side_effect=fake_post):
                vector_search._sync(idx, name)
                self.assertEqual(len(posted), 1)
                self.assertEqual(posted[0][0], "/sync")
                self.assertEqual(posted[0][1], name)
                self.assertGreater(posted[0][2], 0)

                entry = vector_search._sent.get(name)
                self.assertIsInstance(entry, weakref.ReferenceType)
                self.assertIs(entry(), idx)

                # Calling sync() again for the same live Index must deduplicate without spawning a thread.
                with mock.patch.object(vector_search.threading, "Thread") as thread_cls:
                    vector_search.sync(idx, self.root)
                    thread_cls.assert_not_called()

            del idx
            gc.collect()
            self.assertIsNone(ref(), "old Index must be collectible when only referenced by vector_search._sent")
            self.assertIsNone(vector_search._sent[name]())
        finally:
            vector_search._sent.pop(name, None)
            vector_search._busy.discard(name)


if __name__ == "__main__":
    unittest.main()
