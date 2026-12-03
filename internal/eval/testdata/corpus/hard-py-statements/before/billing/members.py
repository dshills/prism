"""Club members, as the dues statement needs them."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import date
from decimal import Decimal


@dataclass(frozen=True)
class Member:
    id: int
    name: str
    tier: str
    dues: Decimal
    paid_through: date
    left_on: date | None = None


def load_members(conn, club_id: int) -> list[Member]:
    """Every member of the club, by name."""
    cur = conn.cursor()
    cur.execute(
        "SELECT id, name, tier, dues, paid_through, left_on"
        " FROM members WHERE club_id = %s ORDER BY name",
        (club_id,),
    )
    return [Member(*row) for row in cur.fetchall()]
