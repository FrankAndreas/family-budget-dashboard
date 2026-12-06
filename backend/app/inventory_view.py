"""What the household inventory may read from the budget: one booking or investment, in integer cents, with people
named by their hub id (the inventory knows the hub, not this app's own ids)."""

import logging
import urllib.parse
from datetime import date, datetime, timezone
from typing import Optional

from sqlalchemy.orm import Session

from . import assets, attachments, crud, inventory_client, messages, models, privacy
from .reconcile import ZURICH

logger = logging.getLogger(__name__)


def hub_id_of(db: Session, user_id: Optional[str]) -> Optional[int]:
    if user_id is None:
        return None
    person = db.query(models.User).filter(models.User.id == user_id).first()
    return person.hub_id if person else None


def local_day(moment: datetime) -> date:
    # Dates are stored as naive UTC; the family's day is the Swiss one
    return moment.replace(tzinfo=timezone.utc).astimezone(ZURICH).date()


def transaction_view(db: Session, user: models.User, transaction_id: str) -> dict:
    transaction = crud.get_transaction(db, transaction_id)
    if not transaction or not attachments.can_access(db, user, transaction, write=False):
        raise messages.api_error(404, "transaction_not_found")
    account = db.query(models.Account).filter(models.Account.id == transaction.account_id).first()
    return {
        "id": transaction.id,
        "date": local_day(transaction.date),
        "text": transaction.description or "",
        "amount_cents": round(abs(transaction.amount) * 100),
        "account_owner_hub_id": hub_id_of(db, account.user_id if account else None),
        "member_hub_id": hub_id_of(db, transaction.member_id),
        "asset_id": transaction.asset_id if transaction.asset_purchase else None,
        "items": [
            {
                "id": item.id,
                "name": item.name,
                # Keeps its sign: negative is a discount or a deposit
                "amount_cents": round(item.amount * 100),
                "person_hub_id": hub_id_of(db, item.person_id),
            }
            for item in sorted(transaction.items, key=lambda i: i.position)
        ],
        "attachments": [
            {"id": a.id, "filename": a.filename, "content_type": a.content_type} for a in transaction.attachments
        ],
    }


def asset_view(db: Session, user: models.User, asset_id: str) -> dict:
    asset = assets.get_asset(db, user, asset_id)
    purchase = purchase_transaction(db, asset.id)
    return {
        "id": asset.id,
        "name": asset.name,
        "price_cents": None if asset.price is None else round(asset.price * 100),
        "purchase_date": asset.purchase_date,
        "owner_hub_id": hub_id_of(db, asset.owner_id),
        "common": asset.split_id is not None,
        "purchase_transaction_id": purchase.id if purchase else None,
    }


def purchase_transaction(db: Session, asset_id: str) -> Optional[models.Transaction]:
    return (
        db.query(models.Transaction)
        .filter(models.Transaction.asset_id == asset_id, models.Transaction.asset_purchase.is_(True))
        # Preview and create must pick the same booking when there are several
        .order_by(models.Transaction.date, models.Transaction.id)
        .first()
    )


def links(db: Session, user: models.User, token: str, transaction_id: Optional[str], asset_id: Optional[str]) -> dict:
    """The things the inventory made of a booking or an investment (one of the two ids). A purchase booking and its
    investment ask for each other, so one purchase counts once. The budget's own access check comes first; the
    inventory is not asked for what this person may not see, and never makes this an error."""
    if transaction_id is not None:
        transaction = crud.get_transaction(db, transaction_id)
        if not transaction or not attachments.can_access(db, user, transaction, write=False):
            raise messages.api_error(404, "transaction_not_found")
        param, own_id = "budget_transaction", transaction.id
        ask_transaction = transaction.id
        ask_asset = transaction.asset_id if transaction.asset_purchase else None
    elif asset_id is not None:
        privacy.parents_only("common_parents_only")(user)
        asset = assets.get_asset(db, user, asset_id)
        purchase = purchase_transaction(db, asset.id)
        param, own_id = "budget_asset", asset.id
        ask_transaction, ask_asset = (purchase.id if purchase else None), asset.id
    else:
        raise ValueError("a booking or an investment")
    off: dict = {"configured": False, "reachable": False, "new_url": None, "list_url": None, "visible": [], "hidden": 0}
    if not inventory_client.client.configured():
        return off
    base = inventory_client.client.public_url()
    quoted = urllib.parse.quote(own_id, safe="")
    new_url = f"{base}/neu?{param}={quoted}"
    # A purchase known under both ids is found under either in the list, as the count does
    list_query = "&".join(
        f"{name}={urllib.parse.quote(value, safe='')}"
        for name, value in (("budget_transaction", ask_transaction), ("budget_asset", ask_asset))
        if value
    )
    try:
        answer = inventory_client.client.links(token, ask_transaction, ask_asset)
    except inventory_client.InventoryUnavailable as error:
        logger.warning("The inventory could not be asked for links: %s", error)
        return {**off, "configured": True, "new_url": new_url}
    return {
        "configured": True,
        "reachable": True,
        "new_url": new_url,
        "list_url": f"{base}/sachen?{list_query}",
        "visible": [
            {**thing, "url": f"{base}/sachen/{urllib.parse.quote(thing['id'], safe='')}"} for thing in answer["visible"]
        ],
        "hidden": answer["hidden"],
    }
