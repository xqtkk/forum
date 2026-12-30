package handlers

import (
	"errors"
	"forum/database"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxStickerSize = 1 << 20
	maxStickerSide = 1024
)

// StickersHandler lets the administrator upload sticker packs. The
// built-in pack is always there and cannot be changed.
func StickersHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	if r.Method == http.MethodPost {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			ErrorHandler(w, "Invalid form. Upload at most 10 MB at a time.", http.StatusBadRequest)
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		packID, _ := strconv.Atoi(r.FormValue("pack"))
		var err error
		note := ""
		switch r.FormValue("action") {
		case "create-pack":
			packID, err = database.CreateStickerPack(h.DB, r.FormValue("name"))
			note = "Sticker pack created: " + r.FormValue("name")
		case "add":
			var added int
			added, err = addStickers(r, h, packID)
			note = "Stickers added: " + strconv.Itoa(added)
		case "delete-sticker":
			id, _ := strconv.Atoi(r.FormValue("id"))
			var path string
			if path, err = database.DeleteSticker(h.DB, id); err == nil {
				removeUpload(path)
			}
			note = "Sticker deleted"
		case "delete-pack":
			var paths []string
			if paths, err = database.DeleteStickerPack(h.DB, packID); err == nil {
				for _, p := range paths {
					removeUpload(p)
				}
			}
			note = "Sticker pack deleted"
		default:
			ErrorHandler(w, "Unknown action", http.StatusBadRequest)
			return
		}
		if err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		database.Audit(h.DB, v.ID, database.AuditSettingChanged, "setting", 0, note)
		target := "/stickers"
		if packID > 0 && r.FormValue("action") != "delete-pack" {
			target += "#pack-" + strconv.Itoa(packID)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	packs, err := database.StickerPacks(h.DB)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data, err := pageData(h.DB, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Builtin"], data["Packs"], data["MaxPerPack"] = packs[0], packs[1:], database.MaxStickersPerPack
	renderPage(w, "stickers.html", data)
}

// addStickers saves the uploaded files into a pack. Each file's name
// (without its extension) becomes the sticker's label.
func addStickers(r *http.Request, h *dbHandle, packID int) (int, error) {
	var n int
	if err := h.QueryRow("SELECT COUNT(*) FROM sticker_packs WHERE id=?", packID).Scan(&n); err != nil || n == 0 {
		return 0, errors.New("Choose a sticker pack")
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File["sticker"]) == 0 {
		return 0, errors.New("Choose one or more pictures")
	}
	added := 0
	for _, header := range r.MultipartForm.File["sticker"] {
		path, err := saveImageHeader(header, maxStickerSize, "Each sticker must be at most 1 MB")
		if err != nil {
			return added, err
		}
		if err = checkStickerSize(path); err != nil {
			removeUpload(path)
			return added, err
		}
		label := strings.TrimSuffix(filepath.Base(header.Filename), filepath.Ext(header.Filename))
		label = strings.NewReplacer("_", " ", "-", " ").Replace(label)
		if err = database.AddSticker(h.DB, packID, path, label); err != nil {
			removeUpload(path)
			return added, err
		}
		added++
	}
	return added, nil
}

// checkStickerSize refuses pictures larger than a sticker needs.
func checkStickerSize(path string) error {
	f, err := os.Open(filepath.FromSlash(path))
	if err != nil {
		return err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return errImageFormat
	}
	if cfg.Width > maxStickerSide || cfg.Height > maxStickerSide {
		return errors.New("A sticker can be at most 1024×1024 pixels; 512×512 is plenty")
	}
	return nil
}

// removeUpload deletes a file that lives under uploads/.
func removeUpload(path string) {
	if strings.HasPrefix(path, "uploads/") && !strings.Contains(path, "..") {
		_ = os.Remove(filepath.FromSlash(path))
	}
}
