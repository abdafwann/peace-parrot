CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,           -- SHA-256 of the bearer token, hex encoded
    user_id TEXT NOT NULL,
    username TEXT NOT NULL,
    created_at INTEGER NOT NULL,   -- unix seconds
    expires_at INTEGER NOT NULL    -- unix seconds
);

CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);
