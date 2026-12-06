module psy/services/management

go 1.25.11

replace psy/pkg/api => ../../pkg/api

require (
	github.com/emersion/go-ical v0.0.0-20261112170022-46c5b53a1723
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.10.0
	golang.org/x/crypto v0.49.0
	golang.org/x/image v0.38.0
	psy/pkg/api v0.0.0
)

require github.com/teambition/rrule-go v1.8.2 // indirect

require (
	github.com/a-h/templ v0.3.1020
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	golang.org/x/sync v0.20.0 // indirect
	golang.org/x/text v0.35.0 // indirect
)
