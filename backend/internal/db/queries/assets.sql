-- Investments. No ORDER BY where Python has none (AssetByID and SetAssetPurchase are with the bookings).

-- name: Assets :many
SELECT * FROM assets;

-- The common ones that are still there.
-- name: CommonAssets :many
SELECT * FROM assets WHERE split_id IS NOT NULL AND archived_on IS NULL;

-- name: AssetsOfOwner :many
SELECT * FROM assets WHERE owner_id = ?;

-- name: InsertAsset :exec
INSERT INTO assets (id, name, price, purchase_date, lifespan_years, owner_id, split_id, notes, archived_on, kind,
                    lease_rate, lease_months, lease_final)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateAsset :exec
UPDATE assets SET name = ?, price = ?, purchase_date = ?, lifespan_years = ?, owner_id = ?, split_id = ?, notes = ?,
    archived_on = ?, kind = ?, lease_rate = ?, lease_months = ?, lease_final = ?
WHERE id = ?;

-- name: SetAssetArchived :exec
UPDATE assets SET archived_on = ? WHERE id = ?;

-- name: SetAssetOwner :exec
UPDATE assets SET owner_id = ?, split_id = ? WHERE id = ?;

-- name: DeleteAsset :exec
DELETE FROM assets WHERE id = ?;

-- The follow-up expenses stay as normal expenses.
-- name: UnlinkAsset :exec
UPDATE transactions SET asset_id = NULL WHERE asset_id = ?;

-- name: TransactionsOfAsset :many
SELECT * FROM transactions WHERE asset_id = ?;

-- name: ExpensesOfAsset :many
SELECT * FROM transactions WHERE asset_id = ? AND asset_purchase IS 0 ORDER BY date DESC;

-- name: TagsOfAsset :many
SELECT l.tag_id FROM asset_tags l JOIN tags t ON t.id = l.tag_id WHERE l.asset_id = ? ORDER BY t.name;

-- name: InsertAssetTag :exec
INSERT INTO asset_tags (asset_id, tag_id) VALUES (?, ?);

-- name: DeleteAssetTags :exec
DELETE FROM asset_tags WHERE asset_id = ?;
