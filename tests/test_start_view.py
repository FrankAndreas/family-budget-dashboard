"""Each person's start view (design 2026-12-07): stored with the person, so the same on every device."""

from helpers import BASE_URL, add_member, bearer, register, set_language


def me(client, headers):
    return client.get(f"{BASE_URL}/me", headers=headers).json()


def put(client, headers, value):
    return client.put(f"{BASE_URL}/me/start-view", headers=headers, json={"start_view": value})


def test_no_start_view_by_default(client):
    mum = register(client, "mum")
    assert me(client, mum)["start_view"] is None


def test_a_person_sets_their_start_view(client):
    mum = register(client, "mum")
    response = put(client, mum, "budgets")
    assert response.status_code == 200
    assert response.json()["start_view"] == "budgets"
    assert me(client, mum)["start_view"] == "budgets"


def test_null_resets_to_the_default(client):
    mum = register(client, "mum")
    put(client, mum, "budgets")
    assert put(client, mum, None).status_code == 200
    assert me(client, mum)["start_view"] is None


def test_unknown_key_is_rejected(client):
    mum = register(client, "mum")
    put(client, mum, "wishes")
    for value in ("settings", "x"):
        assert put(client, mum, value).status_code == 422
    assert me(client, mum)["start_view"] == "wishes"


def test_the_hub_sync_keeps_the_start_view(client):
    mum = register(client, "mum")
    put(client, mum, "wishes")
    set_language(mum, "de")
    found = me(client, mum)
    assert found["language"] == "de"
    assert found["start_view"] == "wishes"


def test_a_jugendlohn_child_sets_their_own(client):
    register(client, "mum")
    kid = register(client, "kid", role="CHILD")
    assert put(client, kid, "analytics").status_code == 200
    assert me(client, kid)["start_view"] == "analytics"


def test_a_dependent_child_cannot(client):
    import fake_hub

    register(client, "mum")
    add_member(client, "kim")
    assert put(client, bearer(fake_hub.token("kim")), "budgets").status_code == 403


def test_it_is_only_ones_own(client):
    mum = register(client, "mum")
    dad = register(client, "dad")
    put(client, mum, "bills")
    assert me(client, dad)["start_view"] is None
