"""Discount codes."""

RATES = {"SPRING10": 10, "STAFF25": 25}


def apply_discount(lines, code):
    """Take the discount for code off each line's price.

    Returns lines, for chaining.
    """
    rate = RATES.get(code, 0)
    for line in lines:
        line["price"] -= line["price"] * rate // 100
    return lines
