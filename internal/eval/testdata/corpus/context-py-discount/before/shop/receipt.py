"""Receipts for finished orders."""


def total(lines):
    """The price of lines in cents."""
    return sum(line["price"] * line["quantity"] for line in lines)
