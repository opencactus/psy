package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	ical "github.com/emersion/go-ical"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"psy/pkg/api"
)

const davTimestamp = "20060102T150405Z"

var scheduleZone = time.FixedZone("MSK", 3*60*60)

type scheduleEvent struct {
	Start       time.Time
	End         time.Time
	AllDay      bool
	Title       string
	Location    string
	Description string
}

func (event scheduleEvent) when() string {
	if event.AllDay {
		if last := event.End.AddDate(0, 0, -1); last.After(event.Start) {
			return event.Start.Format("02.01.2006") + " — " + last.Format("02.01.2006") + ", весь день"
		}
		return event.Start.Format("02.01.2006") + ", весь день"
	}
	start := event.Start.Format("02.01.2006, 15:04")
	if !event.End.After(event.Start) {
		return start
	}
	if event.Start.YearDay() == event.End.YearDay() && event.Start.Year() == event.End.Year() {
		return start + " — " + event.End.Format("15:04")
	}
	return start + " — " + event.End.Format("02.01.2006, 15:04")
}

func (dav calendarDAV) schedule(ctx context.Context, path string, start, end time.Time) ([]*ical.Calendar, error) {
	timeRange := fmt.Sprintf(`start="%s" end="%s"`, start.UTC().Format(davTimestamp), end.UTC().Format(davTimestamp))
	body := `<c:calendar-query ` + davNamespace + `>
		<d:prop><c:calendar-data/></d:prop>
		<c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"><c:time-range ` + timeRange + `/></c:comp-filter></c:comp-filter></c:filter>
		</c:calendar-query>`
	result, err := dav.request(ctx, "REPORT", path, "1", body)
	if err != nil {
		return nil, err
	}
	var calendars []*ical.Calendar
	for _, response := range result.Responses {
		for _, stat := range response.PropStats {
			if !strings.Contains(stat.Status, " 200 ") || stat.Props.CalendarData == "" {
				return nil, errors.New("calendar report did not return event data")
			}
			parsed, err := ical.NewDecoder(strings.NewReader(stat.Props.CalendarData)).Decode()
			if err != nil {
				return nil, errors.New("calendar report returned invalid event data")
			}
			calendars = append(calendars, parsed)
		}
	}
	return calendars, nil
}

func scheduleEvents(calendars []*ical.Calendar, from, until time.Time) []scheduleEvent {
	type recurrenceKey struct {
		uid   string
		start int64
	}
	overrides := make(map[recurrenceKey]bool)
	for _, calendar := range calendars {
		for _, entry := range calendar.Events() {
			recurrenceID, _ := entry.Props.DateTime(ical.PropRecurrenceID, scheduleZone)
			if !recurrenceID.IsZero() {
				uid, _ := entry.Props.Text(ical.PropUID)
				overrides[recurrenceKey{uid, recurrenceID.Unix()}] = true
			}
		}
	}
	var events []scheduleEvent
	for _, calendar := range calendars {
		for _, entry := range calendar.Events() {
			status, _ := entry.Status()
			if status == ical.EventCancelled {
				continue
			}
			start, err := entry.DateTimeStart(scheduleZone)
			if err != nil || start.IsZero() {
				continue
			}
			end, _ := entry.DateTimeEnd(scheduleZone)
			duration := max(end.Sub(start), 0)
			title, _ := entry.Props.Text(ical.PropSummary)
			if title == "" {
				title = "Занятие"
			}
			location, _ := entry.Props.Text(ical.PropLocation)
			description, _ := entry.Props.Text(ical.PropDescription)
			prop := entry.Props.Get(ical.PropDateTimeStart)
			add := func(occurrence time.Time) {
				end := occurrence.Add(duration)
				if occurrence.Before(until) && (!occurrence.Before(from) || end.After(from)) {
					events = append(events, scheduleEvent{
						Start: occurrence.In(scheduleZone), End: end.In(scheduleZone), AllDay: prop.ValueType() == ical.ValueDate,
						Title: title, Location: location, Description: description,
					})
				}
			}
			set, _ := entry.RecurrenceSet(scheduleZone)
			if set == nil || entry.Props.Get(ical.PropRecurrenceID) != nil {
				add(start)
				continue
			}
			uid, _ := entry.Props.Text(ical.PropUID)
			// Yandex returns recurrence rules in calendar-query even when asked to expand them.
			next := set.Iterator()
			for i := 0; i < 100000; i++ {
				occurrence, ok := next()
				if !ok || !occurrence.Before(until) {
					break
				}
				if !overrides[recurrenceKey{uid, occurrence.Unix()}] {
					add(occurrence)
				}
			}
		}
	}
	slices.SortStableFunc(events, func(a, b scheduleEvent) int { return a.Start.Compare(b.Start) })
	return events
}

func calendarSubscription(name string, calendars []*ical.Calendar) ([]byte, error) {
	feed := ical.NewCalendar()
	feed.Props.SetText(ical.PropVersion, "2.0")
	feed.Props.SetText(ical.PropProductID, "-//PSY//Group schedule//RU")
	feed.Props.SetText("X-WR-CALNAME", name)
	timezones := make(map[string]bool)
	for _, calendar := range calendars {
		for _, child := range calendar.Children {
			switch child.Name {
			case ical.CompEvent:
				// Sharing the schedule does not disclose attendee addresses or personal alarms.
				data := ical.NewComponent(ical.CompEvent)
				for _, field := range []string{
					"UID", "DTSTAMP", "DTSTART", "DTEND", "DURATION", "SUMMARY", "DESCRIPTION", "LOCATION",
					"STATUS", "RRULE", "RDATE", "EXDATE", "RECURRENCE-ID", "SEQUENCE",
				} {
					for _, prop := range child.Props.Values(field) {
						data.Props.Add(&prop)
					}
				}
				feed.Children = append(feed.Children, data)
			case ical.CompTimezone:
				key, _ := child.Props.Text("TZID")
				if key != "" && !timezones[key] {
					timezones[key] = true
					feed.Children = append(feed.Children, child)
				}
			}
		}
	}
	var body bytes.Buffer
	if err := ical.NewEncoder(&body).Encode(feed); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

func (app *App) readSchedule(w http.ResponseWriter, r *http.Request, start, end time.Time) (string, []*ical.Calendar, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	token, err := uuid.Parse(r.PathValue("token"))
	if err != nil {
		http.NotFound(w, r)
		return "", nil, false
	}
	var name, path string
	err = app.DB.QueryRow(r.Context(), `
		SELECT name, dav_path FROM management_group_calendars WHERE share_token = $1 AND name <> ''
	`, token).Scan(&name, &path)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return "", nil, false
	}
	if err != nil || !app.Calendar.enabled() {
		http.Error(w, "Расписание временно недоступно.", http.StatusServiceUnavailable)
		return "", nil, false
	}
	calendars, err := app.Calendar.schedule(r.Context(), path, start, end)
	if err != nil {
		slog.Warn("read group schedule", "error", err)
		http.Error(w, "Не удалось получить расписание из Яндекс Календаря. Попробуйте позже.", http.StatusBadGateway)
		return "", nil, false
	}
	return name, calendars, true
}

func (app *App) showGroupSchedule(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(scheduleZone)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, scheduleZone)
	end := start.AddDate(0, 0, 60)
	name, calendars, ok := app.readSchedule(w, r, start, end)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	subscribe := api.GroupSchedulePath(r.PathValue("token")) + "/schedule.ics"
	if err := groupSchedulePage(name, subscribe, scheduleEvents(calendars, start, end)).Render(r.Context(), w); err != nil {
		slog.Warn("render group schedule", "error", err)
	}
}

func (app *App) exportGroupSchedule(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	name, calendars, ok := app.readSchedule(w, r, now.AddDate(0, -3, 0), now.AddDate(1, 0, 0))
	if !ok {
		return
	}
	body, err := calendarSubscription(name, calendars)
	if err != nil {
		http.Error(w, "Не удалось подготовить календарь.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	_, _ = w.Write(body)
}
