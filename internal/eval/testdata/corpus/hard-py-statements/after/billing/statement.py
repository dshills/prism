"""The monthly dues statement a club treasurer receives."""

from __future__ import annotations

import csv
import io
from dataclasses import dataclass
from datetime import date
from decimal import ROUND_HALF_UP, Decimal

from billing.members import Member, active, iter_members
from billing.totals import Summary, summarize

NAME_WIDTH = 30


@dataclass(frozen=True)
class Row:
    name: str
    tier: str
    dues: Decimal
    status: str


@dataclass(frozen=True)
class Statement:
    club_id: int
    as_of: date
    summary: Summary
    rows: list[Row]


def _row(m: Member, as_of: date) -> Row:
    if m.is_overdue(as_of):
        days = (as_of - m.paid_through).days
        status = f"overdue {days}d"
    else:
        status = "paid"
    return Row(name=m.name, tier=m.tier, dues=m.dues, status=status)


def build_statement(conn, club_id: int, as_of: date) -> Statement:
    members = active(iter_members(conn, club_id), as_of)
    summary = summarize(members, as_of)
    rows = [_row(m, as_of) for m in members]
    return Statement(club_id=club_id, as_of=as_of, summary=summary, rows=rows)


def _clip(name: str) -> str:
    if len(name) <= NAME_WIDTH:
        return name
    return name[: NAME_WIDTH - 1] + "…"


def render(st: Statement) -> str:
    """The statement as the plain text of the treasurer's email."""
    out = [f"Dues statement for club {st.club_id} as of {st.as_of.isoformat()}", ""]
    for r in st.rows:
        out.append(f"{_clip(r.name):<{NAME_WIDTH}} {r.tier:<10} {r.dues:>9} {r.status}")
    s = st.summary
    pct = (s.collected_share * 100).quantize(Decimal("0.1"), rounding=ROUND_HALF_UP)
    out += [
        "",
        f"Members: {s.members}  ({', '.join(f'{t} {n}' for t, n in sorted(s.by_tier.items()))})",
        f"Dues this month: {s.dues}",
        f"Overdue: {s.overdue} members, {s.overdue_dues}",
        f"Collected: {pct}%",
    ]
    return "\n".join(out)


def to_csv(st: Statement) -> str:
    """The statement's rows as CSV, attached to the email for spreadsheets."""
    buf = io.StringIO()
    w = csv.writer(buf, lineterminator="\n")
    w.writerow(["name", "tier", "dues", "status"])
    for r in st.rows:
        w.writerow([r.name, r.tier, str(r.dues), r.status])
    return buf.getvalue()
