"""The monthly run that emails each club's treasurer their dues statement."""

from __future__ import annotations

import logging
from collections.abc import Iterator
from dataclasses import dataclass, field
from datetime import date

from billing.statement import build_statement, render, to_csv

log = logging.getLogger(__name__)


@dataclass(frozen=True)
class Club:
    id: int
    name: str
    treasurer_email: str


@dataclass
class RunResult:
    sent: list[int] = field(default_factory=list)
    skipped: list[int] = field(default_factory=list)
    failed: dict[int, str] = field(default_factory=dict)


def iter_clubs(conn) -> Iterator[Club]:
    cur = conn.cursor()
    try:
        cur.execute(
            "SELECT id, name, treasurer_email FROM clubs"
            " WHERE treasurer_email IS NOT NULL AND closed_on IS NULL ORDER BY id"
        )
        for row in cur.fetchall():
            yield Club(*row)
    finally:
        cur.close()


def run_monthly(conn, mailer, as_of: date) -> RunResult:
    """Send every open club its statement. One club failing does not stop
    the others; the failures are reported and retried by hand."""
    result = RunResult()
    for club in iter_clubs(conn):
        try:
            st = build_statement(conn, club.id, as_of)
            if st.summary.members == 0:
                result.skipped.append(club.id)
                continue
            mailer.send(
                to=club.treasurer_email,
                subject=f"{club.name}: dues statement for {as_of:%B %Y}",
                body=render(st),
                attachments={f"dues-{club.id}-{as_of:%Y-%m}.csv": to_csv(st)},
            )
        except Exception as exc:  # noqa: BLE001 - report every failure, keep going
            log.exception("statement for club %s failed", club.id)
            result.failed[club.id] = str(exc)
            continue
        result.sent.append(club.id)
    log.info(
        "dues statements: %d sent, %d skipped, %d failed",
        len(result.sent), len(result.skipped), len(result.failed),
    )
    return result
