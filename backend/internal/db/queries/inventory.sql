-- The booking that bought an investment; of several, always the same one.
-- name: PurchaseOfAsset :one
SELECT * FROM transactions WHERE asset_id = ? AND asset_purchase IS 1 ORDER BY date, id LIMIT 1;
