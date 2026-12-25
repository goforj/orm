CREATE TABLE nodes (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, parent_id INTEGER NOT NULL, status TEXT NOT NULL);
CREATE INDEX nodes_parent ON nodes(parent_id);
CREATE TABLE links (id INTEGER PRIMARY KEY, source_id INTEGER NOT NULL, target_id INTEGER NOT NULL, UNIQUE(source_id,target_id));
CREATE INDEX links_target ON links(target_id);
