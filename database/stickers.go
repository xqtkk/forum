package database

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// A sticker is a picture sent as a comment, like in Telegram or WhatsApp.
// Its key is stored on the comment: "b:<name>" for one of the forum's own
// stickers (files in static/stickers), "u:<id>" for one an administrator
// uploaded into a pack.
type Sticker struct {
	Key   string
	URL   string
	Label string
}

// StickerPack is a named set shown as one tab of the sticker picker.
type StickerPack struct {
	ID       int // 0 for the built-in pack
	Name     string
	Stickers []Sticker
}

// builtinStickers are drawn for this forum (static/stickers/<name>.svg).
var builtinStickers = []struct{ name, label string }{
	{"hello", "Hello"}, {"thumbs-up", "Thumbs up"}, {"heart", "Love it"}, {"laugh", "Laughing"},
	{"love-eyes", "In love"}, {"wow", "Wow"}, {"sad", "Sad"}, {"angry", "Angry"},
	{"thinking", "Hmm…"}, {"party", "Party"}, {"fire", "On fire"}, {"ok", "OK"},
	{"coffee", "Coffee time"}, {"sleepy", "Sleepy"}, {"cool", "Cool"}, {"thanks", "Thank you"},
}

// BuiltinStickerLabels lists the built-in labels (for translations).
func BuiltinStickerLabels() []string {
	labels := make([]string, len(builtinStickers))
	for i, s := range builtinStickers {
		labels[i] = s.label
	}
	return labels
}

// MaxStickersPerPack keeps the picker usable.
const MaxStickersPerPack = 60

// StickerText stands in for a comment that is only a sticker wherever text
// is shown (notifications, activity, search).
const StickerText = "[sticker]"

// StickerPacks returns the built-in pack followed by the uploaded ones.
func StickerPacks(db *sql.DB) ([]StickerPack, error) {
	builtin := StickerPack{Name: "Forum"}
	for _, s := range builtinStickers {
		builtin.Stickers = append(builtin.Stickers, Sticker{Key: "b:" + s.name, URL: "/static/stickers/" + s.name + ".svg", Label: s.label})
	}
	packs := []StickerPack{builtin}
	rows, err := db.Query(`SELECT p.id,p.name,COALESCE(s.id,0),COALESCE(s.path,''),COALESCE(s.label,'')
		FROM sticker_packs p LEFT JOIN stickers s ON s.pack_id=p.id ORDER BY p.id,s.position,s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var packID, stickerID int
		var name, path, label string
		if err = rows.Scan(&packID, &name, &stickerID, &path, &label); err != nil {
			return nil, err
		}
		if last := len(packs) - 1; packs[last].ID != packID {
			packs = append(packs, StickerPack{ID: packID, Name: name})
		}
		if stickerID != 0 {
			last := &packs[len(packs)-1]
			last.Stickers = append(last.Stickers, Sticker{Key: "u:" + strconv.Itoa(stickerID), URL: "/" + path, Label: label})
		}
	}
	return packs, rows.Err()
}

// StickerIndex maps every sticker key to its sticker.
func StickerIndex(db *sql.DB) (map[string]Sticker, error) {
	packs, err := StickerPacks(db)
	if err != nil {
		return nil, err
	}
	index := map[string]Sticker{}
	for _, p := range packs {
		for _, s := range p.Stickers {
			index[s.Key] = s
		}
	}
	return index, nil
}

// ValidSticker reports whether key names an existing sticker ("" is valid:
// no sticker).
func ValidSticker(db *sql.DB, key string) bool {
	if key == "" {
		return true
	}
	if name, ok := strings.CutPrefix(key, "b:"); ok {
		for _, s := range builtinStickers {
			if s.name == name {
				return true
			}
		}
		return false
	}
	if id, ok := strings.CutPrefix(key, "u:"); ok {
		var n int
		return db.QueryRow("SELECT COUNT(*) FROM stickers WHERE id=?", id).Scan(&n) == nil && n == 1
	}
	return false
}

// CreateStickerPack adds an empty pack and returns its ID.
func CreateStickerPack(db *sql.DB, name string) (int, error) {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n < 1 || n > 40 {
		return 0, fmt.Errorf("a pack name must have 1–40 characters")
	}
	res, err := db.Exec("INSERT INTO sticker_packs(name) VALUES(?)", name)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	return int(id), err
}

// AddSticker puts an uploaded picture at the end of a pack.
func AddSticker(db *sql.DB, packID int, path, label string) error {
	label = strings.TrimSpace(label)
	if len([]rune(label)) > 40 {
		label = string([]rune(label)[:40])
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM stickers WHERE pack_id=?", packID).Scan(&count); err != nil {
		return err
	}
	if count >= MaxStickersPerPack {
		return fmt.Errorf("a pack can hold at most %d stickers", MaxStickersPerPack)
	}
	_, err := db.Exec("INSERT INTO stickers(pack_id,path,label,position) SELECT ?,?,?,COALESCE(MAX(position)+1,0) FROM stickers WHERE pack_id=?1", packID, path, label)
	return err
}

// DeleteSticker removes an uploaded sticker and returns its file path.
// Comments that used it show that the sticker was removed.
func DeleteSticker(db *sql.DB, id int) (string, error) {
	var path string
	err := db.QueryRow("DELETE FROM stickers WHERE id=? RETURNING path", id).Scan(&path)
	return path, err
}

// DeleteStickerPack removes a pack with its stickers and returns their files.
func DeleteStickerPack(db *sql.DB, id int) ([]string, error) {
	rows, err := db.Query("DELETE FROM stickers WHERE pack_id=? RETURNING path", id)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var p string
		if err = rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		paths = append(paths, p)
	}
	rows.Close()
	if _, err = db.Exec("DELETE FROM sticker_packs WHERE id=?", id); err != nil {
		return nil, err
	}
	return paths, nil
}
