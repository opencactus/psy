<?php
require_once(__DIR__ . '/../../config.php');

use core\context\course;
use core\exception\moodle_exception;
use core\output\html_writer;
use core\url;
use core_table\output\html_table;
use local_psy_media\disk_client;
use local_psy_media\task\create_folder;

$courseid = required_param('id', PARAM_INT);
if ($courseid <= SITEID) {
    throw new moodle_exception('invalidcourse', 'local_psy_media');
}

$course = get_course($courseid);
require_login($course, false);
$context = course::instance($courseid);
require_capability('local/psy_media:managecoursemedia', $context);
require_capability('moodle/course:update', $context);

$pageurl = new url('/local/psy_media/index.php', ['id' => $courseid]);
$title = get_string('pluginname', 'local_psy_media');
$PAGE->set_url($pageurl);
$PAGE->set_pagelayout('incourse');
$PAGE->set_title($title);
$PAGE->set_heading($course->fullname);

$retry = data_submitted() && optional_param('retry', false, PARAM_BOOL);
if ($retry) {
    require_sesskey();
}

$listing = null;
$notice = '';
$canretry = false;
try {
    if ($retry) {
        disk_client::ensure_folder($course);
    }
    $listing = disk_client::list_files($courseid);
} catch (moodle_exception $exception) {
    if ($exception->errorcode === 'foldermissing') {
        create_folder::enqueue($courseid);
        $notice = 'folderpending';
        $canretry = true;
    } else {
        $notice = $exception->errorcode;
        $canretry = $retry;
    }
}

echo $OUTPUT->header();
echo $OUTPUT->heading($title);

if ($notice !== '') {
    echo $OUTPUT->notification(
        get_string($notice, 'local_psy_media'),
        $notice === 'folderpending' ? 'info' : 'error',
    );
}

$actions = html_writer::link($pageurl, get_string('refreshfiles', 'local_psy_media'), ['class' => 'btn btn-secondary']);
if ($listing !== null) {
    $folder = $listing['folder'];
    if (str_starts_with($folder, 'disk:/')) {
        $segments = explode('/', substr($folder, strlen('disk:/')));
        $diskurl = new url('https://disk.yandex.ru/client/disk/' . implode('/', array_map('rawurlencode', $segments)));
        $actions = html_writer::link($diskurl, get_string('openfolder', 'local_psy_media'), [
            'class' => 'btn btn-primary',
            'target' => '_blank',
            'rel' => 'noopener noreferrer',
        ]) . $actions;
    }
    echo html_writer::tag('p', get_string('folderpath', 'local_psy_media', html_writer::tag('code', s($folder))));
}
if ($canretry) {
    $retryurl = new url($pageurl, ['retry' => 1]);
    $actions .= $OUTPUT->single_button($retryurl, get_string('retryfolder', 'local_psy_media'));
}
echo html_writer::div($actions, 'd-flex flex-wrap align-items-center gap-2 mb-3');

if ($listing !== null) {
    echo html_writer::tag('p', get_string('uploadinstructions', 'local_psy_media'));

    $activities = get_fast_modinfo($course)->get_instances_of('psyvideo');
    $published = [];
    if ($activities) {
        $records = $DB->get_records_list('psyvideo', 'id', array_keys($activities), '', 'id,fileid,name');
        foreach ($records as $record) {
            $published[$record->fileid][] = [$activities[$record->id], $record->name];
        }
    }
    $canadd = has_capability('moodle/course:manageactivities', $context)
        && has_capability('mod/psyvideo:addinstance', $context);

    $table = new html_table();
    $table->head = [
        get_string('filename', 'local_psy_media'),
        get_string('filesize', 'local_psy_media'),
        get_string('filestatus', 'local_psy_media'),
    ];
    foreach ($listing['files'] as $file) {
        $status = get_string('availabletoadd', 'local_psy_media');
        if (isset($published[$file['id']])) {
            $links = [];
            foreach ($published[$file['id']] as [$activity, $name]) {
                $links[] = html_writer::link($activity->url, s($name));
            }
            $status = get_string('alreadyadded', 'local_psy_media') . ' · ' . implode(', ', $links);
            unset($published[$file['id']]);
        } else if ($canadd) {
            $addurl = new url('/course/modedit.php', [
                'add' => 'psyvideo',
                'course' => $courseid,
                'section' => 0,
                'return' => 0,
                'psyfile' => $file['id'],
            ]);
            $status = html_writer::link($addurl, get_string('addtocourse', 'local_psy_media'));
        }
        $table->data[] = [s($file['name']), display_size($file['size']), $status];
    }

    foreach ($published as $entries) {
        foreach ($entries as [$activity, $name]) {
            $status = get_string('filemissing', 'local_psy_media');
            if (has_capability('moodle/course:manageactivities', $activity->context)) {
                $editurl = new url('/course/modedit.php', ['update' => $activity->id]);
                $status .= ' · ' . html_writer::link($editurl, get_string('replacevideo', 'local_psy_media'));
            }
            $table->data[] = [s($name), '', $status];
        }
    }
    if ($table->data) {
        echo html_writer::table($table);
    } else {
        echo $OUTPUT->notification(get_string('nofiles', 'local_psy_media'), 'info');
    }
}

echo $OUTPUT->footer();
