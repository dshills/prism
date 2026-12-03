"""Club members, as the dues statement needs them.

The largest clubs have tens of thousands of members, so members are read
from the database in batches rather than all at once.
"""

from __future__ import annotations

from collections.abc import Iterable, Iterator
from dataclasses import dataclass
from datetime import date
from decimal import Decimal

BATCH_SIZE = 500


@dataclass(frozen=True)
class Member:
    id: int
    name: str
    tier: str
    dues: Decimal
    paid_through: date
    left_on: date | None = None

    def is_active(self, as_of: date) -> bool:
        return self.left_on is None or self.left_on > as_of

    def is_overdue(self, as_of: date) -> bool:
        return self.paid_through < as_of


def iter_members(conn, club_id: int, batch_size: int = BATCH_SIZE) -> Iterator[Member]:
    """Every member of the club, by name, read batch_size rows at a time."""
    cur = conn.cursor()
    try:
        cur.execute(
            "SELECT id, name, tier, dues, paid_through, left_on"
            " FROM members WHERE club_id = %s ORDER BY name, id",
            (club_id,),
        )
        while True:
            rows = cur.fetchmany(batch_size)
            if not rows:
                return
            for row in rows:
                yield Member(*row)
    finally:
        cur.close()


def active(members: Iterable[Member], as_of: date) -> Iterator[Member]:
    """The members who had not left the club by as_of."""
    return (m for m in members if m.is_active(as_of))
