-- migrate:no-transaction
-- The way to work by car, read from the user's memory (user_facts) by a gate
-- call and watched for traffic. What of it is worth telling is a notification
-- of its own kind (commute). SQLite cannot change a CHECK in place, so
-- notifications is rebuilt row for row (rowid kept) with every index, foreign
-- keys off, as in 0060; the file runs outside kit's transaction for the pragma
-- to take.

PRAGMA foreign_keys = OFF;
BEGIN;

CREATE TABLE notifications_new (
    id          TEXT NOT NULL PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('schedule_run', 'schedule_disabled', 'idea_due', 'commute')),
    schedule_id TEXT REFERENCES schedules(id) ON DELETE SET NULL,
    thread_id   TEXT REFERENCES threads(id) ON DELETE SET NULL,
    message_id  TEXT REFERENCES messages(id) ON DELETE SET NULL,
    idea_id     TEXT REFERENCES ideas(id) ON DELETE SET NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    read_at     TEXT
);

INSERT INTO notifications_new (rowid, id, user_id, kind, schedule_id, thread_id, message_id, idea_id, title, body, created_at, read_at)
SELECT rowid, id, user_id, kind, schedule_id, thread_id, message_id, idea_id, title, body, created_at, read_at
FROM notifications;

DROP TABLE notifications;
ALTER TABLE notifications_new RENAME TO notifications;

CREATE INDEX idx_notifications_message ON notifications(message_id) WHERE message_id IS NOT NULL;
CREATE INDEX idx_notifications_schedule ON notifications(schedule_id) WHERE schedule_id IS NOT NULL;
CREATE INDEX idx_notifications_thread ON notifications(thread_id) WHERE thread_id IS NOT NULL;
CREATE INDEX idx_notifications_user ON notifications(user_id, created_at DESC);
CREATE INDEX idx_notifications_idea ON notifications(idea_id) WHERE idea_id IS NOT NULL;

-- One row per user whose facts were read for a way to work; facts_hash as in
-- user_location_state. problem says why a way the memory names is not watched
-- (roads: the motorways to choose from). paused and push are the user's own
-- switches and survive a new reading.
CREATE TABLE commutes (
    user_id     TEXT NOT NULL PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    facts_hash  TEXT NOT NULL,
    fact_id     TEXT NOT NULL DEFAULT '',
    problem     TEXT NOT NULL DEFAULT '' CHECK (problem IN ('', 'road', 'route')),
    roads       TEXT NOT NULL DEFAULT '[]',
    paused      INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    push        INTEGER NOT NULL DEFAULT 1 CHECK (push IN (0, 1)),
    resolved_at TEXT NOT NULL DEFAULT (datetime('now'))
);

-- The two ways of a day. points is the motorway's junctions in driving order
-- (JSON), days the ISO weekdays, the times HH:MM on the Swiss clock.
CREATE TABLE commute_legs (
    user_id    TEXT NOT NULL REFERENCES commutes(user_id) ON DELETE CASCADE,
    leg        TEXT NOT NULL CHECK (leg IN ('out', 'back')),
    road       TEXT NOT NULL,
    from_name  TEXT NOT NULL,
    to_name    TEXT NOT NULL,
    points     TEXT NOT NULL,
    days       TEXT NOT NULL,
    start_time TEXT NOT NULL,
    end_time   TEXT NOT NULL,
    PRIMARY KEY (user_id, leg)
);

-- What was done about one day's way: the pushes sent (JSON list of their keys)
-- and whether the user clicked the line away.
CREATE TABLE commute_trips (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day     TEXT NOT NULL,
    leg     TEXT NOT NULL CHECK (leg IN ('out', 'back')),
    pushed  TEXT NOT NULL DEFAULT '[]',
    hidden  INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
    PRIMARY KEY (user_id, day, leg)
);

-- Speeds (km/h) at the counters along watched ways, to know what is usual: the
-- provider keeps no history. No user in it: a counter is on many ways.
CREATE TABLE traffic_speeds (
    station TEXT NOT NULL,
    at      TEXT NOT NULL,
    speed   INTEGER NOT NULL,
    PRIMARY KEY (station, at)
);
CREATE INDEX idx_traffic_speeds_at ON traffic_speeds(at);

COMMIT;
PRAGMA foreign_keys = ON;
