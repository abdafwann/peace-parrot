CREATE TABLE message_requests (
    author_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    message_id TEXT NOT NULL,
    PRIMARY KEY (author_id, request_id),
    FOREIGN KEY (author_id) REFERENCES users(id),
    FOREIGN KEY (message_id) REFERENCES messages(id)
);
