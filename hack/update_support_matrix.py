# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

"""Apply the support policy for a new release or weekly LTS check."""

import argparse
import re
from datetime import date
from pathlib import Path


INITIAL_RELEASE = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.0")
VERSION_ROW = re.compile(r"\| \*\*v([0-9]+)\.([0-9]+)\*\* \|")
MONTHS = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split()


def update_support_matrix(document, tag, release_date):
    release = INITIAL_RELEASE.fullmatch(tag)
    if not release and tag != "expire-lts":
        return document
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
    version = tuple(map(int, release.groups())) if release else None
    if version and version <= max(existing for _, existing in versions):
        return document

    # The published end month is the first month without support.
    for index, _ in versions:
        _, _, kind, _, end, status, _ = rows[index].split("|")
        if kind.strip(" *") != "LTS" or status.strip(" *") not in {"Active", "Maintenance"}:
            continue
        month, year = end.strip(" *").split()
        if release_date >= date(int(year), MONTHS.index(month) + 1, 1):
            rows[index] = rows[index].replace(status, " **End of Life** ")
    if not release:
        return before + heading + "".join(rows) + separator + after

    line = tag[:-2]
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
    parser.add_argument("tag", help="Stable release tag or expire-lts")
    parser.add_argument("release_date", type=date.fromisoformat)
    args = parser.parse_args()
    path = Path("SUPPORT.md")
    original = path.read_text(encoding="utf-8")
    updated = update_support_matrix(original, args.tag, args.release_date)
    if updated != original:
        path.write_text(updated, encoding="utf-8")


if __name__ == "__main__":
    main()
