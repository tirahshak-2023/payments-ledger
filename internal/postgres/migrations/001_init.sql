-- The limits below mirror ledger.MaxAmount (2^53 - 1).
CREATE TABLE accounts (
    id         text        PRIMARY KEY CHECK (id ~ '^[a-z0-9_-]{1,64}$'),
    name       text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    balance    bigint      NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT balance_in_range CHECK (balance BETWEEN -9007199254740991 AND 9007199254740991),
    CONSTRAINT no_overdraft CHECK (id = 'system' OR balance >= 0)
);

CREATE TABLE journals (
    id              bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    idempotency_key text        NOT NULL UNIQUE CHECK (char_length(idempotency_key) BETWEEN 1 AND 255),
    from_account    text        NOT NULL REFERENCES accounts (id),
    to_account      text        NOT NULL REFERENCES accounts (id),
    amount          bigint      NOT NULL CHECK (amount BETWEEN 1 AND 9007199254740991),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK (from_account <> to_account)
);

CREATE TABLE entries (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    journal_id bigint      NOT NULL REFERENCES journals (id),
    account_id text        NOT NULL REFERENCES accounts (id),
    amount     bigint      NOT NULL CHECK (amount <> 0),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX entries_account_idx ON entries (account_id, id);
CREATE INDEX entries_journal_idx ON entries (journal_id);

-- Checked at commit, once both sides of a journal have been written.
CREATE FUNCTION check_journal_balanced() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (SELECT sum(amount) FROM entries WHERE journal_id = NEW.journal_id) <> 0 THEN
        RAISE EXCEPTION 'journal % does not balance', NEW.journal_id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER entries_balanced
    AFTER INSERT ON entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION check_journal_balanced();

-- History is append-only. Mistakes are corrected with a new transfer.
CREATE FUNCTION reject_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
END $$;

CREATE TRIGGER journals_append_only
    BEFORE UPDATE OR DELETE ON journals
    FOR EACH ROW EXECUTE FUNCTION reject_change();

CREATE TRIGGER entries_append_only
    BEFORE UPDATE OR DELETE ON entries
    FOR EACH ROW EXECUTE FUNCTION reject_change();

INSERT INTO accounts (id, name) VALUES ('system', 'Funding source');
