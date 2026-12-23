package main

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (b *Bot) reportMenu(id int64) {
	var a []Button
	for _, p := range []Button{{"Общие итоги", "/stats"}, {"Диаграммы", "/charts"}, {"Сравнение КУ", "/charts ku"}, {"По командам", "/teams"}, {"По сотрудникам", "/team_people"}, {"Команды в PDF", "/charts teams"}, {"Сотрудники в PDF", "/charts people"}, {"Все сотрудники", "/people"}, {"Все ответы", "/export"}} {
		cmd, arg, _ := strings.Cut(p.Data, " ")
		if b.permitted(Job{ID: id, Kind: cmd[1:], Arg: arg}) {
			a = append(a, Button{p.Label, "period " + p.Data})
		}
	}
	b.panel(id, "Выберите отчёт", a...)
}
func (b *Bot) period(id int64, cmd string) {
	w := monday(b.now)
	m := time.Date(b.now.Year(), b.now.Month(), 1, 0, 0, 0, 0, b.now.Location())
	a := []Button{{"Всё время", "report " + cmd}}
	for _, p := range []struct {
		name       string
		start, end time.Time
	}{{"Эта неделя", w, w.AddDate(0, 0, 6)}, {"Прошлая неделя", w.AddDate(0, 0, -7), w.AddDate(0, 0, -1)}, {"Этот месяц", m, m.AddDate(0, 1, -1)}, {"Прошлый месяц", m.AddDate(0, -1, 0), m.AddDate(0, 0, -1)}} {
		a = append(a, Button{p.name, "report " + cmd + " |" + p.start.Format(date) + " " + p.end.Format(date)})
	}
	a = append(a, Button{"Выбрать неделю", "weeks " + m.Format(date) + " " + cmd}, Button{"Выбрать месяц", "months " + m.Format(date) + " " + cmd})
	b.panel(id, "Период отчёта. Для других дат введите "+cmd+" |2026-01-01 2026-01-31", a...)
}
func (b *Bot) reportCommand(id int64, v string) {
	spec, period, has := strings.Cut(v, " |")
	cmd, arg, _ := strings.Cut(spec, " ")
	cmd, _, _ = strings.Cut(cmd, "@")
	j := Job{ID: id, Kind: strings.TrimPrefix(cmd, "/"), Arg: strings.TrimSpace(arg)}
	if has {
		j.From, j.To, _ = strings.Cut(period, " ")
		if !validDay(j.From) || !validDay(j.To) || j.From > j.To {
			b.say(id, "Проверьте даты.")
			return
		}
	}
	if !b.permitted(j) {
		b.denied(id)
		return
	}
	b.enqueue(j)
}
func (b *Bot) permitted(j Job) bool {
	id := j.ID
	switch j.Kind {
	case "my":
		return b.registered(id)
	case "stats":
		return b.registered(id) || b.manager(id)
	case "charts":
		switch j.Arg {
		case "", "ku":
			return b.registered(id) || b.manager(id)
		case "teams", "people":
			return b.manager(id)
		default:
			return num(j.Arg) > 0 && b.root(id)
		}
	case "teams", "team_people":
		return b.manager(id) && (j.Arg == "" || b.access(id, j.Arg))
	case "weekly":
		return b.root(id) || b.manager(id) && b.user(id).Subscribed
	case "people":
		return b.root(id) && (j.Arg == "" || num(j.Arg) > 0)
	case "users_csv", "export":
		return b.root(id)
	case "archive":
		return true
	}
	return false
}
func (b *Bot) rows(j Job) []*Sheet {
	if !b.permitted(j) {
		return nil
	}
	var rows []*Sheet
	for _, k := range slices.Sorted(maps.Keys(b.Sheets)) {
		s := b.Sheets[k]
		if !s.done() || s.Day < j.From || j.To != "" && s.Day > j.To {
			continue
		}
		switch j.Kind {
		case "my", "archive":
			if s.ID != j.ID {
				continue
			}
		case "export":
		default:
			if len(s.Sent) == 0 {
				continue
			}
			if j.Kind == "teams" || j.Kind == "team_people" {
				if j.Arg != "" && s.Team != j.Arg || s.Team == "" {
					continue
				}
			}
			if j.Kind == "people" || j.Kind == "charts" {
				if n := num(j.Arg); n > 0 && n != s.ID {
					continue
				}
			}
			if j.Kind != "stats" && !(j.Kind == "charts" && (j.Arg == "ku" || j.Arg == "" && !b.manager(j.ID))) && !b.access(j.ID, s.Team) {
				continue
			}
		}
		rows = append(rows, s)
	}
	return rows
}
func csvBytes(rows [][]string) []byte {
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	w := csv.NewWriter(&buf)
	w.Comma = ';'
	for _, r := range rows {
		for i, s := range r {
			if strings.HasPrefix(strings.TrimSpace(s), "=") || strings.HasPrefix(strings.TrimSpace(s), "+") || strings.HasPrefix(strings.TrimSpace(s), "-") || strings.HasPrefix(strings.TrimSpace(s), "@") {
				r[i] = "'" + s
			}
		}
		w.Write(r)
	}
	w.Flush()
	return buf.Bytes()
}

type Group struct {
	Day, Team, Person string
	KU                int
	ID                int64
}
type Total struct {
	Group
	Minutes int
	Tasks   map[string]int
	Reports int
}

func groups(rows []*Sheet, mode string) []*Total {
	index := map[Group]*Total{}
	var out []*Total
	for _, s := range rows {
		g := Group{KU: s.KU}
		switch mode {
		case "teams", "team_people", "people":
			g.Day = s.Day
			g.Team = s.Team
		case "summary":
			if s.Team == "" {
				continue
			}
			g.Team = s.Team
			g.KU = 0
		case "team":
			g.Team = s.Team
		}
		if mode == "people" || mode == "team_people" || mode == "person" {
			g.ID = s.ID
			g.Person = s.Name
			g.Team = s.Team
		}
		x := index[g]
		if x == nil {
			x = &Total{Group: g, Tasks: map[string]int{}}
			out = append(out, x)
			index[g] = x
		}
		x.Reports++
		for i, t := range s.Topics {
			x.Tasks[t] += s.Sent[i]
			x.Minutes += s.Sent[i]
		}
	}
	return out
}
func (b *Bot) csv(j Job) []byte {
	if !b.permitted(j) {
		return nil
	}
	var lines [][]string
	if j.Kind == "users_csv" {
		lines = append(lines, []string{"ID", "ФИО", "КУ", "Команда", "Подписка"})
		for _, id := range b.ids() {
			u := b.Users[id]
			if b.registered(id) {
				lines = append(lines, []string{idstr(id), u.Name, strconv.Itoa(u.KU), u.Team, strconv.FormatBool(u.Subscribed)})
			}
		}
		return csvBytes(lines)
	}
	rows := b.rows(j)
	if len(rows) == 0 {
		return nil
	}
	prev := ""
	day := func(d string) {
		if prev != "" && prev != d {
			lines = append(lines, nil)
		}
		prev = d
	}
	switch j.Kind {
	case "export", "my", "archive":
		lines = append(lines, []string{"Дата", "ID", "ФИО", "Команда", "КУ", "Тема", "Ответ / минуты", "Время", "Доля"})
		for _, s := range rows {
			day(s.Day)
			p := []string{s.Day, idstr(s.ID), s.Name, s.Team, strconv.Itoa(s.KU)}
			for i, t := range s.Topics {
				n := s.Sent[i]
				lines = append(lines, append(slices.Clone(p), t, strconv.Itoa(n), clock(n), percent(n, 480)))
			}
			for i, q := range s.Form {
				lines = append(lines, append(slices.Clone(p), q.Text, s.Answers[i], "", ""))
			}
		}
	default:
		columns := []string{"Дата", "Команда", "ФИО", "КУ", "Тема", "Минуты", "Время", "Доля"}
		skip := 0
		if j.Kind == "stats" {
			skip = 3
		}
		lines = append(lines, columns[skip:])
		for _, g := range groups(rows, j.Kind) {
			day(g.Day)
			for _, t := range slices.Sorted(maps.Keys(g.Tasks)) {
				n := g.Tasks[t]
				lines = append(lines, []string{g.Day, g.Team, g.Person, strconv.Itoa(g.KU), t, strconv.Itoa(n), clock(n), percent(n, g.Minutes)}[skip:])
			}
		}
	}
	return csvBytes(lines)
}
func percent(n, total int) string {
	return fmt.Sprintf("%.1f%%", float64(n)*100/float64(max(1, total)))
}

func (b *Bot) calendar(id int64, mode, arg string) {
	d, cmd, _ := strings.Cut(arg, " ")
	if !validDay(d) {
		return
	}
	m := b.day(d)
	var a []Button
	add := func(start, end time.Time) {
		from, to := start.Format(date), end.Format(date)
		a = append(a, Button{from + " — " + to, "report " + cmd + " |" + from + " " + to})
	}
	step := 1
	title := m.Format("01.2006")
	if mode == "weeks" {
		end := m.AddDate(0, 1, 0)
		for t := monday(m); t.Before(end); t = t.AddDate(0, 0, 7) {
			add(t, t.AddDate(0, 0, 6))
		}
	} else {
		step = 12
		title = m.Format("2006")
		start := time.Date(m.Year(), 1, 1, 0, 0, 0, 0, m.Location())
		for i := 0; i < 12; i++ {
			add(start.AddDate(0, i, 0), start.AddDate(0, i+1, -1))
		}
	}
	turn := func(n int) string { return mode + " " + m.AddDate(0, n, 0).Format(date) + " " + cmd }
	a = append(a, Button{"‹ Назад", turn(-step)}, Button{"Вперёд ›", turn(step)}, Button{"Все периоды", "period " + cmd})
	b.panel(id, title, a...)
}

// Обе выборки уже ограничены правами получателя.
func changes(current, previous []*Sheet) []string {
	if len(current) == 0 || len(previous) == 0 {
		return []string{"Для сравнения нужны данные за обе недели."}
	}
	delta := map[string]float64{}
	for _, pair := range []struct {
		rows []*Sheet
		sign float64
	}{{current, 1}, {previous, -1}} {
		for _, s := range pair.rows {
			for i, t := range s.Topics {
				delta[t] += pair.sign * 100 * float64(s.Sent[i]) / float64(480*len(pair.rows))
			}
		}
	}
	names := slices.Sorted(maps.Keys(delta))
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(math.Abs(delta[b]), math.Abs(delta[a])) })
	var lines []string
	for _, n := range names {
		if len(lines) == 7 || math.Abs(delta[n]) < 0.05 {
			break
		}
		lines = append(lines, fmt.Sprintf("%+.1f п.п.    %s", delta[n], n))
	}
	return lines
}
