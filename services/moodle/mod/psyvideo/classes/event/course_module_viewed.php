<?php
namespace mod_psyvideo\event;

defined('MOODLE_INTERNAL') || die();

/** Opening the course video resource in Moodle. */
class course_module_viewed extends \core\event\course_module_viewed {
    protected function init() {
        $this->data['crud'] = 'r';
        $this->data['edulevel'] = self::LEVEL_PARTICIPATING;
        $this->data['objecttable'] = 'psyvideo';
    }
}
