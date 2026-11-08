#!/usr/bin/env python3
"""Copy the public guides into a checkout of the app2it/site repo.

Usage: scripts/sync-site-docs.py <site path> [set ...]

Sets are evaluate, security, users and administrators; the default is all four.
Only these directories can reach the site, and the site's scan for private
details runs on the result. Any failure stops with a non-zero exit.
"""
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path

SOURCES = {
    "evaluate": "docs/evaluate",
    "security": "docs/security",
    "users": "docs/users",
    "administrators": "docs/operators",
}
NEEDS_CODE = {"users", "administrators"}
NOTICE = "The code isn't public yet. These steps apply once it's released."
LINK = re.compile(r"(\]\()(?!https?:|mailto:|/|#)([^)#\s]+?)\.md((?:#[^)\s]*)?\))")


def rewrite_links(text, name):
    """Turn relative .md links into site paths."""

    def replace(match):
        parts = match.group(2).split("/")
        target_set = name
        if parts[0] == "..":
            source_dir = parts[1] if len(parts) > 2 else ""
            matches = [s for s, d in SOURCES.items() if d == f"docs/{source_dir}"]
            if not matches:
                raise SystemExit(f"link leaves the public guides: {match.group(2)}.md")
            target_set = matches[0]
        page = parts[-1]
        path = f"/docs/{target_set}/" if page == "README" else f"/docs/{target_set}/{page.lower()}/"
        return f"{match.group(1)}{path}{match.group(3)}"

    return LINK.sub(replace, text)


def add_notice(text):
    """Add the code-not-public banner to a page's frontmatter."""
    if not text.startswith("---\n"):
        raise SystemExit("page has no frontmatter")
    return f"---\nbanner:\n  content: \"{NOTICE}\"\n" + text[len("---\n"):]


def main():
    if len(sys.argv) < 2:
        raise SystemExit(__doc__)
    site = Path(sys.argv[1]).resolve()
    chosen = sys.argv[2:] or list(SOURCES)
    target_root = site / "src/content/docs/docs"
    if not target_root.is_dir():
        raise SystemExit(f"not a site checkout: {site}")
    for name in chosen:
        if name not in SOURCES:
            raise SystemExit(f"unknown set: {name}")
        target = target_root / name
        if target.exists():
            shutil.rmtree(target)
        target.mkdir()
        pages = sorted(Path(SOURCES[name]).glob("*.md"))
        if not pages:
            raise SystemExit(f"no pages in {SOURCES[name]}")
        examples = Path(SOURCES[name]) / "examples"
        if examples.is_dir():
            example_target = site / "public/docs/examples"
            example_target.mkdir(parents=True, exist_ok=True)
            for example in sorted(examples.glob("*.json")):
                shutil.copy(example, example_target / example.name)
        images = Path(SOURCES[name]) / "images"
        image_target = site / "public/docs/images"
        if images.is_dir():
            image_target.mkdir(parents=True, exist_ok=True)
            for image in sorted(images.glob("*.svg")):
                shutil.copy(image, image_target / image.name)
        for page in pages:
            text = rewrite_links(page.read_text(), name)
            text = re.sub(r"\]\(images/", "](/docs/images/", text)
            text = re.sub(r"\]\(examples/", "](/docs/examples/", text)
            if name in NEEDS_CODE:
                text = add_notice(text)
            out = "index.md" if page.name == "README.md" else page.name.lower()
            (target / out).write_text(text)
        print(f"{name}: {len(pages)} pages")
    subprocess.run(["npm", "run", "-s", "check:public"], cwd=site, check=True, env={**os.environ, "REQUIRE_LIST": "1"})


if __name__ == "__main__":
    main()
