<?php
namespace local_psy_media;

use core\event\course_created;
use local_psy_media\task\create_folder;

final class observer {
    public static function course_created(course_created $event): void {
        create_folder::enqueue($event->objectid);
    }
}
