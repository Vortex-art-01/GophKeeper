-- Схема одна на PostgreSQL и SQLite. SQLite принимает любые имена типов, поэтому
-- отдельная миграция под него не нужна. Время хранится числом микросекунд с начала
-- эпохи Unix: в обеих СУБД оно сравнивается одинаково.

-- +goose Up
CREATE TABLE users (
    id          UUID   PRIMARY KEY,
    login       TEXT   NOT NULL UNIQUE,
    auth_hash   BYTEA  NOT NULL,
    kdf_salt    BYTEA  NOT NULL,
    kdf_time    BIGINT NOT NULL,
    kdf_memory  BIGINT NOT NULL,
    kdf_threads BIGINT NOT NULL,
    wrapped_key BYTEA  NOT NULL,
    -- Ревизия последнего изменения в хранилище пользователя.
    revision    BIGINT NOT NULL DEFAULT 0,
    created_at  BIGINT NOT NULL
);

CREATE TABLE sessions (
    -- SHA-256 от токена. Сам токен есть только у клиента.
    token_hash BYTEA  PRIMARY KEY,
    user_id    UUID   NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at BIGINT NOT NULL,
    expires_at BIGINT NOT NULL
);

CREATE INDEX sessions_user_id_idx ON sessions (user_id);

CREATE TABLE records (
    user_id    UUID    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Идентификатор выбирает клиент, поэтому он уникален только в пределах
    -- пользователя.
    id         UUID    NOT NULL,
    revision   BIGINT  NOT NULL,
    deleted    BOOLEAN NOT NULL,
    payload    BYTEA   NOT NULL,
    updated_at BIGINT  NOT NULL,
    PRIMARY KEY (user_id, id)
);

CREATE UNIQUE INDEX records_user_id_revision_idx ON records (user_id, revision);

CREATE TABLE settings (
    name  TEXT  PRIMARY KEY,
    value BYTEA NOT NULL
);

-- +goose Down
DROP TABLE settings;
DROP TABLE records;
DROP TABLE sessions;
DROP TABLE users;
