"""Receipts for finished orders."""

from shop.discounts import apply_discount


def total(lines):
    """The price of lines in cents."""
    return sum(line["price"] * line["quantity"] for line in lines)


def build_receipt(order):
    """The receipt for order, with what its discount code saved."""
    lines = order["lines"]
    if not order.get("code"):
        return {"lines": lines, "total": total(lines), "saved": 0}
    discounted = apply_discount(lines, order["code"])
    return {
        "lines": discounted,
        "total": total(discounted),
        "saved": total(lines) - total(discounted),
    }
