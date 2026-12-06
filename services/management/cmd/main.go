package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/a-h/templ"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"psy/pkg/api"
)

const defaultMoodleURL = "http://localhost:8081"

//go:embed schema.sql
var schema string

type App struct {
	DB                *pgxpool.Pool
	URL               string
	Secure            bool
	DemoAuth          bool
	DemoPasswords     map[string]string
	InternalToken     string
	MoodleURL         string
	MoodleInternalURL string
	MoodleToken       string
	MoodleTokenMode   string
	MoodleCredentials *moodlePasswordVault
	Calendar          calendarDAV
	PaymentURL        string
	PaymentToken      string
	ServiceImagesDir  string
	SessionTTL        time.Duration
}

type Session struct {
	TokenHash               string
	CSRF                    string
	UserID                  string
	Email                   string
	Name                    string
	Surname                 string
	Role                    string
	Business                string
	MoodleUsername          string
	MoodlePassword          string
	MoodleAccessUnavailable bool
	TeacherID               string
	Calendars               []scheduleLink
}

func main() {
	api.SetupLogger("management")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("service failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	site := api.Env("URL", "http://localhost:3003")
	parsed, err := url.Parse(site)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("invalid URL")
	}
	config, err := pgxpool.ParseConfig(api.Env("MANAGEMENT_DATABASE_URL", "host=postgres user=management_user dbname=management_db"))
	if err != nil {
		return fmt.Errorf("invalid management database configuration: %w", err)
	}
	if password := os.Getenv("MANAGEMENT_DB_PASS"); password != "" {
		config.ConnConfig.Password = password
	}
	config.ConnConfig.ConnectTimeout = 5 * time.Second
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("connect management database: %w", err)
	}
	defer db.Close()
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := migrate(startup, db); err != nil {
		return fmt.Errorf("migrate management: %w", err)
	}
	demo := strings.EqualFold(api.Env("DEMO_AUTH", "false"), "true") || api.Env("DEMO_AUTH", "") == "1"
	demoPassword := api.Env("MANAGEMENT_DEMO_PASSWORD", "")
	if demoPassword == "" && demo {
		demoPassword = "demo-password"
	}
	demoPasswords := map[string]string{
		"owner":       api.Env("MANAGEMENT_OWNER_PASSWORD", demoPassword),
		"methodist":   api.Env("MANAGEMENT_METHODIST_PASSWORD", demoPassword),
		"participant": api.Env("MANAGEMENT_PARTICIPANT_PASSWORD", demoPassword),
	}
	if demo {
		for role, password := range demoPasswords {
			if password == "" {
				return fmt.Errorf("password for demo account role %s is required when DEMO_AUTH is true", role)
			}
		}
	}
	internalToken := strings.TrimSpace(os.Getenv("MANAGEMENT_INTERNAL_TOKEN"))
	if internalToken == "" {
		return errors.New("MANAGEMENT_INTERNAL_TOKEN is required")
	}
	moodleURL := strings.TrimRight(api.Env("MOODLE_URL", defaultMoodleURL), "/")
	moodleInternalURL := strings.TrimRight(api.Env("MOODLE_INTERNAL_URL", moodleURL), "/")
	moodleCredentials, err := newMoodlePasswordVault(strings.TrimSpace(os.Getenv("MOODLE_CREDENTIALS_KEY")))
	if err != nil {
		return err
	}
	app := &App{
		DB: db, URL: strings.TrimRight(parsed.String(), "/"), Secure: parsed.Scheme == "https",
		DemoAuth: demo, DemoPasswords: demoPasswords,
		InternalToken: internalToken, SessionTTL: 14 * 24 * time.Hour,
		MoodleURL: moodleURL, MoodleInternalURL: moodleInternalURL,
		MoodleToken:       strings.TrimSpace(os.Getenv("MOODLE_TOKEN")),
		MoodleTokenMode:   strings.ToLower(strings.TrimSpace(api.Env("MOODLE_TOKEN_MODE", "auto"))),
		MoodleCredentials: moodleCredentials,
		Calendar:          calendarDAV{origin: calendarDAVOrigin, login: strings.TrimSpace(os.Getenv("CALDAV_LOGIN")), password: os.Getenv("CALDAV_PASSWORD"), token: strings.TrimSpace(os.Getenv("CALENDAR_TOKEN"))},
		PaymentURL:        strings.TrimRight(api.Env("PAYMENT_INTERNAL_URL", "http://payment:3000"), "/"),
		PaymentToken:      strings.TrimSpace(os.Getenv("PAYMENT_INTERNAL_TOKEN")),
		ServiceImagesDir:  api.Env("SERVICE_IMAGES_DIR", "/var/lib/psy/service-images"),
	}
	if err := app.ensureStaffAccounts(startup); err != nil {
		return err
	}
	if demo {
		if err := app.ensureDemoUsers(startup); err != nil {
			return err
		}
	}
	return api.Serve(ctx, ":3003", app.routes())
}

func migrate(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(73505)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, schema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (app *App) ensureDemoUsers(ctx context.Context) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(app.DemoPasswords["participant"]), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash demo password: %w", err)
	}
	_, err = app.DB.Exec(ctx, `
		INSERT INTO management_users (id, email, password_hash, role, name, surname)
		VALUES ($1, 'user@example.com', $2, 'participant', 'Демо-участник', 'Демо')
		ON CONFLICT (email) DO UPDATE SET password_hash = EXCLUDED.password_hash
		WHERE management_users.role = 'participant'
	`, uuid.New(), string(hash))
	return err
}

func (app *App) routes() http.Handler {
	mux := http.NewServeMux()
	staticDir := "internal/static"
	for _, candidate := range []string{"internal/static", "services/frontend/internal/static", "../../../services/frontend/internal/static"} {
		if _, err := os.Stat(candidate); err == nil {
			staticDir = candidate
			break
		}
	}
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.Dir(staticDir)))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".js") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		staticHandler.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /healthz", app.healthz)
	authFormProtection := http.NewCrossOriginProtection()
	mux.HandleFunc("GET /office/login", app.loginPage)
	mux.Handle("POST /office/login", authFormProtection.Handler(http.HandlerFunc(app.login)))
	mux.HandleFunc("GET /office/register", app.registerPage)
	mux.Handle("POST /office/register", authFormProtection.Handler(http.HandlerFunc(app.register)))
	mux.HandleFunc("GET /office/register/verify", app.registrationVerification)
	mux.Handle("POST /office/register/verify", authFormProtection.Handler(http.HandlerFunc(app.confirmRegistration)))
	mux.Handle("POST /office/register/resend", authFormProtection.Handler(http.HandlerFunc(app.resendRegistration)))
	mux.HandleFunc("POST /internal/registration/email/claim", app.internalOnly(app.claimRegistrationEmail))
	mux.HandleFunc("POST /internal/registration/email/{id}/sent", app.internalOnly(app.finishRegistrationEmail))
	mux.HandleFunc("GET /internal/email/brand", app.internalOnly(app.emailBrand))
	mux.HandleFunc("POST /internal/calendar/email/claim", app.internalOnly(app.claimCalendarEmail))
	mux.HandleFunc("POST /internal/calendar/email/{id}/sent", app.internalOnly(app.finishCalendarEmail))
	mux.HandleFunc("GET /office/calendars/shared/{token}", app.showGroupSchedule)
	mux.HandleFunc("GET /office/calendars/shared/{token}/schedule.ics", app.exportGroupSchedule)
	mux.HandleFunc("GET /office/demo", app.demoLogin)
	mux.HandleFunc("GET /office", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/office/", http.StatusSeeOther) })
	mux.HandleFunc("GET /office/{$}", app.auth(app.dashboard))
	mux.HandleFunc("POST /office/logout", app.auth(app.logout))
	mux.HandleFunc("GET /api/v1/me", app.auth(app.me))
	mux.HandleFunc("GET /api/v1/groups", app.authRoles(app.groups, "owner", "methodist", "participant", "teacher"))
	mux.HandleFunc("GET /api/v1/purchases", app.authRoles(app.purchases, "owner", "participant"))
	mux.HandleFunc("POST /internal/moodle/orders/{id}/account", app.prepareMoodleAccount)
	mux.HandleFunc("GET /office/groups/{id}/chat", app.authRoles(app.joinGroupChat, "owner", "methodist", "participant", "teacher"))
	mux.HandleFunc("POST /internal/telemost/chats/claim", app.internalOnly(app.claimTelemostChat))
	mux.HandleFunc("PUT /internal/telemost/chats/{id}", app.internalOnly(app.saveTelemostChat))
	mux.HandleFunc("GET /internal/telemost/invites/next", app.internalOnly(app.nextChatInvite))
	mux.HandleFunc("DELETE /internal/telemost/invites/{id}/{account}", app.internalOnly(app.finishChatInvite))
	mux.HandleFunc("GET /api/v1/management/me", app.auth(app.me))
	mux.HandleFunc("GET /api/v1/management/groups", app.authRoles(app.groups, "owner", "methodist", "participant", "teacher"))
	mux.HandleFunc("GET /api/v1/management/purchases", app.authRoles(app.purchases, "owner", "participant"))
	mux.HandleFunc("GET /api/v1/owner/flows", app.authRoles(app.ownerFlows, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/flows", app.authRoles(app.createFlow, "owner", "methodist"))
	mux.HandleFunc("PATCH /api/v1/owner/flows/{id}", app.authRoles(app.updateFlow, "owner", "methodist"))
	mux.HandleFunc("GET /api/v1/owner/groups", app.authRoles(app.ownerGroups, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/groups/{id}/calendar", app.authRoles(app.saveGroupCalendar, "owner", "methodist"))
	mux.HandleFunc("PATCH /api/v1/owner/groups/{id}/calendar", app.authRoles(app.saveGroupCalendar, "owner"))
	mux.HandleFunc("GET /api/v1/owner/employees", app.authRoles(app.ownerStaff, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/employees/{id}", app.authRoles(app.saveStaff, "owner"))
	mux.HandleFunc("GET /api/v1/owner/teachers", app.authRoles(app.ownerStaff, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/teachers", app.authRoles(app.saveStaff, "owner", "methodist"))
	mux.HandleFunc("PATCH /api/v1/owner/teachers/{id}", app.authRoles(app.saveStaff, "owner", "methodist"))
	mux.HandleFunc("DELETE /api/v1/owner/teachers/{id}", app.authRoles(app.deleteTeacher, "owner", "methodist"))
	mux.HandleFunc("GET /api/v1/owner/groups/{id}/teachers", app.authRoles(app.groupTeachers, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/groups", app.authRoles(app.createGroup, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/groups/special", app.authRoles(app.createSpecialGroup, "owner", "methodist"))
	mux.HandleFunc("PATCH /api/v1/owner/groups/{id}", app.authRoles(app.updateGroup, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/groups/{id}/chat/retry", app.authRoles(app.retryGroupChat, "owner", "methodist"))
	mux.HandleFunc("GET /api/v1/owner/groups/{id}/members", app.authRoles(app.ownerGroupMembers, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/groups/{id}/members", app.authRoles(app.assignGroupMember, "owner", "methodist"))
	mux.HandleFunc("GET /api/v1/owner/participants", app.authRoles(app.ownerParticipants, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/participants", app.authRoles(app.createOwnerParticipant, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/participants/{id}", app.authRoles(app.updateOwnerParticipant, "owner"))
	mux.HandleFunc("DELETE /api/v1/owner/participants/{id}", app.authRoles(app.deleteOwnerParticipant, "owner"))
	mux.HandleFunc("GET /api/v1/owner/participants/{id}/purchases", app.authRoles(app.ownerParticipantPurchases, "owner"))
	mux.HandleFunc("GET /api/v1/owner/participants/{id}/groups", app.authRoles(app.ownerParticipantGroups, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/orders/{id}/refund", app.authRoles(app.ownerRefundOrder, "owner"))
	mux.HandleFunc("GET /api/v1/owner/newcomers/{queue}", app.authRoles(app.ownerNewcomers, "owner", "methodist"))
	mux.HandleFunc("GET /api/v1/owner/newcomers/counts", app.authRoles(app.distributionCounts, "owner", "methodist"))
	mux.HandleFunc("GET /api/v1/owner/categories", app.authRoles(app.ownerCategories, "owner", "methodist"))
	mux.HandleFunc("POST /api/v1/owner/categories", app.authRoles(app.createCategory, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/categories/reorder", app.authRoles(app.reorderCategories, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/categories/{id}", app.authRoles(app.updateCategory, "owner"))
	mux.HandleFunc("DELETE /api/v1/owner/categories/{id}", app.authRoles(app.deleteCategory, "owner"))
	mux.HandleFunc("GET /api/v1/owner/classes", app.authRoles(app.ownerClasses, "owner"))
	mux.HandleFunc("POST /api/v1/owner/classes", app.authRoles(app.createClass, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/classes/{id}", app.authRoles(app.updateClass, "owner"))
	mux.HandleFunc("GET /api/v1/owner/services", app.authRoles(app.ownerServices, "owner"))
	mux.HandleFunc("POST /api/v1/owner/services", app.authRoles(app.createService, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/services/reorder", app.authRoles(app.reorderServices, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/services/{id}", app.authRoles(app.updateService, "owner"))
	mux.HandleFunc("DELETE /api/v1/owner/services/{id}", app.authRoles(app.archiveService, "owner"))
	mux.HandleFunc("POST /api/v1/owner/services/{id}/restore", app.authRoles(app.restoreService, "owner"))
	mux.HandleFunc("PUT /api/v1/owner/services/{id}/reviews", app.authRoles(app.replaceServiceReviews, "owner"))
	mux.HandleFunc("PUT /api/v1/owner/services/{id}/courses", app.authRoles(app.replaceServiceCourses, "owner"))
	mux.HandleFunc("GET /api/v1/owner/services/{id}/courses", app.authRoles(app.serviceCourseLinks, "owner"))
	mux.HandleFunc("GET /api/v1/owner/services/{id}/reviews", app.authRoles(app.serviceReviewLinks, "owner"))
	mux.HandleFunc("GET /api/v1/owner/homepage", app.authRoles(app.ownerHomepage, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/homepage", app.authRoles(app.updateHomepage, "owner"))
	mux.HandleFunc("GET /api/v1/owner/reviews", app.authRoles(app.ownerReviews, "owner"))
	mux.HandleFunc("POST /api/v1/owner/reviews", app.authRoles(app.createReview, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/reviews/{id}", app.authRoles(app.updateReview, "owner"))
	mux.HandleFunc("DELETE /api/v1/owner/reviews/{id}", app.authRoles(app.deleteReview, "owner"))
	mux.HandleFunc("GET /api/v1/owner/courses", app.authRoles(app.ownerCourses, "owner"))
	mux.HandleFunc("POST /api/v1/owner/courses/sync", app.authRoles(app.syncOwnerCourses, "owner"))
	mux.HandleFunc("POST /api/v1/owner/courses", app.authRoles(app.createCourse, "owner"))
	mux.HandleFunc("PATCH /api/v1/owner/courses/{id}", app.authRoles(app.updateCourse, "owner"))
	mux.HandleFunc("GET /items/homepage", app.catalogHomepage)
	mux.HandleFunc("GET /items/services", app.catalogServices)
	mux.HandleFunc("GET /items/services/{id}", app.catalogService)
	mux.HandleFunc("GET /media/services/{name}", app.serveServiceImage)
	mux.HandleFunc("GET /items/reviews", app.catalogReviews)
	mux.HandleFunc("GET /items/orders/{id}", app.catalogOrder)
	mux.HandleFunc("POST /items/orders", app.catalogCreateOrder)
	mux.HandleFunc("PATCH /items/orders/{id}", app.catalogUpdateOrder)
	mux.HandleFunc("GET /cabinet/login", app.loginPage)
	mux.HandleFunc("POST /cabinet/login", app.login)
	mux.HandleFunc("GET /cabinet/demo", app.demoLogin)
	mux.HandleFunc("GET /cabinet", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/office/", http.StatusSeeOther) })
	mux.HandleFunc("GET /cabinet/{$}", app.auth(app.dashboard))
	mux.HandleFunc("POST /cabinet/logout", app.auth(app.logout))
	return app.headers(mux)
}

func (app *App) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && !isServiceImageUpload(r) {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		}
		next.ServeHTTP(w, r)
	})
}

func (app *App) healthz(w http.ResponseWriter, r *http.Request) {
	if err := app.DB.Ping(r.Context()); err != nil {
		http.Error(w, "Unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (app *App) loginPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := LoginPageWithBrand(app.DemoAuth, app.siteName(r.Context())).Render(r.Context(), w); err != nil {
		slog.Error("render login page", "error", err)
	}
}

func (app *App) login(w http.ResponseWriter, r *http.Request) {
	next := chatReturnPath(r.URL.Query().Get("next"))
	email, err := normalizeEmail(r.FormValue("email"))
	if err != nil {
		redirectToLogin(w, r, next, "invalid_email")
		return
	}
	var userID, passwordHash string
	err = app.DB.QueryRow(r.Context(), `SELECT id::text, password_hash FROM management_users WHERE email = $1`, email).Scan(&userID, &passwordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		redirectToLogin(w, r, next, "invalid_credentials")
		return
	}
	if err != nil {
		redirectToLogin(w, r, next, "unavailable")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(r.FormValue("password"))) != nil {
		redirectToLogin(w, r, next, "invalid_credentials")
		return
	}
	if err := app.startSession(w, r, userID); err != nil {
		redirectToLogin(w, r, next, "session")
		return
	}
	if next == "" {
		next = "/office/"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (app *App) demoLogin(w http.ResponseWriter, r *http.Request) {
	if !app.DemoAuth {
		http.NotFound(w, r)
		return
	}
	role := r.URL.Query().Get("role")
	if !hasRole(role, "owner", "methodist", "participant") {
		http.Error(w, "Неизвестная демо-роль", http.StatusBadRequest)
		return
	}
	var userID string
	query := `SELECT id::text FROM management_users WHERE role = $1 AND ($1 <> 'participant' OR email = 'user@example.com')`
	if err := app.DB.QueryRow(r.Context(), query, role).Scan(&userID); err != nil {
		http.Error(w, "Demo account unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := app.startSession(w, r, userID); err != nil {
		http.Error(w, "Cannot create session", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/office/", http.StatusSeeOther)
}

func (app *App) startSession(w http.ResponseWriter, r *http.Request, userID string) error {
	token, err := app.createSession(r.Context(), app.DB, userID)
	if err != nil {
		return err
	}
	app.setSessionCookie(w, token)
	return nil
}

type sessionStore interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (app *App) createSession(ctx context.Context, db sessionStore, userID string) (string, error) {
	token := randomSecret()
	_, err := db.Exec(ctx, `
		INSERT INTO management_sessions (token_hash, user_id, csrf, expires_at) VALUES ($1, $2, $3, $4)
	`, hashSecret(token), userID, randomSecret(), time.Now().Add(app.SessionTTL))
	return token, err
}

func (app *App) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: "management_session", Value: token, Path: "/", Secure: app.Secure,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(app.SessionTTL.Seconds()),
	})
}

func (app *App) auth(next func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
	return app.authRoles(next)
}

func (app *App) authRoles(next func(http.ResponseWriter, *http.Request, Session), roles ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("management_session")
		if err != nil {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			} else {
				redirectToLogin(w, r, r.URL.Path, "")
			}
			return
		}
		var session Session
		err = app.DB.QueryRow(r.Context(), `
			SELECT s.token_hash, s.csrf, u.id::text, u.email,
			       COALESCE(t.name, u.name), COALESCE(t.surname, u.surname),
			       CASE WHEN t.id IS NULL THEN u.role ELSE 'teacher' END, u.business_type,
			       CASE WHEN u.moodle_ready_at IS NOT NULL THEN u.moodle_username ELSE '' END,
			       COALESCE(t.id::text, '')
			FROM management_sessions s
			JOIN management_users u ON u.id = s.user_id
			LEFT JOIN management_teachers t ON u.role = 'participant' AND u.email_confirmed_at IS NOT NULL AND t.email = u.email
			WHERE s.token_hash = $1 AND s.expires_at > now()
		`, hashSecret(cookie.Value)).Scan(&session.TokenHash, &session.CSRF, &session.UserID, &session.Email, &session.Name, &session.Surname, &session.Role, &session.Business, &session.MoodleUsername, &session.TeacherID)
		if err != nil {
			redirectToLogin(w, r, r.URL.Path, "")
			return
		}
		if len(roles) > 0 && !hasRole(session.Role, roles...) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			csrf := r.Header.Get("X-CSRF-Token")
			if csrf == "" && !isServiceImageUpload(r) {
				csrf = r.FormValue("csrf")
			}
			if csrf != session.CSRF {
				http.Error(w, "Invalid CSRF token", http.StatusForbidden)
				return
			}
		}
		next(w, r, session)
	}
}

func (app *App) dashboard(w http.ResponseWriter, r *http.Request, session Session) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tab := r.URL.Query().Get("tab")
	subtab := r.URL.Query().Get("subtab")
	var component templ.Component
	if session.Role == "owner" || session.Role == "methodist" {
		if tab == "" {
			tab = "clients"
		}
		if session.Role == "methodist" {
			if tab == "organization" {
				subtab = "teachers"
			} else if tab != "clients" {
				tab, subtab = "clients", "flows"
			}
		}
		if subtab == "" {
			subtab = map[string]string{"clients": "flows", "content": "services", "roles": "categories", "organization": "orders"}[tab]
		}
		if tab == "roles" && subtab != "classes" {
			subtab = "categories"
		}
		component = OwnerPageWithBrand(session, tab, subtab, app.siteName(r.Context()), app.MoodleURL)
	} else {
		if tab == "" {
			tab = "overview"
		}
		if tab != "overview" && tab != "purchases" && tab != "catalog" && tab != "moodle" {
			tab = "overview"
		}
		if session.Role == "teacher" && tab != "moodle" {
			tab = "overview"
		}
		app.loadScheduleLinks(r.Context(), &session)
		if tab == "moodle" {
			app.loadMoodleCredentials(r.Context(), &session)
		}
		component = ParticipantPageWithBrand(session, tab, app.MoodleURL, app.siteName(r.Context()))
	}
	if err := component.Render(r.Context(), w); err != nil {
		slog.Error("render dashboard", "error", err)
	}
}

func (app *App) logout(w http.ResponseWriter, r *http.Request, session Session) {
	_, _ = app.DB.Exec(r.Context(), `DELETE FROM management_sessions WHERE token_hash = $1`, session.TokenHash)
	http.SetCookie(w, &http.Cookie{Name: "management_session", Value: "", Path: "/", MaxAge: -1, Secure: app.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/office/login", http.StatusSeeOther)
}

func (app *App) me(w http.ResponseWriter, _ *http.Request, session Session) {
	writeJSON(w, http.StatusOK, map[string]string{"id": session.UserID, "email": session.Email, "name": session.Name, "surname": session.Surname, "role": session.Role, "business_type": session.Business, "moodle_username": session.MoodleUsername})
}

func (app *App) groups(w http.ResponseWriter, r *http.Request, session Session) {
	query := `SELECT g.id::text, COALESCE(g.flow_id::text, ''), g.name, g.telemost_state, COALESCE(g.group_number, 0), COALESCE(f.number, 0) FROM management_groups g LEFT JOIN management_flows f ON f.id = g.flow_id ORDER BY f.number DESC NULLS LAST, g.group_number, g.name`
	args := []any{}
	if session.Role == "participant" {
		query = `SELECT g.id::text, COALESCE(g.flow_id::text, ''), g.name, g.telemost_state, COALESCE(g.group_number, 0), COALESCE(f.number, 0)
			FROM management_groups g
			LEFT JOIN management_flows f ON f.id = g.flow_id
			JOIN management_group_members gm ON gm.group_id = g.id
			WHERE gm.user_id = $1
			ORDER BY f.number DESC NULLS LAST, g.group_number, g.name`
		args = append(args, session.UserID)
	} else if session.Role == "teacher" {
		query = `SELECT g.id::text, COALESCE(g.flow_id::text, ''), g.name, g.telemost_state, COALESCE(g.group_number, 0), COALESCE(f.number, 0)
			FROM management_group_teachers gt
			JOIN management_groups g ON g.id = gt.group_id
			LEFT JOIN management_flows f ON f.id = g.flow_id
			WHERE gt.teacher_id = $1
			ORDER BY f.number DESC NULLS LAST, g.group_number, g.name`
		args = append(args, session.TeacherID)
	}
	rows, err := app.DB.Query(r.Context(), query, args...)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	type group struct {
		ID         string `json:"id"`
		FlowID     string `json:"flow_id"`
		Name       string `json:"name"`
		ChatURL    string `json:"chat_url"`
		ChatState  string `json:"chat_state"`
		Number     int    `json:"number"`
		FlowNumber int    `json:"flow_number"`
	}
	result := []group{}
	for rows.Next() {
		var item group
		if err := rows.Scan(&item.ID, &item.FlowID, &item.Name, &item.ChatState, &item.Number, &item.FlowNumber); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
			return
		}
		item.ChatURL = chatLink(item.ID, item.ChatState)
		result = append(result, item)
	}
	writeJSON(w, http.StatusOK, result)
}

func (app *App) purchases(w http.ResponseWriter, r *http.Request, session Session) {
	query := `SELECT id::text, service_title, service_price, status, refund_status, created_at FROM management_orders`
	args := []any{}
	if session.Role == "participant" {
		query += ` WHERE user_id = $1`
		args = append(args, session.UserID)
	}
	query += ` ORDER BY created_at DESC LIMIT 100`
	rows, err := app.DB.Query(r.Context(), query, args...)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	defer rows.Close()
	type purchase struct {
		ID           string    `json:"id"`
		ServiceTitle string    `json:"service_title"`
		ServicePrice int       `json:"service_price,omitempty"`
		Status       string    `json:"status"`
		RefundStatus string    `json:"refund_status"`
		CreatedAt    time.Time `json:"created_at"`
	}
	result := []purchase{}
	for rows.Next() {
		var item purchase
		if err := rows.Scan(&item.ID, &item.ServiceTitle, &item.ServicePrice, &item.Status, &item.RefundStatus, &item.CreatedAt); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
			return
		}
		if session.Role == "participant" {
			item.ServicePrice = 0
		}
		result = append(result, item)
	}
	writeJSON(w, http.StatusOK, result)
}

func normalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	address, err := mail.ParseAddress(value)
	if err != nil || address.Address != value || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("invalid email")
	}
	return value, nil
}

func hasRole(actual string, allowed ...string) bool {
	for _, role := range allowed {
		if actual == role {
			return true
		}
	}
	return false
}

func randomSecret() string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func hashSecret(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
