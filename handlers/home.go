package handlers

import (
	"database/sql"
	"forum/database"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// visibleCategories is how many categories the feed lists before "More".
const visibleCategories = 8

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
	v := currentViewer(r)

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
	// A search lists the best matches first unless another order is picked.
	defaultSort := database.SortNew
	if search != "" {
		defaultSort = database.SortRelevant
	}
	sort := defaultSort
	if r.URL.Query().Get("sort") != "" {
		sort = database.NormalizeSort(r.URL.Query().Get("sort"))
	}
	if sort == database.SortRelevant && search == "" {
		sort = database.SortNew
	}
	feed := database.FeedQuery{CategoryID: categoryID, Search: search, Sort: sort, ViewerID: v.ID, NewSince: feedNewSince(w, r, db, v.ID), Limit: 20, Offset: (page - 1) * 20}
	posts, err := database.GetFeed(db, feed)
	if err != nil {
		ErrorHandler(w, "Error fetching posts", http.StatusInternalServerError)
		return
	}
	// Получаем категории из базы данных
	categories, err := database.GetCategories(db)
	if err != nil {
		ErrorHandler(w, "Error fetching categories", http.StatusInternalServerError)
		return
	}

	selectedCategory := 0
	if categoryID != nil {
		selectedCategory = *categoryID
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["SelectedCategory"] = selectedCategory
	if v.LoggedIn && selectedCategory > 0 {
		data["FollowingCategory"] = database.Following(db, v.ID, "category", selectedCategory)
	}
	data["RequestURI"] = r.URL.RequestURI()
	data["Posts"] = posts
	data["Categories"] = categories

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
		if sortKey != defaultSort {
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
		Count      int
	}
	counts, err := database.CategoryCounts(db, v.ID)
	if err != nil {
		ErrorHandler(w, "Error fetching categories", http.StatusInternalServerError)
		return
	}
	var categoryLinks []navLink
	for _, c := range categories {
		categoryLinks = append(categoryLinks, navLink{ID: c.ID, Label: c.Name, URL: link(c.ID, sort), Active: selectedCategory == c.ID, Count: counts[c.ID]})
	}
	// The busiest categories stay in sight, the rest fold under "More". One
	// or two extra links are not worth folding.
	slices.SortStableFunc(categoryLinks, func(a, b navLink) int { return b.Count - a.Count })
	if len(categoryLinks) > visibleCategories+2 {
		more := categoryLinks[visibleCategories:]
		categoryLinks = categoryLinks[:visibleCategories]
		data["MoreCategories"] = more
		data["MoreCategoriesOpen"] = slices.ContainsFunc(more, func(l navLink) bool { return l.Active })
	}
	data["CategoryLinks"] = categoryLinks
	data["AllURL"] = link(0, sort)
	sortLinks := []navLink{}
	if search != "" {
		sortLinks = append(sortLinks, navLink{Label: "Best match", URL: link(selectedCategory, database.SortRelevant), Active: sort == database.SortRelevant})
	}
	data["SortLinks"] = append(sortLinks, []navLink{
		{Label: "Newest", URL: link(selectedCategory, database.SortNew), Active: sort == database.SortNew},
		{Label: "Top", URL: link(selectedCategory, database.SortTop), Active: sort == database.SortTop},
		{Label: "Most discussed", URL: link(selectedCategory, database.SortDiscussed), Active: sort == database.SortDiscussed},
	}...)
	data["SearchTabs"] = searchTabs(search, "posts")
	if search == "" && page == 1 {
		if data["Trending"], err = database.Trending(db, v.ID, 5); err != nil {
			ErrorHandler(w, "Error fetching posts", http.StatusInternalServerError)
			return
		}
	}
	data["ClearSearchURL"] = func() string {
		q := url.Values{}
		if selectedCategory > 0 {
			q.Set("category_id", strconv.Itoa(selectedCategory))
		}
		if sort != database.SortNew && sort != database.SortRelevant {
			q.Set("sort", sort)
		}
		if len(q) == 0 {
			return "/"
		}
		return "/?" + q.Encode()
	}()
	setPagination(data, r, page, total)
	renderPage(w, "home.html", data)
}

// feedNewSince is the moment before which feed posts are not "new" for the
// viewer: their previous visit. It is kept in a short cookie so the marks
// survive reloads and paging for half an hour, then the next visit counts.
func feedNewSince(w http.ResponseWriter, r *http.Request, db *sql.DB, userID int) string {
	if userID == 0 {
		return ""
	}
	if c, err := r.Cookie("feed_since"); err == nil {
		if since, err := url.QueryUnescape(c.Value); err == nil && (since == "-" || len(since) == len("2006-01-02 15:04:05")) {
			if since == "-" {
				return ""
			}
			return since
		}
	}
	prev, err := database.FeedVisit(db, userID)
	if err != nil {
		return ""
	}
	value := prev
	if value == "" {
		value = "-"
	}
	http.SetCookie(w, &http.Cookie{Name: "feed_since", Value: url.QueryEscape(value), Path: "/", MaxAge: 1800, HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode})
	return prev
}
