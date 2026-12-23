package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Доступ задаётся только на сервере. Содержимое файла не даёт прав на восстановление.
type restoreSession struct {
	bootstrap bool
	owner     int64
	until     time.Time
	candidate *Bot
}
type Document struct {
	ID   string `json:"file_id"`
	Name string `json:"file_name"`
	Size int64  `json:"file_size"`
}

const maxBackup = 16 << 20

// Telegram возвращает относительный путь. Хост и токен берём только из настроенного API.
func (t Telegram) fileURL(path string) (string, error) {
	base, err := url.Parse(t.url)
	if err != nil || base.Scheme != "https" || base.Host == "" || !strings.HasPrefix(base.Path, "/bot") {
		return "", errors.New("неверный адрес API Telegram")
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\\r\n\x00") {
			return "", errors.New("Telegram вернул некорректный путь документа")
		}
	}
	base.Path = "/file" + base.Path + path
	return base.String(), nil
}

func (t Telegram) download(ctx context.Context, doc Document) ([]byte, error) {
	if doc.ID == "" {
		return nil, errors.New("отсутствует идентификатор документа")
	}
	if doc.Size < 0 || doc.Size > maxBackup {
		return nil, errors.New("лимит документа 16 МиБ")
	}
	if doc.Name != "" && !strings.HasSuffix(strings.ToLower(strings.TrimSpace(doc.Name)), ".json") {
		return nil, errors.New("прикрепите исходный файл .json как документ")
	}
	var file struct {
		Path string `json:"file_path"`
	}
	if e := t.call(ctx, "getFile", map[string]any{"file_id": doc.ID}, nil, &file); e != nil {
		var code apiError
		if errors.As(e, &code) {
			return nil, fmt.Errorf("Telegram getFile вернул HTTP %d", code)
		}
		return nil, errors.New("не удалось получить адрес файла через Telegram getFile")
	}
	addr, e := t.fileURL(file.Path)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if e != nil {
		return nil, errors.New("ошибка запроса файла")
	}
	resp, e := t.client.Do(req)
	if e != nil {
		return nil, errors.New("ошибка соединения при скачивании документа из Telegram")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("скачивание документа из Telegram вернуло HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBackup {
		return nil, errors.New("лимит документа 16 МиБ")
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, maxBackup+1))
	if e != nil || len(raw) == 0 {
		return nil, errors.New("не удалось прочитать файл из Telegram")
	}
	if len(raw) > maxBackup {
		return nil, errors.New("лимит документа 16 МиБ")
	}
	if doc.Size > 0 && int64(len(raw)) != doc.Size {
		return nil, errors.New("размер скачанного файла не совпадает с заявленным")
	}
	return raw, nil
}
func (b *Bot) restoreAllowed(id int64) bool { return id > 0 && id == b.restore.owner }
func (b *Bot) requestRestore(id int64) {
	if !b.restoreAllowed(id) {
		b.denied(id)
		return
	}
	b.restore.candidate = nil
	b.restore.until = b.now.Add(10 * time.Minute)
	b.panel(id, "Пришлите JSON-бэкап документом до 16 МиБ в течение 10 минут. Загружайте только собственную копию. Сначала покажу состав данных.", Button{"Отмена", "cancelRestore"})
}
func (b *Bot) cancelRestore() {
	b.restore.candidate = nil
	b.restore.until = time.Time{}
}
func (b *Bot) preview(ctx context.Context, t Telegram, id int64, doc Document) {
	if !b.restoreAllowed(id) {
		return
	}
	b.user(id)
	if !b.now.Before(b.restore.until) {
		b.say(id, "Сначала отправьте /restore, затем прикрепите JSON в течение 10 минут.")
		return
	}
	b.restore.candidate = nil
	reject := func(reason string) {
		b.say(id, "Копия не принята — "+reason+". Данные не изменены.")
	}
	data, e := t.download(ctx, doc)
	if e != nil {
		reject(e.Error())
		return
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	var header struct {
		Format  string
		Version int
		Tables  map[string]json.RawMessage
	}
	if json.Unmarshal(data, &header) != nil {
		reject("файл не содержит корректный JSON бэкапа")
		return
	}
	switch header.Format {
	case "survey-bot":
		if header.Version != 3 {
			reject("для импорта нужна версия 3 Java-бота")
			return
		}
		for _, k := range []string{"user_profiles", "sessions", "subscribers", "report_revisions", "time_drafts", "super_bindings", "team_admins", "user_teams", "weekly_reminders", "form_overrides", "configured_levels", "report_edit_grants", "custom_teams"} {
			v := header.Tables[k]
			if len(v) == 0 || v[0] != '[' {
				reject("отсутствует или повреждена таблица " + k)
				return
			}
		}
	case "local_bot":
	default:
		reject("неизвестный формат копии")
		return
	}
	var next Bot
	if e = next.decodeBackup(data); e != nil {
		var typeError *json.UnmarshalTypeError
		if errors.As(e, &typeError) {
			reject("неверный тип поля JSON")
			return
		}
		reject(e.Error())
		return
	}
	if _, e = time.LoadLocation(next.Zone); e != nil {
		reject("не удалось определить часовой пояс из копии")
		return
	}
	if !next.backupOK(id) {
		reject("получатель или привязка имени в копии не совпадает с вашим аккаунтом")
		return
	}
	next.Queue = nil
	for _, u := range next.Users {
		u.Buttons = nil
		u.Pending = ""
		u.Step = ""
		u.SelectedOn = ""
		u.Topic = 0
	}
	next.ensureAdmins()
	b.restore.candidate = &next
	count := 0
	latest := ""
	for _, s := range next.Sheets {
		if s.done() {
			count++
		}
		if s.Day > latest {
			latest = s.Day
		}
	}
	b.panel(id, fmt.Sprintf("В копии профилей %d, анкет %d, отправлено %d. Последняя дата анкет — %s.\n\nЗаменить текущие настройки, права, профили и %d анкет? Очередь сообщений будет сброшена. Сохраню предыдущую версию на сервере.", len(next.Users), len(next.Sheets), count, latest, len(b.Sheets)), Button{"Восстановить из копии", "applyRestore"}, Button{"Отмена", "cancelRestore"})
}

type restoreImage struct {
	Format string
	Config Config
	State  State
}

func (b *Bot) applyRestore(id int64, config, path string) error {
	next := b.restore.candidate
	if !b.restoreAllowed(id) || next == nil || !b.now.Before(b.restore.until) || !next.backupOK(id) {
		b.say(id, "Запрос устарел. Используйте /restore.")
		return nil
	}
	dir := filepath.Dir(path)
	backup, e := json.Marshal(restoreImage{"local_bot", b.Config, b.State})
	if e != nil {
		return e
	}
	name := fmt.Sprintf("before-restore-%d-%d.json", b.now.UnixNano(), b.Offset)
	if e = atomicWrite(filepath.Join(dir, name), backup); e != nil {
		return e
	}
	next.Offset = b.Offset
	loc, e := time.LoadLocation(next.Zone)
	if e != nil {
		return e
	}
	next.now = b.now.In(loc)
	next.restore.owner = b.restore.owner
	next.say(id, "Восстановление завершено. Проверить данные — /menu. Предыдущая версия сохранена в "+name)
	pending, e := json.Marshal(restoreImage{"local_bot", next.Config, next.State})
	if e != nil {
		return e
	}
	if e = atomicWrite(filepath.Join(dir, "restore.pending"), pending); e != nil {
		return e
	}
	if e = finishRestore(config, path); e != nil {
		return e
	}
	*b = *next
	return nil
}

// После сбоя между двумя переименованиями завершаем ту же операцию до начала опроса Telegram.
func finishRestore(config, path string) error {
	file := filepath.Join(filepath.Dir(path), "restore.pending")
	var img restoreImage
	if e := read(file, &img); os.IsNotExist(e) {
		return nil
	} else if e != nil {
		return e
	}
	b := Bot{Config: img.Config, State: img.State, dirty: true}
	if e := b.check(); e != nil {
		return e
	}
	data, e := configJSON(b.Config)
	if e != nil {
		return e
	}
	if e = atomicWrite(config, data); e != nil {
		return e
	}
	if e = b.commit(path); e != nil {
		return e
	}
	return os.Remove(file)
}
