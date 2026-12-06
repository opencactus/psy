<?php
namespace mod_psyvideo\privacy;

defined('MOODLE_INTERNAL') || die();

/** The activity stores course resource settings. */
class provider implements \core_privacy\local\metadata\null_provider {
    public static function get_reason(): string {
        return 'privacy:metadata';
    }
}
