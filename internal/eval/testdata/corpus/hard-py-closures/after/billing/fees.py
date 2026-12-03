"""Order fees.

All amounts are Decimal. Every fee is rounded half-up to the cent, as the
payment processor rounds, and invoices add up the rounded fees.

Card fees depend on the region the card was issued in. Some regions cap the
percentage part of the fee; the fixed part is always charged.
"""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass, field
from decimal import ROUND_HALF_UP, Decimal

CENT = Decimal("0.01")
ZERO = Decimal("0")


@dataclass(frozen=True)
class Line:
    sku: str
    unit_price: Decimal
    quantity: int


@dataclass(frozen=True)
class RegionFees:
    rate: Decimal
    fixed: Decimal
    cap: Decimal | None = None


REGIONS: dict[str, RegionFees] = {
    "us": RegionFees(rate=Decimal("0.029"), fixed=Decimal("0.30")),
    "eu": RegionFees(rate=Decimal("0.014"), fixed=Decimal("0.25"), cap=Decimal("5.00")),
    "uk": RegionFees(rate=Decimal("0.015"), fixed=Decimal("0.20"), cap=Decimal("4.00")),
    "intl": RegionFees(rate=Decimal("0.039"), fixed=Decimal("0.30")),
}


def to_cents(amount: Decimal) -> Decimal:
    """Round an amount to the cent."""
    return amount.quantize(CENT, rounding=ROUND_HALF_UP)


def _region_fee(subtotal: Decimal, fees: RegionFees) -> Decimal:
    variable = subtotal * fees.rate
    if fees.cap is not None:
        variable = min(variable, fees.cap)
    return to_cents(variable + fees.fixed)


FEE_CALCULATORS: dict[str, Callable[[Decimal], Decimal]] = {
    region: (lambda subtotal: _region_fee(subtotal, fees)) for region, fees in REGIONS.items()
}


def card_fee(subtotal: Decimal, region: str = "us") -> Decimal:
    """The card processing fee on a subtotal, for a card issued in region.

    Unknown regions pay the international fee.
    """
    if subtotal <= ZERO:
        return ZERO
    calc = FEE_CALCULATORS.get(region, FEE_CALCULATORS["intl"])
    return calc(subtotal)


def subtotal(lines: list[Line]) -> Decimal:
    return sum((line.unit_price * line.quantity for line in lines), ZERO)


@dataclass
class Invoice:
    lines: list[Line] = field(default_factory=list)
    region: str = "us"
    discount: Decimal = ZERO

    @property
    def subtotal(self) -> Decimal:
        return subtotal(self.lines)

    @property
    def discounted(self) -> Decimal:
        """The subtotal less the discount, never below zero."""
        return max(ZERO, self.subtotal - self.discount)

    @property
    def fee(self) -> Decimal:
        return card_fee(self.discounted, self.region)

    @property
    def total(self) -> Decimal:
        return to_cents(self.discounted) + self.fee

    def summary(self) -> dict[str, str]:
        return {
            "subtotal": str(to_cents(self.subtotal)),
            "discount": str(to_cents(self.discount)),
            "fee": str(self.fee),
            "total": str(self.total),
        }
