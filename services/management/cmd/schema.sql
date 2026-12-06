CREATE TABLE IF NOT EXISTS management_users (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('owner', 'methodist', 'participant')),
    business_type TEXT NOT NULL DEFAULT 'client' CHECK (business_type IN ('client', 'student')),
    name TEXT NOT NULL DEFAULT '',
    surname TEXT NOT NULL DEFAULT '',
    marathon_completed BOOLEAN NOT NULL DEFAULT false,
    age_confirmed_at TIMESTAMPTZ,
    moodle_username TEXT NOT NULL DEFAULT '',
    moodle_password_ciphertext TEXT NOT NULL DEFAULT '',
    moodle_binding TEXT NOT NULL DEFAULT '',
    moodle_ready_at TIMESTAMPTZ,
    moodle_user_id BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS age_confirmed_at TIMESTAMPTZ;
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS marathon_completed BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS note TEXT NOT NULL DEFAULT '';
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS class_purchase_at TIMESTAMPTZ;
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS class_purchase_order UUID;
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS moodle_ready_at TIMESTAMPTZ;
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS moodle_user_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE management_users ADD COLUMN IF NOT EXISTS moodle_binding TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS management_users_moodle_user_id ON management_users(moodle_user_id) WHERE moodle_user_id > 0;
CREATE UNIQUE INDEX IF NOT EXISTS management_users_moodle_username ON management_users(moodle_username) WHERE moodle_username <> '';

CREATE TABLE IF NOT EXISTS management_retired_moodle_accounts (
    binding TEXT PRIMARY KEY,
    email TEXT NOT NULL,
    username TEXT NOT NULL,
    moodle_user_id BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS management_retired_moodle_accounts_email
    ON management_retired_moodle_accounts(email);

CREATE TABLE IF NOT EXISTS management_sessions (
    token_hash TEXT PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES management_users(id) ON DELETE CASCADE,
    csrf TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS management_sessions_user ON management_sessions(user_id);
CREATE INDEX IF NOT EXISTS management_sessions_expiry ON management_sessions(expires_at);

CREATE TABLE IF NOT EXISTS management_flows (
    id UUID PRIMARY KEY,
    number INTEGER NOT NULL UNIQUE,
    name TEXT NOT NULL DEFAULT '',
    completed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS management_groups (
    id UUID PRIMARY KEY,
    flow_id UUID REFERENCES management_flows(id),
    group_number INTEGER,
    name TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS management_group_members (
    group_id UUID NOT NULL REFERENCES management_groups(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES management_users(id) ON DELETE CASCADE,
    joined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (group_id, user_id)
);

ALTER TABLE management_groups ALTER COLUMN flow_id DROP NOT NULL;
ALTER TABLE management_groups ALTER COLUMN group_number DROP NOT NULL;

ALTER TABLE management_groups
    ADD COLUMN IF NOT EXISTS telemost_state TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS telemost_attempt UUID,
    ADD COLUMN IF NOT EXISTS telemost_started_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS telemost_chat_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS telemost_invite_hash TEXT NOT NULL DEFAULT '',
    DROP COLUMN IF EXISTS chat_url,
    DROP COLUMN IF EXISTS chat_id,
    DROP COLUMN IF EXISTS telemost_version,
    DROP COLUMN IF EXISTS telemost_public;
UPDATE management_groups SET telemost_state = 'link_pending'
    WHERE telemost_state IN ('publish_pending', 'publishing');
DROP INDEX IF EXISTS management_groups_telemost_queue;
CREATE INDEX IF NOT EXISTS management_groups_telemost_jobs
    ON management_groups(created_at) WHERE telemost_state IN ('pending', 'link_pending');

ALTER TABLE management_group_members
    ADD COLUMN IF NOT EXISTS chat_notice_pending BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS management_group_members_chat_notices
    ON management_group_members(joined_at) WHERE chat_notice_pending;

CREATE TABLE IF NOT EXISTS management_categories (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    makes_student BOOLEAN NOT NULL DEFAULT false,
    requires_group BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE management_categories ADD COLUMN IF NOT EXISTS allow_repeat_purchase BOOLEAN NOT NULL DEFAULT true;

CREATE TABLE IF NOT EXISTS management_classes (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    symbol TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO management_classes (id, name, symbol) VALUES
    (gen_random_uuid(), 'Сам(а)', '🕮'),
    (gen_random_uuid(), 'Супер', '★'),
    (gen_random_uuid(), 'Лично', '🜲')
ON CONFLICT (name) DO NOTHING;

CREATE TABLE IF NOT EXISTS management_services (
    id UUID PRIMARY KEY,
    legacy_id SERIAL UNIQUE,
    title TEXT NOT NULL,
    short_desc TEXT NOT NULL DEFAULT '',
    full_desc TEXT NOT NULL DEFAULT '',
    image TEXT NOT NULL DEFAULT '',
    price INTEGER NOT NULL DEFAULT 0,
    old_price INTEGER NOT NULL DEFAULT 0,
    category_id UUID REFERENCES management_categories(id),
    class_id UUID REFERENCES management_classes(id),
    archived_at TIMESTAMPTZ,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Initialize the tab order once, so deleting a category stays effective
-- across restarts. Reassign the services before merging matching categories.
DO $$
DECLARE
    names TEXT[] := ARRAY['Курс', 'Марафон', 'Сеанс', 'Тренинг', 'Мероприятие', 'Факультатив'];
    category RECORD;
BEGIN
    IF NOT EXISTS (
        SELECT FROM pg_attribute
        WHERE attrelid = 'management_categories'::regclass AND attname = 'sort_order' AND NOT attisdropped
    ) THEN
        FOR category IN
            SELECT normalized_name, (array_agg(id ORDER BY (name = normalized_name) DESC, created_at, id))[1] AS winner,
                   array_agg(id) AS ids
            FROM (
                SELECT id, name, created_at, CASE WHEN name IN ('1+2', '3+4', '5') THEN 'Курс'
                    ELSE upper(left(name, 1)) || substr(name, 2) END AS normalized_name
                FROM management_categories
            ) AS normalized
            GROUP BY normalized_name
        LOOP
            UPDATE management_services SET category_id = category.winner
            WHERE category_id = ANY(category.ids) AND category_id <> category.winner;
            DELETE FROM management_categories WHERE id = ANY(category.ids) AND id <> category.winner;
            UPDATE management_categories SET name = category.normalized_name WHERE id = category.winner;
        END LOOP;

        INSERT INTO management_categories (id, name, makes_student, requires_group)
        SELECT gen_random_uuid(), name, name NOT IN ('Сеанс', 'Мероприятие'), name = 'Курс'
        FROM unnest(names) AS defaults(name)
        ON CONFLICT (name) DO NOTHING;

        ALTER TABLE management_categories ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0;
        WITH ordered AS (
            SELECT id, (row_number() OVER (ORDER BY array_position(names, name) NULLS LAST, name, id) - 1)::INTEGER AS position
            FROM management_categories
        )
        UPDATE management_categories SET sort_order = ordered.position
        FROM ordered WHERE management_categories.id = ordered.id;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS management_courses (
    id UUID PRIMARY KEY,
    legacy_id SERIAL UNIQUE,
    name TEXT NOT NULL,
    moodle_course_id INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS management_courses_moodle_course_id_idx
    ON management_courses (moodle_course_id);
CREATE TABLE IF NOT EXISTS management_service_courses (
    service_id UUID NOT NULL REFERENCES management_services(id) ON DELETE CASCADE,
    course_id UUID NOT NULL REFERENCES management_courses(id) ON DELETE CASCADE,
    PRIMARY KEY (service_id, course_id)
);

CREATE TABLE IF NOT EXISTS management_reviews (
    id UUID PRIMARY KEY,
    legacy_id SERIAL UNIQUE,
    author TEXT NOT NULL,
    body TEXT NOT NULL,
    source_url TEXT NOT NULL DEFAULT '',
    visible BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS management_service_reviews (
    service_id UUID NOT NULL REFERENCES management_services(id) ON DELETE CASCADE,
    review_id UUID NOT NULL REFERENCES management_reviews(id) ON DELETE CASCADE,
    PRIMARY KEY (service_id, review_id)
);

-- Keep the development database compatible with schema versions created
-- before the catalog fields were introduced. CREATE TABLE IF NOT EXISTS does
-- not update an existing table, so these idempotent additions are required
-- when the management service is started against an existing volume.
ALTER TABLE management_services ADD COLUMN IF NOT EXISTS legacy_id INTEGER;
ALTER TABLE management_services ADD COLUMN IF NOT EXISTS image TEXT NOT NULL DEFAULT '';
ALTER TABLE management_services ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
ALTER TABLE management_services ADD COLUMN IF NOT EXISTS sort_order INTEGER NOT NULL DEFAULT 0;
ALTER TABLE management_courses ADD COLUMN IF NOT EXISTS legacy_id INTEGER;
ALTER TABLE management_reviews ADD COLUMN IF NOT EXISTS legacy_id INTEGER;

-- Flow and group ordinals are stable identifiers for the owner cabinet. These
-- additions upgrade databases created before the fields existed.
ALTER TABLE management_flows ADD COLUMN IF NOT EXISTS number INTEGER;
ALTER TABLE management_flows ADD COLUMN IF NOT EXISTS completed_at TIMESTAMPTZ;
ALTER TABLE management_groups ADD COLUMN IF NOT EXISTS group_number INTEGER;
ALTER TABLE management_flows ALTER COLUMN name SET DEFAULT '';
ALTER TABLE management_groups ALTER COLUMN name SET DEFAULT '';
CREATE SEQUENCE IF NOT EXISTS management_flows_number_seq;
ALTER TABLE management_flows ALTER COLUMN number SET DEFAULT nextval('management_flows_number_seq');
ALTER SEQUENCE management_flows_number_seq OWNED BY management_flows.number;
UPDATE management_flows SET number = nextval('management_flows_number_seq') WHERE number IS NULL;
SELECT setval('management_flows_number_seq', GREATEST(COALESCE((SELECT MAX(number) FROM management_flows), 0) + 1, 1), false);
ALTER TABLE management_flows ALTER COLUMN number SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS management_flows_number_idx ON management_flows(number);
WITH numbered AS (
    SELECT id, row_number() OVER (PARTITION BY flow_id ORDER BY created_at, id)::INTEGER AS group_number
    FROM management_groups
    WHERE flow_id IS NOT NULL AND group_number IS NULL
)
UPDATE management_groups g
SET group_number = numbered.group_number
FROM numbered
WHERE g.id = numbered.id;
ALTER TABLE management_groups ALTER COLUMN group_number DROP DEFAULT;

CREATE UNIQUE INDEX IF NOT EXISTS management_groups_flow_number_idx
    ON management_groups (flow_id, group_number);

DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'management_groups'::regclass
                   AND conname = 'management_groups_kind_check') THEN
        ALTER TABLE management_groups ADD CONSTRAINT management_groups_kind_check CHECK (
            (flow_id IS NOT NULL AND group_number IS NOT NULL)
            OR (flow_id IS NULL AND group_number IS NULL AND btrim(name) <> '')
        );
    END IF;
END $$;

CREATE SEQUENCE IF NOT EXISTS management_services_legacy_id_seq;
CREATE SEQUENCE IF NOT EXISTS management_courses_legacy_id_seq;
CREATE SEQUENCE IF NOT EXISTS management_reviews_legacy_id_seq;
ALTER TABLE management_services ALTER COLUMN legacy_id SET DEFAULT nextval('management_services_legacy_id_seq');
ALTER TABLE management_courses ALTER COLUMN legacy_id SET DEFAULT nextval('management_courses_legacy_id_seq');
ALTER TABLE management_reviews ALTER COLUMN legacy_id SET DEFAULT nextval('management_reviews_legacy_id_seq');
ALTER SEQUENCE management_services_legacy_id_seq OWNED BY management_services.legacy_id;
ALTER SEQUENCE management_courses_legacy_id_seq OWNED BY management_courses.legacy_id;
ALTER SEQUENCE management_reviews_legacy_id_seq OWNED BY management_reviews.legacy_id;
UPDATE management_services SET legacy_id = nextval('management_services_legacy_id_seq') WHERE legacy_id IS NULL;
UPDATE management_courses SET legacy_id = nextval('management_courses_legacy_id_seq') WHERE legacy_id IS NULL;
UPDATE management_reviews SET legacy_id = nextval('management_reviews_legacy_id_seq') WHERE legacy_id IS NULL;
SELECT setval('management_services_legacy_id_seq', GREATEST(COALESCE((SELECT MAX(legacy_id) FROM management_services), 0) + 1, 1), false);
SELECT setval('management_courses_legacy_id_seq', GREATEST(COALESCE((SELECT MAX(legacy_id) FROM management_courses), 0) + 1, 1), false);
SELECT setval('management_reviews_legacy_id_seq', GREATEST(COALESCE((SELECT MAX(legacy_id) FROM management_reviews), 0) + 1, 1), false);
CREATE UNIQUE INDEX IF NOT EXISTS management_services_legacy_id_key ON management_services(legacy_id);
CREATE UNIQUE INDEX IF NOT EXISTS management_courses_legacy_id_key ON management_courses(legacy_id);
CREATE UNIQUE INDEX IF NOT EXISTS management_reviews_legacy_id_key ON management_reviews(legacy_id);

CREATE TABLE IF NOT EXISTS management_homepage (
    id BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
    page_title TEXT NOT NULL DEFAULT 'Самопознание',
    hero_title TEXT NOT NULL DEFAULT 'Самопознание',
    hero_subtitle TEXT NOT NULL DEFAULT '',
    hero_button TEXT NOT NULL DEFAULT 'Смотреть программы',
    footer_title TEXT NOT NULL DEFAULT 'Самопознание',
    footer_desc TEXT NOT NULL DEFAULT '',
    contact_phone TEXT NOT NULL DEFAULT '',
    contact_email TEXT NOT NULL DEFAULT ''
);
INSERT INTO management_homepage (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS management_orders (
    id UUID PRIMARY KEY,
    user_id UUID REFERENCES management_users(id),
    service_id UUID,
    legacy_service_id INTEGER,
    service_title TEXT NOT NULL,
    service_price INTEGER NOT NULL,
    payment_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'PENDING',
    refund_status TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE management_orders ADD COLUMN IF NOT EXISTS legacy_service_id INTEGER;
CREATE INDEX IF NOT EXISTS management_orders_user ON management_orders(user_id);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT FROM pg_attribute
        WHERE attrelid = 'management_users'::regclass AND attname = 'class_id' AND NOT attisdropped
    ) THEN
        ALTER TABLE management_users ADD COLUMN class_id UUID REFERENCES management_classes(id);
        WITH latest_class AS (
            SELECT DISTINCT ON (o.user_id) o.user_id, s.class_id, o.created_at, o.id
            FROM management_orders o
            JOIN management_services s ON s.id = o.service_id
            WHERE o.user_id IS NOT NULL AND s.class_id IS NOT NULL
              AND lower(o.status) IN ('paid', 'success', 'succeeded')
            ORDER BY o.user_id, o.created_at DESC, o.id DESC
        )
        UPDATE management_users u SET class_id = latest_class.class_id,
            class_purchase_at = latest_class.created_at, class_purchase_order = latest_class.id
        FROM latest_class WHERE u.id = latest_class.user_id;
    END IF;
END $$;

ALTER TABLE management_users
    ADD COLUMN IF NOT EXISTS email_confirmed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS yandex_email TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS staff_config_email TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS moodle_password_next_ciphertext TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS moodle_email TEXT NOT NULL DEFAULT '';
UPDATE management_users SET moodle_email = email WHERE moodle_username <> '' AND moodle_email = '';

CREATE UNIQUE INDEX IF NOT EXISTS management_users_staff_roles ON management_users(role)
    WHERE role IN ('owner', 'methodist');

CREATE TABLE IF NOT EXISTS management_teachers (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL,
    surname TEXT NOT NULL,
    email TEXT NOT NULL UNIQUE,
    yandex_email TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS management_registrations (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    surname TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    next_delivery_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    resend_at TIMESTAMPTZ NOT NULL DEFAULT (now() + interval '1 minute'),
    failures INTEGER NOT NULL DEFAULT 0,
    sent_at TIMESTAMPTZ,
    delivery_id UUID NOT NULL
);
CREATE INDEX IF NOT EXISTS management_registrations_expiry ON management_registrations(expires_at);
CREATE INDEX IF NOT EXISTS management_registrations_delivery ON management_registrations(next_delivery_at) WHERE sent_at IS NULL;

ALTER TABLE management_categories ADD COLUMN IF NOT EXISTS requires_calendar BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS management_group_calendars (
    group_id UUID PRIMARY KEY REFERENCES management_groups(id) ON DELETE CASCADE,
    dav_path TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS management_group_teachers (
    group_id UUID NOT NULL REFERENCES management_groups(id) ON DELETE CASCADE,
    teacher_id UUID NOT NULL REFERENCES management_teachers(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, teacher_id)
);
CREATE INDEX IF NOT EXISTS management_group_teachers_teacher ON management_group_teachers(teacher_id, group_id);

ALTER TABLE management_group_calendars
    ADD COLUMN IF NOT EXISTS share_token UUID NOT NULL DEFAULT gen_random_uuid();
CREATE UNIQUE INDEX IF NOT EXISTS management_group_calendars_share ON management_group_calendars(share_token);

CREATE TABLE IF NOT EXISTS management_calendar_notices (
    group_id UUID NOT NULL,
    user_id UUID NOT NULL,
    delivery_id UUID NOT NULL UNIQUE,
    next_delivery_at TIMESTAMPTZ NOT NULL,
    sent_at TIMESTAMPTZ,
    PRIMARY KEY (group_id, user_id),
    FOREIGN KEY (group_id, user_id) REFERENCES management_group_members(group_id, user_id) ON DELETE CASCADE
);
