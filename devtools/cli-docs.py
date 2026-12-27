#!/usr/bin/env python3
"""Writes docs-saguaro/cli/commands.md from the help of a cactus program: devtools/cli-docs.py <cactus>"""

import pathlib
import re
import subprocess
import sys

SKIP = {"help", "completion"}  # the same in every program
EVERYWHERE = re.compile(r"^\s+(-h, )?--(help|api|token|profile)\b")


def read(*names):
    text = subprocess.run([sys.argv[1], *names, "--help"], check=True, capture_output=True, text=True).stdout
    about, _, rest = text.partition("Usage:\n")
    parts, at = {"about": about.strip(), "usage": []}, "usage"
    for line in rest.splitlines():
        if line and not line.startswith(" ") and line.endswith(":"):
            at = line[:-1]
            parts[at] = []
        elif line.startswith("  ") and not EVERYWHERE.match(line):
            parts.setdefault(at, []).append(line)
    return parts


def cell(text):
    return re.sub(r"<([^>]*)>", r"&lt;\1&gt;", text).replace("|", "\\|")


def section(names, level):
    p = read(*names)
    out = [f"{'#' * level} cactus {' '.join(names)}", ""]
    out += [cell(p["about"]).replace("\\|", "|"), ""]
    runs = [u.strip().removesuffix(" [flags]") for u in p["usage"] if not u.rstrip().endswith("[command]")]
    children = [line.split()[0] for line in p.get("Available Commands", [])]
    if not children or p.get("Flags"):
        out += ["```sh", *runs, "```", ""]
    if p.get("Examples"):
        out += ["For example:", "", "```sh", *(e.strip() for e in p["Examples"]), "```", ""]
    rows = []
    for line in p.get("Flags", []) + p.get("Global Flags", []):
        m = re.match(r"\s+(?:(-\w), )?--([\w-]+)(?: (\w+))?\s{2,}(.*)", line)
        if m:
            short, name, kind, text = m.groups()
            option = f"--{name}" + (f" <{kind}>" if kind else "")
            rows.append(f"| `{short + ', ' if short else ''}{option}` | {cell(text)} |")
    if rows:
        out += ["| Option | About |", "|---|---|", *rows, ""]
    for child in children:
        out += section([*names, child], level + 1)
    return out


top = read()
out = ["---", "description: Every command of cactus with its options, from its own help.", "---", "", "# All commands", "",
       "`cactus <command> --help` says the same for the version that you have. Every command also takes",
       "[`--api`, `--token` and `--profile`](platforms.md#what-comes-first).", ""]
for group, lines in top.items():
    if group in ("about", "usage", "Examples", "Flags", "Additional Commands"):
        continue
    out += [f"## {group}", ""]
    for line in lines:
        name = line.split()[0]
        if name not in SKIP:
            out += section([name], 3)
page = pathlib.Path(__file__).parent.parent / "docs-saguaro/cli/commands.md"
page.write_text("\n".join(out).rstrip() + "\n")
