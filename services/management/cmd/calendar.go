package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const calendarDAVOrigin = "https://caldav.yandex.ru"

var errCalendarExists = errors.New("calendar already exists")

type calendarDAV struct {
	origin, login, password, token string
}

type calendarDAVResponse struct {
	Responses []struct {
		Href      string `xml:"DAV: href"`
		PropStats []struct {
			Status string `xml:"DAV: status"`
			Props  struct {
				DisplayName  *string   `xml:"DAV: displayname"`
				Principal    string    `xml:"current-user-principal>href"`
				Home         string    `xml:"calendar-home-set>href"`
				Calendar     *struct{} `xml:"resourcetype>calendar"`
				CalendarData string    `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
			} `xml:"DAV: prop"`
		} `xml:"DAV: propstat"`
	} `xml:"DAV: response"`
}

const (
	davNamespace = `xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"`
	davPropFind  = `<d:propfind ` + davNamespace + `><d:prop>%s</d:prop></d:propfind>`
)

func (dav calendarDAV) enabled() bool {
	return dav.token != "" || (dav.login != "" && dav.password != "")
}

func (dav calendarDAV) safePath(href string) (string, error) {
	base, _ := url.Parse(dav.origin)
	value, err := url.Parse(href)
	if err != nil || value == nil || value.Path == "" || !strings.HasPrefix(value.Path, "/") ||
		value.User != nil || value.RawQuery != "" || value.Fragment != "" {
		return "", errors.New("invalid calendar resource address")
	}
	ref := base.ResolveReference(value)
	if ref.Host != base.Host || ref.Scheme != base.Scheme {
		return "", errors.New("unexpected calendar resource origin")
	}
	return ref.EscapedPath(), nil
}

func (dav calendarDAV) request(ctx context.Context, method, href, depth, body string) (calendarDAVResponse, error) {
	var result calendarDAVResponse
	path, err := dav.safePath(href)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, method, dav.origin+path, strings.NewReader(body))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	if dav.login != "" && dav.password != "" {
		req.SetBasicAuth(dav.login, dav.password)
	} else {
		req.Header.Set("Authorization", "OAuth "+dav.token)
	}
	client := &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(req)
	if err != nil {
		return result, fmt.Errorf("calendar %s request failed", method)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return result, fmt.Errorf("calendar %s responded with HTTP %d", method, response.StatusCode)
	}
	if response.StatusCode == http.StatusMultiStatus {
		err = xml.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&result)
		if err != nil {
			return result, fmt.Errorf("read calendar %s response: %w", method, err)
		}
	}
	return result, nil
}

func (dav calendarDAV) home(ctx context.Context) (string, error) {
	result, err := dav.request(ctx, "PROPFIND", "/", "0", fmt.Sprintf(davPropFind, "<d:current-user-principal/>"))
	if err != nil {
		return "", err
	}
	var principal string
	for _, response := range result.Responses {
		for _, stat := range response.PropStats {
			if strings.Contains(stat.Status, " 200 ") && stat.Props.Principal != "" {
				principal = stat.Props.Principal
			}
		}
	}
	result, err = dav.request(ctx, "PROPFIND", principal, "0", fmt.Sprintf(davPropFind, "<c:calendar-home-set/>"))
	if err != nil {
		return "", err
	}
	for _, response := range result.Responses {
		for _, stat := range response.PropStats {
			if strings.Contains(stat.Status, " 200 ") && stat.Props.Home != "" {
				return dav.safePath(stat.Props.Home)
			}
		}
	}
	return "", errors.New("calendar home was not returned")
}

func (dav calendarDAV) findCalendar(ctx context.Context, home, name string) (string, error) {
	result, err := dav.request(ctx, "PROPFIND", home, "1", fmt.Sprintf(davPropFind, "<d:displayname/><d:resourcetype/>"))
	if err != nil {
		return "", err
	}
	for _, response := range result.Responses {
		for _, stat := range response.PropStats {
			if strings.Contains(stat.Status, " 200 ") && stat.Props.Calendar != nil &&
				stat.Props.DisplayName != nil && *stat.Props.DisplayName == name {
				return dav.safePath(response.Href)
			}
		}
	}
	return "", nil
}

func calendarNameProperty(name string) string {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(name))
	return "<d:set><d:prop><d:displayname>" + escaped.String() + "</d:displayname></d:prop></d:set>"
}

func (dav calendarDAV) reserve(ctx context.Context, groupID uuid.UUID) (string, error) {
	home, err := dav.home(ctx)
	if err != nil {
		return "", err
	}
	marker := "psy-" + groupID.String()
	path, err := dav.findCalendar(ctx, home, marker)
	if err != nil || path != "" {
		return path, err
	}
	body := "<c:mkcalendar " + davNamespace + ">" + calendarNameProperty(marker) + "</c:mkcalendar>"
	_, createErr := dav.request(ctx, "MKCALENDAR", strings.TrimRight(home, "/")+"/"+marker+"/", "", body)
	// Yandex allocates its own href and does not include it in the CREATE response.
	path, err = dav.findCalendar(ctx, home, marker)
	if err != nil || path != "" {
		return path, err
	}
	if createErr != nil {
		return "", createErr
	}
	return "", errors.New("created calendar did not appear in calendar home")
}

func (dav calendarDAV) rename(ctx context.Context, path, name string) error {
	body := "<d:propertyupdate " + davNamespace + ">" + calendarNameProperty(name) + "</d:propertyupdate>"
	result, err := dav.request(ctx, "PROPPATCH", path, "", body)
	if err != nil {
		return err
	}
	for _, response := range result.Responses {
		for _, stat := range response.PropStats {
			if strings.Contains(stat.Status, " 200 ") && stat.Props.DisplayName != nil {
				return nil
			}
		}
	}
	return errors.New("calendar service did not accept the new name")
}

func (app *App) saveGroupCalendar(w http.ResponseWriter, r *http.Request, _ Session) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !app.Calendar.enabled() {
		http.Error(w, "Подключение к Яндекс Календарю не настроено.", http.StatusServiceUnavailable)
		return
	}
	input, ok := decodeObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(stringValue(input["name"]))
	if name == "" || len(name) > 255 {
		http.Error(w, "Укажите название календаря до 255 байт.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	if r.Method == http.MethodPost {
		if err := app.reserveGroupCalendar(ctx, id); err != nil {
			groupCalendarError(w, r, id, err)
			return
		}
	}
	if err := app.renameGroupCalendar(ctx, id, name, r.Method == http.MethodPost); err != nil {
		groupCalendarError(w, r, id, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

func (app *App) reserveGroupCalendar(ctx context.Context, id uuid.UUID) error {
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var groupID uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM management_groups WHERE id = $1 FOR UPDATE", id).Scan(&groupID); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM management_group_calendars WHERE group_id = $1)", id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return tx.Commit(ctx)
	}
	path, err := app.Calendar.reserve(ctx, groupID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO management_group_calendars (group_id, dav_path, name) VALUES ($1, $2, '')", id, path); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (app *App) renameGroupCalendar(ctx context.Context, id uuid.UUID, name string, create bool) error {
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var path, currentName string
	if err := tx.QueryRow(ctx, "SELECT dav_path, name FROM management_group_calendars WHERE group_id = $1 FOR UPDATE", id).Scan(&path, &currentName); err != nil {
		return err
	}
	if create && currentName != "" {
		if currentName == name {
			return tx.Commit(ctx)
		}
		return errCalendarExists
	}
	if err := app.Calendar.rename(ctx, path, name); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE management_group_calendars SET name = $2 WHERE group_id = $1", id, name); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func groupCalendarError(w http.ResponseWriter, r *http.Request, id uuid.UUID, err error) {
	if errors.Is(err, errCalendarExists) {
		http.Error(w, "У группы уже есть календарь.", http.StatusConflict)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	slog.Warn("save group calendar", "group_id", id, "error", err)
	http.Error(w, "Не удалось сохранить календарь. Проверьте подключение к Яндексу или повторите попытку.", http.StatusBadGateway)
}
