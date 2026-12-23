package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"time"
)

type Account struct {
	ID       int64
	Username string
	Bot      bool `json:"is_bot"`
}
type Message struct {
	Document *Document
	From     Account
	Chat     struct {
		ID   int64
		Type string
	}
	ID   int64 `json:"message_id"`
	Text string
	Date int64
}
type Update struct {
	ID       int64 `json:"update_id"`
	Message  *Message
	Callback *struct {
		ID, Data string
		From     Account
		Message  *Message
	} `json:"callback_query"`
}

func (b *Bot) receive(up Update) {
	b.acceptUpdate(context.Background(), Telegram{}, up, "", "")
}
func (b *Bot) acceptUpdate(ctx context.Context, t Telegram, up Update, config, path string) error {
	if up.ID < b.Offset {
		return nil
	}
	b.Offset = up.ID + 1
	b.dirty = true
	m := up.Message
	var a Account
	if q := up.Callback; q != nil {
		m = q.Message
		a = q.From
	} else if m != nil {
		a = m.From
	}
	if m == nil || a.ID <= 0 || a.Bot || m.Chat.Type != "private" || m.Chat.ID != a.ID {
		return nil
	}
	if b.restore.bootstrap && !b.restoreAllowed(a.ID) {
		return nil
	}
	if up.Callback != nil {
		if m.ID > 0 {
			if b.restoreAllowed(a.ID) && b.user(a.ID).Buttons[up.Callback.Data] == "applyRestore" {
				return b.applyRestore(a.ID, config, path)
			}
			b.edit = m.ID
			b.callback(a.ID, up.Callback.Data)
			b.edit = 0
		}
		return nil
	}
	if m.Document != nil {
		b.preview(ctx, t, a.ID, *m.Document)
		return nil
	}
	if m.Text == "" {
		return nil
	}
	if b.restore.bootstrap {
		// До восстановления профиль владельца ещё не загружен из копии.
		b.user(a.ID)
		command, _, _ := strings.Cut(strings.TrimSpace(m.Text), "@")
		switch command {
		case "/restore":
			b.requestRestore(a.ID)
		case "/id":
			b.say(a.ID, idstr(a.ID))
		default:
			b.say(a.ID, "Бот запущен. Для переноса данных отправьте /restore, затем прикрепите JSON-бэкап.")
		}
		return nil
	}
	if b.restoreAllowed(a.ID) {
		b.cancelRestore()
	}
	h := handle(a.Username)
	if h != "" && b.Bindings[h] == 0 && slices.ContainsFunc(b.SuperUsernames, func(v string) bool { return handle(v) == h }) {
		b.Bindings[h] = a.ID
	}
	if time.Unix(m.Date, 0).In(b.now.Location()).Format(date) != b.today() && !strings.HasPrefix(m.Text, "/") {
		b.say(a.ID, "Сообщение за прошлый день. Откройте /survey.")
		return nil
	}
	b.input(a.ID, m.Text)
	return nil
}

type Telegram struct {
	client *http.Client
	url    string
}
type apiError int

func (e apiError) Error() string { return fmt.Sprintf("Telegram HTTP %d", int(e)) }
func (t Telegram) call(ctx context.Context, method string, fields map[string]any, d *Delivery, result any) error {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range fields {
		s, ok := v.(string)
		if !ok {
			p, e := json.Marshal(v)
			if e != nil {
				return e
			}
			s = string(p)
		}
		if e := w.WriteField(k, s); e != nil {
			return e
		}
	}
	if d != nil {
		part, e := w.CreateFormFile("document", d.File)
		if e != nil {
			return e
		}
		if _, e = part.Write(d.Data); e != nil {
			return e
		}
	}
	if e := w.Close(); e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", t.url+method, &body)
	if e != nil {
		return errors.New("ошибка параметров Telegram")
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, e := t.client.Do(req)
	if e != nil {
		return errors.New("ошибка соединения с Telegram")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return apiError(resp.StatusCode)
	}
	var reply struct {
		OK     bool
		Result json.RawMessage
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&reply); e != nil || !reply.OK {
		return errors.New("неверный ответ Telegram")
	}
	if result != nil {
		return json.Unmarshal(reply.Result, result)
	}
	return nil
}
func (t Telegram) send(ctx context.Context, id int64, d Delivery) error {
	fields := map[string]any{"chat_id": id}
	if d.File != "" {
		return t.call(ctx, "sendDocument", fields, &d, nil)
	}
	if d.Text == "" {
		return nil
	}
	fields["text"] = d.Text
	if len(d.Keys) > 0 {
		fields["reply_markup"] = map[string]any{"inline_keyboard": d.Keys}
	}
	if d.Edit > 0 {
		fields["message_id"] = d.Edit
		if e := t.call(ctx, "editMessageText", fields, nil, nil); e != apiError(400) {
			return e
		}
		delete(fields, "message_id")
	}
	return t.call(ctx, "sendMessage", fields, nil, nil)
}

type sender interface {
	send(context.Context, int64, Delivery) error
}

func (b *Bot) flush(ctx context.Context, t sender, dir, path string) error {
	for i := 0; i < len(b.Queue) && ctx.Err() == nil; {
		j := b.Queue[i]
		if j.Retry > b.now.Unix() {
			i++
			continue
		}
		d, e := b.prepare(j, dir)
		if e == nil && (d.Text != "" || d.File != "") {
			e = t.send(ctx, j.ID, d)
		}
		if ctx.Err() != nil {
			return nil
		}
		if e != nil {
			var code apiError
			if errors.As(e, &code) {
				log.Printf("Не удалось отправить %s: Telegram HTTP %d", j.Kind, code)
			} else {
				log.Printf("Не удалось подготовить или отправить %s (%T)", j.Kind, e)
			}
		}
		if e != nil && (j.Kind == "backup" || e != apiError(400) && e != apiError(403)) {
			delay := time.Minute
			if j.Kind == "backup" {
				delay = 15 * time.Minute
			}
			b.Queue[i].Retry = b.now.Add(delay).Unix()
			i++
		} else {
			b.Queue = slices.Delete(b.Queue, i, i+1)
		}
		b.dirty = true
		if e = b.commit(path); e != nil {
			return e
		}
	}
	return nil
}
