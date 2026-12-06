package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"psy/pkg/api"

	"github.com/google/uuid"
)

// moodleCourse is the small subset returned by core_course_get_courses that
// is needed by the management catalogue. Moodle can return an empty fullname
// for category-like records, so the fallback names keep every valid course
// selectable in the owner cabinet.
type moodleCourse struct {
	ID          int    `json:"id"`
	FullName    string `json:"fullname"`
	DisplayName string `json:"displayname"`
	ShortName   string `json:"shortname"`
}

// syncMoodleCourses imports the current Moodle course list into the local
// catalogue. Missing Moodle configuration is an intentional no-op for local
// development and demo deployments; manually-created rows continue to work.
func (app *App) syncMoodleCourses(ctx context.Context) (int, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(app.MoodleInternalURL), "/")
	token := strings.TrimSpace(app.MoodleToken)
	if baseURL == "" || token == "" {
		return 0, nil
	}

	courses, err := fetchMoodleCoursesWithMode(ctx, baseURL, app.MoodleURL, token, app.MoodleTokenMode)
	if err != nil {
		return 0, err
	}

	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin Moodle course sync: %w", err)
	}
	defer tx.Rollback(context.Background())

	seen := make(map[int]struct{}, len(courses))
	count := 0
	for _, course := range courses {
		// Moodle's course with ID 1 is the site/organisation course. It is
		// not a selectable catalogue course and must never be imported into
		// the management list.
		if course.ID <= 1 {
			continue
		}
		if _, ok := seen[course.ID]; ok {
			continue
		}
		seen[course.ID] = struct{}{}
		name := strings.TrimSpace(course.FullName)
		if name == "" {
			name = strings.TrimSpace(course.DisplayName)
		}
		if name == "" {
			name = strings.TrimSpace(course.ShortName)
		}
		if name == "" {
			name = "Курс Moodle " + strconv.Itoa(course.ID)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO management_courses (id, name, moodle_course_id)
			VALUES ($1, $2, $3)
			ON CONFLICT (moodle_course_id) DO UPDATE
			SET name = EXCLUDED.name
		`, uuid.New(), name, course.ID); err != nil {
			return 0, fmt.Errorf("store Moodle course %d: %w", course.ID, err)
		}
		count++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit Moodle course sync: %w", err)
	}
	return count, nil
}

func fetchMoodleCourses(ctx context.Context, baseURL, publicURL, token string) ([]moodleCourse, error) {
	return fetchMoodleCoursesWithMode(ctx, baseURL, publicURL, token, "auto")
}

func fetchMoodleCoursesWithMode(ctx context.Context, baseURL, publicURL, token, mode string) ([]moodleCourse, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "pat", "personal", "personal_access_token", "personal-access-token":
		courses, err := fetchMoodleRESTCourses(ctx, baseURL, publicURL, token)
		if err != nil {
			return nil, fmt.Errorf("Moodle Personal Access Token request failed: %w. Moodle 5.3 does not provide a core course-list route in the default REST API; use a classic Security key or install a course REST endpoint", err)
		}
		return courses, nil
	case "legacy", "webservice", "web-service", "security-key":
		return fetchMoodleWebServiceCourses(ctx, baseURL, publicURL, token)
	case "", "auto":
		// Continue below. Auto mode preserves compatibility with existing
		// deployments that already use a classic Web service security key.
	default:
		return nil, fmt.Errorf("unsupported MOODLE_TOKEN_MODE %q (use auto, pat, or legacy)", mode)
	}

	legacyCourses, legacyErr := fetchMoodleWebServiceCourses(ctx, baseURL, publicURL, token)
	if legacyErr == nil {
		return legacyCourses, nil
	}

	// Moodle 5.3 introduced Personal Access Tokens for its routed REST API.
	// Those tokens are deliberately not accepted by /webservice/rest/server.php
	// (that endpoint still requires a classic Web service security key). Try the
	// routed API after the legacy call so existing installations keep working,
	// while PAT users receive a useful error instead of a generic JSON failure.
	modernCourses, modernErr := fetchMoodleRESTCourses(ctx, baseURL, publicURL, token)
	if modernErr == nil {
		return modernCourses, nil
	}

	return nil, fmt.Errorf(
		"Moodle course API unavailable: classic Web service: %v; Personal Access Token REST API: %v. Moodle 5.3 PATs cannot authenticate classic web-service functions; create a Moodle Security key for an enabled REST external service, or install a Moodle REST course endpoint that exposes course listing",
		legacyErr, modernErr,
	)
}

func fetchMoodleWebServiceCourses(ctx context.Context, baseURL, publicURL, token string) ([]moodleCourse, error) {
	params := url.Values{
		"wstoken":            {token},
		"wsfunction":         {"core_course_get_courses"},
		"moodlewsrestformat": {"json"},
	}
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, baseURL+"/webservice/rest/server.php", strings.NewReader(params.Encode()))
	if err != nil {
		return nil, fmt.Errorf("create Moodle request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// The Moodle container routes requests by the public virtual host and
	// expects HTTPS forwarding headers even when management reaches it over
	// the private Docker network. Mirror provision's request behavior here.
	if public, parseErr := url.Parse(strings.TrimSpace(publicURL)); parseErr == nil && public.Host != "" {
		req.Host = public.Host
		if public.Scheme != "" {
			req.Header.Set("X-Forwarded-Proto", public.Scheme)
		}
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("Moodle request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Moodle returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, api.MaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Moodle response: %w", err)
	}
	if len(body) > api.MaxResponseBytes {
		return nil, errors.New("Moodle response exceeds size limit")
	}
	var failure struct {
		Exception string `json:"exception"`
	}
	if err := json.Unmarshal(body, &failure); err == nil && failure.Exception != "" {
		return nil, fmt.Errorf("Moodle API rejected %s", params.Get("wsfunction"))
	}
	var courses []moodleCourse
	if err := json.Unmarshal(body, &courses); err != nil {
		return nil, errors.New("invalid Moodle classic web-service course response")
	}
	return courses, nil
}

// fetchMoodleRESTCourses calls the versioned REST API introduced in Moodle 5.3.
// The endpoint is intentionally probed rather than assumed to exist: Moodle
// 5.3 ships the PAT authentication layer, but its core distribution does not
// expose a course collection route yet. Sites can add one through a plugin,
// and newer Moodle releases may provide one in the future.
func fetchMoodleRESTCourses(ctx context.Context, baseURL, publicURL, token string) ([]moodleCourse, error) {
	paths := []string{
		"/api/rest/v2/course/courses",
		"/api/rest/v2/core_course/courses",
	}
	var lastErr error
	for _, path := range paths {
		courses, err := fetchMoodleRESTCoursePath(ctx, baseURL+path, publicURL, token)
		if err == nil {
			return courses, nil
		}
		lastErr = err
		var unavailable *moodleEndpointUnavailableError
		if !errors.As(err, &unavailable) {
			return nil, err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no Moodle REST course endpoint configured")
	}
	return nil, lastErr
}

type moodleEndpointUnavailableError struct {
	Path       string
	StatusCode int
}

func (e *moodleEndpointUnavailableError) Error() string {
	if e.StatusCode == http.StatusNotFound {
		return fmt.Sprintf("Moodle REST endpoint %s is not available (HTTP 404)", e.Path)
	}
	return fmt.Sprintf("Moodle REST endpoint %s is unavailable (HTTP %d)", e.Path, e.StatusCode)
}

func fetchMoodleRESTCoursePath(ctx context.Context, endpoint, publicURL, token string) ([]moodleCourse, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create Moodle REST request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	setMoodleForwardingHeaders(req, publicURL)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("Moodle REST request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return nil, &moodleEndpointUnavailableError{Path: req.URL.Path, StatusCode: resp.StatusCode}
		}
		return nil, fmt.Errorf("Moodle REST API returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, api.MaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Moodle REST response: %w", err)
	}
	if len(body) > api.MaxResponseBytes {
		return nil, errors.New("Moodle REST response exceeds size limit")
	}
	return decodeMoodleRESTCourses(body)
}

func decodeMoodleRESTCourses(body []byte) ([]moodleCourse, error) {
	var courses []moodleCourse
	if err := json.Unmarshal(body, &courses); err == nil {
		return courses, nil
	}
	// Collection resources in Moodle's routed API are represented as an
	// envelope. Accept the common names used by the API and by compatible
	// course-list plugins, while keeping the local DTO independent of the
	// pagination metadata.
	var envelope struct {
		Items   []moodleCourse `json:"items"`
		Courses []moodleCourse `json:"courses"`
		Results []moodleCourse `json:"results"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.New("invalid Moodle REST course response")
	}
	switch {
	case envelope.Items != nil:
		return envelope.Items, nil
	case envelope.Courses != nil:
		return envelope.Courses, nil
	case envelope.Results != nil:
		return envelope.Results, nil
	default:
		return nil, errors.New("Moodle REST response does not contain a course collection")
	}
}

func setMoodleForwardingHeaders(req *http.Request, publicURL string) {
	// The Moodle container routes requests by the public virtual host and
	// expects HTTPS forwarding headers even when management reaches it over the
	// private Docker network. Mirror provision's request behavior here.
	if public, parseErr := url.Parse(strings.TrimSpace(publicURL)); parseErr == nil && public.Host != "" {
		req.Host = public.Host
		if public.Scheme != "" {
			req.Header.Set("X-Forwarded-Proto", public.Scheme)
		}
	}
}
