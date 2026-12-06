package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"

	"psy/pkg/api"
)

var (
	errDiskAuthorization    = errors.New("Yandex Disk authorization failed")
	errDiskResourceNotFound = errors.New("Yandex Disk resource not found")
)

type mediaFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
}

type mediaRecord struct {
	mediaFile
	CourseID int    `json:"course_id"`
	Path     string `json:"path"`
}

type mediaConfig struct {
	DiskURL       string
	DiskToken     string
	DiskBasePath  string
	InternalToken string
}

type yandexDiskMedia struct {
	HTTP   *http.Client
	Config mediaConfig
}

func writeMediaJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeMediaError(w http.ResponseWriter, status int, code string) {
	writeMediaJSON(w, status, map[string]string{"error": code})
}

func (app *ProvisionApp) mediaHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /media/courses/{courseID}/folder", app.handleCourseMediaFolder)
	mux.HandleFunc("GET /media/courses/{courseID}/files", app.handleCourseMediaFiles)
	mux.HandleFunc("GET /media/stream/{id}", app.handleMediaStream)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := app.Media.Config.InternalToken
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			writeMediaError(w, http.StatusForbidden, "media_forbidden")
			return
		}
		if app.MediaStore == nil || app.Media.Config.DiskURL == "" || app.Media.Config.DiskToken == "" {
			writeMediaError(w, http.StatusServiceUnavailable, "media_not_configured")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (app *ProvisionApp) serveMedia(ctx context.Context) error {
	server := &http.Server{Addr: ":3002", Handler: api.LogRequests(app.mediaHandler()), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	err := server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (app *ProvisionApp) handleCourseMediaFolder(w http.ResponseWriter, r *http.Request) {
	courseID, _ := strconv.Atoi(r.PathValue("courseID"))
	var input struct {
		Name string `json:"name"`
	}
	body := http.MaxBytesReader(w, r.Body, 8192)
	if courseID <= 1 || json.NewDecoder(body).Decode(&input) != nil || strings.TrimSpace(input.Name) == "" {
		writeMediaError(w, http.StatusBadRequest, "media_invalid_course")
		return
	}
	folder, err := app.reserveCourseMediaFolder(r.Context(), courseID, input.Name)
	if err != nil {
		writeMediaError(w, http.StatusServiceUnavailable, "media_catalog_unavailable")
		return
	}
	if err := app.Media.ensureDirectory(r.Context(), folder); err != nil {
		writeDiskError(w, err, "media_folder_not_found")
		return
	}
	writeMediaJSON(w, http.StatusOK, map[string]string{"folder": folder})
}

func courseMediaKey(courseID int) string {
	return "course." + strconv.Itoa(courseID)
}

func (app *ProvisionApp) reserveCourseMediaFolder(ctx context.Context, courseID int, title string) (string, error) {
	key := courseMediaKey(courseID)
	entry, err := app.MediaStore.Get(ctx, key)
	if err == nil {
		return string(entry.Value()), nil
	}
	if !errors.Is(err, jetstream.ErrKeyNotFound) {
		return "", err
	}
	base := app.Media.Config.DiskBasePath
	if !strings.Contains(base, ":/") {
		base = "disk:/" + strings.TrimLeft(base, "/")
	}
	folder := path.Join(base, strconv.Itoa(courseID)+" - "+courseMediaFolderName(title))
	// Reserve the path before making external requests. Task retries and
	// simultaneous requests then target the same folder even after a rename.
	if _, err = app.MediaStore.Create(ctx, key, []byte(folder)); errors.Is(err, jetstream.ErrKeyExists) {
		entry, err = app.MediaStore.Get(ctx, key)
		if err == nil {
			return string(entry.Value()), nil
		}
	}
	return folder, err
}

func courseMediaFolderName(title string) string {
	title = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`\/:*?"<>|`, r) {
			return ' '
		}
		return r
	}, title)
	title = strings.Join(strings.Fields(title), " ")
	for index := range title {
		if index > 180 {
			title = title[:index]
			break
		}
	}
	title = strings.Trim(title, " .")
	if title == "" {
		return "Курс"
	}
	return title
}

func (app *ProvisionApp) handleCourseMediaFiles(w http.ResponseWriter, r *http.Request) {
	courseID, _ := strconv.Atoi(r.PathValue("courseID"))
	if courseID <= 1 {
		writeMediaError(w, http.StatusBadRequest, "media_invalid_course")
		return
	}
	entry, err := app.MediaStore.Get(r.Context(), courseMediaKey(courseID))
	if errors.Is(err, jetstream.ErrKeyNotFound) {
		writeMediaError(w, http.StatusNotFound, "media_folder_not_found")
		return
	}
	if err != nil {
		writeMediaError(w, http.StatusServiceUnavailable, "media_catalog_unavailable")
		return
	}
	folder := string(entry.Value())
	resources, err := app.Media.listFiles(r.Context(), folder)
	if err != nil {
		writeDiskError(w, err, "media_folder_not_found")
		return
	}
	files := make([]mediaFile, 0, len(resources))
	seen := make(map[string]bool, len(resources))
	for _, resource := range resources {
		file := resource.mediaFile(courseID, folder)
		if file == nil || seen[file.ID] {
			continue
		}
		data, _ := json.Marshal(file)
		if _, err := app.MediaStore.Create(r.Context(), "file."+file.ID, data); err != nil && !errors.Is(err, jetstream.ErrKeyExists) {
			writeMediaError(w, http.StatusServiceUnavailable, "media_catalog_unavailable")
			return
		}
		files = append(files, file.mediaFile)
		seen[file.ID] = true
	}
	writeMediaJSON(w, http.StatusOK, struct {
		Folder string      `json:"folder"`
		Files  []mediaFile `json:"files"`
	}{folder, files})
}

func (app *ProvisionApp) handleMediaStream(w http.ResponseWriter, r *http.Request) {
	courseID, _ := strconv.Atoi(r.URL.Query().Get("course_id"))
	if courseID <= 1 {
		writeMediaError(w, http.StatusBadRequest, "media_invalid_course")
		return
	}
	id := r.PathValue("id")
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		writeMediaError(w, http.StatusNotFound, "media_file_not_found")
		return
	}
	entry, err := app.MediaStore.Get(r.Context(), "file."+id)
	if errors.Is(err, jetstream.ErrKeyNotFound) {
		writeMediaError(w, http.StatusNotFound, "media_file_not_found")
		return
	}
	var record mediaRecord
	if err != nil || json.Unmarshal(entry.Value(), &record) != nil {
		writeMediaError(w, http.StatusServiceUnavailable, "media_catalog_unavailable")
		return
	}
	if record.CourseID != courseID {
		writeMediaError(w, http.StatusNotFound, "media_file_not_found")
		return
	}
	folder := path.Dir(record.Path)
	resource, err := app.Media.fileMetadata(r.Context(), record.Path)
	if err != nil {
		writeDiskError(w, err, "media_file_not_found")
		return
	}
	// A deleted or replaced file must not silently play an unrelated upload
	// bearing the same filename.
	current := resource.mediaFile(courseID, folder)
	if current == nil || current.ID != record.ID {
		writeMediaError(w, http.StatusNotFound, "media_file_not_found")
		return
	}
	if r.Method == http.MethodHead && r.Header.Get("Range") == "" {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", record.Mime)
		w.Header().Set("Content-Length", strconv.FormatInt(record.Size, 10))
		w.Header().Set("Accept-Ranges", "bytes")
		return
	}
	response, err := app.Media.download(r.Context(), record.Path, r.Method, r.Header.Get("Range"))
	if err != nil {
		writeDiskError(w, err, "media_file_not_found")
		return
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		w.Header().Set("Content-Type", record.Mime)
		for _, header := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
			if value := response.Header.Get(header); value != "" {
				w.Header().Set(header, value)
			}
		}
	case http.StatusRequestedRangeNotSatisfiable:
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(record.Size, 10))
	case http.StatusNotFound:
		writeMediaError(w, http.StatusNotFound, "media_file_not_found")
		return
	default:
		writeMediaError(w, http.StatusBadGateway, "yandex_disk_unavailable")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodGet && response.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		_, _ = io.Copy(w, response.Body)
	}
}

func writeDiskError(w http.ResponseWriter, err error, missingCode string) {
	switch {
	case errors.Is(err, errDiskAuthorization):
		writeMediaError(w, http.StatusBadGateway, "yandex_disk_authorization")
	case errors.Is(err, errDiskResourceNotFound):
		writeMediaError(w, http.StatusNotFound, missingCode)
	default:
		writeMediaError(w, http.StatusBadGateway, "yandex_disk_unavailable")
	}
}

const diskResourceFields = "name,type,size,mime_type,resource_id,sha256,md5,modified"

type diskResource struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	Mime       string `json:"mime_type"`
	ResourceID string `json:"resource_id"`
	SHA256     string `json:"sha256"`
	MD5        string `json:"md5"`
	Modified   string `json:"modified"`
}

func (resource diskResource) mediaFile(courseID int, folder string) *mediaRecord {
	if resource.Type != "file" || resource.Size <= 0 ||
		strings.ContainsAny(resource.Name, "/\\") || !strings.EqualFold(path.Ext(resource.Name), ".mp4") {
		return nil
	}
	switch resource.Mime {
	case "", "application/octet-stream", "video/mp4":
	default:
		return nil
	}
	remotePath := path.Join(folder, resource.Name)
	fingerprint := resource.SHA256
	if fingerprint == "" {
		fingerprint = resource.MD5
	}
	if fingerprint == "" {
		fingerprint = resource.Modified
	}
	if fingerprint == "" {
		return nil
	}
	key := fmt.Sprintf("%d\x00%s\x00%s\x00%d\x00%s", courseID, remotePath, resource.ResourceID, resource.Size, fingerprint)
	return &mediaRecord{
		mediaFile: mediaFile{ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(key)).String(), Name: resource.Name, Size: resource.Size, Mime: "video/mp4"},
		CourseID:  courseID,
		Path:      remotePath,
	}
}

func (c yandexDiskMedia) ensureDirectory(ctx context.Context, directory string) error {
	switch directory {
	case ".", "/", "disk:", "app:":
		return nil
	}
	if err := c.ensureDirectory(ctx, path.Dir(directory)); err != nil {
		return err
	}
	var details struct {
		Error string `json:"error"`
	}
	status, err := c.diskResourceRequest(ctx, http.MethodPut, "", url.Values{"path": {directory}}, &details)
	if err != nil {
		return err
	}
	if status == http.StatusCreated || (status == http.StatusConflict && details.Error == "DiskPathPointsToExistentDirectoryError") {
		return nil
	}
	return diskAPIError("create directory", status)
}

func (c yandexDiskMedia) listFiles(ctx context.Context, folder string) ([]diskResource, error) {
	const limit = 100
	resources := []diskResource{}
	params := url.Values{
		"path": {folder}, "limit": {strconv.Itoa(limit)}, "sort": {"name"},
		"fields": {"type,_embedded.total,_embedded.items." + strings.ReplaceAll(diskResourceFields, ",", ",_embedded.items.")},
	}
	for offset := 0; ; {
		params.Set("offset", strconv.Itoa(offset))
		var page struct {
			Type     string `json:"type"`
			Embedded *struct {
				Total int            `json:"total"`
				Items []diskResource `json:"items"`
			} `json:"_embedded"`
		}
		status, err := c.diskResourceRequest(ctx, http.MethodGet, "", params, &page)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, diskAPIError("list directory", status)
		}
		if page.Type != "dir" || page.Embedded == nil {
			return nil, errDiskResourceNotFound
		}
		resources = append(resources, page.Embedded.Items...)
		offset += len(page.Embedded.Items)
		if len(page.Embedded.Items) == 0 || offset >= page.Embedded.Total {
			return resources, nil
		}
	}
}

func (c yandexDiskMedia) fileMetadata(ctx context.Context, filePath string) (diskResource, error) {
	var resource diskResource
	params := url.Values{"path": {filePath}, "fields": {diskResourceFields}}
	status, err := c.diskResourceRequest(ctx, http.MethodGet, "", params, &resource)
	if err == nil && status != http.StatusOK {
		err = diskAPIError("get file metadata", status)
	}
	return resource, err
}

func (c yandexDiskMedia) diskResourceRequest(ctx context.Context, method, endpoint string, params url.Values, result any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Config.DiskURL, "/")+"/v1/disk/resources"+endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "OAuth "+c.Config.DiskToken)
	response, err := c.HTTP.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusConflict {
		if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(result); err != nil {
			return response.StatusCode, err
		}
	}
	return response.StatusCode, nil
}

func diskAPIError(operation string, status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errDiskAuthorization
	case http.StatusNotFound:
		return errDiskResourceNotFound
	}
	return fmt.Errorf("Yandex Disk %s returned HTTP %d", operation, status)
}

func (c yandexDiskMedia) download(ctx context.Context, remotePath, method, rangeHeader string) (*http.Response, error) {
	var target struct {
		Href string `json:"href"`
	}
	status, err := c.diskResourceRequest(ctx, http.MethodGet, "/download", url.Values{"path": {remotePath}}, &target)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, diskAPIError("download URL", status)
	}
	request, err := http.NewRequestWithContext(ctx, method, target.Href, nil)
	if err != nil {
		return nil, err
	}
	if request.URL.Host == "" || (request.URL.Scheme != "https" && request.URL.Scheme != "http") {
		return nil, errors.New("Yandex Disk returned an invalid download URL")
	}
	request.Header.Set("Accept-Encoding", "identity")
	if rangeHeader != "" {
		request.Header.Set("Range", rangeHeader)
	}
	return c.HTTP.Do(request)
}
