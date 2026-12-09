CREATE TABLE channels_old (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    type TEXT NOT NULL CHECK(type IN ('text', 'voice')),
    topic TEXT,
    position INTEGER NOT NULL DEFAULT 0,
    created_by TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (created_by) REFERENCES users(id)
);
INSERT INTO channels_old (id, name, type, topic, position, created_by, created_at, updated_at)
SELECT id, name, type, topic, position, COALESCE(created_by, 'system'), created_at, updated_at FROM channels;
DROP TABLE channels;
ALTER TABLE channels_old RENAME TO channels;
CREATE INDEX idx_channels_type ON channels(type);
CREATE INDEX idx_channels_position ON channels(position);

CREATE TABLE server_settings_old (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    icon_url TEXT,
    owner_id TEXT NOT NULL,
    invite_expiry_default INTEGER,
    slow_mode_seconds INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    icon_public_id TEXT,
    description TEXT,
    FOREIGN KEY (owner_id) REFERENCES users(id)
);
INSERT INTO server_settings_old (id, name, icon_url, owner_id, invite_expiry_default, slow_mode_seconds, created_at, updated_at, icon_public_id, description)
SELECT id, name, icon_url, COALESCE(owner_id, 'system'), invite_expiry_default, slow_mode_seconds, created_at, updated_at, icon_public_id, description FROM server_settings;
DROP TABLE server_settings;
ALTER TABLE server_settings_old RENAME TO server_settings;
