package api

type GroupScheduleEmail struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	Name         string `json:"name"`
	CalendarName string `json:"calendar_name"`
	Token        string `json:"token"`
}

func GroupSchedulePath(token string) string {
	return "/office/calendars/shared/" + token
}
