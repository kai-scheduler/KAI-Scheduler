# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Update the support matrix for a stable release or a weekly LTS check."""

import argparse
import calendar
import re
from datetime import date
from pathlib import Path


INITIAL_RELEASE = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.0")
VERSION_ROW = re.compile(r"\| \*\*v([0-9]+)\.([0-9]+)\*\* \|")
MONTHS = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split()


def expire_lts(document, changelog, as_of):
    """Use the initial release day, since the matrix only records the month."""
    published = dict(re.findall(
        r"^## \[(v\d+\.\d+)\.0\] - (\d{4}-\d{2}-\d{2})$", changelog, re.MULTILINE
    ))
    before, heading, rest = document.partition("## Support Matrix\n")
    matrix, separator, after = rest.partition("\n## ")
    if not heading:
        raise ValueError("Could not find the Support Matrix")
    rows = matrix.splitlines(keepends=True)
    for index, row in enumerate(rows):
        if not VERSION_ROW.match(row):
            continue
        version, kind, _, _, status = [
            cell.strip().strip("*") for cell in row.split("|")[1:-1]
        ]
        if kind != "LTS" or status not in {"Active", "Maintenance"}:
            continue
        if version not in published:
            raise ValueError(f"Missing initial release date for {version}.0 in CHANGELOG.md")
        start = date.fromisoformat(published[version])
        # A leap-day release reaches its first anniversary on February 28.
        last_day = calendar.monthrange(start.year + 1, start.month)[1]
        anniversary = start.replace(year=start.year + 1, day=min(start.day, last_day))
        if as_of >= anniversary:
            rows[index] = row.replace(status, "End of Life")
    return before + heading + "".join(rows) + separator + after


def update_support_matrix(document, tag, release_date):
    release = INITIAL_RELEASE.fullmatch(tag)
    if not release:
        return document
    version = tuple(map(int, release.groups()))
    line = tag[:-2]
    before, heading, rest = document.partition("## Support Matrix\n")
    matrix, separator, after = rest.partition("\n## ")
    rows = matrix.splitlines(keepends=True)
    versions = [
        (index, tuple(map(int, match.groups())))
        for index, row in enumerate(rows)
        if (match := VERSION_ROW.match(row))
    ]
    if not heading or not versions:
        raise ValueError("Could not find release rows in the Support Matrix")
    if version <= max(existing for _, existing in versions):
        return document

    month = MONTHS[release_date.month - 1]
    lts = version[1] % 2 == 0
    kind = "**LTS**" if lts else "Standard"
    end = f"{month} {release_date.year + 1}" if lts else f"*Until v{version[0]}.{version[1] + 1}*"
    for index, _ in versions:
        if not rows[index].rstrip().endswith("| **Active** |"):
            continue
        _, name, kind_cell, released, end_cell, _, _ = rows[index].split("|")
        if kind_cell.strip() == "Standard":
            end_cell = f" *Until {line}* "
            status = "End of Life"
        elif kind_cell.strip() in {"LTS", "**LTS**"}:
            status = "Maintenance"
        else:
            raise ValueError(f"Unknown support type for {name.strip()}")
        rows[index] = f"|{name}|{kind_cell}|{released}|{end_cell}| **{status}** |\n"

    rows.insert(
        versions[0][0],
        f"| **{line}** | {kind} | {month} {release_date.year} | {end} | **Active** |\n",
    )
    return before + heading + "".join(rows) + separator + after


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag", help="Stable release tag or 'expire-lts' for the weekly check")
    parser.add_argument("release_date", type=date.fromisoformat)
    args = parser.parse_args()
    path = Path("SUPPORT.md")
    original = path.read_text(encoding="utf-8")
    updated = update_support_matrix(original, args.tag, args.release_date)
    if args.tag == "expire-lts" or updated != original:
        changelog = Path("CHANGELOG.md").read_text(encoding="utf-8")
        updated = expire_lts(updated, changelog, args.release_date)
    if updated != original:
        path.write_text(updated, encoding="utf-8")


if __name__ == "__main__":
    main()
