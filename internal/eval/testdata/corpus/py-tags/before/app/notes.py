from dataclasses import dataclass, field
from datetime import datetime, timezone
from uuid import uuid4


@dataclass
class Note:
    id: str
    title: str
    body: str
    tags: list[str] = field(default_factory=list)
    created_at: datetime = field(default_factory=lambda: datetime.now(timezone.utc))
    updated_at: datetime = field(default_factory=lambda: datetime.now(timezone.utc))


def new_id() -> str:
    return uuid4().hex


def summary(note: Note, width: int = 80) -> str:
    """Return the note's title and the start of its body on one line."""
    text = f"{note.title}: {' '.join(note.body.split())}"
    if len(text) <= width:
        return text
    return text[: width - 1] + "…"
