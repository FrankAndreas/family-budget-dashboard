-- Planned costs. No ORDER BY: Python has none.

-- name: PlannedCosts :many
SELECT * FROM planned_costs;

-- name: PlannedCostsByFrequency :many
SELECT * FROM planned_costs WHERE frequency = ?;

-- name: CommonPlannedCosts :many
SELECT * FROM planned_costs WHERE split_id IS NOT NULL;

-- name: PlannedCostsOfOwner :many
SELECT * FROM planned_costs WHERE owner_id = ?;

-- name: PlannedCostByID :one
SELECT * FROM planned_costs WHERE id = ?;

-- name: InsertPlannedCost :exec
INSERT INTO planned_costs (id, name, category_id, amount, frequency, due_month, owner_id, split_id, notes)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdatePlannedCost :exec
UPDATE planned_costs SET name = ?, category_id = ?, amount = ?, frequency = ?, due_month = ?, owner_id = ?,
    split_id = ?, notes = ?
WHERE id = ?;

-- name: SetPlannedCostOwner :exec
UPDATE planned_costs SET owner_id = ?, split_id = ? WHERE id = ?;

-- name: DeletePlannedCost :exec
DELETE FROM planned_costs WHERE id = ?;
