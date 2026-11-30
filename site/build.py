#!/usr/bin/env python3
"""Build the bothouse home page (site/pages -> site/public) and write public/sitemap.xml.

Same layout as the Hopover site. site.json holds the site origin (canonical, hreflang, sitemap,
llms.txt) and the images to copy from the repo's existing README assets into public/img/,
so the site never keeps its own copy of a screenshot. Build and deploy:

    python3 site/build.py && npx wrangler@4.24.0 pages deploy site/public --project-name bothouse --branch main

Text files under pages/ get {{ORIGIN}} replaced. HTML pages may contain <!--FAQ_JSONLD-->: it becomes a
FAQPage JSON-LD block built from the page's own <details><summary>q</summary><p>a</p></details> items.
"""
import html
import json
import re
import shutil
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
REPO, PAGES, PUBLIC = ROOT.parent, ROOT / "pages", ROOT / "public"
CONF = json.loads((ROOT / "site.json").read_text())
ORIGIN = CONF["origin"].rstrip("/")


def text(fragment):
    return html.unescape(re.sub(r"<[^>]+>", "", fragment)).strip()


def faq_jsonld(page):
    items = re.findall(r"(?s)<details><summary>(.*?)</summary><p>(.*?)</p></details>", page)
    data = {"@context": "https://schema.org", "@type": "FAQPage", "mainEntity": [
        {"@type": "Question", "name": text(q), "acceptedAnswer": {"@type": "Answer", "text": text(a)}}
        for q, a in items]}
    body = json.dumps(data, ensure_ascii=False, indent=2).replace("</", "<\\/")
    return '<script type="application/ld+json">\n' + body + "\n</script>"


def render(src):
    out = src.read_text().replace("{{ORIGIN}}", ORIGIN)
    if src.suffix == ".html":
        out = out.replace("<!--FAQ_JSONLD-->", faq_jsonld(out))
        for block in re.findall(r'(?s)<script type="application/ld\+json">(.*?)</script>', out):
            json.loads(block)  # fail the build on broken structured data
    left = re.findall(r"\{\{[A-Z_]+\}\}", out)
    if left:
        sys.exit(f"{src}: unreplaced placeholders {left}")
    return out


shutil.rmtree(PUBLIC, ignore_errors=True)
urls = []
for src in sorted(PAGES.rglob("*")):
    if src.is_dir() or src.name.startswith("."):
        continue
    rel = src.relative_to(PAGES)
    dst = PUBLIC / rel
    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_text(render(src))
    if src.suffix == ".html":
        p = rel.as_posix()
        urls.append(ORIGIN + "/" + (p[: -len("index.html")] if p.endswith("index.html") else p))

(PUBLIC / "img").mkdir(exist_ok=True)
for name, path in CONF["assets"].items():
    shutil.copyfile(REPO / path, PUBLIC / "img" / name)

sitemap = ['<?xml version="1.0" encoding="UTF-8"?>', '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">']
sitemap += [f"  <url><loc>{u}</loc></url>" for u in urls]
sitemap.append("</urlset>")
(PUBLIC / "sitemap.xml").write_text("\n".join(sitemap) + "\n")
print(f"built {len(urls)} pages:", *urls, sep="\n  ")
