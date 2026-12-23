package bot

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
)

func (b *Bot) pdf(j Job) ([]byte, error) {
	if !b.permitted(j) {
		return nil, nil
	}
	rows := b.rows(j)
	weekly := j.Kind == "weekly"
	if len(rows) == 0 && !weekly {
		return nil, nil
	}
	pdf := fpdf.New("P", "pt", "A4", "")
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	if pdf.Err() {
		return nil, pdf.Error()
	}
	pdf.SetTextColor(18, 43, 69)
	pdf.SetFillColor(4, 140, 133)
	pdf.AddPage()
	width, height := pdf.GetPageSize()
	const margin = 38.0
	width -= 2 * margin
	y := margin
	line := func(text string, size int, bar float64) {
		// Глифы за пределами BMP не поддерживаются UTF-8 шрифтами fpdf.
		text = strings.Map(func(r rune) rune {
			if r > 0xffff {
				return '?'
			}
			if r < ' ' {
				return ' '
			}
			return r
		}, text)
		pdf.SetFont("Go", "", float64(size))
		parts := pdf.SplitText(text, width)
		step := float64(size) + 4
		if y+step*float64(len(parts))+10 > height-margin {
			pdf.AddPage()
			y = margin
		}
		for _, part := range parts {
			y += step
			pdf.Text(margin, y, part)
		}
		if bar > 0 {
			pdf.Rect(margin, y+5, width*bar, 4, "F")
		}
		y += 10
	}
	line("Учёт времени   /   "+strings.TrimSpace(j.From+"  "+j.To), 19, 0)
	line(fmt.Sprintf("Отчётов %d     ·     %d ч", len(rows), 8*len(rows)), 13, 0)
	if weekly {
		last := j
		last.From = shift(b.day(j.From), -7)
		last.To = shift(b.day(j.To), -7)
		old := b.rows(last)
		line(fmt.Sprintf("Прошлая неделя   ·   отчётов %d     ·     %d ч", len(old), 8*len(old)), 12, 0)
		for _, change := range changes(rows, old) {
			line(change, 11, 0)
		}
	}
	modes := []string{"ku"}
	if b.manager(j.ID) && j.Arg != "ku" {
		modes = []string{"summary", "team", "ku", "person"}
		if j.Arg == "teams" {
			modes = modes[:2]
		}
		if j.Arg == "people" {
			modes = []string{"person"}
		}
	}
	if weekly {
		modes = []string{"summary", "ku"}
	}
	for _, mode := range modes {
		for _, g := range groups(rows, mode) {
			title := strings.TrimSpace(g.Team + " " + g.Person)
			if g.KU != 0 {
				title += fmt.Sprintf("   КУ %d", g.KU)
			}
			line(fmt.Sprintf("%s   ·   %d ч", short(title, 42), g.Minutes/60), 15, 0)
			tasks := slices.Sorted(maps.Keys(g.Tasks))
			slices.SortStableFunc(tasks, func(a, c string) int { return g.Tasks[c] - g.Tasks[a] })
			for i, t := range tasks {
				if mode == "summary" && i >= 4 {
					break
				}
				n := g.Tasks[t]
				if n > 0 {
					value := clock(n)
					if mode == "ku" {
						value = clock((n+g.Reports/2)/g.Reports) + " в среднем"
					}
					line(fmt.Sprintf("%s    %s    %s", value, percent(n, g.Minutes), t), 11, float64(n)/float64(g.Minutes))
				}
			}
		}
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
