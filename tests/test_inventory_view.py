"""What the household inventory reads from the budget: a booking or an investment, in cents, people by hub id."""

import fake_hub

from helpers import (
    BASE_URL,
    add_member,
    add_transaction,
    bearer,
    category_id,
    create_account,
    create_split,
    register,
    remove_from_hub,
    user_id,
)

INV = f"{BASE_URL}/inventory"
PDF = b"%PDF-1.4\n%fake but starts like a PDF\n"


def receipt(client, headers, items, **extra):
    account = create_account(client, headers)
    response = client.post(
        f"{BASE_URL}/transactions", json={"account_id": account, "items": items, **extra}, headers=headers
    )
    assert response.status_code == 200, response.text
    return response.json()


def line(client, name, amount, **extra):
    return {"name": name, "amount": amount, "category_id": category_id(client, "Clothing"), **extra}


def test_booking_with_items_for_inventory(client):
    mum = register(client, "mum")
    register(client, "kid", role="CHILD")
    kid_id = user_id(client, mum, "kid")
    booking = receipt(
        client,
        mum,
        [line(client, "Velo", 899, person_id=kid_id), line(client, "Rabatt", -50)],
        description="Velo Shop",
        date="2026-07-01T23:30:00Z",
    )
    body = client.get(f"{INV}/transactions/{booking['id']}", headers=mum).json()
    assert body["amount_cents"] == 84900 and body["text"] == "Velo Shop"
    # 23:30 UTC is already the next day in Zurich
    assert body["date"] == "2026-07-02"
    assert body["account_owner_hub_id"] == fake_hub.current.people["mum"].id
    assert body["member_hub_id"] is None and body["asset_id"] is None
    assert body["items"][0] == {
        "id": body["items"][0]["id"],
        "name": "Velo",
        "amount_cents": 89900,
        "person_hub_id": fake_hub.current.people["kid"].id,
    }
    assert body["items"][1]["amount_cents"] == -5000 and body["items"][1]["person_hub_id"] is None


def test_attachments_listed_with_type(client):
    mum = register(client, "mum")
    booking = receipt(client, mum, [line(client, "Hose", 40)])
    stored = client.post(
        f"{BASE_URL}/transactions/{booking['id']}/attachments", files={"file": ("quittung.pdf", PDF)}, headers=mum
    ).json()
    body = client.get(f"{INV}/transactions/{booking['id']}", headers=mum).json()
    assert body["attachments"] == [{"id": stored["id"], "filename": "quittung.pdf", "content_type": "application/pdf"}]


def test_other_parents_private_booking_is_404(client):
    mum = register(client, "mum")
    dad = register(client, "dad")
    booking = receipt(client, mum, [line(client, "Hose", 40)])
    response = client.get(f"{INV}/transactions/{booking['id']}", headers=dad)
    assert response.status_code == 404 and response.json()["detail"] == "Transaction not found"
    assert client.get(f"{INV}/transactions/nope", headers=dad).status_code == 404


def test_jugendlohn_child_reads_own_booking(client):
    kid = register(client, "kid", role="CHILD")
    booking = receipt(client, kid, [line(client, "Mütze", 20)])
    assert client.get(f"{INV}/transactions/{booking['id']}", headers=kid).status_code == 200


def test_dependent_child_refused(client):
    register(client, "mum")
    add_member(client, "little")
    response = client.get(f"{INV}/transactions/x", headers=bearer(fake_hub.token("little")))
    assert response.status_code == 403 and response.json()["detail"] == "You can look at your costs here, nothing else."


def make_asset(client, headers, **extra):
    if "split_id" not in extra:
        extra["owner_id"] = user_id(client, headers, "mum")
    response = client.post(
        f"{BASE_URL}/assets",
        json={"name": "Velo", "price": 899, "purchase_date": "2026-07-01", "lifespan_years": 8, **extra},
        headers=headers,
    )
    assert response.status_code == 200, response.text
    return response.json()


def test_purchase_booking_names_its_asset(client):
    mum = register(client, "mum")
    asset = make_asset(client, mum)
    account = create_account(client, mum)
    groceries = category_id(client, "Transportation")
    purchase = add_transaction(client, mum, account, groceries, 899, asset_id=asset["id"], asset_purchase=True).json()
    repair = add_transaction(client, mum, account, groceries, 20, asset_id=asset["id"]).json()
    assert client.get(f"{INV}/transactions/{purchase['id']}", headers=mum).json()["asset_id"] == asset["id"]
    assert client.get(f"{INV}/transactions/{repair['id']}", headers=mum).json()["asset_id"] is None


def test_asset_for_inventory(client):
    mum = register(client, "mum")
    dad = register(client, "dad")
    register(client, "kid", role="CHILD")
    remove_from_hub("Admin")
    split = create_split(client, mum, "Equal", {user_id(client, mum, "mum"): 50, user_id(client, mum, "dad"): 50})
    common = make_asset(client, mum, split_id=split.json()["id"])
    purchase = add_transaction(
        client,
        mum,
        create_account(client, mum),
        category_id(client, "Transportation"),
        899,
        asset_id=common["id"],
        asset_purchase=True,
        date="2026-07-01T10:00:00Z",
    ).json()
    body = client.get(f"{INV}/assets/{common['id']}", headers=dad).json()
    assert body == {
        "id": common["id"],
        "name": "Velo",
        "price_cents": 89900,
        "purchase_date": "2026-07-01",
        "owner_hub_id": None,
        "common": True,
        "purchase_transaction_id": purchase["id"],
    }
    kid = bearer(fake_hub.token("kid"))
    assert client.get(f"{INV}/assets/{common['id']}", headers=kid).status_code == 403
    private = make_asset(client, mum)
    body = client.get(f"{INV}/assets/{private['id']}", headers=mum).json()
    assert body["common"] is False and body["purchase_transaction_id"] is None
    assert body["owner_hub_id"] == fake_hub.current.people["mum"].id
    other = client.get(f"{INV}/assets/{private['id']}", headers=dad)
    assert other.status_code == 404 and other.json()["detail"] == "Investment not found"


def test_single_transaction_read(client):
    mum = register(client, "mum")
    dad = register(client, "dad")
    booking = receipt(client, mum, [line(client, "Hose", 40)])
    client.post(f"{BASE_URL}/transactions/{booking['id']}/attachments", files={"file": ("q.pdf", PDF)}, headers=mum)
    body = client.get(f"{BASE_URL}/transactions/{booking['id']}", headers=mum).json()
    assert body["id"] == booking["id"] and len(body["items"]) == 1 and len(body["attachments"]) == 1
    assert "state" in body
    assert client.get(f"{BASE_URL}/transactions/{booking['id']}", headers=dad).status_code == 404


def test_outside_refused(client):
    mum = register(client, "mum")
    headers = {**mum, "Cf-Connecting-Ip": "203.0.113.7"}
    assert client.get(f"{INV}/transactions/x", headers=headers).status_code == 401
