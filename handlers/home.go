package handlers

import (
	"forum/database"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// HomeHandler обрабатывает запросы на главную страницу
func HomeHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		ErrorHandler(w, "Page not found", 404)
		return
	}
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", 405)
		return
	}
	// Получаем сессию пользователя
	sessionID, err := GetSessionID(w, r)
	if err != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}

	// Проверяем, авторизован ли пользователь
	sessionUser, loggedIn := lookupSessionRequest(r, sessionID.Value)
	username := sessionUser.Initial
	UserID := 0
	var role string
	if loggedIn {
		UserID = sessionUser.ID

		// Получаем роль пользователя
		db, release, err := requestDB(r)
		if err != nil {
			ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
			return
		}
		defer release()

		role, err = GetUserRole(db, UserID)
		if err != nil {
			ErrorHandler(w, "Error fetching user role", http.StatusInternalServerError)
			return
		}
	}
	Moders := false
	if role == "moderator" || role == "admin" {
		Moders = true
	}

	admin := false
	if role == "admin" {
		admin = true
	}

	var categoryID *int
	categoryParam := r.URL.Query().Get("category_id")
	if r.URL.Query().Get("category_id") != "" {
		id, err := strconv.Atoi(categoryParam)
		if err != nil {
			ErrorHandler(w, "Invalid category ID", http.StatusBadRequest)
			return
		}
		categoryID = &id // Передаём указатель, если категория выбрана
	}

	// Получаем посты из базы данных
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()

	page := pageNumber(r)
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(search)) > 100 {
		search = string([]rune(search)[:100])
	}
	sort := database.NormalizeSort(r.URL.Query().Get("sort"))
	feed := database.FeedQuery{CategoryID: categoryID, Search: search, Sort: sort, Limit: 20, Offset: (page - 1) * 20}
	posts, err := database.GetFeed(db, feed)
	if err != nil {
		ErrorHandler(w, "Error fetching posts", http.StatusInternalServerError)
		return
	}
	status, err := database.GetPromotionStatus(db, UserID)
	if err != nil {
		ErrorHandler(w, "Error fetching promotion status", http.StatusInternalServerError)
		return
	}
	stat := true
	if status == "pending" {
		stat = false
	}
	// Получаем категории из базы данных
	categories, err := database.GetCategories(db)
	if err != nil {
		ErrorHandler(w, "Error fetching categories", http.StatusInternalServerError)
		return
	}

	// Загружаем шаблон и передаем данные
	tmpl, err := parsePage("home.html")
	if err != nil {
		ErrorHandler(w, err.Error(), http.StatusInternalServerError)
		return
	}

	selectedCategory := 0
	if categoryID != nil {
		selectedCategory = *categoryID
	}
	data := map[string]interface{}{
		"SelectedCategory": selectedCategory,
		"LoggedIn":         loggedIn,
		"ID":               UserID,
		"Username":         username,
		"Avatar":           sessionUser.AvatarPath,
		"Posts":            posts,
		"Categories":       categories,
		"Moder":            Moders,
		"Admin":            admin,
		"Stat":             stat,
	}

	total, err := database.CountFeed(db, feed)
	if err != nil {
		ErrorHandler(w, "Unable to count posts", 500)
		return
	}
	data["TotalPosts"] = total
	data["Search"] = search
	data["Sort"] = sort
	// Links keep the current search, sort and category.
	link := func(category int, sortKey string) string {
		q := url.Values{}
		if category > 0 {
			q.Set("category_id", strconv.Itoa(category))
		}
		if sortKey != database.SortNew {
			q.Set("sort", sortKey)
		}
		if search != "" {
			q.Set("q", search)
		}
		if len(q) == 0 {
			return "/"
		}
		return "/?" + q.Encode()
	}
	type navLink struct {
		ID         int
		Label, URL string
		Active     bool
	}
	var categoryLinks []navLink
	for _, c := range categories {
		categoryLinks = append(categoryLinks, navLink{ID: c.ID, Label: c.Name, URL: link(c.ID, sort), Active: selectedCategory == c.ID})
	}
	data["CategoryLinks"] = categoryLinks
	data["AllURL"] = link(0, sort)
	data["SortLinks"] = []navLink{
		{Label: "Newest", URL: link(selectedCategory, database.SortNew), Active: sort == database.SortNew},
		{Label: "Top", URL: link(selectedCategory, database.SortTop), Active: sort == database.SortTop},
		{Label: "Most discussed", URL: link(selectedCategory, database.SortDiscussed), Active: sort == database.SortDiscussed},
	}
	data["ClearSearchURL"] = func() string {
		q := url.Values{}
		if selectedCategory > 0 {
			q.Set("category_id", strconv.Itoa(selectedCategory))
		}
		if sort != database.SortNew {
			q.Set("sort", sort)
		}
		if len(q) == 0 {
			return "/"
		}
		return "/?" + q.Encode()
	}()
	setPagination(data, r, page, total)
	err = executeTemplate(w, tmpl, data)
	if err != nil {
		ErrorHandler(w, "Template rendering error", http.StatusInternalServerError)
	}
}
