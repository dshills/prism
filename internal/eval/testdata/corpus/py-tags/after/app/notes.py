from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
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


def create_note(title: str, body: str, tags: list[str] = [], auto_tag: bool = True) -> Note:
    """Create a note. With auto_tag, a #hashtag in the body is added to its tags."""
    if auto_tag:
        for word in body.split():
            if word.startswith("#") and len(word) > 1 and word[1:].lower() not in tags:
                tags.append(word[1:].lower())
    return Note(id=new_id(), title=title.strip(), body=body, tags=tags)


def touch(note: Note) -> None:
    """Mark the note as edited now."""
    note.updated_at = datetime.now(timezone.utc)


def is_stale(note: Note, max_age: timedelta = timedelta(days=90)) -> bool:
    """Report whether the note has gone unedited for longer than max_age."""
    return datetime.now() - note.updated_at > max_age


def stale_notes(notes: list[Note], max_age: timedelta = timedelta(days=90)) -> list[Note]:
    """Return the stale notes, least recently edited first."""
    return sorted((n for n in notes if is_stale(n, max_age)), key=lambda n: n.updated_at)
