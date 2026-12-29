-- +goose Up
CREATE TABLE store_users (
    user_id bigint PRIMARY KEY,
    version bigint NOT NULL CHECK (version > 0),
    data bytea NOT NULL
);

CREATE TABLE store_updates (
    update_id bigint PRIMARY KEY,
    claimed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX store_updates_claimed_at_idx ON store_updates (claimed_at);

-- +goose Down
DROP TABLE store_updates;
DROP TABLE store_users;
