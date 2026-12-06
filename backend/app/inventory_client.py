"""The household inventory (FrankAndreas/family-inventory) as the budget asks it: which things a booking or an
investment became, with the viewer's own hub token. Settings are read when used: INVENTORY_URL (how the backend
reaches the inventory) and INVENTORY_PUBLIC_URL (the browser's address of it). Empty: the connection is off."""

import json
import os
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Callable
from typing import Optional

TIMEOUT_SECONDS = 5

# url, headers -> status, body, content type
Transport = Callable[[str, dict[str, str]], tuple[int, bytes, str]]


class InventoryUnavailable(Exception):
    """The inventory doesn't answer usefully (down, timeout, any error status, garbage). Never carries the token."""


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """A redirect comes back as its status: following it would carry the person's token to wherever it points."""

    def redirect_request(self, *args, **kwargs):
        return None


_opener = urllib.request.build_opener(_NoRedirect)


def _http(url: str, headers: dict[str, str]) -> tuple[int, bytes, str]:
    request = urllib.request.Request(url, headers=headers)
    try:
        with _opener.open(request, timeout=TIMEOUT_SECONDS) as response:  # nosec B310 - the inventory's URL
            return response.status, response.read(), response.headers.get("Content-Type", "")
    except urllib.error.HTTPError as error:
        return error.code, b"", ""
    except (urllib.error.URLError, OSError) as error:
        # Only the kind of failure: the request carries the person's login
        raise InventoryUnavailable(type(error).__name__) from None


def _setting(name: str) -> str:
    return os.environ.get(name, "").strip()


class InventoryClient:
    def __init__(self, transport: Optional[Transport] = None):
        self.transport: Transport = transport or _http

    def configured(self) -> bool:
        return bool(_setting("INVENTORY_URL") and _setting("INVENTORY_PUBLIC_URL"))

    def public_url(self) -> str:
        return _setting("INVENTORY_PUBLIC_URL").rstrip("/")

    def links(self, token: str, transaction_id: Optional[str], asset_id: Optional[str]) -> dict:
        """{visible: [{id, name}], hidden: int}, as the inventory answers."""
        query = {k: v for k, v in (("transaction", transaction_id), ("asset", asset_id)) if v}
        encoded = urllib.parse.urlencode(query, quote_via=urllib.parse.quote)
        url = f"{_setting('INVENTORY_URL').rstrip('/')}/api/budget-links?{encoded}"
        try:
            status, body, _ = self.transport(url, {"Authorization": f"Bearer {token}"})
        except InventoryUnavailable:
            raise
        except (urllib.error.URLError, OSError) as error:
            raise InventoryUnavailable(type(error).__name__) from None
        if status != 200:
            # 3xx is a misconfigured address, 4xx a login or access the inventory refuses, 5xx it is down
            raise InventoryUnavailable(str(status))
        try:
            answer = json.loads(body)
            visible = [{"id": str(t["id"]), "name": str(t["name"])} for t in answer["visible"]]
            hidden = int(answer["hidden"])
        except ValueError, TypeError, KeyError:
            raise InventoryUnavailable("garbage") from None
        return {"visible": visible, "hidden": hidden}


client = InventoryClient()
