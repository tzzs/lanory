-- Remote inventories are isolated from device identity, probe targets and settings.
CREATE TABLE agent_snapshots (
    name TEXT PRIMARY KEY,
    received_at INTEGER NOT NULL,
    payload BLOB NOT NULL
);
