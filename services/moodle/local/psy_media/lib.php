<?php
defined('MOODLE_INTERNAL') || die();

use core\context\course;
use core\navigation\navigation_node;
use core\navigation\settings_navigation;
use core\url;

function local_psy_media_extend_settings_navigation(settings_navigation $navigation, \core\context $context): void {
    global $COURSE, $PAGE;

    if (empty($COURSE->id) || $COURSE->id <= SITEID) {
        return;
    }

    $coursecontext = course::instance($COURSE->id);
    if (!has_all_capabilities(['local/psy_media:managecoursemedia', 'moodle/course:update'], $coursecontext)) {
        return;
    }

    $courseadmin = $navigation->find('courseadmin', navigation_node::TYPE_COURSE);
    if (!$courseadmin) {
        return;
    }

    $url = new url('/local/psy_media/index.php', ['id' => $COURSE->id]);
    $node = $courseadmin->add(
        get_string('pluginname', 'local_psy_media'),
        $url,
        navigation_node::TYPE_SETTING,
        null,
        'local_psy_media',
    );
    if ($PAGE->url->compare($url, URL_MATCH_BASE)) {
        $node->make_active();
    }
}
