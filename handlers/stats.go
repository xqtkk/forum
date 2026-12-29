package handlers

import (
	"fmt"
	"forum/database"
	"html/template"
	"net/http"
	"strings"
	"time"
)

const statsDays = 14

// barChart draws one series of daily counts as an SVG bar chart: one hue,
// thin bars with rounded tops on a recessive baseline, a tooltip per bar
// and labels on the first, middle and last day.
func barChart(lang, title string, days []database.DayCount) template.HTML {
	const width, height, top, bottom, left = 360.0, 160.0, 14.0, 24.0, 26.0
	max := 0
	for _, d := range days {
		if d.Count > max {
			max = d.Count
		}
	}
	scaleMax := max
	if scaleMax < 4 {
		scaleMax = 4
	}
	plotH := height - top - bottom
	slot := (width - left) / float64(len(days))
	barW := slot - 6
	if barW > 28 {
		barW = 28
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="bar-chart" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`, width, height, template.HTMLEscapeString(translate(lang, "%s, last %d days, peak %d", translate(lang, title), len(days), max)))
	// Recessive grid: the baseline and the top of the scale only.
	fmt.Fprintf(&b, `<line class="chart-grid" x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f"/>`, left, width, top, top)
	fmt.Fprintf(&b, `<text class="chart-axis" x="%.0f" y="%.1f" text-anchor="end">%d</text>`, left-6, top+4, scaleMax)
	fmt.Fprintf(&b, `<line class="chart-baseline" x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f"/>`, left, width, height-bottom, height-bottom)
	fmt.Fprintf(&b, `<text class="chart-axis" x="%.0f" y="%.1f" text-anchor="end">0</text>`, left-6, height-bottom+4)
	for i, d := range days {
		x := left + float64(i)*slot + (slot-barW)/2
		h := float64(d.Count) / float64(scaleMax) * plotH
		day, _ := time.Parse("2006-01-02", d.Day)
		label := day.Format("2 Jan")
		if lang == langRU {
			label = fmt.Sprintf("%d %s", day.Day(), ruMonthsShort[day.Month()-1])
		}
		fmt.Fprintf(&b, `<g class="chart-mark"><title>%s: %d</title><rect class="chart-hit" x="%.1f" y="%.1f" width="%.1f" height="%.1f"/>`, label, d.Count, left+float64(i)*slot, top, slot, plotH)
		if d.Count > 0 {
			r := 4.0
			if h < r {
				r = h
			}
			y := height - bottom - h
			// A bar with rounded top corners, square at the baseline.
			fmt.Fprintf(&b, `<path class="chart-bar" d="M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ"/>`,
				x, height-bottom, y+r, x, y, x+r, y, x+barW-r, x+barW, y, x+barW, y+r, height-bottom)
		}
		b.WriteString(`</g>`)
		if i == 0 || i == len(days)-1 || i == len(days)/2 {
			fmt.Fprintf(&b, `<text class="chart-axis" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, x+barW/2, height-6, label)
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

type statsSeries struct {
	Title string
	Total int
	Chart template.HTML
	Days  []database.DayCount
}

// StatsHandler shows the administrator how the forum is doing.
func StatsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	totals, err := database.ForumTotals(h.DB)
	if err != nil {
		ErrorHandler(w, "Unable to load statistics", http.StatusInternalServerError)
		return
	}
	var series []statsSeries
	for _, s := range []struct{ table, title string }{{"users", "New members"}, {"posts", "New posts"}, {"comments", "New comments"}} {
		days, err := database.DailyCounts(h.DB, s.table, statsDays, time.Now())
		if err != nil {
			ErrorHandler(w, "Unable to load statistics", http.StatusInternalServerError)
			return
		}
		sum := 0
		for _, d := range days {
			sum += d.Count
		}
		series = append(series, statsSeries{Title: s.title, Total: sum, Chart: barChart(langOf(w), s.title, days), Days: days})
	}
	data, err := pageData(h.DB, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Totals"], data["Series"], data["StatsDays"] = totals, series, statsDays
	renderPage(w, "stats.html", data)
}
