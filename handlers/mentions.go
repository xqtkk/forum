package handlers

import (
	"database/sql"
	"forum/database"
	"html/template"
)

// linkMentions fills ContentHTML for comments and their replies: the text is
// escaped and every @username of an existing user becomes a profile link.
func linkMentions(db *sql.DB, comments []database.Comment) error {
	var names []string
	var walk func([]database.Comment)
	walk = func(list []database.Comment) {
		for _, c := range list {
			for _, m := range database.FindMentions(c.Content) {
				names = append(names, m.Name)
			}
			walk(c.Replies)
		}
	}
	walk(comments)
	ids, err := database.ResolveUsernames(db, names)
	if err != nil {
		return err
	}
	var fill func([]database.Comment)
	fill = func(list []database.Comment) {
		for i := range list {
			list[i].ContentHTML = renderMentions(list[i].Content, ids)
			fill(list[i].Replies)
		}
	}
	fill(comments)
	return nil
}

// mentionHTML escapes text and links the @mentions of existing users.
func mentionHTML(db *sql.DB, text string) (template.HTML, error) {
	var names []string
	for _, m := range database.FindMentions(text) {
		names = append(names, m.Name)
	}
	ids, err := database.ResolveUsernames(db, names)
	if err != nil {
		return "", err
	}
	return renderMentions(text, ids), nil
}
