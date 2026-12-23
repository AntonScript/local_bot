package bot

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func short(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
func (b *Bot) say(id int64, text string) {
	for len(text) > 0 {
		r := []rune(text)
		n := min(len(r), 2000)
		b.enqueue(Job{ID: id, Kind: "text", Text: string(r[:n])})
		text = string(r[n:])
	}
}
func (b *Bot) panel(id int64, text string, buttons ...Button) {
	u := b.user(id)
	u.Buttons = map[string]string{}
	j := Job{ID: id, Kind: "panel", Text: short(text, 2000), Edit: b.edit}
	b.edit = 0
	if len([]rune(text)) > 2000 {
		b.say(id, text)
		j.Text = "Выберите действие"
	}
	buttons = append(buttons, Button{"🏠 Главное меню", "/menu"})
	for _, btn := range buttons {
		if len(j.Keys) == 90 {
			b.enqueue(j)
			j.Keys = nil
			j.Edit = 0
			j.Text = "Продолжение"
		}
		var k [12]byte
		rand.Read(k[:])
		s := hex.EncodeToString(k[:])
		u.Buttons[s] = btn.Data
		j.Keys = append(j.Keys, []Button{{short(btn.Label, 60), s}})
	}
	b.enqueue(j)
}
func (b *Bot) callback(id int64, data string) {
	u := b.user(id)
	act := u.Buttons[data]
	if act != "" {
		u.Buttons = nil
	}
	if act == "" || u.SelectedOn != "" && u.SelectedOn != b.today() && !strings.HasPrefix(act, "/") {
		b.say(id, "Кнопка устарела. Откройте /menu.")
		return
	}
	if strings.HasPrefix(act, "/") {
		b.input(id, act)
		return
	}
	cmd, arg, _ := strings.Cut(act, " ")
	if cmd == "value" || cmd == "time" || cmd == "answer" {
		b.input(id, arg)
		return
	}
	if cmd != "cancelRestore" {
		b.activity(id)
	}
	switch cmd {
	case "weekly":
		if b.registered(id) {
			u.Weekly = arg == "on"
			b.home(id)
		}
	case "cancelRestore":
		if b.restoreAllowed(id) {
			b.cancelRestore()
			b.say(id, "Восстановление отменено.")
		}
	case "confirm":
		b.admin(id, arg, true)
	case "day":
		b.survey(id, arg)
	case "members":
		b.members(id, int(num(arg)))
	case "weeks", "months":
		b.calendar(id, cmd, arg)
	case "period":
		b.period(id, arg)
	case "report":
		b.reportCommand(id, arg)
	default:
		b.sheetAction(id, cmd, arg)
	}
}
func (b *Bot) home(id int64) {
	u := b.user(id)
	u.Step = ""
	u.Pending = ""
	u.SelectedOn = ""
	text := b.today() + " · Учёт времени"
	var a []Button
	if b.registered(id) {
		state := "рассылка отключена"
		if u.Subscribed {
			state = "подписка активна"
		}
		if u.Weekly {
			state += " · напоминания в конце недели"
		}
		text += fmt.Sprintf("\n%s · КУ %d · %s\n%s\n%s", u.Name, u.KU, u.Team, state, b.Sheets[key(id, b.today())].status())
		if !b.working(b.today()) {
			text += "\nВыходной, сдавать отчёт не нужно."
		}
		a = append(a, Button{"Опрос за сегодня", "/survey"}, Button{"Мои итоги", "period /my"}, Button{"Статистика", "/reports"}, Button{"Сменить команду", "/team"}, Button{"Напоминания", "/reminders"})
		if b.PastDays > 0 {
			a = append(a, Button{"Выбрать дату", "/dates"})
		}
		if u.Subscribed {
			a = append(a, Button{"Остановить рассылку", "/stop"})
		} else {
			a = append(a, Button{"Возобновить", "/start"})
		}
	} else {
		a = append(a, Button{"Начать", "/start"})
	}
	if b.manager(id) {
		_, summary := b.roster(id)
		text += "\n" + summary
		a = append(a, Button{"Отчёты за сегодня", "/missing"}, Button{"Участники", "/users"}, Button{"Перевести участника", "/move"}, Button{"Отчёты команд", "/reports"})
		if b.PastDays > 0 {
			a = append(a, Button{"Пропуски", "/gaps"})
		}
	}
	if b.root(id) {
		a = append(a, Button{"Управление", "/admin"})
	}
	if b.restoreAllowed(id) {
		a = append(a, Button{"Восстановить JSON-бэкап", "/restore"})
	}
	b.panel(id, text, append(a, Button{"Справка", "/help"})...)
}

var nameRE = regexp.MustCompile(`^[\p{L}]{2,}(?:-[\p{L}]+)?(?: [\p{L}]{2,}(?:-[\p{L}]+)?){2,}$`)

func (b *Bot) chooseTeam(id int64) {
	u := b.user(id)
	u.Step = "team"
	var a []Button
	for _, t := range b.teams() {
		a = append(a, Button{t, "value " + t})
	}
	if b.root(id) {
		a = append(a, Button{"Без команды", "value Без команды"})
	}
	b.panel(id, "Выберите команду", a...)
}
func (b *Bot) chooseKU(id int64) {
	b.user(id).Step = "ku"
	var a []Button
	for i := 1; i <= 6; i++ {
		v := strconv.Itoa(i)
		a = append(a, Button{"КУ " + v, "value " + v})
	}
	b.panel(id, "Выберите КУ", a...)
}
func (b *Bot) move(id int64, t string) {
	b.user(id).Team = t
	if s := b.Sheets[key(id, b.today())]; s != nil && !s.done() {
		s.Team = t
	}
}
func (b *Bot) start(id int64) {
	u := b.user(id)
	if !b.registered(id) && !b.Open && !slices.Contains(b.Allowed, id) {
		if b.manager(id) {
			b.home(id)
		} else {
			b.say(id, "Регистрация закрыта.")
		}
		return
	}
	if u.Name == "" {
		u.Step = "name"
		b.say(id, "Введите полное ФИО одним сообщением.")
		return
	}
	if u.KU == 0 && len(u.Form) == 0 {
		b.chooseKU(id)
		return
	}
	if _, fixed := b.Participants[id]; u.Team == "" && (!b.root(id) || !u.Subscribed) && !fixed {
		b.chooseTeam(id)
		return
	}
	u.Subscribed = true
	if b.working(b.today()) {
		b.open(id, b.today())
	}
	b.home(id)
}
func (b *Bot) input(id int64, v string) {
	u := b.user(id)
	v = strings.TrimSpace(v)
	if v == "" {
		return
	}
	cmd, arg, _ := strings.Cut(v, " ")
	cmd, _, _ = strings.Cut(cmd, "@")
	if cmd != "/restore" {
		b.activity(id)
	}
	if !strings.HasPrefix(v, "/") && v != "☰ Меню" {
		switch u.Step {
		case "name":
			v = strings.Join(strings.Fields(v), " ")
			if !nameRE.MatchString(v) || len([]rune(v)) > 200 {
				b.say(id, "Укажите фамилию, имя и отчество без инициалов.")
				return
			}
			u.Name = v
			b.chooseKU(id)
		case "ku":
			n := num(v)
			if n < 1 || n > 6 {
				b.chooseKU(id)
				return
			}
			u.Pending = v
			b.chooseTeam(id)
		case "team":
			if v == "Без команды" && b.root(id) {
				v = ""
			} else if !slices.Contains(b.teams(), v) {
				b.chooseTeam(id)
				return
			}
			if u.Pending != "" && u.KU == 0 {
				u.KU = int(num(u.Pending))
			}
			if !b.registered(id) {
				b.say(id, "Регистрация недоступна.")
				return
			}
			b.move(id, v)
			u.Subscribed = true
			if b.working(b.today()) {
				b.open(id, b.today())
			}
			b.home(id)
		case "admin":
			b.admin(id, u.Pending+" "+v, false)
		default:
			b.answer(id, v)
		}
		return
	}
	arg = strings.TrimSpace(arg)
	if cmd != "/back" {
		u.Step = ""
		u.Pending = ""
		u.Buttons = nil
		u.SelectedOn = ""
	}
	switch cmd {
	case "/restore":
		b.requestRestore(id)
	case "/start":
		b.start(id)
	case "/id":
		b.say(id, idstr(id))
	case "/stop":
		u.Subscribed = false
		if !b.registered(id) {
			u.Name = ""
			u.KU = 0
		}
		b.say(id, "Рассылка остановлена. Возобновить — /start.")
	case "/menu", "/profile", "☰":
		b.home(id)
	case "/back":
		if u.Step == "ku" {
			u.Name = ""
			b.start(id)
		} else if u.Step == "team" && u.KU == 0 && len(u.Form) == 0 {
			b.chooseKU(id)
		} else if s := b.Sheets[key(id, b.today())]; s != nil && u.Step == "answer" && !s.done() && len(s.Answers) > 0 {
			s.Answers = s.Answers[:len(s.Answers)-1]
			b.survey(id, b.today())
		} else {
			b.home(id)
		}
	case "/team":
		if b.registered(id) {
			b.chooseTeam(id)
		} else {
			b.start(id)
		}
	case "/survey":
		b.survey(id, b.today())
	case "/dates":
		b.dates(id)
	case "/reminders":
		b.panel(id, "Когда напоминать об отчётах?", Button{"Каждый рабочий день", "weekly off"}, Button{"Только в конце недели", "weekly on"})
	case "/users", "/missing":
		b.members(id, 0)
	case "/gaps":
		b.showGaps(id)
	case "/reports":
		b.reportMenu(id)
	case "/help":
		text := "Все · /start /id /menu /stop /back\nУчастник · /survey /team /reminders /my /stats /charts"
		if b.PastDays > 0 {
			text += " /dates"
		}
		if b.manager(id) {
			text += "\nЛид · /users /missing /move /teams /team_people /charts teams /charts people"
			if b.PastDays > 0 {
				text += " /gaps"
			}
		}
		if b.root(id) {
			text += "\nСуперадминистратор · /admin /addteam /grant /revoke /leads /ku /form /setform /resetform /export /people /users_csv"
		}
		if b.restoreAllowed(id) {
			text += "\n/restore — восстановить данные из JSON"
		}
		b.panel(id, text)
	case "/export", "/my", "/stats", "/teams", "/team_people", "/people", "/charts", "/users_csv":
		b.reportCommand(id, v)
	default:
		b.admin(id, v, false)
	}
}
