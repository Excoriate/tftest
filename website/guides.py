"""Publish the same Markdown on GitHub and Pages, including guides outside docs/."""
import posixpath
import re
from pathlib import Path
from urllib.parse import urlsplit

from mkdocs.structure.files import File
from pymdownx.superfences import fence_code_format

ROOT = Path(__file__).resolve().parents[1]
GUIDES = {"examples.md": "examples/README.md", "contribute.md": "CONTRIBUTING.md"}
PAGES = {source: page for page, source in GUIDES.items()}


def on_config(config):
    config.mdx_configs["pymdownx.superfences"] = {
        "custom_fences": [{"name": "mermaid", "class": "mermaid", "format": fence_code_format}]
    }


def on_files(files, config):
    for name, source in {
        **GUIDES,
        "assets/logo.svg": "img/tftest-logo.svg",
        "assets/mermaid.min.js": "build/diagrams/dist/mermaid.min.js",
        "assets/mermaid-LICENSE.txt": "build/diagrams/LICENSE",
    }.items():
        files.append(File.generated(config, name, content=(ROOT / source).read_bytes()))


def on_page_markdown(markdown, page, config, files):
    # Resolve relative Markdown links from the original file, not its virtual URL.
    dest = page.file.src_uri
    origin = GUIDES.get(dest, "docs/" + dest)

    def relocate(match):
        link = urlsplit(match[1])
        if link.scheme or link.netloc or not link.path:
            return match[0]
        path = posixpath.normpath(posixpath.join(posixpath.dirname(origin), link.path))
        target = (ROOT / path).resolve()
        if not target.is_relative_to(ROOT) or not target.exists():
            raise ValueError(f"{origin}: missing repository link {match[1]}")
        if path.startswith("docs/") or path in PAGES:
            relative = PAGES.get(path, path.removeprefix("docs/"))
            href = posixpath.relpath(relative, posixpath.dirname(dest) or ".")
        else:
            kind = "tree" if target.is_dir() else "blob"
            href = f"{config.repo_url}/{kind}/main/{path}"
        return "](" + link._replace(path=href).geturl() + ")"

    return re.sub(r"\]\(([^ )\n]+)\)", relocate, markdown)
