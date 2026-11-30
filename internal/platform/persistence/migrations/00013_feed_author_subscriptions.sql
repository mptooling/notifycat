-- +goose Up
CREATE TABLE feed_author_subscriptions (
    id         INTEGER  PRIMARY KEY,
    token_id   TEXT     NOT NULL REFERENCES access_tokens(id) ON DELETE CASCADE,
    author_id  TEXT     NOT NULL,
    created_at DATETIME NOT NULL,
    UNIQUE (token_id, author_id)
);
CREATE INDEX feed_pull_requests_author ON feed_pull_requests(author_id);

-- +goose Down
DROP INDEX feed_pull_requests_author;
DROP TABLE feed_author_subscriptions;
