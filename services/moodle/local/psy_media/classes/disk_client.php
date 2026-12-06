<?php
namespace local_psy_media;

use core\exception\moodle_exception;
use stdClass;

final class disk_client {
    public static function ensure_folder(stdClass $course): array {
        return self::request('/media/courses/' . (int)$course->id . '/folder', ['name' => $course->fullname]);
    }

    public static function list_files(int $courseid): array {
        $data = self::request('/media/courses/' . $courseid . '/files');
        if (!is_array($data['files'] ?? null) || !array_is_list($data['files'])) {
            throw new moodle_exception('diskunavailable', 'local_psy_media');
        }

        foreach ($data['files'] as $file) {
            if (!is_string($file['id'] ?? null) || !is_string($file['name'] ?? null) ||
                !is_int($file['size'] ?? null) || !is_string($file['mime'] ?? null)) {
                throw new moodle_exception('diskunavailable', 'local_psy_media');
            }
        }

        return $data;
    }

    public static function stream_url(int $courseid, string $fileid): string {
        return self::base_url() . '/media/stream/' . rawurlencode($fileid) . '?course_id=' . $courseid;
    }

    public static function authorization_header(): string {
        $token = (string)getenv('PROVISION_MEDIA_TOKEN');
        if ($token === '' || preg_match('/\s/', $token)) {
            throw new moodle_exception('missingconfig', 'local_psy_media');
        }

        return 'Authorization: Bearer ' . $token;
    }

    private static function base_url(): string {
        $base = rtrim((string)getenv('PROVISION_MEDIA_URL'), '/');
        $url = parse_url($base);
        if (!filter_var($base, FILTER_VALIDATE_URL) || empty($url['host']) ||
            !in_array($url['scheme'] ?? '', ['http', 'https'], true) ||
            isset($url['user']) || isset($url['query']) || isset($url['fragment'])) {
            throw new moodle_exception('missingconfig', 'local_psy_media');
        }

        return $base;
    }

    private static function request(string $path, ?array $body = null): array {
        $headers = [self::authorization_header(), 'Accept: application/json'];
        $options = [
            CURLOPT_CONNECTTIMEOUT => 2,
            CURLOPT_TIMEOUT => 8,
            CURLOPT_RETURNTRANSFER => true,
        ];
        if ($body !== null) {
            $headers[] = 'Content-Type: application/json';
            $options[CURLOPT_POST] = true;
            $options[CURLOPT_POSTFIELDS] = json_encode($body, JSON_THROW_ON_ERROR | JSON_INVALID_UTF8_SUBSTITUTE);
        }
        $options[CURLOPT_HTTPHEADER] = $headers;
        $curl = curl_init(self::base_url() . $path);
        curl_setopt_array($curl, $options);
        $response = curl_exec($curl);
        $status = (int)curl_getinfo($curl, CURLINFO_RESPONSE_CODE);
        $data = is_string($response) ? json_decode($response, true) : null;
        $error = $data['error'] ?? '';

        if ($status === 404 && $error === 'media_folder_not_found') {
            throw new moodle_exception('foldermissing', 'local_psy_media');
        }
        if ($status === 502 && $error === 'yandex_disk_authorization') {
            throw new moodle_exception('diskauthorizationfailed', 'local_psy_media');
        }
        if (in_array($status, [401, 403], true) || ($status === 503 && $error === 'media_not_configured')) {
            throw new moodle_exception('missingconfig', 'local_psy_media');
        }
        if ($status !== 200 || !is_string($data['folder'] ?? null) || $data['folder'] === '') {
            throw new moodle_exception('diskunavailable', 'local_psy_media');
        }

        return $data;
    }
}
