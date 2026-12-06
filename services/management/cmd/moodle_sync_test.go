package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMoodleCourseURL(t *testing.T) {
	tests := []struct {
		name string
		base string
		id   int
		want string
	}{
		{name: "public Moodle URL", base: "https://moodle.example.test", id: 42, want: "https://moodle.example.test/course/view.php?id=42"},
		{name: "base path and existing query", base: "https://example.test/moodle/?lang=ru", id: 7, want: "https://example.test/moodle/course/view.php?id=7&lang=ru"},
		{name: "site course is hidden", base: "https://moodle.example.test", id: 1, want: ""},
		{name: "invalid base", base: "moodle.example.test", id: 42, want: ""},
		{name: "unsafe base", base: "javascript://moodle.example.test", id: 42, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := moodleCourseURL(tt.base, tt.id); got != tt.want {
				t.Fatalf("moodleCourseURL(%q, %d) = %q, want %q", tt.base, tt.id, got, tt.want)
			}
		})
	}
}

func TestFetchMoodleCoursesUsesClassicWebServiceToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/webservice/rest/server.php" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		if got := r.Form.Get("wstoken"); got != "security-key" {
			t.Fatalf("unexpected token: %q", got)
		}
		if got := r.Form.Get("wsfunction"); got != "core_course_get_courses" {
			t.Fatalf("unexpected function: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"id":12,"fullname":"Legacy course","shortname":"legacy"}]`)
	}))
	defer server.Close()

	courses, err := fetchMoodleCourses(context.Background(), server.URL, "", "security-key")
	if err != nil {
		t.Fatalf("fetch courses: %v", err)
	}
	if len(courses) != 1 || courses[0].ID != 12 || courses[0].FullName != "Legacy course" {
		t.Fatalf("unexpected courses: %#v", courses)
	}
}

func TestFetchMoodleCoursesSupportsPersonalAccessTokenRESTEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/webservice/rest/server.php":
			// PATs are intentionally not accepted by the classic web-service API.
			fmt.Fprint(w, `{"exception":"moodle_exception","errorcode":"invalidtoken","message":"Invalid token"}`)
		case "/api/rest/v2/course/courses":
			if got := r.Header.Get("Authorization"); got != "Bearer personal-access-token" {
				t.Fatalf("unexpected authorization header: %q", got)
			}
			fmt.Fprint(w, `{"items":[{"id":21,"displayname":"PAT course"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	courses, err := fetchMoodleCoursesWithMode(context.Background(), server.URL, "", "personal-access-token", "pat")
	if err != nil {
		t.Fatalf("fetch courses: %v", err)
	}
	if len(courses) != 1 || courses[0].ID != 21 || courses[0].DisplayName != "PAT course" {
		t.Fatalf("unexpected courses: %#v", courses)
	}
}

func TestFetchMoodleCoursesPATModeDoesNotSendTokenToLegacyEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/webservice/rest/server.php" {
			t.Fatal("PAT mode must not send a personal token to the legacy endpoint")
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, err := fetchMoodleCoursesWithMode(context.Background(), server.URL, "", "personal-access-token", "pat")
	if err == nil || !strings.Contains(err.Error(), "Personal Access Token") {
		t.Fatalf("expected PAT error, got %v", err)
	}
}

func TestFetchMoodleCoursesExplainsPATAndClassicTokenMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/webservice/rest/server.php" {
			fmt.Fprint(w, `{"exception":"moodle_exception","errorcode":"invalidtoken","message":"Invalid token"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	_, err := fetchMoodleCourses(context.Background(), server.URL, "", "personal-access-token")
	if err == nil {
		t.Fatal("expected PAT/classic-token error")
	}
	message := err.Error()
	for _, expected := range []string{"Personal Access Token REST API", "PATs cannot authenticate classic web-service functions", "Security key"} {
		if !strings.Contains(message, expected) {
			t.Fatalf("error %q does not contain %q", message, expected)
		}
	}
}

func TestMoodleForwardingHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://moodle:80/api/rest/v2/course/courses", nil)
	setMoodleForwardingHeaders(req, "https://moodle.example.test")
	if req.Host != "moodle.example.test" {
		t.Fatalf("unexpected host: %q", req.Host)
	}
	if got := req.Header.Get("X-Forwarded-Proto"); got != "https" {
		t.Fatalf("unexpected forwarded proto: %q", got)
	}
	if _, err := url.Parse(req.URL.String()); err != nil {
		t.Fatalf("request URL became invalid: %v", err)
	}
}
