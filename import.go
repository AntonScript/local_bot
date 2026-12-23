package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

type legacyForm struct {
	KU        int
	Questions []Question
}
type legacyRow struct {
	Kind                                        string
	UID                                         int64
	FullName                                    string `json:"full_name"`
	KU                                          int
	Name, Team, Handle, Categories, Participant string
	Day                                         string `json:"work_day"`
	Questionnaire                               legacyForm
	Replies                                     []string
	Completed                                   bool
	Minutes                                     []int
	From                                        string   `json:"date_from"`
	To                                          string   `json:"date_to"`
	At                                          string   `json:"submitted_at"`
	Old                                         []string `json:"old_replies"`
	New                                         []string `json:"new_replies"`
}
type legacyBackup struct {
	Format  string
	Version int
	Survey  struct {
		Zone, Time, DebtReminderTime, ReminderTime, LeadReminderTime, WeeklyReportTime, BackupTime, BackupUsername, AutoSubmitFrom string
		BackupUserID                                                                                                               int64
		OpenRegistration                                                                                                           bool
		PastEditDays                                                                                                               int
		DaysOff, ExtraWorkdays, Teams, SuperUsernames                                                                              []string
		Admins, AllowedUsers                                                                                                       []int64
		Participants                                                                                                               []struct {
			ID         int64
			Name, Form string
			KU         int
		}
		Forms  map[string]legacyForm
		Levels map[int]struct{ Categories []string }
	}
	Tables map[string][]legacyRow
}

func numbers(v []string) ([]int, error) {
	var a []int
	for _, s := range v {
		n, e := strconv.Atoi(s)
		if e != nil || n < 0 || n > 480 {
			return nil, errors.New("неверное время в копии")
		}
		a = append(a, n)
	}
	return a, nil
}
func (b *Bot) importBackup(path string) error {
	raw, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return b.decodeBackup(raw)
}
func (b *Bot) decodeBackup(raw []byte) error {
	var head struct{ Format string }
	if e := json.Unmarshal(raw, &head); e != nil {
		return e
	}
	if head.Format == "local_bot" {
		var snapshot struct {
			Config Config
			State  State
		}
		if e := json.Unmarshal(raw, &snapshot); e != nil {
			return e
		}
		b.Config = snapshot.Config
		b.State = snapshot.State
		return b.check()
	}
	var old legacyBackup
	if e := json.Unmarshal(raw, &old); e != nil {
		return e
	}
	if old.Format != "survey-bot" || old.Version != 3 || old.Tables == nil {
		return errors.New("ожидается резервная копия survey-bot версии 3")
	}
	s := old.Survey
	c := Config{Zone: s.Zone, Open: s.OpenRegistration, Teams: s.Teams, Allowed: s.AllowedUsers, Admins: s.Admins, SuperUsernames: s.SuperUsernames, DaysOff: s.DaysOff, ExtraWorkdays: s.ExtraWorkdays, BackupUsername: s.BackupUsername, BackupUserID: s.BackupUserID, PastDays: s.PastEditDays, AutoFrom: s.AutoSubmitFrom, Levels: map[int][]string{}, Participants: map[int64]Profile{}}
	for n, t := range s.Levels {
		c.Levels[n] = t.Categories
	}
	for _, p := range s.Participants {
		c.Participants[p.ID] = Profile{Name: p.Name, KU: p.KU, Form: s.Forms[p.Form].Questions}
	}
	for _, x := range []struct {
		dst *string
		src string
	}{{&c.Start, s.Time}, {&c.Debt, s.DebtReminderTime}, {&c.Reminder, s.ReminderTime}, {&c.Lead, s.LeadReminderTime}, {&c.Weekly, s.WeeklyReportTime}, {&c.Backup, s.BackupTime}} {
		if len(x.src) >= 5 {
			*x.dst = x.src[:5]
		}
	}
	b.Config = c
	b.State = fresh()
	tables := old.Tables
	kinds := map[string]string{"BACKUP": "backup", "REMINDER": "reminder", "LEAD_REMINDER": "lead", "WEEKLY": "weekly", "DEBT_REMINDER": "debt", "AUTO_SUBMIT": "auto"}
	for _, r := range tables["reminder_runs"] {
		if name := kinds[r.Kind]; name != "" && validDay(r.Day) && b.Runs[name] < r.Day {
			b.Runs[name] = r.Day
		}
	}
	for _, r := range tables["user_profiles"] {
		b.user(r.UID).Profile = Profile{Name: r.FullName, KU: r.KU}
	}
	for n, p := range c.Participants {
		b.user(n).Profile = p
	}
	for _, r := range tables["configured_levels"] {
		u := b.user(r.UID)
		u.KU = r.KU
		u.LevelOverride = r.KU
		u.Form = nil
	}
	for _, r := range tables["subscribers"] {
		b.user(r.UID).Subscribed = true
	}
	for _, r := range tables["weekly_reminders"] {
		b.user(r.UID).Weekly = true
	}
	for _, r := range tables["user_teams"] {
		b.user(r.UID).Team = r.Team
	}
	for _, r := range tables["team_admins"] {
		u := b.user(r.UID)
		u.Leads = append(u.Leads, r.Team)
	}
	for _, r := range tables["super_bindings"] {
		b.Bindings[handle(r.Handle)] = r.UID
		b.user(r.UID)
	}
	for _, r := range tables["custom_teams"] {
		b.State.Teams = append(b.State.Teams, r.Name)
	}
	for _, r := range tables["form_overrides"] {
		b.Overrides[r.KU] = strings.Split(r.Categories, "\n")
	}
	for _, r := range tables["report_edit_grants"] {
		u := b.user(r.UID)
		u.From = r.From
		u.To = r.To
	}
	for _, r := range tables["sessions"] {
		q := r.Questionnaire
		sh := &Sheet{ID: r.UID, Day: r.Day, Profile: Profile{Name: r.Participant, Team: r.Team, KU: q.KU}}
		if q.KU == 0 {
			sh.Form = q.Questions
			sh.Answers = r.Replies
		} else {
			for _, t := range q.Questions {
				sh.Topics = append(sh.Topics, t.Text)
			}
			v, e := numbers(r.Replies)
			if e != nil {
				return e
			}
			if r.Completed {
				sh.Sent = v
			}
			sh.Draft = slices.Clone(v)
			for len(sh.Draft) < len(sh.Topics) {
				sh.Draft = append(sh.Draft, 0)
			}
		}
		k := key(r.UID, r.Day)
		if sh.done() != r.Completed || b.Sheets[k] != nil {
			return errors.New("противоречивые данные анкеты")
		}
		b.Sheets[k] = sh
	}
	for _, r := range tables["time_drafts"] {
		sh := b.Sheets[key(r.UID, r.Day)]
		if sh == nil {
			return errors.New("черновик без анкеты")
		}
		sh.Draft = r.Minutes
	}
	for _, r := range tables["report_revisions"] {
		sh := b.Sheets[key(r.UID, r.Day)]
		if sh == nil {
			return errors.New("версия без анкеты")
		}
		before, e := numbers(r.Old)
		if e != nil {
			return e
		}
		after, e := numbers(r.New)
		if e != nil {
			return e
		}
		sh.History = append(sh.History, Revision{r.At, before, after, false})
	}
	return b.check()
}
func (b *Bot) check() error {
	if e := b.Config.validate(); e != nil {
		return e
	}
	if b.Version != 1 || b.Users == nil || b.Bindings == nil || b.Sheets == nil || b.Overrides == nil || b.Runs == nil {
		return errors.New("неверный формат состояния")
	}
	for id, u := range b.Users {
		if id <= 0 || u == nil || u.KU < 0 || u.KU > 6 {
			return errors.New("неверный профиль")
		}
	}
	for k, t := range b.Overrides {
		if k < 1 || k > 6 || !validTopics(t) {
			return errors.New("неверная анкета")
		}
	}
	for k, s := range b.Sheets {
		if s == nil || s.ID <= 0 || k != key(s.ID, s.Day) || !validDay(s.Day) {
			return errors.New("неверная дата или ключ анкеты")
		}
		if s.KU == 0 && len(s.Form) > 0 && len(s.Answers) <= len(s.Form) && len(s.Topics) == 0 && len(s.Sent) == 0 {
			continue
		}
		if s.KU < 1 || s.KU > 6 || len(s.Form) > 0 || !validTopics(s.Topics) || len(s.Draft) != len(s.Topics) || sum(s.Draft) > 480 || slices.ContainsFunc(s.Draft, func(n int) bool { return n < 0 || n > 480 }) || s.done() && (!full(s.Sent) || len(s.Sent) != len(s.Topics)) {
			return fmt.Errorf("некорректный отчёт за %s", s.Day)
		}
	}
	return nil
}
func configJSON(c Config) ([]byte, error) { return json.MarshalIndent(c, "", "  ") }
