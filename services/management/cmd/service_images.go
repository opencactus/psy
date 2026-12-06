package main

import (
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "golang.org/x/image/webp"
)

const serviceImagePrefix = "/media/services/"

var serviceImageExtensions = map[string]string{
	"jpeg": ".jpg",
	"png":  ".png",
	"gif":  ".gif",
	"webp": ".webp",
}

var errServiceImageFormat = errors.New("unsupported service image format")

func isServiceImageUpload(r *http.Request) bool {
	const services = "/api/v1/owner/services"
	if r.Method == http.MethodPatch {
		id, found := strings.CutPrefix(r.URL.Path, services+"/")
		if _, err := uuid.Parse(id); !found || err != nil {
			return false
		}
	} else if r.Method != http.MethodPost || r.URL.Path != services {
		return false
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return contentType == "multipart/form-data"
}

func (app *App) decodeServiceInput(w http.ResponseWriter, r *http.Request) (map[string]any, string, bool) {
	if !isServiceImageUpload(r) {
		input, ok := decodeObject(w, r)
		return input, "", ok
	}

	// Keep the regular API deadlines for JSON. The authenticated file stream
	// can take longer depending on the file size and the client's connection.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Time{})
	_ = controller.SetWriteDeadline(time.Time{})
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "Некорректная форма загрузки", http.StatusBadRequest)
		return nil, "", false
	}
	var input map[string]any
	var imageURL string
	ok := false
	defer func() {
		if !ok {
			app.removeServiceImage(imageURL)
		}
	}()
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			http.Error(w, "Не удалось прочитать форму загрузки", http.StatusBadRequest)
			return nil, "", false
		}
		switch {
		case part.FormName() == "service" && input == nil:
			const maxMetadata = 64 << 10
			metadata, err := io.ReadAll(io.LimitReader(part, maxMetadata+1))
			if err != nil || len(metadata) > maxMetadata || json.Unmarshal(metadata, &input) != nil || input == nil {
				http.Error(w, "Некорректные данные услуги", http.StatusBadRequest)
				return nil, "", false
			}
		case part.FormName() == "image" && imageURL == "":
			imageURL, err = app.storeServiceImage(part)
			if err != nil {
				if errors.Is(err, errServiceImageFormat) {
					http.Error(w, "Выберите изображение JPEG, PNG, WebP или GIF", http.StatusUnsupportedMediaType)
				} else {
					slog.Warn("save service image", "error", err)
					http.Error(w, "Не удалось сохранить изображение", http.StatusInternalServerError)
				}
				return nil, "", false
			}
		default:
			http.Error(w, "Некорректная форма загрузки", http.StatusBadRequest)
			return nil, "", false
		}
	}
	if input == nil {
		http.Error(w, "Укажите данные услуги", http.StatusBadRequest)
		return nil, "", false
	}
	ok = true
	return input, imageURL, true
}

func (app *App) storeServiceImage(source io.Reader) (string, error) {
	if app.ServiceImagesDir == "" {
		return "", errors.New("service images directory is not configured")
	}
	file, err := os.CreateTemp(app.ServiceImagesDir, ".upload-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	config, format, err := image.DecodeConfig(io.TeeReader(source, file))
	ext := serviceImageExtensions[format]
	if err != nil || ext == "" || config.Width < 1 || config.Height < 1 {
		return "", errServiceImageFormat
	}
	if _, err := io.Copy(file, source); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	name := uuid.NewString() + ext
	if err := os.Rename(file.Name(), filepath.Join(app.ServiceImagesDir, name)); err != nil {
		return "", err
	}
	return serviceImagePrefix + name, nil
}

func serviceImageType(name string) (string, bool) {
	base, ext, _ := strings.Cut(name, ".")
	id, err := uuid.Parse(base)
	if err != nil || id.String() != base {
		return "", false
	}
	for format, extension := range serviceImageExtensions {
		if "."+ext == extension {
			return "image/" + format, true
		}
	}
	return "", false
}

func (app *App) removeServiceImage(imageURL string) {
	name, found := strings.CutPrefix(imageURL, serviceImagePrefix)
	if _, valid := serviceImageType(name); !found || !valid || app.ServiceImagesDir == "" {
		return
	}
	if err := os.Remove(filepath.Join(app.ServiceImagesDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("remove service image", "error", err)
	}
}

func (app *App) serveServiceImage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	contentType, valid := serviceImageType(name)
	if !valid || app.ServiceImagesDir == "" {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(filepath.Join(app.ServiceImagesDir, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, info.ModTime(), file)
}
