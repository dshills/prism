"""Order fees.

All amounts are Decimal. Every fee is rounded half-up to the cent, as the
payment processor rounds, and invoices add up the rounded fees.
"""

from __future__ import annotations

from dataclasses import dataclass
from decimal import ROUND_HALF_UP, Decimal

CENT = Decimal("0.01")
CARD_RATE = Decimal("0.029")
CARD_FIXED = Decimal("0.30")


@dataclass(frozen=True)
class Line:
    sku: str
    unit_price: Decimal
    quantity: int


def card_fee(subtotal: Decimal) -> Decimal:
    """The card processing fee on a subtotal."""
    fee = subtotal * CARD_RATE + CARD_FIXED
    return fee.quantize(CENT, rounding=ROUND_HALF_UP)


def subtotal(lines: list[Line]) -> Decimal:
    return sum((line.unit_price * line.quantity for line in lines), Decimal("0"))
