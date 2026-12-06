<?php
namespace local_psy_media\task;

use core\task\adhoc_task;
use core\task\manager;
use local_psy_media\disk_client;

final class create_folder extends adhoc_task {
    public static function enqueue(int $courseid): void {
        if ($courseid <= SITEID) {
            return;
        }
        $task = new self();
        $task->set_custom_data(['courseid' => $courseid]);
        manager::queue_adhoc_task($task, true);
    }

    public function get_name(): string {
        return get_string('createfoldertask', 'local_psy_media');
    }

    public function execute(): void {
        global $DB;

        $courseid = (int)$this->get_custom_data()->courseid;
        $course = $DB->get_record('course', ['id' => $courseid], 'id,fullname');
        if ($course && $courseid > SITEID) {
            disk_client::ensure_folder($course);
        }
    }
}
