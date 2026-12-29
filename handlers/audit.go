package handlers

import (
	"forum/database"
	"net/http"
)

// auditLabels names each journal action for people, in the order the filter
// lists them.
var auditLabels = []struct{ Action, Label string }{
	{database.AuditPostApproved, "Post approved"},
	{database.AuditPostRejected, "Post rejected"},
	{database.AuditPostDeleted, "Post deleted"},
	{database.AuditCommentDeleted, "Comment deleted"},
	{database.AuditPostPinned, "Post pinned"},
	{database.AuditPostUnpinned, "Post unpinned"},
	{database.AuditPostLocked, "Discussion closed"},
	{database.AuditPostUnlocked, "Discussion reopened"},
	{database.AuditReportResolved, "Report closed, post kept"},
	{database.AuditUserSuspended, "User suspended"},
	{database.AuditUserUnsuspended, "Suspension lifted"},
	{database.AuditUserPromoted, "Made moderator"},
	{database.AuditUserDemoted, "Moderator removed"},
	{database.AuditRequestApproved, "Moderator request approved"},
	{database.AuditRequestDenied, "Moderator request denied"},
	{database.AuditCategoryCreated, "Category created"},
	{database.AuditCategoryRenamed, "Category renamed"},
	{database.AuditCategoryDeleted, "Category deleted"},
	{database.AuditSettingChanged, "Setting changed"},
	{database.AuditAccountDeleted, "Account deleted"},
}

func auditLabel(action string) string {
	for _, l := range auditLabels {
		if l.Action == action {
			return l.Label
		}
	}
	return action
}

// AuditHandler shows the moderation journal to the administrator.
func AuditHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	action := r.URL.Query().Get("action")
	if auditLabel(action) == action {
		action = ""
	}
	page := pageNumber(r)
	entries, total, err := database.AuditEntries(h.DB, action, 20, (page-1)*20)
	if err != nil {
		ErrorHandler(w, "Unable to load the journal", http.StatusInternalServerError)
		return
	}
	data, err := pageData(h.DB, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Entries"], data["Actions"], data["Filter"] = entries, auditLabels, action
	setPagination(data, r, page, total)
	renderPage(w, "audit.html", data)
}
