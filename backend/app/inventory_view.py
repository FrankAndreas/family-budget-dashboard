"""What the household inventory may read from the budget: one booking or investment, in integer cents, with people
named by their hub id (the inventory knows the hub, not this app's own ids)."""

from datetime import date, datetime, timezone
from typing import Optional

from sqlalchemy.orm import Session

from . import assets, attachments, crud, messages, models
from .reconcile import ZURICH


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
    purchase = (
        db.query(models.Transaction)
        .filter(models.Transaction.asset_id == asset.id, models.Transaction.asset_purchase.is_(True))
        .first()
    )
    return {
        "id": asset.id,
        "name": asset.name,
        "price_cents": None if asset.price is None else round(asset.price * 100),
        "purchase_date": asset.purchase_date,
        "owner_hub_id": hub_id_of(db, asset.owner_id),
        "common": asset.split_id is not None,
        "purchase_transaction_id": purchase.id if purchase else None,
    }
