"""Each person's start view (design 2026-12-07): the sub-tab the app opens with, stored in users.start_view."""

from typing import Literal, Optional, get_args

from sqlalchemy.orm import Session

from . import messages, models

StartViewKey = Literal["overview", "analytics", "common", "budgets", "bills", "wishes", "investments"]
KEYS: tuple[str, ...] = get_args(StartViewKey)


# A child doesn't see these sub-tabs (frontend/src/navigation.ts); Common also needs a second parent, who may come
# later, so a parent may choose it and the app falls back to Accounts meanwhile
PARENT_ONLY = {"common", "bills", "investments"}


def set_start_view(db: Session, user: models.User, key: Optional[str]) -> models.User:
    """Store (or, with None, forget) the person's start view."""
    if key in PARENT_ONLY and user.role != models.UserRole.PARENT:
        raise messages.CodedError(403, "start_view_parents_only")
    user.start_view = key
    db.commit()
    db.refresh(user)
    return user
