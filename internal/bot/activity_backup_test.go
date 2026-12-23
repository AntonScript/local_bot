package bot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withBackup(t *testing.T) *Bot {
	t.Helper()
	b := fixture(t)
	b.SuperUsernames = []string{"boss"}
	b.BackupUsername = "boss"
	b.BackupUserID = 30
	b.Bindings["boss"] = 30
	return b
}

type backupSink struct {
	files     []Delivery
	recipient int64
	fail      bool
}

func (s *backupSink) send(_ context.Context, id int64, d Delivery) error {
	if !strings.HasSuffix(d.File, ".json") {
		return nil
	}
	if s.fail {
		return apiError(503)
	}
	s.recipient = id
	s.files = append(s.files, d)
	return nil
}
func (s *backupSink) flush(t *testing.T, b *Bot, dir string) {
	t.Helper()
	if err := b.flush(context.Background(), s, dir, filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
}
func TestActivityBackupDebouncesAcrossUsersAndRestarts(t *testing.T) {
	b := withBackup(t)
	dir := t.TempDir()
	sink := &backupSink{}
	transfer(t, b, Telegram{}, dir, 1, 1, "text", "/survey")
	b.now = b.now.Add(4 * time.Minute)
	transfer(t, b, Telegram{}, dir, 2, 1, "callback", actionKey(t, b, 1, "pick 0"))
	b.now = b.now.Add(time.Minute)
	sink.flush(t, b, dir)
	if len(sink.files) != 0 {
		t.Fatal("кнопка не продлила ожидание")
	}
	transfer(t, b, Telegram{}, dir, 3, 1, "text", "90")
	b.now = b.now.Add(4 * time.Minute)
	transfer(t, b, Telegram{}, dir, 4, 2, "text", "/reminders")
	transfer(t, b, Telegram{}, dir, 5, 2, "callback", actionKey(t, b, 2, "weekly on"))
	path := filepath.Join(dir, "state.json")
	if err := b.commit(path); err != nil {
		t.Fatal(err)
	}
	var saved State
	if err := read(path, &saved); err != nil {
		t.Fatal(err)
	}
	b.State = saved
	b.now = b.now.Add(5*time.Minute - time.Second)
	transfer(t, b, Telegram{}, dir, 5, 2, "text", "/start")
	transfer(t, b, Telegram{}, dir, 6, 2, "callback", "expired")
	sink.flush(t, b, dir)
	if len(sink.files) != 0 || len(b.Queue) != 1 || b.pollTimeout(b.now) != 1 {
		t.Fatal("ожидалась ровно одна отложенная копия")
	}
	b.now = b.now.Add(time.Second)
	sink.flush(t, b, dir)
	sink.flush(t, b, dir)
	if len(sink.files) != 1 || sink.recipient != 30 {
		t.Fatal("неверное количество или адресат")
	}
	var img restoreImage
	if err := json.Unmarshal(sink.files[0].Data, &img); err != nil {
		t.Fatal(err)
	}
	if img.State.Sheets[key(1, b.today())].Draft[0] != 90 || !img.State.Users[2].Weekly || len(img.State.Queue) > 0 {
		t.Fatal("неактуальная копия")
	}
	transfer(t, b, Telegram{}, dir, 7, 1, "text", "/stop")
	b.now = b.now.Add(5 * time.Minute)
	sink.flush(t, b, dir)
	if len(sink.files) != 2 || sink.files[0].File == sink.files[1].File {
		t.Fatal("новая серия должна дать отдельный файл")
	}
}
func TestActivityBackupMergesDailyAndRetries(t *testing.T) {
	b := withBackup(t)
	b.now = b.now.Add(4*time.Hour + 58*time.Minute)
	dir := t.TempDir()
	sink := &backupSink{}
	b.input(1, "/menu")
	b.now = b.now.Add(2 * time.Minute)
	b.schedule()
	sink.flush(t, b, dir)
	if len(sink.files) != 0 || len(b.Queue) != 1 || b.Runs["backup"] != b.today() {
		t.Fatal("совпадение с ежедневной копией")
	}
	b.now = b.now.Add(3 * time.Minute)
	sink.fail = true
	sink.flush(t, b, dir)
	b.input(2, "/stop")
	sink.fail = false
	b.now = b.now.Add(15 * time.Minute)
	b.schedule()
	sink.flush(t, b, dir)
	if len(sink.files) != 1 || len(b.Queue) != 0 {
		t.Fatal("повторная попытка продублировала файл")
	}
}
func TestActivityBackupCrossesMidnightAndRechecksAccess(t *testing.T) {
	b := withBackup(t)
	dir := t.TempDir()
	sink := &backupSink{}
	b.now = b.now.Add(14*time.Hour + 58*time.Minute)
	b.input(1, "/menu")
	b.now = b.now.Add(6 * time.Minute)
	sink.flush(t, b, dir)
	if len(sink.files) != 1 || !strings.Contains(sink.files[0].File, b.today()) {
		t.Fatal("потеряна копия после полуночи")
	}
	b.input(1, "/survey")
	delete(b.Bindings, "boss")
	b.now = b.now.Add(5 * time.Minute)
	sink.flush(t, b, dir)
	if len(sink.files) != 1 || len(b.Queue) != 0 {
		t.Fatal("нет прав на доставку")
	}
}
