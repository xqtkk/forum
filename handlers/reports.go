package handlers

import (
	"database/sql"
	"forum/database" // Импортируй правильный путь к database
	"net/http"
	"strconv"
)

// Структура для хранения данных репорта
type Report struct {
	ID        int
	PostID    int
	PostTitle string
	Reporter  string
	Reason    string
}

// ReportsHandler - обработчик для отображения открытых репортов
func ReportsHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	db := h.DB

	// Обработка POST-запросов (действия с репортами)
	if r.Method == http.MethodPost {
		action := r.URL.Query().Get("action")
		reportID := r.URL.Query().Get("id") // Получаем ID репорта

		if reportID == "" {
			ErrorHandler(w, "Missing report ID", http.StatusBadRequest)
			return
		}

		reportIDInt, err := strconv.Atoi(reportID)
		if err != nil {
			ErrorHandler(w, "Invalid report ID", http.StatusBadRequest)
			return
		}
		if action == "keep-comment" || action == "delete-comment" {
			var commentID int
			var author, content string
			if err := db.QueryRow(`SELECT r.comment_id,COALESCE(u.username,''),c.content FROM reports r JOIN comments c ON c.id=r.comment_id
				LEFT JOIN users u ON u.id=c.user_id WHERE r.id=? AND r.status='open'`, reportIDInt).Scan(&commentID, &author, &content); err != nil {
				ErrorHandler(w, "Report not found", http.StatusNotFound)
				return
			}
			deleteIt := action == "delete-comment"
			if err := database.ResolveCommentReports(db, commentID, deleteIt); err != nil {
				ErrorHandler(w, "Unable to resolve the report", http.StatusInternalServerError)
				return
			}
			if runes := []rune(content); len(runes) > 80 {
				content = string(runes[:80]) + "…"
			}
			if deleteIt {
				database.Audit(db, v.ID, database.AuditCommentDeleted, "comment", commentID, "After report: "+author+": "+content)
			} else {
				database.Audit(db, v.ID, database.AuditReportResolved, "comment", commentID, "Kept comment: "+author+": "+content)
			}
			http.Redirect(w, r, "/reports", http.StatusFound)
			return
		}

		var postID int
		if err := db.QueryRow("SELECT post_id FROM reports WHERE id = ? AND status='open' AND comment_id IS NULL", reportIDInt).Scan(&postID); err != nil {
			ErrorHandler(w, "Report not found", http.StatusNotFound)
			return
		}
		title := database.PostTitle(db, postID)
		switch action {
		case "dismiss", "ignore":
			// The post stays; the reporting moderators are told.
			if err := database.DismissReports(db, postID); err != nil {
				ErrorHandler(w, "Error updating report status", http.StatusInternalServerError)
				return
			}
			database.Audit(db, v.ID, database.AuditReportResolved, "post", postID, "Kept: "+title)
		case "delete":
			// Deleting the post resolves the reports and notifies the moderators.
			if err := database.DeletePost(db, postID); err != nil {
				ErrorHandler(w, "Error deleting post", http.StatusInternalServerError)
				return
			}
			database.Audit(db, v.ID, database.AuditPostDeleted, "post", postID, "After report: "+title)
		default:
			ErrorHandler(w, "Invalid action", http.StatusBadRequest)
			return
		}

		// После обработки запроса перенаправляем обратно на страницу репортов
		http.Redirect(w, r, "/reports", http.StatusFound)
		return
	}

	// Получаем список репортов
	rows, err := db.Query(`
		SELECT reports.id, reports.post_id, COALESCE(posts.title, 'Deleted Post'), users.username, reports.reason
		FROM reports
		LEFT JOIN posts ON reports.post_id = posts.id
		LEFT JOIN users ON reports.reported_by = users.id
		WHERE reports.status = 'open' AND reports.comment_id IS NULL
		ORDER BY reports.id
	`)
	if err != nil {
		ErrorHandler(w, "Database query error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	// Создаём массив для хранения репортов
	var reports []Report
	for rows.Next() {
		var report Report
		var postTitle sql.NullString

		if err := rows.Scan(&report.ID, &report.PostID, &postTitle, &report.Reporter, &report.Reason); err != nil {
			ErrorHandler(w, "Error scanning reports", http.StatusInternalServerError)
			return
		}

		if postTitle.Valid {
			report.PostTitle = postTitle.String
		} else {
			report.PostTitle = "Deleted Post"
		}

		reports = append(reports, report)
	}

	if err = rows.Err(); err != nil {
		ErrorHandler(w, "Database iteration error", http.StatusInternalServerError)
		return
	}

	// Загружаем HTML-шаблон
	tmpl, err := parsePage("reports.html")
	if err != nil {
		ErrorHandler(w, "Template parsing error", http.StatusInternalServerError)
		return
	}

	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Reports"] = reports
	if data["CommentReports"], err = database.OpenCommentReports(db); err != nil {
		ErrorHandler(w, "Unable to load comment reports", http.StatusInternalServerError)
		return
	}

	// Отправляем данные в шаблон
	err = executeTemplate(w, tmpl, data)
	if err != nil {
		ErrorHandler(w, "Template rendering error", http.StatusInternalServerError)
	}
}
