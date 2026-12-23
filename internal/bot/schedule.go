package bot

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (b *Bot) run(name, at string) bool {
	if b.Runs[name] == b.today() || b.now.Format("15:04") < at {
		return false
	}
	b.Runs[name] = b.today()
	b.dirty = true
	return true
}
func (b *Bot) personal(id int64) bool {
	u := b.Users[id]
	return u != nil && b.registered(id) && u.Subscribed && b.working(b.today()) && (!u.Weekly || b.lastWork())
}

const activityBackup = "activity"

func (b *Bot) activity(id int64) {
	if b.Open || b.registered(id) || b.manager(id) || slices.Contains(b.Allowed, id) {
		b.planBackup(true)
	}
}

// Для всех чатов нужна одна актуальная копия. Срок хранится в очереди вместе
// с изменениями пользователя и позицией Telegram, в том числе при перезапуске.
func (b *Bot) planBackup(activity bool) {
	id := b.BackupUserID
	if b.restore.bootstrap || !b.backupOK(id) {
		return
	}
	var due int64
	if activity {
		deadline := b.now.Add(5 * time.Minute)
		due = deadline.Unix()
		if deadline.Nanosecond() != 0 {
			due++
		}
	}
	for i := range b.Queue {
		j := &b.Queue[i]
		if j.Kind != "backup" || j.ID != id || (j.Arg != activityBackup && j.Day != b.today()) {
			continue
		}
		if activity {
			j.Arg = activityBackup
			j.Retry = max(j.Retry, due)
			b.dirty = true
		}
		return
	}
	job := Job{ID: id, Kind: "backup", Retry: due}
	if activity {
		job.Arg = activityBackup
	}
	b.enqueue(job)
}

// Не задерживаем готовый бэкап на полный цикл long polling.
func (b *Bot) pollTimeout(now time.Time) int64 {
	timeout := int64(20)
	for _, j := range b.Queue {
		if j.Kind == "backup" && j.Retry > 0 {
			timeout = min(timeout, max(1, j.Retry-now.Unix()))
		}
	}
	return timeout
}

func (b *Bot) schedule() {
	d := b.today()
	if b.AutoFrom != "" && d > b.AutoFrom && b.run("auto", "00:00") {
		for _, s := range b.Sheets {
			if s.Day >= b.AutoFrom && s.Day < d {
				b.submit(s, true)
			}
		}
	}
	if b.backupOK(b.BackupUserID) && b.run("backup", b.Backup) {
		b.planBackup(false)
	}
	if b.now.Weekday() == time.Friday && b.run("weekly", b.Weekly) {
		for _, id := range b.ids() {
			j := Job{ID: id, Kind: "weekly", From: monday(b.now).Format(date), To: d}
			if b.permitted(j) {
				b.enqueue(j)
			}
		}
	}
	if !b.working(d) || b.now.Format("15:04") < b.Start {
		return
	}
	morning := b.run("start", b.Start)
	debt := b.PastDays > 0 && b.run("debt", b.Debt)
	reminder := b.run("reminder", b.Reminder)
	lead := b.run("lead", b.Lead)
	if !morning && !debt && !reminder && !lead {
		return
	}
	for _, id := range b.ids() {
		u := b.Users[id]
		if !u.Subscribed {
			continue
		}
		if lead {
			for _, t := range u.Leads {
				b.enqueue(Job{ID: id, Kind: "lead", Arg: t})
			}
		}
		if !b.registered(id) {
			continue
		}
		if morning && b.Sheets[key(id, d)] == nil {
			if _, fixed := b.Participants[id]; u.Team != "" || b.root(id) || fixed {
				b.open(id, d)
			}
			if !u.Weekly {
				b.enqueue(Job{ID: id, Kind: "start"})
			}
		}
		if !b.personal(id) {
			continue
		}
		if debt && len(b.gaps(id)) > 0 {
			b.enqueue(Job{ID: id, Kind: "debt"})
		}
		if reminder {
			b.enqueue(Job{ID: id, Kind: "reminder"})
		}
	}
}

type Delivery struct {
	Edit       int64
	Text, File string
	Data       []byte
	Keys       [][]Button
}

func (b *Bot) prepare(j Job, dir string) (Delivery, error) {
	var out Delivery
	id := j.ID
	u := b.Users[id]
	switch j.Kind {
	case "text", "panel":
		if j.Day != b.today() || u == nil {
			return out, nil
		}
		if j.Privilege != "" && b.privilege(id) != j.Privilege {
			return out, nil
		}
		out.Text = j.Text
		out.Keys = j.Keys
		out.Edit = j.Edit
	case "archive":
		j.From = j.Day
		j.To = j.Day
		if p := b.csv(j); len(p) > 0 {
			return out, atomicWrite(filepath.Join(dir, "archive", j.Day, idstr(id)+".csv"), p)
		}
	case "backup":
		if !b.backupOK(id) || (j.Arg != activityBackup && j.Day != b.today()) {
			return out, nil
		}
		state := b.State
		state.Queue = nil
		data, e := json.Marshal(struct {
			Format string
			Config Config
			State  State
		}{"local_bot", b.Config, state})
		if e != nil {
			return out, e
		}
		out.Data = data
		out.File = "survey-backup-" + j.Day + ".json"
		if j.Arg == activityBackup {
			out.File = "survey-backup-" + b.now.Format("2006-01-02-150405") + ".json"
		}
	case "start", "debt", "reminder":
		if j.Day != b.today() || !b.personal(id) {
			return out, nil
		}
		if j.Kind == "debt" {
			if v := b.gaps(id); len(v) > 0 {
				out.Text = "Не отправлены отчёты за " + strings.Join(v, ", ") + ". Выберите дату — /dates."
			}
			break
		}
		s := b.Sheets[key(id, j.Day)]
		if s != nil && s.done() {
			return out, nil
		}
		if _, fixed := b.Participants[id]; u.Team == "" && !b.root(id) && !fixed {
			out.Text = "Выберите команду через /team."
			break
		}
		if j.Kind == "start" {
			if !u.Weekly {
				out.Text = "Доброе утро! Опрос за сегодня — /survey."
			}
			break
		}
		out.Text = "Отчёт ещё не отправлен. " + s.status() + ". Откройте /survey."
		if s != nil && s.KU != 0 {
			out.Text += " Учтено " + clock(sum(s.Draft)) + " из 8:00."
		}
	case "lead":
		if j.Day != b.today() || u == nil || !u.Subscribed || !slices.Contains(u.Leads, j.Arg) {
			return out, nil
		}
		var names []string
		for _, n := range b.ids() {
			v := b.Users[n]
			s := b.Sheets[key(n, j.Day)]
			if b.registered(n) && v.Subscribed && v.Team == j.Arg && (s == nil || !s.done()) {
				names = append(names, v.Name)
			}
		}
		if len(names) > 0 {
			out.Text = fmt.Sprintf("%s · ещё не сдали %d\n%s\n/missing", j.Arg, len(names), short(strings.Join(names, "\n"), 1700))
		}
	default:
		if !b.permitted(j) {
			return out, nil
		}
		name := j.Kind
		if j.From != "" {
			name += "-" + j.From + "-" + j.To
		}
		if j.Kind == "charts" || j.Kind == "weekly" {
			data, e := b.pdf(j)
			if e != nil {
				return out, e
			}
			out.Data = data
			out.File = name + ".pdf"
		} else {
			out.Data = b.csv(j)
			out.File = name + ".csv"
		}
		if len(out.Data) == 0 {
			out.File = ""
			out.Text = "За этот период нет отправленных отчётов."
		}
	}
	return out, nil
}
func (b *Bot) privilege(id int64) string {
	if b.root(id) {
		return "root"
	}
	if u := b.Users[id]; u != nil && len(u.Leads) > 0 {
		p, _ := json.Marshal(u.Leads)
		return string(p)
	}
	return "user"
}
