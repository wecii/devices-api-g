CREATE TYPE device_state AS ENUM ('available', 'in-use', 'inactive');

CREATE TABLE brands (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name TEXT COLLATE "C" NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 255),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE TABLE devices (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 255),
    brand_id BIGINT NOT NULL REFERENCES brands (id),
    state device_state NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX brands_active_name_idx ON brands (name) WHERE deleted_at IS NULL;

CREATE INDEX devices_brand_id_idx ON devices (brand_id);
CREATE INDEX devices_active_created_id_idx ON devices (created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX devices_active_brand_created_id_idx ON devices (brand_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX devices_active_state_created_id_idx ON devices (state, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
