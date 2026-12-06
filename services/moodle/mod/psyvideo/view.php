<?php
require('../../config.php');
require_once($CFG->dirroot . '/mod/psyvideo/lib.php');
require_once($CFG->libdir . '/completionlib.php');

$id = required_param('id', PARAM_INT);
$cm = get_coursemodule_from_id('psyvideo', $id, 0, false, MUST_EXIST);
$course = get_course($cm->course);
psyvideo_require_access($course, $cm);

$context = context_module::instance($cm->id);
$video = $DB->get_record('psyvideo', ['id' => $cm->instance, 'course' => $course->id], '*', MUST_EXIST);
$PAGE->set_url('/mod/psyvideo/view.php', ['id' => $cm->id]);
$PAGE->set_title($video->name);
$PAGE->set_heading($course->fullname);
$PAGE->set_activity_record($video);
$PAGE->add_body_class('limitedwidth');

$event = \mod_psyvideo\event\course_module_viewed::create([
    'context' => $context,
    'objectid' => $video->id,
]);
$event->add_record_snapshot('course', $course);
$event->add_record_snapshot('course_modules', $cm);
$event->add_record_snapshot('psyvideo', $video);
$event->trigger();
$completion = new completion_info($course);
$completion->set_module_viewed($cm);

// Moodle's media manager reads the filename or file query parameter to pick the player.
$source = new moodle_url('/mod/psyvideo/stream.php', ['id' => $cm->id, 'file' => 'video.mp4']);
$player = core_media_manager::instance()->embed_url($source, $video->name, 0, 0, [
    core_media_manager::OPTION_FALLBACK_TO_BLANK => true,
    core_media_manager::OPTION_NO_LINK => true,
]);
if ($player === '') {
    $player = html_writer::tag(
        'video',
        html_writer::empty_tag('source', ['src' => $source, 'type' => 'video/mp4']),
        ['controls' => true, 'preload' => 'metadata', 'class' => 'w-100']
    );
}

echo $OUTPUT->header();
echo $OUTPUT->box($player, 'generalbox');
echo $OUTPUT->footer();
