-- Rows created by the server itself (seeded channels, settings created before
-- the first account) used the placeholder user id 'system', which is not a real
-- user. Foreign keys are now enforced, so these columns become nullable and the
-- placeholder becomes NULL.

CREATE TABLE channels_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    type TEXT NOT NULL CHECK(type IN ('text', 'voice')),
    topic TEXT,
    position INTEGER NOT NULL DEFAULT 0,
    created_by TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (created_by) REFERENCES users(id)
);
INSERT INTO channels_new (id, name, type, topic, position, created_by, created_at, updated_at)
SELECT id, name, type, topic, position,
       CASE WHEN created_by IN (SELECT id FROM users) THEN created_by ELSE NULL END,
       created_at, updated_at
FROM channels;
DROP TABLE channels;
ALTER TABLE channels_new RENAME TO channels;
CREATE INDEX idx_channels_type ON channels(type);
CREATE INDEX idx_channels_position ON channels(position);

CREATE TABLE server_settings_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    icon_url TEXT,
    owner_id TEXT,
    invite_expiry_default INTEGER,
    slow_mode_seconds INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    icon_public_id TEXT,
    description TEXT,
    FOREIGN KEY (owner_id) REFERENCES users(id)
);
INSERT INTO server_settings_new (id, name, icon_url, owner_id, invite_expiry_default, slow_mode_seconds, created_at, updated_at, icon_public_id, description)
SELECT id, name, icon_url,
       CASE WHEN owner_id IN (SELECT id FROM users) THEN owner_id ELSE NULL END,
       invite_expiry_default, slow_mode_seconds, created_at, updated_at, icon_public_id, description
FROM server_settings;
DROP TABLE server_settings;
ALTER TABLE server_settings_new RENAME TO server_settings;
