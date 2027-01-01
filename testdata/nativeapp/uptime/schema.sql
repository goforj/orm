CREATE TABLE monitors (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_status TEXT NOT NULL DEFAULT '',
    owner_id INTEGER
);
CREATE TABLE checks (
    id INTEGER PRIMARY KEY,
    monitor_id INTEGER NOT NULL
        REFERENCES monitors(id),
    status TEXT NOT NULL
);

INSERT INTO monitors VALUES
    (1, 'Checkout', TRUE, 'down', 9),
    (2, 'Search', TRUE, 'up', NULL),
    (3, 'Worker', FALSE, 'idle', NULL);
INSERT INTO checks VALUES
    (1, 1, 'up'), (2, 1, 'down'),
    (3, 1, 'down'), (4, 2, 'up');
