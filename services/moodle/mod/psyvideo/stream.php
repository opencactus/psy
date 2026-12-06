<?php
use local_psy_media\disk_client;

define('NO_DEBUG_DISPLAY', true);
require('../../config.php');
require_once($CFG->dirroot . '/mod/psyvideo/lib.php');

header('Cache-Control: private, no-store');
header('X-Content-Type-Options: nosniff');

$method = $_SERVER['REQUEST_METHOD'];
if ($method !== 'GET' && $method !== 'HEAD') {
    header('Allow: GET, HEAD');
    http_response_code(405);
    exit;
}
if (!isloggedin() || isguestuser()) {
    http_response_code(403);
    exit;
}

$id = optional_param('id', 0, PARAM_INT);
$cm = get_coursemodule_from_id('psyvideo', $id);
if (!$cm) {
    http_response_code(404);
    exit;
}
$course = get_course($cm->course);
try {
    psyvideo_require_access($course, $cm, true);
} catch (\core\exception\moodle_exception $exception) {
    http_response_code(403);
    exit;
}

$video = $DB->get_record('psyvideo', ['id' => $cm->instance, 'course' => $course->id]);
if (!$video) {
    http_response_code(404);
    exit;
}
$range = $_SERVER['HTTP_RANGE'] ?? '';
if ($range !== '' && (strlen($range) > 64 || !preg_match('/\Abytes=(?:[0-9]+-[0-9]*|-[0-9]+)\z/i', $range))) {
    http_response_code(400);
    exit;
}

\core\session\manager::write_close();
try {
    $url = disk_client::stream_url($course->id, $video->fileid);
    $headers = [disk_client::authorization_header(), 'Connection: close'];
} catch (\core\exception\moodle_exception $exception) {
    http_response_code(503);
    exit;
}
if ($range !== '') {
    $headers[] = 'Range: ' . $range;
}

$options = stream_context_create(['http' => [
    'method' => $method,
    'header' => $headers,
    'ignore_errors' => true,
    'follow_location' => 0,
    'timeout' => 60,
]]);
$stream = @fopen($url, 'rb', false, $options);
if ($stream === false) {
    http_response_code(502);
    exit;
}
$status = 502;
$responseheaders = [];
foreach (stream_get_meta_data($stream)['wrapper_data'] as $line) {
    if (preg_match('/\AHTTP\/\S+\s+(\d{3})\b/', $line, $matches)) {
        $status = (int) $matches[1];
    } else if (preg_match('/\A(Content-Length|Content-Range|Accept-Ranges):\s*(.+)\z/i', $line, $matches)) {
        $responseheaders[strtolower($matches[1])] = $line;
    }
}
if ($status === 416 && isset($responseheaders['content-range'])) {
    header($responseheaders['content-range']);
}
if ($status !== 200 && $status !== 206) {
    http_response_code(in_array($status, [404, 416], true) ? $status : 502);
    fclose($stream);
    exit;
}

http_response_code($status);
header('Content-Type: video/mp4');
header('X-Accel-Buffering: no');
foreach ($responseheaders as $line) {
    header($line);
}
if ($method === 'GET') {
    fpassthru($stream);
}
fclose($stream);
