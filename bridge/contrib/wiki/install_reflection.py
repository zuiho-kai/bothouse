"""Install the main Mac wiki's reflection runner from a GitHub Actions checkout."""

import fcntl
import hashlib
import json
import os
import stat
import tempfile
from pathlib import Path


def replace(path: Path, contents: bytes) -> None:
    if path.read_bytes() == contents:
        return
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as staged:
        temporary = Path(staged.name)
        try:
            staged.write(contents)
            staged.close()
            temporary.chmod(stat.S_IMODE(path.stat().st_mode))
            temporary.replace(path)
        finally:
            temporary.unlink(missing_ok=True)


def main() -> None:
    home = Path.home()
    wiki = home / "wiki"
    entry = wiki / "bin/ingest.py"
    target = home / ".bothouse/wiki/llmwiki/ingest.py"
    if entry.resolve(strict=True) != target.resolve(strict=True):
        raise SystemExit(f"Unexpected nightly entry target for {entry}")

    source = Path(__file__).with_name("llmwiki") / "ingest.py"
    contents = source.read_bytes()
    compile(contents, str(source), "exec")
    config = wiki / "config.json"
    routing = {"reflect_codex_model": "gpt-6-luna", "reflect_codex_provider": "openai"}
    with (wiki / ".ingest.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        settings = json.loads(config.read_bytes())
        replace(target, contents)
        if any(settings.get(key) != value for key, value in routing.items()):
            settings.update(routing)
            replace(config, (json.dumps(settings, ensure_ascii=False, indent=2) + "\n").encode())
        installed = entry.read_bytes()
        current = json.loads(config.read_bytes())
        if installed != contents or any(current.get(key) != value for key, value in routing.items()):
            raise SystemExit("Nightly entry or reflection routing differs from the deployment")
    print(f"Nightly entry SHA-256 {hashlib.sha256(installed).hexdigest()}")


if __name__ == "__main__":
    main()
