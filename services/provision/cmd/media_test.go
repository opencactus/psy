package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nats-io/nats.go/jetstream"
)

type testMediaStore struct {
	jetstream.KeyValue
	mu   sync.Mutex
	data map[string][]byte
}

func (kv *testMediaStore) Get(_ context.Context, key string) (jetstream.KeyValueEntry, error) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	data, ok := kv.data[key]
	if !ok {
		return nil, jetstream.ErrKeyNotFound
	}
	return testEntry{data: data}, nil
}

func (kv *testMediaStore) Create(_ context.Context, key string, data []byte, _ ...jetstream.KVCreateOpt) (uint64, error) {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	if _, ok := kv.data[key]; ok {
		return 0, jetstream.ErrKeyExists
	}
	kv.data[key] = append([]byte(nil), data...)
	return 1, nil
}

func newMediaTestApp(t *testing.T, disk http.HandlerFunc) *ProvisionApp {
	t.Helper()
	server := httptest.NewServer(disk)
	t.Cleanup(server.Close)
	return &ProvisionApp{
		MediaStore: &testMediaStore{data: map[string][]byte{}},
		Media: yandexDiskMedia{HTTP: server.Client(), Config: mediaConfig{
			DiskURL: server.URL, DiskToken: "disk-token", InternalToken: "moodle-token", DiskBasePath: "psy-media",
		}},
	}
}

func mediaTestRequest(handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer moodle-token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestCourseFolderSurvivesRetryAndRename(t *testing.T) {
	const folder = "disk:/psy-media/42 - Основы самопознания"
	app := newMediaTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v1/disk/resources" || r.Header.Get("Authorization") != "OAuth disk-token" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		switch r.URL.Query().Get("path") {
		case "disk:/psy-media", folder:
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":"DiskPathPointsToExistentDirectoryError"}`)
		default:
			t.Errorf("unexpected folder %q", r.URL.Query().Get("path"))
			w.WriteHeader(http.StatusNotFound)
		}
	})
	handler := app.mediaHandler()
	uri := "/media/courses/42/folder"
	for _, body := range []string{`{"name":" Основы / самопознания "}`, `{"name":"Новое название"}`} {
		response := mediaTestRequest(handler, http.MethodPost, uri, body)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), folder) {
			t.Fatalf("folder response = %d %q", response.Code, response.Body)
		}
	}
}

func TestCourseMediaReportsMissingFolderAndDiskAuthorization(t *testing.T) {
	app := newMediaTestApp(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	handler := app.mediaHandler()
	response := mediaTestRequest(handler, http.MethodGet, "/media/courses/42/files", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("unregistered course folder returned %d", response.Code)
	}
	response = mediaTestRequest(handler, http.MethodPost, "/media/courses/42/folder", `{"name":"Название"}`)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "yandex_disk_authorization") {
		t.Fatalf("Disk auth failure response = %d %q", response.Code, response.Body)
	}
	response = mediaTestRequest(handler, http.MethodGet, "/media/courses/42/files", "")
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "yandex_disk_authorization") {
		t.Fatalf("Disk auth failure response = %d %q", response.Code, response.Body)
	}
}

func TestMediaDiscoveryAndStreamRequireCurrentCourseFile(t *testing.T) {
	const folder = "disk:/psy-media/2 - Тест"
	const remotePath = folder + "/lesson.MP4"
	original := `{"name":"lesson.MP4","type":"file","size":5,"mime_type":"video/mp4","resource_id":"file-identifier","sha256":"hash-one"}`
	var mu sync.Mutex
	var metadata = original
	app := newMediaTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/disk/resources":
			if r.Header.Get("Authorization") != "OAuth disk-token" {
				t.Error("missing Disk authorization")
			}
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusCreated)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch r.URL.Query().Get("path") {
			case folder:
				switch r.URL.Query().Get("offset") {
				case "0":
					fmt.Fprint(w, `{"type":"dir","_embedded":{"total":3,"items":[{"name":"text.txt","type":"file","size":5,"mime_type":"text/plain"},{"name":"../escape.mp4","type":"file","size":5,"mime_type":"video/mp4","sha256":"extra"}]}}`)
				case "2":
					fmt.Fprintf(w, `{"type":"dir","_embedded":{"total":3,"items":[%s]}}`, metadata)
				default:
					t.Errorf("unexpected offset %q", r.URL.Query().Get("offset"))
				}
			case remotePath:
				if metadata == "" {
					http.NotFound(w, r)
					return
				}
				fmt.Fprint(w, metadata)
			default:
				t.Errorf("requested unexpected file %s", r.URL)
			}
		case "/v1/disk/resources/download":
			if r.URL.Query().Get("path") != remotePath {
				t.Error("requested a different stored video")
			}
			fmt.Fprintf(w, `{"href":"http://%s/download-target"}`, r.Host)
		case "/download-target":
			if r.Header.Get("Authorization") != "" {
				t.Error("Disk token forwarded to the download host")
			}
			if r.Header.Get("Range") == "bytes=99-100" {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				fmt.Fprint(w, "upstream error body")
				return
			}
			if r.Header.Get("Range") != "bytes=2-4" {
				t.Error("range was not forwarded")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Range", "bytes 2-4/5")
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, "deo")
		default:
			http.NotFound(w, r)
		}
	})
	handler := app.mediaHandler()
	response := mediaTestRequest(handler, http.MethodPost, "/media/courses/2/folder", `{"name":"Тест"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("creating course folder = %d %q", response.Code, response.Body)
	}
	list := func() mediaFile {
		t.Helper()
		response := mediaTestRequest(handler, http.MethodGet, "/media/courses/2/files", "")
		var catalogue struct {
			Folder string      `json:"folder"`
			Files  []mediaFile `json:"files"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &catalogue); err != nil ||
			response.Code != http.StatusOK || catalogue.Folder != folder || len(catalogue.Files) != 1 ||
			catalogue.Files[0].Name != "lesson.MP4" || catalogue.Files[0].Mime != "video/mp4" {
			t.Fatalf("file catalogue = %d %q with %v", response.Code, response.Body, err)
		}
		return catalogue.Files[0]
	}
	file := list()
	if file.ID == "" || list().ID != file.ID {
		t.Fatalf("unstable file ID %q", file.ID)
	}
	for _, scenario := range []struct {
		courseID string
		token    string
		status   int
		method   string
		rng      string
	}{
		{"2", "", http.StatusForbidden, http.MethodGet, "bytes=2-4"},
		{"3", "moodle-token", http.StatusNotFound, http.MethodGet, "bytes=2-4"},
		{"2", "moodle-token", http.StatusPartialContent, http.MethodGet, "bytes=2-4"},
		{"2", "moodle-token", http.StatusRequestedRangeNotSatisfiable, http.MethodGet, "bytes=99-100"},
		{"2", "moodle-token", http.StatusOK, http.MethodHead, ""},
	} {
		request := httptest.NewRequest(scenario.method, "/media/stream/"+file.ID+"?course_id="+scenario.courseID, nil)
		request.Header.Set("Authorization", "Bearer "+scenario.token)
		request.Header.Set("Range", scenario.rng)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != scenario.status {
			t.Fatalf("course %s status = %d, want %d", scenario.courseID, response.Code, scenario.status)
		}
		switch scenario.status {
		case http.StatusPartialContent:
			if response.Header().Get("Content-Range") != "bytes 2-4/5" ||
				response.Header().Get("Content-Type") != "video/mp4" || response.Body.String() != "deo" {
				t.Fatalf("unexpected partial response: %v %q", response.Header(), response.Body.String())
			}
		case http.StatusRequestedRangeNotSatisfiable:
			if response.Header().Get("Content-Range") != "bytes */5" || response.Body.Len() != 0 {
				t.Fatalf("unexpected 416 response: %v %q", response.Header(), response.Body.String())
			}
		case http.StatusOK:
			if response.Header().Get("Content-Length") != "5" || response.Body.Len() != 0 {
				t.Fatalf("unexpected HEAD response: %v %q", response.Header(), response.Body.String())
			}
		}
	}

	mu.Lock()
	metadata = strings.ReplaceAll(original, "hash-one", "hash-two")
	mu.Unlock()
	if replacement := list(); replacement.ID == file.ID {
		t.Fatal("replacement was attached to the existing file ID")
	}
	streamURI := "/media/stream/" + file.ID + "?course_id=2"
	response = mediaTestRequest(handler, http.MethodGet, streamURI, "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("replaced file returned %d", response.Code)
	}

	mu.Lock()
	metadata = ""
	mu.Unlock()
	response = mediaTestRequest(handler, http.MethodGet, streamURI, "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("deleted file returned %d", response.Code)
	}
}
