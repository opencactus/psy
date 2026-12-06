<?php
defined('MOODLE_INTERNAL') || die();

$observers = [
    [
        'eventname' => '\core\event\course_created',
        'callback' => '\local_psy_media\observer::course_created',
        'internal' => false,
    ],
];
