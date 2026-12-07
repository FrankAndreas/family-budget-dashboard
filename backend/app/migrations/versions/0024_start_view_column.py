"""The start view gets its own column (issue #215): the hub sync rewrites users.settings and could undo a choice."""

from alembic import op
import sqlalchemy as sa

revision = "0024"
down_revision = "0023"
branch_labels = None
depends_on = None


def upgrade() -> None:
    with op.batch_alter_table("users") as batch:
        batch.add_column(sa.Column("start_view", sa.String(), nullable=True))
    op.execute("UPDATE users SET start_view = json_extract(settings, '$.start_view') WHERE settings IS NOT NULL")
    op.execute("UPDATE users SET settings = json_remove(settings, '$.start_view') WHERE settings IS NOT NULL")


def downgrade() -> None:
    op.execute(
        "UPDATE users SET settings = json_set(COALESCE(settings, '{}'), '$.start_view', start_view)"
        " WHERE start_view IS NOT NULL"
    )
    with op.batch_alter_table("users") as batch:
        batch.drop_column("start_view")
