<?php
defined('MOODLE_INTERNAL') || die();

require_once($CFG->dirroot . '/course/moodleform_mod.php');

/** Course resource form populated from the course folder on Yandex Disk. */
class mod_psyvideo_mod_form extends moodleform_mod {
    /** @var array<string, array> Catalogue entries visible in this form. */
    private array $videos = [];

    public function definition() {
        $mform = $this->_form;
        $course = $this->get_course();
        $existingfile = $this->current->fileid ?? '';
        $catalogueerror = '';
        try {
            $this->videos = \mod_psyvideo\catalog::files($course->id);
        } catch (\core\exception\moodle_exception $exception) {
            if ($exception->errorcode === 'foldermissing') {
                \local_psy_media\task\create_folder::enqueue($course->id);
            }
            $catalogueerror = $exception->getMessage();
        }

        $mform->addElement('header', 'general', get_string('general', 'form'));
        $mform->addElement('text', 'name', get_string('name'), ['maxlength' => 255]);
        $mform->setType('name', PARAM_TEXT);
        $mform->addRule('name', null, 'required', null, 'client');
        $mform->addRule('name', get_string('maximumchars', '', 255), 'maxlength', 255, 'client');

        $choices = ['' => get_string('choosedots')];
        foreach ($this->videos as $id => $file) {
            $choices[$id] = get_string('fileoption', 'mod_psyvideo', (object) [
                'name' => s($file['name']),
                'size' => display_size((int) $file['size']),
            ]);
        }
        if ($existingfile !== '' && !isset($this->videos[$existingfile])) {
            $status = $catalogueerror === '' ? 'fileunavailable' : 'fileunverified';
            $choices[$existingfile] = get_string($status, 'mod_psyvideo', s($this->current->filename));
        }
        $mform->addElement('select', 'fileid', get_string('sourcevideo', 'mod_psyvideo'), $choices);
        $mform->setType('fileid', PARAM_ALPHANUMEXT);
        $mform->addRule('fileid', null, 'required', null, 'client');

        if ($catalogueerror !== '') {
            $mform->addElement('static', 'cataloguestatus', '', s($catalogueerror));
        } else if ($this->videos === []) {
            $mform->addElement('static', 'cataloguestatus', '', get_string('nofiles', 'mod_psyvideo'));
        }

        $manageurl = new moodle_url('/local/psy_media/index.php', ['id' => $course->id]);
        $mform->addElement('static', 'managefiles', '', html_writer::link($manageurl, get_string('managefiles', 'mod_psyvideo')));
        if ($existingfile === '') {
            $preferredfile = optional_param('psyfile', '', PARAM_ALPHANUMEXT);
            if (isset($this->videos[$preferredfile])) {
                $mform->setDefault('fileid', $preferredfile);
                $defaultname = pathinfo($this->videos[$preferredfile]['name'], PATHINFO_FILENAME);
                $mform->setDefault('name', \core_text::substr($defaultname, 0, 255));
            }
        }

        $this->standard_intro_elements();
        $this->standard_coursemodule_elements();
        $this->add_action_buttons();
    }

    public function validation($data, $files) {
        $errors = parent::validation($data, $files);
        $fileid = $data['fileid'] ?? '';
        $existingfile = $this->current->fileid ?? '';
        if (!is_string($fileid) || $fileid === '' || (!isset($this->videos[$fileid]) && $fileid !== $existingfile)) {
            $errors['fileid'] = get_string('invalidvideo', 'mod_psyvideo');
        }
        return $errors;
    }
}
