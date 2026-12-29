package handlers

import (
	"forum/database"
	"net/http"
	"strconv"
	"strings"
)

func CategoryHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	db := h.DB

	// Обработка POST-запросов (создание, редактирование, удаление)
	if r.Method == http.MethodPost {
		action := r.URL.Query().Get("action")
		if action == "create" || action == "edit" {
			name := strings.TrimSpace(r.FormValue("name"))
			if len([]rune(name)) < 1 || len([]rune(name)) > 60 {
				ErrorHandler(w, "Category names must contain 1–60 characters", 422)
				return
			}
		}
		switch action {
		case "create":
			categoryName := strings.TrimSpace(r.FormValue("name"))
			if err := database.CreateCategory(db, categoryName); err != nil {
				ErrorHandler(w, "Category already exists or could not be created", 409)
				return
			}
			database.Audit(db, v.ID, database.AuditCategoryCreated, "category", 0, categoryName)
		case "edit":
			categoryID, _ := strconv.Atoi(r.URL.Query().Get("id"))
			newName := strings.TrimSpace(r.FormValue("name"))
			var oldName string
			_ = db.QueryRow("SELECT name FROM categories WHERE id=?", categoryID).Scan(&oldName)
			_, err := db.Exec("UPDATE categories SET name = ? WHERE id = ?", newName, categoryID)
			if err != nil {
				ErrorHandler(w, "Category already exists or could not be renamed", http.StatusConflict)
				return
			}
			database.Audit(db, v.ID, database.AuditCategoryRenamed, "category", categoryID, oldName+" → "+newName)
		case "delete":
			categoryID, _ := strconv.Atoi(r.URL.Query().Get("id"))
			var oldName string
			_ = db.QueryRow("SELECT name FROM categories WHERE id=?", categoryID).Scan(&oldName)
			_, err := db.Exec("DELETE FROM categories WHERE id = ?", categoryID)
			if err != nil {
				ErrorHandler(w, "Error deleting category", http.StatusInternalServerError)
				return
			}
			database.Audit(db, v.ID, database.AuditCategoryDeleted, "category", categoryID, oldName)
		default:
			ErrorHandler(w, "Invalid action", http.StatusBadRequest)
			return
		}

		// После изменения перенаправляем обратно на страницу категорий
		http.Redirect(w, r, "/categories", http.StatusSeeOther)
		return
	}

	// Получаем список категорий
	rows, err := db.Query("SELECT id, name FROM categories")
	if err != nil {
		ErrorHandler(w, "Error fetching categories", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var categories []struct {
		ID   int
		Name string
	}

	for rows.Next() {
		var category struct {
			ID   int
			Name string
		}
		if err := rows.Scan(&category.ID, &category.Name); err != nil {
			ErrorHandler(w, "Error scanning categories", http.StatusInternalServerError)
			return
		}
		categories = append(categories, category)
	}

	// Загружаем HTML-шаблон
	tmpl, err := parsePage("categories.html")
	if err != nil {
		ErrorHandler(w, "Template parsing error", http.StatusInternalServerError)
		return
	}

	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Categories"] = categories

	// Отправляем данные в шаблон
	err = executeTemplate(w, tmpl, data)
	if err != nil {
		ErrorHandler(w, "Template rendering error", http.StatusInternalServerError)
	}
}
