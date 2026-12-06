package main

import (
	"net/http"
)

const paidGroupOrder = `o.status = 'SUCCESS'
	AND COALESCE(o.refund_status, '') NOT IN ('pending', 'succeeded')
	AND (NOT c.makes_student OR c.requires_group)`

const pendingDistribution = `
	FROM management_orders o
	JOIN management_users u ON u.id = o.user_id AND u.role = 'participant'
	JOIN management_services s ON s.id = o.service_id
	JOIN management_categories c ON c.id = s.category_id
	WHERE ` + paidGroupOrder + `
	  AND NOT EXISTS (
		SELECT 1 FROM management_group_members gm
		JOIN management_groups g ON g.id = gm.group_id
		WHERE gm.user_id = u.id AND (g.flow_id IS NOT NULL) = c.makes_student
	  )`

func studentQueue(queue string) (bool, bool) {
	switch queue {
	case "students":
		return true, true
	case "clients":
		return false, true
	default:
		return false, false
	}
}

func (app *App) distributionCounts(w http.ResponseWriter, r *http.Request, _ Session) {
	var students, clients int
	err := app.DB.QueryRow(r.Context(), `
		SELECT count(DISTINCT u.id) FILTER (WHERE c.makes_student),
		       count(DISTINCT u.id) FILTER (WHERE NOT c.makes_student)
	`+pendingDistribution).Scan(&students, &clients)
	if err != nil {
		http.Error(w, "Не удалось загрузить количество участников", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"students": students, "clients": clients})
}

func (app *App) ownerNewcomers(w http.ResponseWriter, r *http.Request, _ Session) {
	student, valid := studentQueue(r.PathValue("queue"))
	if !valid {
		http.NotFound(w, r)
		return
	}
	rows, err := app.DB.Query(r.Context(), `
		SELECT u.id::text, u.email, u.name, u.surname, string_agg(DISTINCT o.service_title, ', ' ORDER BY o.service_title)
	`+pendingDistribution+`
		AND c.makes_student = $1
		GROUP BY u.id
		ORDER BY u.surname, u.name, u.email
	`, student)
	if err != nil {
		http.Error(w, "Не удалось загрузить участников для распределения", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	result := []map[string]string{}
	for rows.Next() {
		var id, email, name, surname, services string
		if err := rows.Scan(&id, &email, &name, &surname, &services); err != nil {
			http.Error(w, "Не удалось загрузить участников для распределения", http.StatusServiceUnavailable)
			return
		}
		result = append(result, map[string]string{"id": id, "email": email, "name": name, "surname": surname, "service_title": services})
	}
	if rows.Err() != nil {
		http.Error(w, "Не удалось загрузить участников для распределения", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
