CREATE TABLE notes (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL,
    owner_kind TEXT NOT NULL,
    body TEXT NOT NULL
);
INSERT INTO notes VALUES
    (1, 3, 'check', 'timeout'),
    (2, 1, 'monitor', 'primary');
