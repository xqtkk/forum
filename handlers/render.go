package handlers

import (
	"bytes"
	"errors"
	"forum/templates"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strings"
)

func parsePage(name string) (*template.Template, error) {
	return template.New(name).Funcs(templateFuncs).Funcs(pageFuncs(langEN)).ParseFS(templateFS(), name, "layout.html")
}

var templateFuncs = template.FuncMap{
	"when":       timeTag,
	"auditLabel": auditLabel,
	"list":       func(items ...string) []string { return items },
	"highlight":  highlightText,
	"plain":      plainText,
	"until":      formatUTC,
	"initial": func(name string) string {
		for _, r := range name {
			return strings.ToUpper(string(r))
		}
		return "?"
	},
	// dict builds a map from key/value pairs, for passing several values to a sub-template.
	"dict": func(pairs ...interface{}) (map[string]interface{}, error) {
		if len(pairs)%2 != 0 {
			return nil, errors.New("dict needs key/value pairs")
		}
		m := make(map[string]interface{}, len(pairs)/2)
		for i := 0; i < len(pairs); i += 2 {
			key, ok := pairs[i].(string)
			if !ok {
				return nil, errors.New("dict keys must be strings")
			}
			m[key] = pairs[i+1]
		}
		return m, nil
	},
}

func templatesEmbedded() fs.FS { return templates.Files }

func executeTemplate(w http.ResponseWriter, tmpl *template.Template, data interface{}) error {
	tmpl = localized(w, tmpl)
	var body bytes.Buffer
	if err := tmpl.Execute(&body, data); err != nil {
		log.Printf("template=%s error=%v", tmpl.Name(), err)
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err := w.Write(body.Bytes())
	return err
}

func renderTemplateBytes(tmpl *template.Template, data interface{}) ([]byte, error) {
	var b bytes.Buffer
	err := tmpl.Execute(&b, data)
	return b.Bytes(), err
}
