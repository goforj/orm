CREATE TABLE accounts(id INTEGER PRIMARY KEY, tenant_id INTEGER NOT NULL, name TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1, deleted_at TIMESTAMP NULL, UNIQUE(tenant_id,name));
CREATE TABLE profiles(id INTEGER PRIMARY KEY, account_id INTEGER UNIQUE REFERENCES accounts(id), tenant_id INTEGER NOT NULL, description TEXT);
CREATE TABLE tags(id TEXT PRIMARY KEY, tenant_id INTEGER NOT NULL, label TEXT NOT NULL);
CREATE TABLE memberships(account_id INTEGER NOT NULL, tag_id TEXT NOT NULL, PRIMARY KEY(account_id,tag_id));
