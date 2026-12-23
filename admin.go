package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func (b *Bot) roster(id int64) ([]int64, string) {
	var ids []int64
	done, ready, drafts := 0, 0, 0
	for _, n := range b.ids() {
		u := b.Users[n]
		if !u.Subscribed || !b.registered(n) || !b.access(id, u.Team) {
			continue
		}
		ids = append(ids, n)
		s := b.Sheets[key(n, b.today())]
		if s != nil {
			if s.done() {
				done++
			} else if full(s.Draft) {
				ready++
			} else if sum(s.Draft) > 0 || len(s.Answers) > 0 {
				drafts++
			}
		}
	}
	slices.SortStableFunc(ids, func(a, c int64) int {
		rank := func(n int64) string {
			u := b.Users[n]
			s := b.Sheets[key(n, b.today())]
			return fmt.Sprintf("%t %s %s", s != nil && s.done(), u.Team, u.Name)
		}
		return strings.Compare(rank(a), rank(c))
	})
	return ids, fmt.Sprintf("Сдали %d из %d (%d%%) · 8 часов без отправки %d · черновики %d · пусто %d", done, len(ids), 100*done/max(1, len(ids)), ready, drafts, len(ids)-done-ready-drafts)
}
func (b *Bot) members(id int64, page int) {
	if !b.manager(id) {
		b.denied(id)
		return
	}
	ids, text := b.roster(id)
	start := max(0, min(page*8, len(ids)))
	for _, n := range ids[start:min(start+8, len(ids))] {
		u := b.Users[n]
		text += fmt.Sprintf("\n%s · %s · КУ %d · %s", u.Team, u.Name, u.KU, b.Sheets[key(n, b.today())].status())
	}
	a := []Button{{"Обновить", "members " + strconv.Itoa(page)}}
	if page > 0 {
		a = append(a, Button{"Назад", "members " + strconv.Itoa(page-1)})
	}
	if start+8 < len(ids) {
		a = append(a, Button{"Далее", "members " + strconv.Itoa(page+1)})
	}
	if b.root(id) {
		a = append(a, Button{"Скачать CSV", "/users_csv"})
	}
	b.panel(id, text, a...)
}
func (b *Bot) showGaps(id int64) {
	if !b.manager(id) || b.PastDays == 0 {
		b.denied(id)
		return
	}
	ids, _ := b.roster(id)
	var rows []string
	for _, n := range ids {
		if v := b.gaps(n); len(v) > 0 {
			rows = append(rows, b.Users[n].Name+" · "+strings.Join(v, ", "))
		}
	}
	if len(rows) == 0 {
		b.say(id, "Пропусков нет.")
	} else {
		b.say(id, strings.Join(rows, "\n"))
	}
}
func (b *Bot) denied(id int64) {
	b.say(id, "Нет доступа или действие устарело. Откройте /menu.")
}
func (b *Bot) admin(id int64, v string, confirm bool) {
	cmd, arg, _ := strings.Cut(v, " ")
	arg = strings.TrimSpace(arg)
	if !b.root(id) && (cmd != "/move" || !b.manager(id)) {
		b.denied(id)
		return
	}
	u := b.user(id)
	u.Step = ""
	u.Pending = ""
	if cmd == "/admin" {
		a := []Button{{"Добавить команду", "/addteam"}, {"Лиды команд", "/leads"}, {"Назначить лида", "/grant"}, {"Снять роль", "/revoke"}, {"Изменить КУ", "/ku"}, {"Сменить команду", "/move"}, {"Все ответы", "period /export"}}
		for i := 1; i <= 6; i++ {
			s := strconv.Itoa(i)
			a = append(a, Button{"Анкета КУ " + s, "/form " + s})
		}
		b.panel(id, "Управление", a...)
		return
	}
	if cmd == "/leads" {
		text := "Лиды команд"
		for _, n := range b.ids() {
			p := b.Users[n]
			if len(p.Leads) > 0 {
				text += "\n" + p.Name + " · " + strings.Join(p.Leads, ", ")
			}
		}
		b.say(id, text)
		return
	}
	if arg == "" && slices.Contains([]string{"/move", "/grant", "/revoke", "/ku"}, cmd) {
		var a []Button
		for _, n := range b.ids() {
			p := b.Users[n]
			if b.registered(n) && b.access(id, p.Team) && (!b.root(n) || b.root(id)) {
				a = append(a, Button{p.Name + " · " + p.Team, cmd + " " + idstr(n)})
			}
		}
		b.panel(id, "Выберите сотрудника", a...)
		return
	}
	first, rest, _ := strings.Cut(arg, " ")
	n := num(first)
	target := b.Users[n]
	label := ""
	apply := func() {}
	switch cmd {
	case "/addteam":
		if arg == "" {
			u.Step = "admin"
			u.Pending = cmd
			b.say(id, "Введите название команды.")
			return
		}
		if len([]rune(arg)) > 80 || strings.ContainsAny(arg, "\n\r") || strings.HasPrefix(arg, "/") || strings.EqualFold(arg, "Без команды") || slices.ContainsFunc(b.teams(), func(t string) bool { return strings.EqualFold(t, arg) }) {
			b.say(id, "Проверьте название. Возможно, команда уже существует.")
			return
		}
		label = "Создать команду «" + arg + "»"
		apply = func() { b.State.Teams = append(b.State.Teams, arg) }
	case "/form", "/setform", "/resetform":
		level, lines, _ := strings.Cut(arg, "\n")
		k := int(num(strings.TrimSpace(level)))
		if k < 1 || k > 6 {
			b.say(id, "Укажите КУ от 1 до 6.")
			return
		}
		if cmd == "/form" {
			topics := b.Overrides[k]
			if topics == nil {
				topics = b.Levels[k]
			}
			b.panel(id, "/setform "+level+"\n"+strings.Join(topics, "\n"), Button{"Изменить", "/setform " + level}, Button{"Сбросить", "/resetform " + level})
			return
		}
		if cmd == "/setform" && lines == "" {
			u.Step = "admin"
			u.Pending = cmd + " " + level + "\n"
			b.say(id, "Отправьте темы по одной на строку.")
			return
		}
		topics := strings.Split(lines, "\n")
		for i := range topics {
			topics[i] = strings.TrimSpace(topics[i])
		}
		if cmd == "/setform" && (!validTopics(topics) || len([]rune(lines)) > 4000) {
			b.say(id, "Проверьте длину и повторы тем.")
			return
		}
		label = cmd + " " + arg
		apply = func() {
			if cmd == "/resetform" {
				delete(b.Overrides, k)
			} else {
				b.Overrides[k] = topics
			}
		}
	case "/move", "/grant", "/revoke", "/ku", "/allow", "/deny":
		if !b.registered(n) || !b.access(id, target.Team) || b.root(n) && !b.root(id) {
			b.denied(id)
			return
		}
		if rest == "" && cmd != "/deny" {
			var a []Button
			values := b.teams()
			if cmd == "/ku" {
				values = []string{"1", "2", "3", "4", "5", "6"}
			}
			if cmd == "/allow" {
				b.say(id, "/allow ID ГГГГ-ММ-ДД ГГГГ-ММ-ДД")
				return
			}
			for _, t := range values {
				a = append(a, Button{t, cmd + " " + first + " " + t})
			}
			b.panel(id, "Выберите значение для "+target.Name, a...)
			return
		}
		label = cmd + " · " + target.Name + " · " + rest
		switch cmd {
		case "/allow", "/deny":
			from, to, _ := strings.Cut(rest, " ")
			if b.PastDays == 0 || cmd == "/allow" && (!validDay(from) || !validDay(to) || from > to || to >= b.today()) {
				b.denied(id)
				return
			}
			apply = func() {
				if cmd == "/deny" {
					from = ""
					to = ""
				}
				target.From = from
				target.To = to
			}
		case "/ku":
			k := int(num(rest))
			if k < 1 || k > 6 {
				b.denied(id)
				return
			}
			apply = func() { target.KU = k; target.LevelOverride = k; target.Form = nil }
		default:
			if !slices.Contains(b.teams(), rest) {
				b.say(id, "Команда не найдена.")
				return
			}
			if cmd == "/move" && confirm && u.TeamAtConfirm != target.Team {
				b.denied(id)
				return
			}
			u.TeamAtConfirm = target.Team
			apply = func() {
				switch cmd {
				case "/move":
					b.move(n, rest)
				case "/grant":
					if !slices.Contains(target.Leads, rest) {
						target.Leads = append(target.Leads, rest)
					}
				case "/revoke":
					target.Leads = slices.DeleteFunc(target.Leads, func(t string) bool { return t == rest })
				}
			}
		}
	default:
		b.say(id, "Неизвестная команда. Справка — /help.")
		return
	}
	if !confirm {
		b.panel(id, "Подтвердите действие\n"+label, Button{"Подтвердить", "confirm " + v})
		return
	}
	apply()
	b.say(id, "Готово.")
	b.home(id)
}
