#!/bin/bash
set -e

cat > /var/www/html/config.php <<'EOF'
<?php
unset($CFG);
global $CFG;
$CFG = new stdClass();

$CFG->dbtype    = 'pgsql';
$CFG->dblibrary = 'native';
$CFG->dbhost    = 'postgres';
$CFG->dbname    = 'moodle_db';
$CFG->dbuser    = 'moodle_user';
$CFG->dbpass    = getenv('MOODLE_DB_PASS') ?: '';
$CFG->prefix    = 'mdl_';

$CFG->wwwroot   = getenv('MOODLE_URL') ?: 'http://localhost:8081';
$CFG->sslproxy  = parse_url($CFG->wwwroot, PHP_URL_SCHEME) === 'https';
$CFG->dataroot  = '/var/www/moodledata';
$CFG->directorypermissions = 0777;
$CFG->authloginviaemail = true;
$CFG->minpasswordnonalphanum = 0;
$CFG->noemailever = !in_array(strtolower((string)getenv('MOODLE_MAIL_ENABLED')), ['true', '1'], true);

require_once(__DIR__ . '/lib/setup.php');
EOF

chown www-data:www-data /var/www/html/config.php
chmod 644 /var/www/html/config.php

exec "$@"
