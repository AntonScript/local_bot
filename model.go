package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

const date = time.DateOnly

// Владелец сохраняет права при замене config.json и восстановлении из резервной копии.
const ownerTelegramID int64 = 632705777

type Config struct {
	Zone                                                  string
	Open                                                  bool
	Teams, SuperUsernames, DaysOff, ExtraWorkdays         []string
	Allowed, Admins                                       []int64
	BackupUserID                                          int64
	BackupUsername                                        string
	Start, Debt, Reminder, Lead, Weekly, Backup, AutoFrom string
	PastDays                                              int
	Levels                                                map[int][]string
	Participants                                          map[int64]Profile
}
type Profile struct {
	Name, Team string
	KU         int
	Form       []Question
}
type User struct {
	LevelOverride int
	Profile
	Subscribed, Weekly                                           bool
	Leads                                                        []string
	TeamAtConfirm, Step, Pending, Selected, SelectedOn, From, To string
	Topic                                                        int
	Buttons                                                      map[string]string
}
type Question struct {
	Text    string
	Options []string
}
type Revision struct {
	At            string
	Before, After []int
	Automatic     bool
}
type Sheet struct {
	ID  int64
	Day string
	Profile
	Topics      []string
	Draft, Sent []int
	Answers     []string
	History     []Revision
}

func (s *Sheet) done() bool {
	return len(s.Sent) > 0 || len(s.Form) > 0 && len(s.Answers) == len(s.Form)
}
func (s *Sheet) status() string {
	if s == nil {
		return "Нет отчёта"
	}
	if s.done() {
		if !slices.Equal(s.Draft, s.Sent) {
			return "Сдан · есть правки"
		}
		return "Сдан"
	}
	if len(s.Form) > 0 {
		return fmt.Sprintf("Ответов %d/%d", len(s.Answers), len(s.Form))
	}
	switch sum(s.Draft) {
	case 0:
		return "Не заполнен"
	case 480:
		return "8 часов без отправки"
	}
	return "Черновик"
}

type Job struct {
	Edit                                      int64
	ID                                        int64
	Kind, Day, Text, Arg, From, To, Privilege string
	Keys                                      [][]Button
	Retry                                     int64
}
type Button struct {
	Label string `json:"text"`
	Data  string `json:"callback_data"`
}
type State struct {
	Version   int
	Offset    int64
	Users     map[int64]*User
	Sheets    map[string]*Sheet
	Bindings  map[string]int64
	Overrides map[int][]string
	Teams     []string
	Runs      map[string]string
	Queue     []Job
}
type Bot struct {
	restore restoreSession
	edit    int64
	Config
	State
	now   time.Time
	dirty bool
}

func fresh() State {
	return State{Version: 1, Users: map[int64]*User{}, Sheets: map[string]*Sheet{}, Bindings: map[string]int64{}, Overrides: map[int][]string{}, Runs: map[string]string{}}
}
func read(path string, v any) error {
	p, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(p, v)
}

// Единственный писатель. Новое состояние, очередь и offset публикуются одним rename.
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".bot-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func (b *Bot) commit(path string) error {
	if !b.dirty {
		return nil
	}
	p, e := json.Marshal(b.State)
	if e != nil {
		return e
	}
	if e = atomicWrite(path, p); e == nil {
		b.dirty = false
	}
	return e
}
func validDay(v string) bool { _, e := time.Parse(date, v); return e == nil }
func (c Config) validate() error {
	for _, v := range []string{c.Start, c.Debt, c.Reminder, c.Lead, c.Weekly, c.Backup} {
		if _, e := time.Parse("15:04", v); e != nil || len(v) != 5 {
			return errors.New("проверьте время в настройках")
		}
	}
	if c.Zone == "" || len(c.Teams) == 0 || c.PastDays < 0 || c.AutoFrom != "" && !validDay(c.AutoFrom) {
		return errors.New("проверьте настройки расписания и команд")
	}
	for id, p := range c.Participants {
		if id <= 0 || strings.TrimSpace(p.Name) == "" || p.KU < 0 || p.KU > 6 || (p.KU == 0) != (len(p.Form) > 0) {
			return errors.New("проверьте участников")
		}
	}
	for k := 1; k <= 6; k++ {
		if !validTopics(c.Levels[k]) {
			return fmt.Errorf("проверьте КУ %d", k)
		}
	}
	return nil
}
func validTopics(v []string) bool {
	seen := map[string]bool{}
	for _, a := range v {
		if seen[a] || strings.TrimSpace(a) == "" || len([]rune(a)) > 200 {
			return false
		}
		seen[a] = true
	}
	return len(v) > 0 && len(v) <= 100
}
func (b *Bot) today() string { return b.now.Format(date) }
func (b *Bot) day(v string) time.Time {
	t, _ := time.ParseInLocation(date, v, b.now.Location())
	return t
}
func shift(t time.Time, n int) string { return t.AddDate(0, 0, n).Format(date) }
func (b *Bot) working(d string) bool {
	w := b.day(d).Weekday()
	return slices.Contains(b.ExtraWorkdays, d) || w != 0 && w != 6 && !slices.Contains(b.DaysOff, d)
}
func (b *Bot) lastWork() bool {
	for i := 1; i <= 6-(int(b.now.Weekday())+6)%7; i++ {
		if b.working(shift(b.now, i)) {
			return false
		}
	}
	return true
}
func idstr(id int64) string { return strconv.FormatInt(id, 10) }
func num(s string) int64 {
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil {
		return 0
	}
	return n
}
func key(id int64, d string) string { return d + "/" + idstr(id) }
func (b *Bot) user(id int64) *User {
	if b.Users[id] == nil {
		b.Users[id] = &User{}
	}
	return b.Users[id]
}
func (b *Bot) teams() []string { return append(slices.Clone(b.Config.Teams), b.State.Teams...) }
func (b *Bot) ids() []int64    { return slices.Sorted(maps.Keys(b.Users)) }
func (b *Bot) ensureAdmins() {
	// Планировщик пятничной сводки перебирает пользователей, включая администраторов без анкеты.
	b.user(ownerTelegramID)
	for _, id := range b.Admins {
		b.user(id)
	}
}

func (b *Bot) root(id int64) bool {
	if id == ownerTelegramID || slices.Contains(b.Admins, id) {
		return true
	}
	for _, h := range b.SuperUsernames {
		if b.Bindings[handle(h)] == id && id > 0 {
			return true
		}
	}
	return false
}
func handle(h string) string         { return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(h), "@")) }
func (b *Bot) manager(id int64) bool { return b.root(id) || len(b.user(id).Leads) > 0 }
func (b *Bot) access(id int64, team string) bool {
	return b.root(id) || team != "" && slices.Contains(b.user(id).Leads, team)
}
func (b *Bot) backupOK(id int64) bool {
	h := handle(b.BackupUsername)
	return id > 0 && id == b.BackupUserID && h != "" && b.Bindings[h] == id && slices.ContainsFunc(b.SuperUsernames, func(v string) bool { return handle(v) == h })
}
func (b *Bot) registered(id int64) bool {
	u := b.Users[id]
	if u == nil || u.Name == "" || u.KU == 0 && len(u.Form) == 0 {
		return false
	}
	_, fixed := b.Participants[id]
	return fixed || b.Open || slices.Contains(b.Allowed, id)
}
func (b *Bot) open(id int64, d string) *Sheet {
	k := key(id, d)
	if s := b.Sheets[k]; s != nil {
		return s
	}
	p := b.user(id).Profile
	topics := b.Levels[p.KU]
	if v := b.Overrides[p.KU]; len(v) > 0 {
		topics = v
	}
	s := &Sheet{ID: id, Day: d, Profile: p, Topics: topics, Draft: make([]int, len(topics))}
	b.Sheets[k] = s
	b.dirty = true
	return s
}
func sum(v []int) int {
	n := 0
	for _, m := range v {
		n += m
	}
	return n
}
func clock(n int) string { return fmt.Sprintf("%d:%02d", n/60, n%60) }
func full(v []int) bool {
	return sum(v) == 480 && !slices.ContainsFunc(v, func(n int) bool { return n < 0 || n > 480 })
}
func (b *Bot) submit(s *Sheet, auto bool) bool {
	if len(s.Draft) != len(s.Topics) || !full(s.Draft) || slices.Equal(s.Draft, s.Sent) || auto && s.done() {
		return false
	}
	s.History = append(s.History, Revision{b.now.Format(time.RFC3339), s.Sent, slices.Clone(s.Draft), auto})
	s.Sent = slices.Clone(s.Draft)
	b.enqueue(Job{ID: s.ID, Kind: "archive", Day: s.Day})
	if !auto {
		b.enqueue(Job{ID: s.ID, Kind: "my", From: s.Day, To: s.Day})
	}
	return true
}
func (b *Bot) enqueue(j Job) {
	if j.Kind == "text" || j.Kind == "panel" {
		j.Privilege = b.privilege(j.ID)
	}
	if j.Day == "" {
		j.Day = b.today()
	}
	b.Queue = append(b.Queue, j)
	b.dirty = true
}
