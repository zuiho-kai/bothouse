"""Independent in-memory peer for the five BotHouse wire frames (Python 3.9+).

Use one Stream per account/kind/id. The owner and authentication stay outside
the packet. Send frames() to a peer's receive(), then resume with its ack.
"""
import time
import uuid


def uid():
    return str(uuid.uuid4())


class Stream:
    def __init__(self, kind, stream, node=None):
        self.kind, self.stream = kind, stream
        self.node = self.writer = node or uid()
        self.epoch = uid()
        self.entries = {}
        self.rows = []
        self.offsets = {}
        self.compacted = 0

    def read(self):
        if self.kind != "group":
            return list(self.entries.values())
        visible = {}
        for entry in sorted(self.entries.values(), key=lambda e: (e["clock"], e["node"])):
            if all(parent in visible for parent in entry["parents"]):
                visible[entry["id"]] = entry
        return list(visible.values())

    def _store(self, event, tip=None):
        known = self.entries.get(event["id"])
        if known is not None:
            if known != event:
                raise ValueError("conflicting event")
            return
        self.entries[event["id"]] = event
        self.rows.append(dict(type="data", seq=len(self.rows)+1, tip=tip or uid(), event=event))

    def append(self, event):
        if self.writer != self.node:
            raise ValueError("not this stream's writer")
        entry = dict(event, node=self.node)
        entry.setdefault("id", uid())
        if entry["id"] in self.entries:
            return self.entries[entry["id"]]
        entry.setdefault("at", time.time_ns() // 1_000_000)
        if self.kind == "group":
            heads = {}
            clock = 0
            for prior in self.read():
                for parent in prior["parents"]:
                    heads.pop(parent, None)
                heads[prior["id"]] = None
                clock = prior["clock"]
            entry.update(clock=clock + 1, parents=list(heads))
        self._store(entry)
        return entry

    def compact(self, through=None):
        if self.kind == "group":
            raise ValueError("group history is immutable")
        self.compacted = min(through or len(self.rows), len(self.rows))
        seen = set()
        for row in reversed(self.rows[:self.compacted]):
            key = row.get("event", {}).get("key")
            if key is None:
                continue
            if key in seen:
                del self.entries[row.pop("event")["id"]]
            seen.add(key)

    def frames(self, ack=None):
        seq, tip = 0, ""
        if ack:
            seq, tip = ack["seq"], ack["tip"]
            if (ack["epoch"] != self.epoch or not 0 <= seq <= len(self.rows)
                    or (seq and self.rows[seq-1]["tip"] != tip)):
                raise ValueError("stale cursor")
        data = [r for r in self.rows[seq:] if "event" in r]
        return [
            dict(type="node", node=self.writer),
            dict(type="open", kind=self.kind, id=self.stream, epoch=self.epoch,
                 after=seq, tip=tip, compacted=self.compacted),
            *data,
            dict(type="close", count=len(data), seq=len(self.rows),
                 tip=self.rows[-1]["tip"] if self.rows else ""),
        ]

    def receive(self, frames):
        header, start, *data, end = frames
        peer, epoch = header["node"], start["epoch"]
        if (header["type"], start["type"], end["type"], start["kind"], start["id"]) != (
                "node", "open", "close", self.kind, self.stream):
            raise ValueError("wrong stream")
        prior = self.offsets.get(peer, dict(epoch=epoch, seq=0, tip=""))
        if (epoch != prior["epoch"] or start["after"] > prior["seq"] or end["seq"] < prior["seq"]
                or (start["after"] == prior["seq"] and start["tip"] != prior["tip"])
                or (end["seq"] == prior["seq"] and end["tip"] != prior["tip"])):
            raise ValueError("stale cursor")
        seq, tip = start["after"], start["tip"]
        data.sort(key=lambda row: row["seq"])
        for row in data:
            if row["type"] != "data" or row["seq"] <= seq:
                raise ValueError("unexpected data frame")
            if self.kind == "group" and row["seq"] != seq+1:
                raise ValueError("gap in group history")
            seq, tip = row["seq"], row["tip"]
        if (seq, tip, len(data)) != (end["seq"], end["tip"], end["count"]):
            raise ValueError("incomplete frame set")
        if self.kind != "group":
            if self.rows and (self.writer != peer or self.epoch != epoch):
                raise ValueError("wrong writer")
            self.writer, self.epoch = peer, epoch
        for row in data:
            if self.kind == "group":
                self._store(row["event"])
            elif row["seq"] > prior["seq"]:
                while len(self.rows) < row["seq"]-1:
                    self.rows.append({})
                self._store(row["event"], row["tip"])
        if start.get("compacted"):
            self.compact(start["compacted"])
        ack = dict(type="ack", kind=self.kind, id=self.stream, epoch=epoch, seq=seq, tip=tip)
        self.offsets[peer] = ack
        return ack
