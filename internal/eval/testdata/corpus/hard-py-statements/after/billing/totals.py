"""Totals for the dues statement."""

from __future__ import annotations

from collections import Counter
from collections.abc import Iterable
from dataclasses import dataclass, field
from datetime import date
from decimal import Decimal

from billing.members import Member

ZERO = Decimal("0")


@dataclass
class Summary:
    members: int = 0
    dues: Decimal = ZERO
    overdue: int = 0
    overdue_dues: Decimal = ZERO
    by_tier: Counter[str] = field(default_factory=Counter)

    @property
    def collected_share(self) -> Decimal:
        """The share of the month's dues not overdue, from 0 to 1."""
        if self.dues == ZERO:
            return Decimal("1")
        return (self.dues - self.overdue_dues) / self.dues


def summarize(members: Iterable[Member], as_of: date) -> Summary:
    s = Summary()
    for m in members:
        s.members += 1
        s.dues += m.dues
        s.by_tier[m.tier] += 1
        if m.is_overdue(as_of):
            s.overdue += 1
            s.overdue_dues += m.dues
    return s
