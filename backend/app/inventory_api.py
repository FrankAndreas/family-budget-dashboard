"""What the household inventory reads: one booking or investment, and what it asks the inventory (the rules are in
inventory_view.py)."""

from typing import Optional

from fastapi import APIRouter, Depends, Request
from sqlalchemy.orm import Session

from . import auth, database, inventory_view, messages, models, schemas

router = APIRouter()


@router.get("/inventory/transactions/{transaction_id}", response_model=schemas.InventoryTransaction)
def read_transaction(
    transaction_id: str,
    current_user: models.User = Depends(auth.get_current_user_from_token),
    db: Session = Depends(database.get_db),
):
    return inventory_view.transaction_view(db, current_user, transaction_id)


@router.get("/inventory/assets/{asset_id}", response_model=schemas.InventoryAsset)
def read_asset(
    asset_id: str,
    current_user: models.User = Depends(auth.require_parent),
    db: Session = Depends(database.get_db),
):
    return inventory_view.asset_view(db, current_user, asset_id)


@router.get("/inventory/links", response_model=schemas.InventoryLinks)
def read_links(
    request: Request,
    transaction: Optional[str] = None,
    asset: Optional[str] = None,
    current_user: models.User = Depends(auth.get_current_user_from_token),
    db: Session = Depends(database.get_db),
):
    if (transaction is None) == (asset is None):
        raise messages.api_error(422, "inventory_link_one_id")
    token, _ = auth.request_token(request)
    return inventory_view.links(db, current_user, token or "", transaction, asset)
