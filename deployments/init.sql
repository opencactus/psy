\getenv moodle_pass MOODLE_DB_PASS
\getenv payment_pass PAYMENT_DB_PASS
\getenv management_pass MANAGEMENT_DB_PASS

CREATE USER moodle_user WITH ENCRYPTED PASSWORD :'moodle_pass';
CREATE DATABASE moodle_db OWNER moodle_user;
GRANT ALL PRIVILEGES ON DATABASE moodle_db TO moodle_user;

CREATE USER payment_user WITH ENCRYPTED PASSWORD :'payment_pass';
CREATE DATABASE payment_db OWNER payment_user;
GRANT ALL PRIVILEGES ON DATABASE payment_db TO payment_user;

CREATE USER management_user WITH ENCRYPTED PASSWORD :'management_pass';
CREATE DATABASE management_db OWNER management_user;
GRANT ALL PRIVILEGES ON DATABASE management_db TO management_user;

-- Service-owned tables are created by versioned migrations in the payment image.
