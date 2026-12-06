<?php
defined('MOODLE_INTERNAL') || die();

/**
 * Defines the standard Moodle resource behavior.
 *
 * @param string $feature The feature to query.
 * @return mixed The feature value.
 */
function psyvideo_supports($feature) {
    return match ($feature) {
        FEATURE_MOD_ARCHETYPE => MOD_ARCHETYPE_RESOURCE,
        FEATURE_MOD_PURPOSE => MOD_PURPOSE_CONTENT,
        FEATURE_MOD_INTRO => true,
        FEATURE_SHOW_DESCRIPTION => true,
        FEATURE_COMPLETION_TRACKS_VIEWS => true,
        default => null,
    };
}

/** Creates the resource with a video selected from its course folder. */
function psyvideo_add_instance($data, $mform = null) {
    global $DB;

    $data->filename = psyvideo_get_selected_filename($data->course, $data->fileid);
    $data->timemodified = time();
    return $DB->insert_record('psyvideo', $data);
}

/** Updates the resource and rechecks any replacement against the course folder. */
function psyvideo_update_instance($data, $mform = null) {
    global $DB;

    $existing = $DB->get_record('psyvideo', ['id' => $data->instance], '*', MUST_EXIST);
    $data->id = $existing->id;
    $data->course = $existing->course;
    $data->filename = $data->fileid === $existing->fileid
        ? $existing->filename
        : psyvideo_get_selected_filename($existing->course, $data->fileid);
    $data->timemodified = time();
    return $DB->update_record('psyvideo', $data);
}

/** Removes the Moodle resource. Files are managed in Yandex Disk. */
function psyvideo_delete_instance($id) {
    global $DB;

    if (!$DB->record_exists('psyvideo', ['id' => $id])) {
        return false;
    }
    $DB->delete_records('psyvideo', ['id' => $id]);
    return true;
}

/** Returns the catalogue filename for a choice that belongs to this course. */
function psyvideo_get_selected_filename(int $courseid, string $fileid): string {
    $files = \mod_psyvideo\catalog::files($courseid);
    if (!isset($files[$fileid])) {
        throw new \core\exception\moodle_exception('invalidvideo', 'mod_psyvideo');
    }
    return \core_text::substr($files[$fileid]['name'], 0, 255);
}

/** Checks the course and activity even when the browser requests only a byte range. */
function psyvideo_require_access(stdClass $course, stdClass $cm, bool $stream = false): void {
    require_login($course, false, $cm, !$stream, $stream);
    $context = context_module::instance($cm->id);
    $coursecontext = context_course::instance($course->id);
    if (isguestuser() || (!is_enrolled($coursecontext, null, '', true) && !is_viewing($coursecontext))) {
        throw new \core\exception\moodle_exception('courseaccessrequired', 'mod_psyvideo');
    }
    require_capability('mod/psyvideo:view', $context);
}
