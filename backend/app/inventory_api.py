"""What the household inventory reads: one booking or investment (the rules are in inventory_view.py)."""

from fastapi import APIRouter, Depends
from sqlalchemy.orm import Session

from . import auth, database, inventory_view, models, schemas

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
