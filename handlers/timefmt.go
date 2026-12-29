package handlers

import (
	"fmt"
	"html/template"
	"strings"
	"time"
)

// Timestamps are stored in UTC in a few textual shapes depending on how they
// were written (CURRENT_TIMESTAMP, Go strings, or the driver's RFC 3339).
var timeLayouts = []string{
	"2006-01-02 15:04:05",
	time.RFC3339Nano,
	"2006-01-02T15:04:05Z",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04",
}

func parseUTC(value interface{}) (time.Time, bool) {
	switch v := value.(type) {
	case time.Time:
		return v.UTC(), !v.IsZero()
	case *string:
		if v == nil {
			return time.Time{}, false
		}
		return parseUTC(*v)
	case string:
		s := strings.TrimSpace(v)
		for _, layout := range timeLayouts {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

func formatUTC(value string) string {
	t, ok := parseUTC(value)
	if !ok {
		return value
	}
	if t.Year() >= 9999 {
		return "further notice"
	}
	return t.Format("2 Jan 2006 15:04") + " UTC"
}

// relativeTime says how long ago t was, in plain English.
func relativeTime(t, now time.Time) string {
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit + " ago"
		}
		return fmt.Sprintf("%d %ss ago", n, unit)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour")
	case d < 48*time.Hour:
		return "yesterday"
	case d < 30*24*time.Hour:
		return plural(int(d.Hours()/24), "day")
	}
	if t.Year() == now.Year() {
		return t.Format("2 Jan")
	}
	return t.Format("2 Jan 2006")
}

// timeTag renders a <time> element: relative text now, exact time on hover.
// The page script rewrites the hover text in the reader's own time zone.
func timeTag(value interface{}) template.HTML {
	t, ok := parseUTC(value)
	if !ok {
		return ""
	}
	iso := t.Format(time.RFC3339)
	exact := t.Format("2 Jan 2006 15:04") + " UTC"
	return template.HTML(fmt.Sprintf(`<time class="when" datetime="%s" title="%s">%s</time>`,
		template.HTMLEscapeString(iso), template.HTMLEscapeString(exact), template.HTMLEscapeString(relativeTime(t, time.Now().UTC()))))
}
