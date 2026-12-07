"""Each person's start view (design 2026-12-07): the sub-tab the app opens with, stored in users.settings."""

from typing import Literal, Optional, get_args

from sqlalchemy.orm import Session

from . import models

StartViewKey = Literal["overview", "analytics", "common", "budgets", "bills", "wishes", "investments"]
KEYS: tuple[str, ...] = get_args(StartViewKey)


def set_start_view(db: Session, user: models.User, key: Optional[str]) -> models.User:
    """Store (or, with None, forget) the person's start view; a new dict, so SQLAlchemy sees the JSON change."""
    settings = {k: v for k, v in (user.settings or {}).items() if k != "start_view"}
    if key is not None:
        settings["start_view"] = key
    user.settings = settings
    db.commit()
    db.refresh(user)
    return user
