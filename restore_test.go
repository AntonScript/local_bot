package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func backupTransport(t *testing.T, raw []byte) Telegram {
	return Telegram{&http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		var data []byte
		switch r.URL.Path {
		case "/botfake/getFile":
			data = []byte(`{"ok":true,"result":{"file_path":"documents/file_1.json"}}`)
		case "/file/botfake/documents/file_1.json":
			data = raw
		default:
			t.Fatalf("неожиданный запрос %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}, "https://example.invalid/botfake/"}
}
func transfer(t *testing.T, b *Bot, tg Telegram, dir string, update int64, id int64, kind, value string) {
	t.Helper()
	var up Update
	up.ID = update
	m := &Message{From: Account{ID: id}, Date: b.now.Unix()}
	m.Chat.ID = id
	m.Chat.Type = "private"
	up.Message = m
	switch kind {
	case "text":
		m.Text = value
	case "doc":
		m.Document = &Document{ID: "F", Name: value}
	case "callback":
		data := fmt.Sprintf(`{"update_id":%d,"callback_query":{"data":%q,"from":{"id":%d},"message":{"chat":{"type":"private","id":%d},"message_id":88}}}`, update, value, id, id)
		up = Update{}
		if err := json.Unmarshal([]byte(data), &up); err != nil {
			t.Fatal(err)
		}
	}
	if e := b.acceptUpdate(context.Background(), tg, up, filepath.Join(dir, "config.json"), filepath.Join(dir, "state.json")); e != nil {
		t.Fatal(e)
	}
}
func actionKey(t *testing.T, b *Bot, id int64, action string) string {
	t.Helper()
	for k, a := range b.user(id).Buttons {
		if a == action {
			return k
		}
	}
	t.Fatalf("нет действия %s", action)
	return ""
}
func restoreFixture(t *testing.T) ([]byte, int64) {
	old := fixture(t)
	old.BackupUserID = 30
	old.SuperUsernames = []string{"boss"}
	old.BackupUsername = "boss"
	old.Bindings["boss"] = 30
	old.submit(filled(old, 1, old.today()), false)
	old.Offset = 9999
	data, e := json.Marshal(restoreImage{"local_bot", old.Config, old.State})
	if e != nil {
		t.Fatal(e)
	}
	return data, 30
}
func TestRestoreViaDocument(t *testing.T) {
	raw, id := restoreFixture(t)
	if p := os.Getenv("TEST_JAVA_SNAPSHOT"); p != "" {
		var e error
		raw, e = os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		id = 52
	}
	b := fixture(t)
	b.State = fresh()
	b.restore = restoreSession{owner: id, bootstrap: true}
	tg := backupTransport(t, raw)
	dir := t.TempDir()
	transfer(t, b, tg, dir, 1, id, "text", "/restore")
	transfer(t, b, tg, dir, 2, id, "doc", "backup.json")
	if len(b.Sheets) != 0 || b.restore.candidate == nil {
		t.Fatal("данные изменились до подтверждения или файл отклонён")
	}
	k := actionKey(t, b, id, "applyRestore")
	transfer(t, b, tg, dir, 3, 200, "callback", k)
	if len(b.Sheets) > 0 {
		t.Fatal("чужая кнопка")
	}
	transfer(t, b, tg, dir, 4, id, "callback", k)
	if b.Offset != 5 || len(b.Sheets) == 0 || len(b.Queue) != 1 || b.restore.bootstrap || !b.backupOK(id) {
		t.Fatal("неверное состояние после восстановления")
	}
	var disk Bot
	if read(filepath.Join(dir, "config.json"), &disk.Config) != nil || read(filepath.Join(dir, "state.json"), &disk.State) != nil || disk.check() != nil || disk.Offset != 5 {
		t.Fatal("повторное чтение")
	}
	transfer(t, b, tg, dir, 5, id, "callback", k)
	files, _ := filepath.Glob(filepath.Join(dir, "before-restore-*.json"))
	if len(files) != 1 {
		t.Fatal("число локальных копий", len(files))
	}
	if info, e := os.Stat(files[0]); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(e)
	}
}
func TestRestoreRejectsUnauthorizedInvalidExpiredOrCancelled(t *testing.T) {
	raw, id := restoreFixture(t)
	b := fixture(t)
	b.restore.owner = id
	dir := t.TempDir()
	tg := backupTransport(t, raw)
	filled(b, 1, b.today())
	transfer(t, b, Telegram{}, dir, 1, 2, "text", "/restore")
	transfer(t, b, Telegram{}, dir, 2, 2, "doc", "copy.json")
	transfer(t, b, Telegram{}, dir, 3, id, "doc", "copy.json")
	transfer(t, b, tg, dir, 4, id, "text", "/restore")
	transfer(t, b, Telegram{}, dir, 5, id, "doc", "copy.txt")
	transfer(t, b, backupTransport(t, []byte("{")), dir, 6, id, "doc", "copy.json")
	if b.restore.candidate != nil {
		t.Fatal()
	}
	transfer(t, b, tg, dir, 7, id, "doc", "copy.json")
	transfer(t, b, tg, dir, 8, id, "callback", actionKey(t, b, id, "cancelRestore"))
	if b.restore.candidate != nil {
		t.Fatal()
	}
	transfer(t, b, tg, dir, 9, id, "text", "/restore")
	transfer(t, b, tg, dir, 10, id, "doc", "copy.json")
	b.now = b.now.Add(11 * time.Minute)
	transfer(t, b, tg, dir, 11, id, "callback", actionKey(t, b, id, "applyRestore"))
	files, _ := os.ReadDir(dir)
	if len(files) != 0 || len(b.Sheets) != 1 {
		t.Fatal("изменения без согласия")
	}
}
func TestRecoverInterruptedRestore(t *testing.T) {
	raw, _ := restoreFixture(t)
	dir := t.TempDir()
	pending := filepath.Join(dir, "restore.pending")
	config := filepath.Join(dir, "config.json")
	state := filepath.Join(dir, "state.json")
	if e := atomicWrite(pending, raw); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if e := finishRestore(config, state); e != nil {
			t.Fatal(e)
		}
	}
	var restored State
	if e := read(state, &restored); e != nil || len(restored.Sheets) != 1 {
		t.Fatal(e)
	}
}
