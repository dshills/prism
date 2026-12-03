"""The monthly dues statement a club treasurer receives."""

from __future__ import annotations

from datetime import date
from decimal import Decimal

from billing.members import load_members


def build_statement(conn, club_id: int, as_of: date) -> str:
    members = load_members(conn, club_id)
    lines = []
    total = Decimal("0")
    for m in members:
        if m.left_on is not None and m.left_on <= as_of:
            continue
        lines.append(f"{m.name:<30} {m.tier:<10} {m.dues:>8}")
        total += m.dues
    lines.append(f"{'Total':<41} {total:>8}")
    return "\n".join(lines)
