<?php
namespace mod_psyvideo;

use local_psy_media\disk_client;

defined('MOODLE_INTERNAL') || die();

/** Video choices from the stored folder of a single Moodle course. */
final class catalog {
    /** @var array<int, array<string, array>> Cached choices for the current page request. */
    private static array $files = [];

    /**
     * Finds selectable MP4 files indexed by their immutable media IDs.
     *
     * @param int $courseid The Moodle course ID.
     * @return array<string, array> Metadata for each selectable video.
     */
    public static function files(int $courseid): array {
        if (isset(self::$files[$courseid])) {
            return self::$files[$courseid];
        }
        $catalogue = disk_client::list_files($courseid);
        $files = [];
        foreach ($catalogue['files'] as $file) {
            if (($file['mime'] ?? '') !== 'video/mp4' || !isset($file['id'], $file['name'])) {
                continue;
            }
            $files[$file['id']] = $file;
        }
        return self::$files[$courseid] = $files;
    }
}
