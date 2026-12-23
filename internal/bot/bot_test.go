package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) *Bot {
	t.Helper()
	b := &Bot{State: fresh()}
	if e := read("../../config.example.json", &b.Config); e != nil {
		t.Fatal(e)
	}
	loc, e := time.LoadLocation(b.Zone)
	if e != nil {
		t.Fatal(e)
	}
	b.now = time.Date(2026, 12, 21, 9, 0, 0, 0, loc)
	b.AutoFrom = b.today()
	b.Levels[1] = []string{"Задачи", "Встречи"}
	b.Admins = []int64{30}
	b.Users[1] = &User{Profile: Profile{Name: "Первый", Team: "Разработка", KU: 1}, Subscribed: true}
	b.Users[2] = &User{Profile: Profile{Name: "Второй", Team: "Тестирование", KU: 1}, Subscribed: true}
	b.Users[3] = &User{Leads: []string{"Разработка"}, Subscribed: true}
	b.user(30)
	if e = b.check(); e != nil {
		t.Fatal(e)
	}
	return b
}
func press(t *testing.T, b *Bot, id int64, action string) string {
	t.Helper()
	for k, v := range b.user(id).Buttons {
		if v == action {
			b.callback(id, k)
			return k
		}
	}
	t.Fatalf("Нет действия %q среди %v", action, b.user(id).Buttons)
	return ""
}
func filled(b *Bot, id int64, d string) *Sheet {
	s := b.open(id, d)
	s.Draft = []int{360, 120}
	return s
}
func TestRegistrationAndManualSubmit(t *testing.T) {
	b := fixture(t)
	b.input(8, "/start")
	b.input(8, "А. И.")
	if b.registered(8) {
		t.Fatal()
	}
	b.input(8, "Примеров Иван Сергеевич")
	press(t, b, 8, "value 1")
	press(t, b, 8, "value Разработка")
	press(t, b, 8, "/survey")
	press(t, b, 8, "pick 0")
	b.input(8, "6 ч")
	press(t, b, 8, "pick 1")
	b.input(8, "121")
	s := b.Sheets[key(8, b.today())]
	if sum(s.Draft) != 360 {
		t.Fatal(s)
	}
	press(t, b, 8, "time +120")
	key := press(t, b, 8, "submit")
	b.callback(8, key)
	if !s.done() || !slices.Equal(s.Sent, []int{360, 120}) || len(s.History) != 1 {
		t.Fatal(s)
	}
	b.input(8, "/survey")
	press(t, b, 8, "pick 1")
	b.input(8, "1:00")
	press(t, b, 8, "pick 0")
	b.input(8, "+1:00")
	if s.Sent[0] != 360 {
		t.Fatal("неотправленная правка попала в отчёт")
	}
	press(t, b, 8, "restore")
	if !slices.Equal(s.Sent, s.Draft) {
		t.Fatal(s)
	}
}
func TestMinutes(t *testing.T) {
	for v, n := range map[string]int{"01:30": 90, "0:60": -1, "+10": -1, "2 часа 5 минут": 125, "90 мин": 90, "-1": -1, "8ч": 480, "": -1} {
		if minutes(v) != n {
			t.Errorf("%s", v)
		}
	}
}
func TestAutoSubmit(t *testing.T) {
	b := fixture(t)
	old := filled(b, 1, shift(b.now, -1))
	a := filled(b, 1, b.today())
	p := filled(b, 2, b.today())
	p.Draft[1]--
	b.schedule()
	if a.done() {
		t.Fatal()
	}
	z := filled(b, 1, shift(b.now, 2))
	previous := filled(b, 2, shift(b.now, 2))
	b.submit(previous, false)
	previous.Draft = []int{400, 80}
	b.now = b.now.AddDate(0, 0, 6)
	today := filled(b, 1, b.today())
	b.schedule()
	b.schedule()
	if old.done() || !a.done() || !z.done() || p.done() || today.done() || len(a.History) != 1 || !a.History[0].Automatic || previous.Sent[0] != 360 {
		t.Fatal("неверный автоприём")
	}
}
func TestDisabledAndStale(t *testing.T) {
	b := fixture(t)
	b.AutoFrom = ""
	s := filled(b, 1, b.today())
	b.input(1, "/survey")
	b.now = b.now.AddDate(0, 0, 1)
	press(t, b, 1, "submit")
	b.schedule()
	if s.done() || b.canEdit(1, s.Day) {
		t.Fatal()
	}
	b.PastDays = 1
	if !b.canEdit(1, s.Day) {
		t.Fatal()
	}
	b.PastDays = 0
	b.user(1).From = s.Day
	b.user(1).To = s.Day
	if b.canEdit(1, s.Day) {
		t.Fatal()
	}
}
func TestRepeatByName(t *testing.T) {
	b := fixture(t)
	p := filled(b, 1, b.today())
	b.submit(p, false)
	b.now = b.now.AddDate(0, 0, 1)
	b.Levels[1] = []string{"Встречи", "Задачи"}
	b.input(1, "/survey")
	press(t, b, 1, "copy "+p.Day)
	s := b.Sheets[key(1, b.today())]
	if !slices.Equal(s.Draft, []int{120, 360}) || s.done() {
		t.Fatal(s)
	}
}
func TestScopesAndRevocation(t *testing.T) {
	b := fixture(t)
	for _, n := range []int64{1, 2} {
		b.submit(filled(b, n, b.today()), false)
	}
	data := string(b.csv(Job{ID: 1, Kind: "stats"}))
	if strings.Contains(data, "Первый") || strings.Contains(data, "Разработка") || !strings.Contains(data, "720") {
		t.Fatal(data)
	}
	j := Job{ID: 3, Kind: "team_people"}
	data = string(b.csv(j))
	if strings.Contains(data, "Второй") || !strings.Contains(data, "Первый") {
		t.Fatal(data)
	}
	if b.permitted(Job{ID: 3, Kind: "export"}) || b.permitted(Job{ID: 1, Kind: "charts", Arg: "people"}) {
		t.Fatal()
	}
	b.input(3, "/move 1 Тестирование")
	b.Users[3].Leads = nil
	press(t, b, 3, "confirm /move 1 Тестирование")
	d, e := b.prepare(j, t.TempDir())
	if e != nil || len(d.Data) > 0 || b.Users[1].Team != "Разработка" {
		t.Fatal()
	}
}
func TestRoleAndFormManagement(t *testing.T) {
	b := fixture(t)
	s := b.open(1, b.today())
	for _, v := range []string{"/grant 1 Тестирование", "/addteam Новая", "/setform 1\nАнализ\nРазработка", "/ku 2 3"} {
		b.input(30, v)
		press(t, b, 30, "confirm "+v)
	}
	if !b.access(1, "Тестирование") || !slices.Contains(b.teams(), "Новая") || s.Topics[0] != "Задачи" || b.Overrides[1][0] != "Анализ" || b.Users[2].KU != 3 {
		t.Fatal()
	}
}
func TestAnonymousPDF(t *testing.T) {
	b := fixture(t)
	b.submit(filled(b, 1, b.today()), false)
	p, e := b.pdf(Job{ID: 2, Kind: "charts"})
	if e != nil || !bytes.HasPrefix(p, []byte("%PDF")) {
		t.Fatal(e)
	}
	if path := os.Getenv("BOT_TEST_PDF"); path != "" {
		if e = os.WriteFile(path, p, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
func TestBackups(t *testing.T) {
	b := fixture(t)
	b.SuperUsernames = []string{"boss"}
	b.BackupUsername = "boss"
	b.BackupUserID = 30
	b.Bindings["boss"] = 30
	b.now = b.now.AddDate(0, 0, 6).Add(6 * time.Hour)
	b.schedule()
	if len(b.Queue) != 1 || b.Queue[0].Kind != "backup" {
		t.Fatal(b.Queue)
	}
	d, e := b.prepare(b.Queue[0], t.TempDir())
	if e != nil || len(d.Data) == 0 {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "copy.json")
	if e = atomicWrite(path, d.Data); e != nil {
		t.Fatal(e)
	}
	var restored Bot
	if e = restored.importBackup(path); e != nil || len(restored.Queue) > 0 || !restored.backupOK(30) {
		t.Fatal(e)
	}
	b.Bindings["boss"] = 2
	d, _ = b.prepare(b.Queue[0], t.TempDir())
	if d.Data != nil {
		t.Fatal()
	}
}
func TestSchedule(t *testing.T) {
	b := fixture(t)
	b.user(1).Weekly = true
	b.now = b.now.Add(8 * time.Hour)
	b.schedule()
	if b.Sheets[key(1, b.today())] == nil {
		t.Fatal()
	}
	for _, j := range b.Queue {
		if j.ID == 1 {
			t.Fatal(j)
		}
	}
	b.now = b.now.AddDate(0, 0, 4).Add(2 * time.Hour)
	b.schedule()
	count := len(b.Queue)
	b.schedule()
	if count != len(b.Queue) || !slices.ContainsFunc(b.Queue, func(j Job) bool { return j.Kind == "weekly" && j.ID == 3 }) {
		t.Fatal()
	}
	j := Job{ID: 1, Kind: "reminder", Day: b.today()}
	d, _ := b.prepare(j, "")
	if d.Text == "" {
		t.Fatal()
	}
	b.submit(filled(b, 1, b.today()), false)
	d, _ = b.prepare(j, "")
	if d.Text != "" {
		t.Fatal()
	}
}
func TestPrivateAndCursor(t *testing.T) {
	b := fixture(t)
	m := &Message{From: Account{ID: 1}, Text: "/stop", Date: b.now.Unix()}
	m.Chat.Type = "private"
	m.Chat.ID = 2
	b.receive(Update{ID: 100, Message: m})
	m.Chat.ID = 1
	b.receive(Update{ID: 100, Message: m})
	if !b.Users[1].Subscribed {
		t.Fatal()
	}
	b.receive(Update{ID: 101, Message: m})
	if b.Users[1].Subscribed || b.Offset != 102 {
		t.Fatal()
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if e := b.commit(path); e != nil {
		t.Fatal(e)
	}
	var state State
	if e := read(path, &state); e != nil || state.Offset != 102 || len(state.Queue) == 0 {
		t.Fatal(e)
	}
}

type fakeSender struct {
	err   error
	calls int
}

func (f *fakeSender) send(context.Context, int64, Delivery) error { f.calls++; return f.err }
func TestRetry(t *testing.T) {
	b := fixture(t)
	f := &fakeSender{err: errors.New("offline")}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	b.say(1, "Проверка")
	for range 2 {
		if e := b.flush(context.Background(), f, dir, path); e != nil {
			t.Fatal(e)
		}
	}
	if f.calls != 1 || len(b.Queue) != 1 {
		t.Fatal()
	}
	b.now = b.now.Add(time.Minute)
	f.err = nil
	if e := b.flush(context.Background(), f, dir, path); e != nil || len(b.Queue) != 0 || f.calls != 2 {
		t.Fatal(e)
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTelegramWire(t *testing.T) {
	transport := fakeTransport(func(r *http.Request) (*http.Response, error) {
		if e := r.ParseMultipartForm(4096); e != nil || r.FormValue("chat_id") != "1" || !strings.Contains(r.FormValue("reply_markup"), "callback_data") {
			t.Fatal(e)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`))}, nil
	})
	tg := Telegram{&http.Client{Transport: transport}, "https://example.invalid/"}
	if e := tg.send(context.Background(), 1, Delivery{Text: "Меню", Keys: [][]Button{{{"Открыть", "k"}}}}); e != nil {
		t.Fatal(e)
	}
	var u Update
	if e := json.Unmarshal([]byte(`{"update_id":123,"callback_query":{"data":"k","from":{"id":1},"message":{"chat":{"type":"private","id":1},"message_id":88}}}`), &u); e != nil {
		t.Fatal(e)
	}
	b := fixture(t)
	b.user(1).Buttons = map[string]string{"k": "/stop"}
	b.receive(u)
	if b.user(1).Subscribed {
		t.Fatal()
	}
}

func TestLegacyImport(t *testing.T) {
	const fixture = `{"format":"survey-bot","version":3,
 "survey":{"zone":"Europe/Ulyanovsk","time":"09:00:00","debtReminderTime":"11:00","reminderTime":"17:00","leadReminderTime":"18:30","weeklyReportTime":"19:00","backupTime":"14:00",
 "teams":["Разработка"],"allowedUsers":[101],"levels":{"1":{"categories":["Код"]},"2":{"categories":["Код"]},"3":{"categories":["Код"]},"4":{"categories":["Код"]},"5":{"categories":["Код"]},"6":{"categories":["Код"]}}},
 "tables":{"user_profiles":[{"uid":101,"full_name":"Участник","ku":1}],"subscribers":[{"uid":101}],"weekly_reminders":[{"uid":101}],
 "user_teams":[{"uid":101,"team":"Разработка"}],"team_admins":[{"uid":101,"team":"Разработка"}],
 "sessions":[{"uid":101,"work_day":"2026-12-21","participant":"Участник","team":"Разработка","questionnaire":{"ku":1,"questions":[{"text":"Код"}]},"replies":["480"],"completed":true}],
 "time_drafts":[{"uid":101,"work_day":"2026-12-21","minutes":[270]}],
 "report_revisions":[{"uid":101,"work_day":"2026-12-21","old_replies":[],"new_replies":["480"]}]}}`
	path := filepath.Join(t.TempDir(), "java.json")
	if e := atomicWrite(path, []byte(fixture)); e != nil {
		t.Fatal(e)
	}
	var b Bot
	if e := b.importBackup(path); e != nil {
		t.Fatal(e)
	}
	s := b.Sheets[key(101, "2026-12-21")]
	if !b.registered(101) || !b.manager(101) || !b.Users[101].Weekly || s.Draft[0] != 270 || s.Sent[0] != 480 || len(s.History) != 1 {
		t.Fatal()
	}
	if e := atomicWrite(path, []byte(strings.Replace(fixture, "480", "460", 1))); e != nil {
		t.Fatal(e)
	}
	if b.importBackup(path) == nil {
		t.Fatal("неверная сумма принята")
	}
}
func TestPeriodsAndArchive(t *testing.T) {
	b := fixture(t)
	b.submit(filled(b, 1, b.today()), false)
	b.submit(filled(b, 1, shift(b.now, -3)), false)
	p := b.csv(Job{ID: 1, Kind: "my"})
	if bytes.Count(p, []byte("\n\n")) != 1 {
		t.Fatal(string(p))
	}
	dir := t.TempDir()
	if _, e := b.prepare(b.Queue[0], dir); e != nil {
		t.Fatal(e)
	}
	if info, e := os.Stat(filepath.Join(dir, "archive", b.today(), "1.csv")); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(e)
	}
	b.period(1, "/my")
	press(t, b, 1, "weeks 2026-12-01 /my")
	press(t, b, 1, "report /my |2026-12-21 2026-12-27")
	if rows := b.rows(b.Queue[len(b.Queue)-1]); len(rows) != 1 || rows[0].Day != b.today() {
		t.Fatal(rows)
	}
}
func TestPastGrants(t *testing.T) {
	b := fixture(t)
	b.PastDays = 1
	day := shift(b.now, -7)
	if b.canEdit(1, day) {
		t.Fatal()
	}
	cmd := "/allow 1 " + day + " " + day
	b.input(30, cmd)
	press(t, b, 30, "confirm "+cmd)
	b.input(1, "/dates")
	press(t, b, 1, "day "+day)
	press(t, b, 1, "pick 0")
	b.input(30, "/deny 1")
	press(t, b, 30, "confirm /deny 1")
	b.input(1, "480")
	if sum(b.Sheets[key(1, day)].Draft) != 0 {
		t.Fatal()
	}
}
func TestOrdinarySurvey(t *testing.T) {
	b := fixture(t)
	b.user(2).KU = 0
	b.user(2).Form = []Question{{"Оценка", []string{"Хорошо", "Плохо"}}, {"Комментарий", nil}}
	b.input(2, "/survey")
	b.input(2, "неверно")
	press(t, b, 2, "answer Хорошо")
	b.input(2, "ответ")
	if len(b.rows(Job{ID: 2, Kind: "my"})) != 1 || len(b.rows(Job{ID: 2, Kind: "stats"})) != 0 {
		t.Fatal()
	}
}
func TestWeeklyAndDebt(t *testing.T) {
	b := fixture(t)
	b.PastDays = 7
	b.ExtraWorkdays = []string{shift(b.now, 5)}
	b.user(1).Weekly = true
	b.open(1, b.today())
	b.now = b.now.AddDate(0, 0, 4).Add(8 * time.Hour)
	if b.personal(1) {
		t.Fatal()
	}
	b.now = b.now.AddDate(0, 0, 1)
	b.schedule()
	if !b.personal(1) {
		t.Fatal()
	}
	j := Job{ID: 1, Day: b.today(), Kind: "debt"}
	d, _ := b.prepare(j, "")
	if !strings.Contains(d.Text, "2026-12-21") {
		t.Fatal(d)
	}
	b.input(1, "/stop")
	d, _ = b.prepare(j, "")
	if d.Text != "" {
		t.Fatal()
	}
}
func TestWeeklyComparison(t *testing.T) {
	b := fixture(t)
	p := filled(b, 1, shift(b.now, -7))
	p.Draft = []int{120, 360}
	b.submit(p, false)
	b.submit(filled(b, 1, b.today()), false)
	b.submit(filled(b, 2, b.today()), false)
	j := Job{ID: 3, Kind: "weekly", From: b.today(), To: shift(b.now, 4)}
	rows := b.rows(j)
	if len(rows) != 1 {
		t.Fatal()
	}
	delta := changes(rows, []*Sheet{p})
	if len(delta) != 2 || !strings.Contains(strings.Join(delta, " "), "50.0") {
		t.Fatal(delta)
	}
	pdf, e := b.pdf(j)
	if e != nil || len(pdf) == 0 {
		t.Fatal(e)
	}
	if path := os.Getenv("BOT_TEST_PDF"); path != "" {
		if e = os.WriteFile(path+".weekly.pdf", pdf, 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestOwnerAccessWithoutConfigAndAfterRestore(t *testing.T) {
	t.Setenv("RESTORE_USER_ID", "")
	b := fixture(t)
	b.restore = restoreSession{bootstrap: true, owner: restoreOwner()}
	transfer(t, b, Telegram{}, t.TempDir(), 1, ownerTelegramID, "text", "/restore")
	if !b.now.Before(b.restore.until) || !b.root(ownerTelegramID) || b.root(1) {
		t.Fatal("неверные права владельца")
	}
	raw, _ := restoreFixture(t)
	var restored Bot
	if e := restored.decodeBackup(raw); e != nil {
		t.Fatal(e)
	}
	restored.ensureAdmins()
	if !restored.root(ownerTelegramID) || !restored.root(30) || restored.root(1) || restored.Users[ownerTelegramID] == nil {
		t.Fatal("неверные права после восстановления")
	}
	restored.input(ownerTelegramID, "/admin")
	actionKey(t, &restored, ownerTelegramID, "/addteam")
	t.Setenv("RESTORE_USER_ID", "0")
	if restoreOwner() != 0 || !restored.root(ownerTelegramID) {
		t.Fatal("отключение восстановления изменило права")
	}
	t.Setenv("RESTORE_USER_ID", "1")
	if restoreOwner() != 1 || restored.root(1) {
		t.Fatal("получатель получил права администратора")
	}
}
