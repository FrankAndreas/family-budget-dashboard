-- As the Python backend's Alembic migrations made it (head 0024). Databases exist at this version: do not edit.
CREATE TABLE "accounts" (
	id VARCHAR NOT NULL, 
	user_id VARCHAR, 
	name VARCHAR, 
	type VARCHAR(8), iban VARCHAR, 
	PRIMARY KEY (id), 
	FOREIGN KEY(user_id) REFERENCES users (id)
);
CREATE TABLE alembic_version (
	version_num VARCHAR(32) NOT NULL, 
	CONSTRAINT alembic_version_pkc PRIMARY KEY (version_num)
);
CREATE TABLE article_rule_suggestion_tags (
	suggestion_id VARCHAR NOT NULL, 
	tag_id VARCHAR NOT NULL, 
	PRIMARY KEY (suggestion_id, tag_id), 
	FOREIGN KEY(suggestion_id) REFERENCES article_rule_suggestions (id) ON DELETE CASCADE, 
	FOREIGN KEY(tag_id) REFERENCES tags (id) ON DELETE CASCADE
);
CREATE TABLE article_rule_suggestions (
	id VARCHAR NOT NULL, 
	name VARCHAR NOT NULL, 
	name_key VARCHAR NOT NULL, 
	category_id VARCHAR NOT NULL, 
	created_at DATETIME, 
	updated_at DATETIME, 
	PRIMARY KEY (id), 
	UNIQUE (name_key), 
	FOREIGN KEY(category_id) REFERENCES categories (id) ON DELETE CASCADE
);
CREATE TABLE article_rule_tags (
	rule_id VARCHAR NOT NULL, 
	tag_id VARCHAR NOT NULL, 
	PRIMARY KEY (rule_id, tag_id), 
	FOREIGN KEY(rule_id) REFERENCES article_rules (id) ON DELETE CASCADE, 
	FOREIGN KEY(tag_id) REFERENCES tags (id) ON DELETE CASCADE
);
CREATE TABLE "article_rules" (
	id VARCHAR NOT NULL, 
	name VARCHAR NOT NULL, 
	category_id VARCHAR NOT NULL, 
	created_at DATETIME, 
	name_key VARCHAR NOT NULL, 
	PRIMARY KEY (id), 
	CONSTRAINT uq_article_rules_name_key UNIQUE (name_key), 
	FOREIGN KEY(category_id) REFERENCES categories (id)
);
CREATE TABLE asset_tags (
	asset_id VARCHAR NOT NULL, 
	tag_id VARCHAR NOT NULL, 
	PRIMARY KEY (asset_id, tag_id), 
	FOREIGN KEY(asset_id) REFERENCES assets (id) ON DELETE CASCADE, 
	FOREIGN KEY(tag_id) REFERENCES tags (id) ON DELETE CASCADE
);
CREATE TABLE "assets" (
	id VARCHAR NOT NULL, 
	name VARCHAR, 
	price INTEGER, 
	purchase_date DATE, 
	lifespan_years INTEGER, 
	owner_id VARCHAR, 
	split_id VARCHAR, 
	notes VARCHAR, 
	archived_on DATE, 
	kind VARCHAR DEFAULT 'PURCHASE' NOT NULL, 
	lease_rate INTEGER, 
	lease_months INTEGER, 
	lease_final INTEGER, 
	PRIMARY KEY (id), 
	FOREIGN KEY(owner_id) REFERENCES users (id), 
	FOREIGN KEY(split_id) REFERENCES splits (id)
);
CREATE TABLE attachments (
	id VARCHAR NOT NULL, 
	transaction_id VARCHAR, 
	owner_id VARCHAR, 
	filename VARCHAR NOT NULL, 
	content_type VARCHAR NOT NULL, 
	size INTEGER NOT NULL, 
	sha256 VARCHAR NOT NULL, 
	created_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(owner_id) REFERENCES users (id) ON DELETE SET NULL, 
	FOREIGN KEY(transaction_id) REFERENCES transactions (id) ON DELETE CASCADE
);
CREATE TABLE bank_rows (
	id VARCHAR NOT NULL, 
	account_id VARCHAR NOT NULL, 
	transaction_id VARCHAR, 
	booked_on DATE NOT NULL, 
	valuta_on DATE, 
	text VARCHAR NOT NULL, 
	amount INTEGER NOT NULL, 
	balance INTEGER, 
	reference VARCHAR NOT NULL, 
	imported_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(account_id) REFERENCES accounts (id), 
	FOREIGN KEY(transaction_id) REFERENCES transactions (id) ON DELETE SET NULL, 
	UNIQUE (reference)
);
CREATE TABLE "budgets" (
	id VARCHAR NOT NULL, 
	user_id VARCHAR, 
	category_id VARCHAR, 
	"limit" INTEGER, 
	period VARCHAR, 
	tag_id VARCHAR, 
	PRIMARY KEY (id), 
	CONSTRAINT fk_budgets_tag_id_tags FOREIGN KEY(tag_id) REFERENCES tags (id), 
	FOREIGN KEY(category_id) REFERENCES categories (id), 
	FOREIGN KEY(user_id) REFERENCES users (id)
);
CREATE TABLE categories (
	id VARCHAR NOT NULL, 
	name VARCHAR, 
	type VARCHAR(8), 
	icon VARCHAR, 
	is_global BOOLEAN, system_key VARCHAR, default_key VARCHAR, 
	PRIMARY KEY (id), 
	UNIQUE (name)
);
CREATE TABLE "import_rules" (
	id VARCHAR NOT NULL, 
	text VARCHAR, 
	category_id VARCHAR, 
	created_at DATETIME, 
	receipt_expected BOOLEAN DEFAULT 0 NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(category_id) REFERENCES categories (id)
);
CREATE TABLE inbox_mails (
	id VARCHAR NOT NULL, 
	person_id VARCHAR, 
	from_addr VARCHAR NOT NULL, 
	subject VARCHAR NOT NULL, 
	sent_at DATETIME, 
	received_at DATETIME NOT NULL, 
	message_id VARCHAR NOT NULL, 
	attachment_names JSON NOT NULL, 
	size INTEGER NOT NULL, 
	sha256 VARCHAR NOT NULL, 
	booked_at DATETIME, 
	PRIMARY KEY (id), 
	FOREIGN KEY(person_id) REFERENCES users (id) ON DELETE SET NULL, 
	UNIQUE (message_id)
);
CREATE TABLE inbox_photos (
	id VARCHAR NOT NULL, 
	person_id VARCHAR, 
	taken_at DATETIME NOT NULL, 
	size INTEGER NOT NULL, 
	sha256 VARCHAR NOT NULL, 
	read_state VARCHAR NOT NULL, 
	draft JSON, 
	booked_at DATETIME, 
	PRIMARY KEY (id), 
	FOREIGN KEY(person_id) REFERENCES users (id) ON DELETE SET NULL
);
CREATE TABLE "planned_costs" (
	id VARCHAR NOT NULL, 
	name VARCHAR, 
	category_id VARCHAR, 
	amount INTEGER, 
	frequency VARCHAR(7), 
	due_month INTEGER, 
	owner_id VARCHAR, 
	split_id VARCHAR, 
	notes VARCHAR, 
	PRIMARY KEY (id), 
	FOREIGN KEY(category_id) REFERENCES categories (id), 
	FOREIGN KEY(owner_id) REFERENCES users (id), 
	FOREIGN KEY(split_id) REFERENCES splits (id)
);
CREATE TABLE receipt_reads (
	id VARCHAR NOT NULL, 
	user_id VARCHAR NOT NULL, 
	read_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE CASCADE
);
CREATE TABLE "settlements" (
	id VARCHAR NOT NULL, 
	from_user_id VARCHAR, 
	to_user_id VARCHAR, 
	amount INTEGER, 
	date DATETIME, 
	from_transaction_id VARCHAR, 
	to_transaction_id VARCHAR, 
	PRIMARY KEY (id), 
	FOREIGN KEY(from_transaction_id) REFERENCES transactions (id), 
	FOREIGN KEY(from_user_id) REFERENCES users (id), 
	FOREIGN KEY(to_transaction_id) REFERENCES transactions (id), 
	FOREIGN KEY(to_user_id) REFERENCES users (id)
);
CREATE TABLE shares (
	id VARCHAR NOT NULL, 
	owner_id VARCHAR, 
	grantee_id VARCHAR, 
	level VARCHAR(4), 
	PRIMARY KEY (id), 
	FOREIGN KEY(grantee_id) REFERENCES users (id), 
	FOREIGN KEY(owner_id) REFERENCES users (id)
);
CREATE TABLE splits (
	id VARCHAR NOT NULL, 
	name VARCHAR, 
	shares JSON, 
	PRIMARY KEY (id), 
	UNIQUE (name)
);
CREATE TABLE tags (
	id VARCHAR NOT NULL, 
	name VARCHAR NOT NULL, 
	icon VARCHAR, 
	PRIMARY KEY (id), 
	UNIQUE (name)
);
CREATE TABLE transaction_item_tags (
	item_id VARCHAR NOT NULL, 
	tag_id VARCHAR NOT NULL, 
	PRIMARY KEY (item_id, tag_id), 
	FOREIGN KEY(item_id) REFERENCES transaction_items (id) ON DELETE CASCADE, 
	FOREIGN KEY(tag_id) REFERENCES tags (id) ON DELETE CASCADE
);
CREATE TABLE transaction_items (
	id VARCHAR NOT NULL, 
	transaction_id VARCHAR NOT NULL, 
	position INTEGER NOT NULL, 
	name VARCHAR NOT NULL, 
	amount INTEGER NOT NULL, 
	category_id VARCHAR NOT NULL, 
	person_id VARCHAR, 
	PRIMARY KEY (id), 
	FOREIGN KEY(category_id) REFERENCES categories (id), 
	FOREIGN KEY(person_id) REFERENCES users (id) ON DELETE SET NULL, 
	FOREIGN KEY(transaction_id) REFERENCES transactions (id) ON DELETE CASCADE
);
CREATE TABLE "transactions" (
	id VARCHAR NOT NULL, 
	account_id VARCHAR, 
	category_id VARCHAR, 
	amount INTEGER, 
	date DATETIME, 
	description VARCHAR, 
	member_id VARCHAR, 
	split_id VARCHAR, 
	split_shares JSON, 
	asset_id VARCHAR, 
	reference VARCHAR, 
	receipt_expected BOOLEAN DEFAULT 0 NOT NULL, 
	difference INTEGER, 
	difference_accepted BOOLEAN DEFAULT 0 NOT NULL, 
	asset_purchase BOOLEAN DEFAULT 0 NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(account_id) REFERENCES accounts (id), 
	FOREIGN KEY(asset_id) REFERENCES assets (id), 
	FOREIGN KEY(category_id) REFERENCES categories (id), 
	FOREIGN KEY(member_id) REFERENCES users (id), 
	FOREIGN KEY(split_id) REFERENCES splits (id)
);
CREATE TABLE user_emails (
	id VARCHAR NOT NULL, 
	user_id VARCHAR NOT NULL, 
	address VARCHAR NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE CASCADE, 
	UNIQUE (address)
);
CREATE TABLE users (
	id VARCHAR NOT NULL, 
	username VARCHAR, 
	pin_hash VARCHAR, 
	role VARCHAR(6), 
	has_allowance BOOLEAN, 
	privacy_enabled BOOLEAN, 
	is_active BOOLEAN, 
	settings JSON, failed_logins INTEGER, locked_until DATETIME, token_version INTEGER, lockouts INTEGER, wrong_pins INTEGER, hub_id INTEGER, start_view VARCHAR, 
	PRIMARY KEY (id)
);
CREATE TABLE "wishes" (
	id VARCHAR NOT NULL, 
	name VARCHAR, 
	estimate INTEGER, 
	notes VARCHAR, 
	owner_id VARCHAR, 
	split_id VARCHAR, 
	best_price INTEGER, 
	best_shop VARCHAR, 
	best_url VARCHAR, 
	best_checked DATE, 
	position INTEGER, 
	family_position INTEGER, 
	bought_on DATE, 
	created_at DATETIME, 
	PRIMARY KEY (id), 
	FOREIGN KEY(owner_id) REFERENCES users (id), 
	FOREIGN KEY(split_id) REFERENCES splits (id)
);
CREATE UNIQUE INDEX ix_accounts_iban ON accounts (iban);
CREATE INDEX ix_attachments_transaction_id ON attachments (transaction_id);
CREATE INDEX ix_bank_rows_account_id ON bank_rows (account_id);
CREATE INDEX ix_bank_rows_transaction_id ON bank_rows (transaction_id);
CREATE UNIQUE INDEX ix_categories_default_key ON categories (default_key);
CREATE UNIQUE INDEX ix_categories_system_key ON categories (system_key);
CREATE INDEX ix_inbox_mails_sha256 ON inbox_mails (sha256);
CREATE INDEX ix_inbox_photos_sha256 ON inbox_photos (sha256);
CREATE INDEX ix_receipt_reads_user_id ON receipt_reads (user_id);
CREATE INDEX ix_transaction_items_transaction_id ON transaction_items (transaction_id);
CREATE INDEX ix_transactions_account_date ON transactions (account_id, date);
CREATE INDEX ix_transactions_reference ON transactions (reference);
CREATE INDEX ix_user_emails_user_id ON user_emails (user_id);
CREATE UNIQUE INDEX ix_users_hub_id ON users (hub_id);
CREATE UNIQUE INDEX ix_users_username ON users (username);
