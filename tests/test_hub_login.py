"""Logging in through the family hub, and the people the hub gives this app (spec 2026-10-30, part B)."""

import threading

import fake_hub
from helpers import BASE_URL, ADMIN, admin_headers, bearer, create_account, register, user_id

from app import database, hub, hub_people, models


def me(client, headers=None, **kwargs):
    return client.get(f"{BASE_URL}/me", headers=headers, **kwargs)


def test_no_token_401(client):
    assert me(client).status_code == 401


def test_unknown_token_401(client):
    assert me(client, bearer("tok-nobody")).status_code == 401


def test_cookie_login_needs_header_for_changes(client):
    client.cookies.set("hub_session", fake_hub.token(ADMIN))
    assert me(client).json()["username"] == ADMIN
    body = {"name": "Bank", "type": "BANK"}
    # Another site could make the browser send the cookie, but not this header
    refused = client.post(f"{BASE_URL}/accounts", json=body)
    assert refused.status_code == 403
    assert refused.json()["detail"] == "This request needs the app's own header."
    assert client.post(f"{BASE_URL}/accounts", json=body, headers={"X-Requested-With": "budget"}).status_code == 200


def test_no_access_403(client, family_hub):
    family_hub.add("Max", "PARENT", access=False)
    response = me(client, bearer(fake_hub.token("Max")))
    assert response.status_code == 403
    assert response.json()["code"] == "no_access"


def test_hub_down_503(client, family_hub):
    family_hub.down = True
    response = me(client, admin_headers(client))
    assert response.status_code == 503
    assert response.json()["code"] == "hub_unavailable"


def test_new_person_appears(client, family_hub):
    family_hub.add("Lena", "CHILD")
    found = {u["username"]: u for u in client.get(f"{BASE_URL}/users", headers=admin_headers(client)).json()}
    assert found["Lena"]["role"] == "CHILD"
    assert found["Lena"]["has_allowance"] is False


def test_existing_row_linked_by_name(client, family_hub):
    with database.SessionLocal() as db:
        before = db.query(models.User).filter(models.User.username == ADMIN).one()
        assert before.hub_id is None
    headers = admin_headers(client)
    account = create_account(client, headers)
    with database.SessionLocal() as db:
        after = db.query(models.User).filter(models.User.username == ADMIN).one()
        assert (after.id, after.hub_id) == (before.id, family_hub.people[ADMIN].id)
        assert db.query(models.Account).filter(models.Account.id == account).one().user_id == before.id


def test_removed_person_hidden_and_back(client, family_hub):
    lena = register(client, "Lena", "CHILD")
    account = create_account(client, lena)
    family_hub.remove_access("Lena")
    admin = admin_headers(client)
    assert "Lena" not in [u["username"] for u in client.get(f"{BASE_URL}/users", headers=admin).json()]
    assert me(client, lena).status_code == 403
    family_hub.give_access("Lena")
    assert "Lena" in [u["username"] for u in client.get(f"{BASE_URL}/users", headers=admin).json()]
    assert account in [a["id"] for a in client.get(f"{BASE_URL}/accounts", headers=lena).json()]


def test_rename_follows_hub(client, family_hub):
    register(client, "Lena", "CHILD")
    lena_id = user_id(client, admin_headers(client), "Lena")
    family_hub.rename("Lena", "Lea")
    assert user_id(client, admin_headers(client), "Lea") == lena_id


def test_names_swapped(client, family_hub):
    register(client, "Lena", "CHILD")
    register(client, "Max", "CHILD")
    admin = admin_headers(client)
    lena, max_ = user_id(client, admin, "Lena"), user_id(client, admin, "Max")
    family_hub.rename("Lena", "Tmp")
    family_hub.rename("Max", "Lena")
    family_hub.rename("Tmp", "Max")
    assert (user_id(client, admin, "Max"), user_id(client, admin, "Lena")) == (lena, max_)


def test_role_and_language_follow_hub(client, family_hub):
    register(client, "Lena", "CHILD")
    family_hub.set_role("Lena", "PARENT")
    family_hub.set_language("Lena", "de")
    found = me(client, bearer(fake_hub.token("Lena"))).json()
    assert (found["role"], found["language"]) == ("PARENT", "de")


def test_theme_follows_hub(client, family_hub):
    register(client, "Lena", "CHILD")
    assert me(client, bearer(fake_hub.token("Lena"))).json()["theme"] == "aurora"
    # Passed on as the hub sends it: the page decides what it can show
    family_hub.set_theme("Lena", "daely")
    assert me(client, bearer(fake_hub.token("Lena"))).json()["theme"] == "daely"


def test_concurrent_first_requests(client, family_hub):
    family_hub.add("Lena", "CHILD")
    family_hub.add("Max", "CHILD")
    errors = []

    def refresh():
        try:
            with database.SessionLocal() as db:
                hub_people.refresh(db, fake_hub.token(ADMIN), force=True)
        except Exception as error:  # noqa: BLE001 - any error fails the test below
            errors.append(error)

    threads = [threading.Thread(target=refresh) for _ in range(4)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    assert errors == []
    with database.SessionLocal() as db:
        names = sorted(u.username for u in db.query(models.User))
    assert names == ["Admin", "Lena", "Max"]


def test_logout_is_in_the_hub(client):
    # "Log out" sends the browser to the hub's /logout, which ends the login for every app
    assert client.post(f"{BASE_URL}/logout", headers={"X-Requested-With": "budget"}).status_code in (404, 405)


def test_hub_login_url(client, monkeypatch):
    monkeypatch.setenv("HUB_PUBLIC_URL", "https://home.local.example.ch")
    assert client.get(f"{BASE_URL}/hub").json() == {"login_url": "https://home.local.example.ch"}


def test_removed_endpoints(client):
    admin = admin_headers(client)
    assert client.post(f"{BASE_URL}/login", json={"username": ADMIN, "pin": "0000"}).status_code in (404, 405)
    assert client.post(f"{BASE_URL}/users", json={"username": "X", "pin": "1234"}, headers=admin).status_code in (
        404,
        405,
    )
    assert client.post(f"{BASE_URL}/members", json={"username": "X"}, headers=admin).status_code in (404, 405)
    assert client.post(f"{BASE_URL}/me/logout-everywhere", headers=admin).status_code in (404, 405)
    assert client.patch(f"{BASE_URL}/me/language", json={"language": "de"}, headers=admin).status_code in (404, 405)
    admin_id = user_id(client, admin, ADMIN)
    assert client.put(f"{BASE_URL}/users/{admin_id}", json={"username": "Boss"}, headers=admin).status_code == 422


# App integration review 2026-11-07: someone who only opens this app never opens the hub, which renews a login. In its
# last week the hub says so, and the page sends the browser through the hub once (frontend api.ts)
def test_a_login_in_its_last_week_is_renewed_through_the_hub(client, family_hub):
    headers = bearer(fake_hub.token(ADMIN))
    assert "X-Hub-Renew" not in client.get(f"{BASE_URL}/me", headers=headers).headers
    family_hub.renewing.add(ADMIN)
    hub.client.forget()
    assert client.get(f"{BASE_URL}/me", headers=headers).headers["X-Hub-Renew"] == "1"


# The person's look (light themes design 2026-11-29)

def test_theme_change_in_the_hub_is_seen_at_once(client, family_hub):
    # A person picks another look in the hub and comes back: the login is asked anew, but the people kept here are
    # younger than their refresh interval. Their stored theme must not win
    from dataclasses import replace

    headers = admin_headers(client)
    assert me(client, headers).json()["theme"] == "aurora"
    family_hub.people[ADMIN] = replace(family_hub.people[ADMIN], theme="pastel")
    hub.client.forget()
    assert me(client, headers).json()["theme"] == "pastel"


def test_a_look_that_differs_during_an_outage_keeps_the_person_in(client, family_hub):
    # The kept login (or its grace answer while the hub is down) can carry an older theme than the people kept here:
    # during an outage that must not turn into "hub can't be reached"
    headers = admin_headers(client)
    assert me(client, headers).status_code == 200
    with database.SessionLocal() as db:
        row = db.query(models.User).filter(models.User.username == ADMIN).one()
        row.settings = {**(row.settings or {}), "theme": "pastel"}
        db.commit()
    family_hub.down = True
    response = me(client, headers)
    assert response.status_code == 200 and response.json()["theme"] == "pastel"


def test_a_look_the_kept_login_lags_behind_is_refreshed_once(client, family_hub, monkeypatch):
    # The people kept here already have the new theme, the login the client keeps (up to a minute, or its grace answer
    # during an outage) still the old one: one forced refresh can't settle that, so it isn't repeated on every request
    from dataclasses import replace

    headers = admin_headers(client)
    assert me(client, headers).json()["theme"] == "aurora"
    family_hub.people[ADMIN] = replace(family_hub.people[ADMIN], theme="pastel")
    with database.SessionLocal() as db:
        row = db.query(models.User).filter(models.User.username == ADMIN).one()
        row.settings = {**(row.settings or {}), "theme": "pastel"}
        db.commit()
    calls = []
    real = hub.client.fetch_people
    monkeypatch.setattr(hub.client, "fetch_people", lambda token: calls.append(1) or real(token))
    for _ in range(3):
        assert me(client, headers).status_code == 200
    assert len(calls) <= 1


def test_a_look_set_back_is_seen_at_once(client, family_hub):
    # A parent changes the look A to B in the hub: the login the person keeps still says A, one refresh is forced.
    # When they pick A again themselves, that must be forced anew, not mistaken for the old A
    from dataclasses import replace

    headers = admin_headers(client)
    assert me(client, headers).json()["theme"] == "aurora"
    family_hub.people[ADMIN] = replace(family_hub.people[ADMIN], theme="pastel")
    with database.SessionLocal() as db:
        row = db.query(models.User).filter(models.User.username == ADMIN).one()
        row.settings = {**(row.settings or {}), "theme": "pastel"}
        db.commit()
    assert me(client, headers).status_code == 200  # kept login lags: forced once
    hub.client.forget()
    assert me(client, headers).json()["theme"] == "pastel"  # login and people agree
    family_hub.people[ADMIN] = replace(family_hub.people[ADMIN], theme="aurora")
    hub.client.forget()
    assert me(client, headers).json()["theme"] == "aurora"


def test_a_skipped_forced_refresh_is_tried_again(client, family_hub, monkeypatch):
    # Another refresh was running and may have fetched the people from before the change: the skipped, forced one
    # must not count as done
    from dataclasses import replace

    headers = admin_headers(client)
    assert me(client, headers).json()["theme"] == "aurora"
    family_hub.people[ADMIN] = replace(family_hub.people[ADMIN], theme="pastel")
    hub.client.forget()
    real = hub_people.refresh
    skipped = []

    def refresh(db, token, force=False):
        if force and not skipped:
            skipped.append(1)
            return False
        return real(db, token, force)

    monkeypatch.setattr(hub_people, "refresh", refresh)
    assert me(client, headers).status_code == 200
    assert skipped
    assert me(client, headers).json()["theme"] == "pastel"


def test_two_logins_of_one_person_dont_take_turns(client, family_hub, monkeypatch):
    # Phone and tablet: the phone's login says the look the people kept here have, the tablet's kept login an older
    # one. The phone's requests must not make the tablet's force a hub call again each time, not even with the hub down
    from dataclasses import replace

    from app import auth

    assert me(client, admin_headers(client)).json()["theme"] == "aurora"
    family_hub.people[ADMIN] = replace(family_hub.people[ADMIN], theme="pastel")
    with database.SessionLocal() as db:
        row = db.query(models.User).filter(models.User.username == ADMIN).one()
        row.settings = {**(row.settings or {}), "theme": "pastel"}
        db.commit()
    hub.client.forget()
    real_session = hub.client.session
    real_people = hub.client.fetch_people
    calls = []

    def as_admin(login_):
        return hub.Login(fake_hub.token(ADMIN)) if login_.token == "tablet-tok" else login_

    def session(login_):
        found = real_session(as_admin(login_))
        if login_.token == "tablet-tok":
            found = replace(found, person=replace(found.person, theme="aurora"))
        return found

    def fetch_people(login_):
        if login_.token == "tablet-tok":
            calls.append(1)
        return real_people(as_admin(login_))

    monkeypatch.setattr(hub.client, "session", session)
    monkeypatch.setattr(hub.client, "fetch_people", fetch_people)
    phone, tablet = bearer(fake_hub.token(ADMIN)), bearer("tablet-tok")
    for _ in range(6):
        assert me(client, phone).status_code == 200
        assert me(client, tablet).status_code == 200
    assert len(calls) <= 1
    auth._forced_for.clear()
    calls.clear()
    family_hub.down = True
    for _ in range(6):
        assert me(client, phone).status_code == 200
        assert me(client, tablet).status_code == 200
    assert len(calls) <= 1
