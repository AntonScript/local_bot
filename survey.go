package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var hours = regexp.MustCompile(`^([0-9]{1,2})\s*ч(?:ас(?:а|ов)?)?(?:\s*([0-9]{1,2})(?:\s*мин(?:ут[аы]?)?)?)?$`)
var mins = regexp.MustCompile(`^([0-9]{1,4})(?:\s*мин(?:ут[аы]?)?)?$`)
var hm = regexp.MustCompile(`^([0-9]{1,2}):([0-5][0-9])$`)

func minutes(v string) int {
	v = strings.ToLower(strings.TrimSpace(v))
	if m := mins.FindStringSubmatch(v); m != nil {
		return int(num(m[1]))
	}
	for _, r := range []*regexp.Regexp{hours, hm} {
		if m := r.FindStringSubmatch(v); m != nil && num(m[2]) < 60 {
			return int(num(m[1])*60 + num(m[2]))
		}
	}
	return -1
}
func (b *Bot) canEdit(id int64, d string) bool {
	if d == b.today() {
		return true
	}
	u := b.user(id)
	return validDay(d) && b.PastDays > 0 && d < b.today() && b.working(d) && u.KU > 0 && (d >= shift(b.now, -b.PastDays) || u.From != "" && u.From <= d && u.To >= d)
}
func (b *Bot) selected(id int64) string {
	u := b.user(id)
	if u.SelectedOn == b.today() && b.canEdit(id, u.Selected) {
		return u.Selected
	}
	return b.today()
}
func (b *Bot) gaps(id int64) []string {
	if b.PastDays == 0 || b.user(id).KU == 0 {
		return nil
	}
	first := b.today()
	for _, s := range b.Sheets {
		if s.ID == id && s.Day < first {
			first = s.Day
		}
	}
	var out []string
	for t := b.day(first); t.Format(date) < b.today(); t = t.AddDate(0, 0, 1) {
		d := t.Format(date)
		s := b.Sheets[key(id, d)]
		if b.canEdit(id, d) && (s == nil || !s.done()) {
			out = append(out, d)
		}
	}
	return out
}
func (b *Bot) previous(s *Sheet) (string, []int) {
	var prev *Sheet
	for _, p := range b.Sheets {
		if p.ID == s.ID && p.Day < s.Day && p.done() && (prev == nil || p.Day > prev.Day) {
			prev = p
		}
	}
	if prev == nil || prev.KU != s.KU || len(prev.Topics) != len(s.Topics) || sum(s.Draft) != 0 || s.done() {
		return "", nil
	}
	v := make([]int, len(s.Topics))
	for i, k := range s.Topics {
		n := slices.Index(prev.Topics, k)
		if n < 0 {
			return "", nil
		}
		v[i] = prev.Sent[n]
	}
	return prev.Day, v
}
func (b *Bot) survey(id int64, d string) {
	u := b.user(id)
	if !b.registered(id) || !b.canEdit(id, d) {
		b.say(id, "Откройте /start или выберите доступную дату.")
		return
	}
	if _, fixed := b.Participants[id]; u.Team == "" && !b.root(id) && !fixed {
		b.chooseTeam(id)
		return
	}
	u.Selected = d
	u.SelectedOn = b.today()
	u.Step = ""
	u.Topic = 0
	s := b.open(id, d)
	if len(s.Form) > 0 {
		if s.done() {
			b.say(id, "Анкета заполнена. Итоги — /my")
			return
		}
		q := s.Form[len(s.Answers)]
		u.Step = "answer"
		var a []Button
		for _, opt := range q.Options {
			a = append(a, Button{opt, "answer " + opt})
		}
		b.panel(id, q.Text, a...)
		return
	}
	text := fmt.Sprintf("%s · КУ %d\n%s · %s из 8:00", d, s.KU, s.status(), clock(sum(s.Draft)))
	var a []Button
	if full(s.Draft) && !slices.Equal(s.Sent, s.Draft) {
		label := "Отправить отчёт"
		if s.done() {
			label = "Отправить исправления"
		} else if b.AutoFrom != "" && d >= b.AutoFrom {
			text += "\nПосле полуночи бот примет 8 часов автоматически."
		}
		a = append(a, Button{"✅ " + label, "submit"})
	}
	if s.done() && !slices.Equal(s.Sent, s.Draft) {
		a = append(a, Button{"Вернуть отправленную версию", "restore"})
	}
	if day, _ := b.previous(s); day != "" {
		a = append(a, Button{"Повторить отчёт за " + day, "copy " + day})
	}
	if len(s.History) > 0 {
		a = append(a, Button{"История отправок", "history"})
	}
	for i, t := range s.Topics {
		a = append(a, Button{clock(s.Draft[i]) + "  ·  " + short(t, 44), "pick " + strconv.Itoa(i)})
	}
	b.panel(id, text, a...)
}
func (b *Bot) answer(id int64, v string) {
	u := b.user(id)
	d := b.selected(id)
	s := b.Sheets[key(id, d)]
	if !b.registered(id) || u.SelectedOn != b.today() || d != u.Selected || s == nil {
		b.say(id, "Откройте /survey заново.")
		return
	}
	if u.Step == "answer" && !s.done() && len(s.Form) > 0 {
		opts := s.Form[len(s.Answers)].Options
		if len(opts) == 0 || slices.Contains(opts, v) {
			s.Answers = append(s.Answers, v)
			if s.done() {
				b.enqueue(Job{ID: id, Kind: "archive", Day: d})
				b.enqueue(Job{ID: id, Kind: "my", From: d, To: d})
			}
		}
		b.survey(id, d)
		return
	}
	i := u.Topic - 1
	if u.Step != "time" || i < 0 || i >= len(s.Draft) {
		b.say(id, "Выберите тему в /survey.")
		return
	}
	n := minutes(strings.TrimPrefix(v, "+"))
	if n >= 0 && strings.HasPrefix(v, "+") {
		n += s.Draft[i]
	}
	if n < 0 || sum(s.Draft)-s.Draft[i]+n > 480 {
		b.say(id, "Проверьте время. Можно ввести от 0 до "+clock(480-sum(s.Draft)+s.Draft[i])+".")
		return
	}
	s.Draft[i] = n
	b.survey(id, d)
}
func (b *Bot) sheetAction(id int64, cmd, arg string) {
	u := b.user(id)
	d := b.selected(id)
	s := b.Sheets[key(id, d)]
	if !b.registered(id) || d != u.Selected || u.SelectedOn != b.today() || s == nil || s.KU == 0 {
		b.say(id, "Откройте /survey заново.")
		return
	}
	switch cmd {
	case "pick":
		i, e := strconv.Atoi(arg)
		if e != nil || i < 0 || i >= len(s.Topics) {
			return
		}
		u.Topic = i + 1
		u.Step = "time"
		b.panel(id, s.Topics[i]+" · "+clock(s.Draft[i])+"\nВведите 1:30, 1 ч 30 мин или 90. Для добавления укажите +0:30.",
			Button{"+15 мин", "time +15"}, Button{"+30 мин", "time +30"}, Button{"+1 час", "time +60"}, Button{"Весь остаток", "time +" + strconv.Itoa(480-sum(s.Draft))}, Button{"Обнулить", "time 0"}, Button{"К списку тем", "list"})
		return
	case "restore":
		if s.done() {
			s.Draft = slices.Clone(s.Sent)
		}
	case "copy":
		if p, v := b.previous(s); p == arg && v != nil {
			s.Draft = v
		}
	case "submit":
		b.submit(s, false)
	case "history":
		var lines []string
		for _, r := range s.History {
			label := "вручную"
			if r.Automatic {
				label = "автоматически"
			}
			lines = append(lines, fmt.Sprintf("%s · %s · %v → %v мин", r.At, label, r.Before, r.After))
		}
		b.say(id, strings.Join(lines, "\n"))
		return
	}
	b.survey(id, d)
}
func (b *Bot) dates(id int64) {
	if b.PastDays == 0 || b.user(id).KU == 0 {
		b.say(id, "Доступен только сегодняшний отчёт.")
		return
	}
	var buttons []Button
	u := b.user(id)
	start := shift(b.now, -b.PastDays)
	if u.From != "" && u.From < start {
		start = u.From
	}
	for t := b.now; t.Format(date) >= start; t = t.AddDate(0, 0, -1) {
		d := t.Format(date)
		if b.canEdit(id, d) {
			buttons = append(buttons, Button{d + " · " + b.Sheets[key(id, d)].status(), "day " + d})
		}
	}
	b.panel(id, "Выберите дату отчёта", buttons...)
}
func monday(t time.Time) time.Time { return t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)) }
