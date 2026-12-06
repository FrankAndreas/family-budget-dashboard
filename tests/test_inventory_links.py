"""The budget asks the household inventory which things a booking or an investment became."""

import fake_hub
import pytest
from fake_inventory import FakeInventory

from app import inventory_client
from helpers import BASE_URL, add_transaction, category_id, create_account, register, user_id

LINKS = f"{BASE_URL}/inventory/links"
PUBLIC = "https://inventar.example.test"


@pytest.fixture
def inventory(monkeypatch):
    fake = FakeInventory()
    monkeypatch.setattr(inventory_client.client, "transport", fake)
    monkeypatch.setenv("INVENTORY_URL", "http://inventory.test:8089")
    # A trailing slash is stripped
    monkeypatch.setenv("INVENTORY_PUBLIC_URL", PUBLIC + "/")
    return fake


def booking(client, headers, **extra):
    account = create_account(client, headers)
    return add_transaction(client, headers, account, category_id(client, "Transportation"), 899, **extra).json()


def test_links_from_inventory(client, inventory):
    mum = register(client, "mum")
    b = booking(client, mum)
    inventory.answer = {"visible": [{"id": "x", "name": "Velo"}], "hidden": 1}
    body = client.get(LINKS, params={"transaction": b["id"]}, headers=mum).json()
    assert body["configured"] and body["reachable"]
    assert body["visible"] == [{"id": "x", "name": "Velo", "url": f"{PUBLIC}/sachen/x"}]
    assert body["hidden"] == 1
    assert body["new_url"] == f"{PUBLIC}/neu?budget_transaction={b['id']}"
    assert body["list_url"] == f"{PUBLIC}/sachen?budget_transaction={b['id']}"
    url, headers, query = inventory.calls[0]
    assert url.startswith("http://inventory.test:8089/api/budget-links?")
    assert headers == {"Authorization": f"Bearer {fake_hub.token('mum')}"}
    assert query == {"transaction": b["id"]}


def make_asset(client, headers):
    response = client.post(
        f"{BASE_URL}/assets",
        json={
            "name": "Velo",
            "price": 899,
            "purchase_date": "2026-07-01",
            "lifespan_years": 8,
            "owner_id": user_id(client, headers, "mum"),
        },
        headers=headers,
    )
    assert response.status_code == 200, response.text
    return response.json()


def test_purchase_booking_sends_both_ids(client, inventory):
    mum = register(client, "mum")
    asset = make_asset(client, mum)
    purchase = booking(client, mum, asset_id=asset["id"], asset_purchase=True)
    body = client.get(LINKS, params={"transaction": purchase["id"]}, headers=mum).json()
    assert inventory.calls[0][2] == {"transaction": purchase["id"], "asset": asset["id"]}
    assert body["new_url"].endswith(f"/neu?budget_transaction={purchase['id']}")
    # The list finds the purchase under either id, as the count does
    assert body["list_url"] == f"{PUBLIC}/sachen?budget_transaction={purchase['id']}&budget_asset={asset['id']}"
    # From the investment's side: the same two ids
    from_asset = client.get(LINKS, params={"asset": asset["id"]}, headers=mum).json()
    assert inventory.calls[1][2] == {"transaction": purchase["id"], "asset": asset["id"]}
    assert from_asset["list_url"] == body["list_url"]


def test_asset_without_purchase_booking(client, inventory):
    mum = register(client, "mum")
    asset = make_asset(client, mum)
    body = client.get(LINKS, params={"asset": asset["id"]}, headers=mum).json()
    assert inventory.calls[0][2] == {"asset": asset["id"]}
    assert body["new_url"] == f"{PUBLIC}/neu?budget_asset={asset['id']}"


def test_not_configured(client, monkeypatch):
    monkeypatch.delenv("INVENTORY_URL", raising=False)
    monkeypatch.setenv("INVENTORY_PUBLIC_URL", PUBLIC)
    mum = register(client, "mum")
    b = booking(client, mum)
    body = client.get(LINKS, params={"transaction": b["id"]}, headers=mum).json()
    assert body == {
        "configured": False,
        "reachable": False,
        "new_url": None,
        "list_url": None,
        "visible": [],
        "hidden": 0,
    }


@pytest.mark.parametrize("failure", ["raises", "refuses", "5xx", "redirect", "garbage"])
def test_inventory_down_is_not_an_error(client, inventory, caplog, failure):
    mum = register(client, "mum")
    b = booking(client, mum)
    if failure == "raises":
        inventory.error = OSError("no route")
    elif failure == "garbage":
        inventory.answer = ["not", "a", "dict"]
    else:
        inventory.status = {"refuses": 401, "5xx": 502, "redirect": 302}[failure]
    response = client.get(LINKS, params={"transaction": b["id"]}, headers=mum)
    assert response.status_code == 200
    body = response.json()
    assert body["configured"] and not body["reachable"]
    assert body["new_url"] == f"{PUBLIC}/neu?budget_transaction={b['id']}" and body["list_url"] is None
    assert body["visible"] == [] and body["hidden"] == 0
    assert fake_hub.token("mum") not in caplog.text


def test_other_parents_booking_404_and_inventory_not_asked(client, inventory):
    mum = register(client, "mum")
    dad = register(client, "dad")
    b = booking(client, mum)
    response = client.get(LINKS, params={"transaction": b["id"]}, headers=dad)
    assert response.status_code == 404 and response.json()["detail"] == "Transaction not found"
    asset = make_asset(client, mum)
    response = client.get(LINKS, params={"asset": asset["id"]}, headers=dad)
    assert response.status_code == 404 and response.json()["detail"] == "Investment not found"
    assert inventory.calls == []


def test_one_id_is_needed(client, inventory):
    mum = register(client, "mum")
    assert client.get(LINKS, headers=mum).status_code == 422
    assert client.get(LINKS, params={"transaction": "a", "asset": "b"}, headers=mum).status_code == 422
    assert inventory.calls == []


def test_purchase_booking_picked_by_date_then_id(client, inventory):
    """Two purchase bookings of one asset: preview and create must agree, so the oldest one wins."""
    from datetime import datetime

    from app import database, inventory_view, models

    mum = register(client, "mum")
    asset = make_asset(client, mum)
    later = booking(client, mum, asset_id=asset["id"], asset_purchase=True)
    earlier = booking(client, mum, asset_id=asset["id"], asset_purchase=True)
    with database.SessionLocal() as db:
        for row, day in ((later, 20), (earlier, 3)):
            db.get(models.Transaction, row["id"]).date = datetime(2026, 7, day, 12)
        db.commit()
        assert inventory_view.purchase_transaction(db, asset["id"]).id == earlier["id"]


def test_client_does_not_follow_redirects(monkeypatch):
    """A 3xx is an unavailable inventory, and the token is not sent on to the redirect's target."""
    import threading
    from http.server import BaseHTTPRequestHandler, HTTPServer

    seen = []

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            seen.append((self.path.split("?")[0], self.headers.get("Authorization")))
            self.send_response(302)
            self.send_header("Location", "/elsewhere")
            self.end_headers()

        def log_message(self, *args):
            pass

    server = HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    monkeypatch.setenv("INVENTORY_URL", f"http://127.0.0.1:{server.server_port}")
    try:
        with pytest.raises(inventory_client.InventoryUnavailable):
            inventory_client.InventoryClient().links("tok-secret", "t1", None)
    finally:
        server.shutdown()
    assert seen == [("/api/budget-links", "Bearer tok-secret")]
