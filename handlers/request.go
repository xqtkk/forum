package handlers

import (
	"forum/database"
	"net/http"
	"strconv"
	"strings"
)

// ShowPromotionFormHandler shows the "become a moderator" request form.
func ShowPromotionFormHandler(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	renderPage(w, "formoder.html", data)
}

// SubmitPromotionRequestHandler files a request for the moderator role.
func SubmitPromotionRequestHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	if refuseBanned(w, v) {
		return
	}
	if v.IsStaff() {
		ErrorHandler(w, "You already have a staff role", http.StatusConflict)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" || len([]rune(reason)) > 2000 {
		ErrorHandler(w, "Tell the administrator why you want to moderate (up to 2,000 characters)", http.StatusBadRequest)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()
	status, err := database.GetPromotionStatus(db, v.ID)
	if err != nil {
		ErrorHandler(w, "Unable to check your request", http.StatusInternalServerError)
		return
	}
	if status == "pending" {
		ErrorHandler(w, "Your request is already waiting for the administrator", http.StatusConflict)
		return
	}
	if _, err = db.Exec(`INSERT INTO promotion_requests (user_id, reason, status) VALUES (?, ?, 'pending')`, v.ID, reason); err != nil {
		ErrorHandler(w, "Unable to save your request", http.StatusInternalServerError)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	renderPage(w, "formoders.html", data)
}

// adminOnly opens the database for an administrator's request. Guests go to
// the login page; other users get 403. The caller must call release.
func adminOnly(w http.ResponseWriter, r *http.Request) (viewer, *dbHandle, bool) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return v, nil, false
	}
	if !v.IsAdmin() {
		ErrorHandler(w, "Only the administrator can open this page", http.StatusForbidden)
		return v, nil, false
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return v, nil, false
	}
	return v, &dbHandle{DB: db, release: release}, true
}

// AdminPromotionRequestsHandler lists pending moderator requests.
func AdminPromotionRequestsHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	requests, err := database.GetPendingPromotionRequests(h.DB)
	if err != nil {
		ErrorHandler(w, "Error fetching requests", http.StatusInternalServerError)
		return
	}
	data, err := pageData(h.DB, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Requests"] = requests
	renderPage(w, "admin_promotion_requests.html", data)
}

func answerPromotionRequest(w http.ResponseWriter, r *http.Request, approve bool) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	requestID, err := strconv.Atoi(r.FormValue("request_id"))
	if err != nil {
		ErrorHandler(w, "Invalid request ID", http.StatusBadRequest)
		return
	}
	var requesterID int
	_ = h.DB.QueryRow("SELECT user_id FROM promotion_requests WHERE id=?", requestID).Scan(&requesterID)
	if approve {
		err = database.ApprovePromotionRequest(h.DB, requestID)
	} else {
		err = database.DenyPromotionRequest(h.DB, requestID)
	}
	if err != nil {
		ErrorHandler(w, "This request was already answered or does not exist", http.StatusConflict)
		return
	}
	if approve {
		database.Audit(h.DB, v.ID, database.AuditRequestApproved, "user", requesterID, database.Username(h.DB, requesterID))
	} else {
		database.Audit(h.DB, v.ID, database.AuditRequestDenied, "user", requesterID, database.Username(h.DB, requesterID))
	}
	http.Redirect(w, r, "/requests", http.StatusFound)
}

// ApproveRequestHandler makes the requesting user a moderator.
func ApproveRequestHandler(w http.ResponseWriter, r *http.Request) {
	answerPromotionRequest(w, r, true)
}

// DenyRequestHandler declines a moderator request.
func DenyRequestHandler(w http.ResponseWriter, r *http.Request) { answerPromotionRequest(w, r, false) }
