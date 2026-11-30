"""Who is logged in: the family hub's login (spec 2026-10-30, part B).

At home the browser sends the hub's cookie `hub_session` (set for local.<domain>, so every family app gets it); tests
and scripts may send the same token as `Authorization: Bearer`. The hub says whose login it is and whether they may
use this app; the app's people come from the hub too (hub_people.py). No PINs here any more."""

import logging
from typing import Optional

from fastapi import Depends, Request, Response, status
from fastapi.concurrency import run_in_threadpool
from sqlalchemy.orm import Session

from . import database, hub, hub_people, i18n, messages, models, privacy

logger = logging.getLogger(__name__)

# The login theme a people refresh was last forced for, per person and login: one person's logins
# on several devices can carry different looks and mustn't take turns forcing (family-sized, so never pruned)
_forced_for: dict[tuple[int, str], str] = {}

COOKIE = "hub_session"
# With the cookie, a change must carry this header: another site can make the browser send the cookie (sibling apps
# share the site), but not a custom header without this app allowing it (spec: CSRF)
CSRF_HEADER = "X-Requested-With"
CSRF_VALUE = "budget"
SAFE_METHODS = {"GET", "HEAD", "OPTIONS"}
TUNNEL_HEADER = "Cf-Connecting-Ip"
# All a dependent child (no Jugendlohn) may ask: who they are, and their own costs (read-only, spec 2026-10-30)
# The hub login is in its last week (app integration review 2026-11-07)
RENEW_HEADER = "X-Hub-Renew"
CHILD_PATHS = {("GET", "/api/v1/me"), ("GET", "/api/v1/my-costs")}


def request_token(request: Request) -> tuple[Optional[str], bool]:
    """The hub token of the request, and whether it came as the cookie."""
    scheme, _, value = request.headers.get("Authorization", "").partition(" ")
    if scheme.lower() == "bearer" and value.strip():
        return value.strip(), False
    cookie = request.cookies.get(COOKIE)
    return (cookie, True) if cookie else (None, False)


def _not_logged_in() -> messages.CodedError:
    return messages.CodedError(status.HTTP_401_UNAUTHORIZED, "not_logged_in", headers={"WWW-Authenticate": "Bearer"})


def _active(db: Session, hub_id: int) -> Optional[models.User]:
    return db.query(models.User).filter(models.User.hub_id == hub_id, models.User.is_active.is_(True)).first()


def _resolve(request: Request, db: Session) -> tuple[models.User, hub.HubPerson, bool]:
    """The person behind the request's login, as here and in the hub, and whether the hub login asks to be renewed.
    Blocking (the hub, the database): runs in a worker thread."""
    # Home-only: Cloudflare sets this on everything through its tunnel (only the receipt mails come that way, with their
    # own secret); a hub login arriving from outside can only be a stolen home cookie (family-hub README, "For apps")
    if TUNNEL_HEADER in request.headers:
        raise _not_logged_in()
    token, from_cookie = request_token(request)
    if not token:
        raise _not_logged_in()
    if from_cookie and request.method not in SAFE_METHODS and request.headers.get(CSRF_HEADER) != CSRF_VALUE:
        raise messages.CodedError(status.HTTP_403_FORBIDDEN, "csrf")
    try:
        session = hub.client.session(hub.Login(token))
        person = session.person
        if person is None:
            raise _not_logged_in()
        if not session.access:
            raise messages.CodedError(status.HTTP_403_FORBIDDEN, "no_access")
        forced_key = (person.id, hub.client._key(hub.Login(token)))
        hub_people.refresh(db, token)
        user = _active(db, person.id)
        if user is None:
            # Given access a moment ago: the people kept here are older than that
            hub_people.refresh(db, token, force=True)
            user = _active(db, person.id)
        if user is None:
            # Another request of theirs was refreshing at the same moment: wait for it, then look again
            hub_people.wait_for_running(hub.TIMEOUT_SECONDS)
            user = _active(db, person.id)
        elif user.theme != person.theme and _forced_for.get(forced_key) != person.theme:
            # The look picked in the hub a moment ago (light themes design 2026-11-29). The kept login can also be
            # older than the people: during an outage the person kept here still answers. Once per person and login
            # theme: when the login is the older one, another refresh can't settle it (light themes minors)
            ran = True
            try:
                ran = hub_people.refresh(db, token, force=True)
            except hub.HubUnavailable:
                pass
            if ran:
                _forced_for[forced_key] = person.theme
            else:
                # Skipped, another refresh is running and may have fetched before the change: wait, and force again
                # at the next request
                hub_people.wait_for_running(hub.TIMEOUT_SECONDS)
            db.refresh(user)
        elif user.theme == person.theme:
            # Settled: a look set back to an earlier one must be forced anew
            _forced_for.pop(forced_key, None)
    except hub.HubUnavailable as error:
        logger.warning("The family hub can't be reached (%s)", error)
        raise messages.CodedError(status.HTTP_503_SERVICE_UNAVAILABLE, "hub_unavailable") from None
    if user is None:
        raise messages.CodedError(status.HTTP_403_FORBIDDEN, "no_access")
    if user.role == models.UserRole.CHILD and not user.has_allowance:
        if (request.method, request.url.path) not in CHILD_PATHS:
            raise messages.CodedError(status.HTTP_403_FORBIDDEN, "read_only_child")
    return user, person, session.renew


async def get_current_user_from_token(
    request: Request, response: Response, db: Session = Depends(database.get_db)
) -> models.User:
    user, person, renew = await run_in_threadpool(_resolve, request, db)
    if renew:
        # The hub login is in its last week: the page sends the browser once through the hub, which renews it
        response.headers[RENEW_HEADER] = "1"
    # From here on, the request speaks the person's language (the hub's, which may be newer than the row's). Set here,
    # in the request's own context: a worker thread's setting wouldn't reach the endpoint
    i18n.set_current(person.language if person.language in i18n.LANGUAGES else i18n.user_language(user))
    return user


async def get_optional_user(
    request: Request, response: Response, db: Session = Depends(database.get_db)
) -> Optional[models.User]:
    """The logged-in person if the request has a valid login, else None (for endpoints open to everyone)."""
    if request_token(request)[0] is None:
        return None
    try:
        return await get_current_user_from_token(request, response, db)
    except messages.CodedError:
        return None


def require_parent(current_user: models.User = Depends(get_current_user_from_token)) -> models.User:
    """The logged-in parent, for routes only parents use (common budget, investments, planned costs)."""
    privacy.parents_only("common_parents_only")(current_user)
    return current_user
