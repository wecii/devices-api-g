CREATE TYPE device_state AS ENUM ('available', 'in-use', 'inactive');

CREATE TABLE brands (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name TEXT COLLATE "C" NOT NULL UNIQUE CHECK (char_length(btrim(name)) BETWEEN 1 AND 255)
);

CREATE TABLE devices (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 255),
    brand_id BIGINT NOT NULL REFERENCES brands (id),
    state device_state NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE INDEX devices_brand_id_idx ON devices (brand_id);
CREATE INDEX devices_active_created_id_idx ON devices (created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX devices_active_state_idx ON devices (state) WHERE deleted_at IS NULL;
