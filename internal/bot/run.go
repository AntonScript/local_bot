package bot

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func restoreOwner() int64 {
	v := strings.TrimSpace(os.Getenv("RESTORE_USER_ID"))
	if v == "" {
		return ownerTelegramID
	}
	return num(v)
}

// При первом восстановлении в контейнере сохраняем конфигурацию рядом с состоянием.
func configPath(config, dir string, explicit bool) string {
	if explicit {
		return config
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		return config
	}
	return filepath.Join(dir, "config.json")
}

// Run загружает состояние и запускает обработку обновлений Telegram.
func Run(restoreDefaults []byte) error {
	config := flag.String("config", "config.json", "настройки")
	dir := flag.String("data", "data", "каталог состояния и архива")
	source := flag.String("import", "", "копия JSON для новой установки")
	check := flag.Bool("check", false, "проверка без Telegram")
	flag.Parse()
	explicitConfig := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			explicitConfig = true
		}
	})
	if *source == "" {
		*config = configPath(*config, *dir, explicitConfig)
	}
	path := filepath.Join(*dir, "state.json")
	b := Bot{State: fresh()}
	if flag.NArg() != 0 {
		return errors.New("лишние аргументы")
	}
	if *source != "" && *check {
		return errors.New("проверка и импорт запускаются отдельно")
	}
	if !*check || *source != "" {
		if e := os.MkdirAll(*dir, 0700); e != nil {
			return e
		}
		lock, e := os.OpenFile(filepath.Join(*dir, "bot.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if e != nil {
			return e
		}
		defer lock.Close()
		if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
			return errors.New("каталог данных уже занят")
		}
	}
	if *source == "" {
		if !*check {
			b.restore.owner = restoreOwner()
			if e := finishRestore(*config, path); e != nil {
				return e
			}
		}
		if e := read(*config, &b.Config); e != nil {
			// Чистый сервер до восстановления отвечает только владельцу.
			if _, err := os.Stat(path); !os.IsNotExist(e) || b.restore.owner <= 0 || (!os.IsNotExist(err) && err != nil) {
				return e
			}
			if e = json.Unmarshal(restoreDefaults, &b.Config); e != nil {
				return e
			}
			b.Config.Open = false
			b.restore.bootstrap = true
		}
	}
	if *source != "" {
		for _, p := range []string{path, *config} {
			if _, e := os.Lstat(p); !os.IsNotExist(e) {
				return errors.New("для импорта нужны новые пути состояния и конфигурации")
			}
		}
		if e := b.importBackup(*source); e != nil {
			return e
		}
	} else if e := read(path, &b.State); e != nil && !os.IsNotExist(e) {
		return e
	}
	if b.restore.bootstrap && (len(b.Sheets) > 0 || len(b.Users) > 1 || len(b.Users) == 1 && b.Users[b.restore.owner] == nil) {
		return errors.New("для существующего состояния нужен config.json")
	}
	if e := b.check(); e != nil {
		return e
	}
	loc, e := time.LoadLocation(b.Zone)
	if e != nil {
		return e
	}
	for n, p := range b.Participants {
		u := b.user(n)
		team := u.Team
		u.Profile = p
		if team != "" {
			u.Team = team
		}
		if u.LevelOverride > 0 {
			u.KU = u.LevelOverride
			u.Form = nil
		}
	}
	if !b.restore.bootstrap {
		b.ensureAdmins()
	}
	if *source != "" {
		data, e := configJSON(b.Config)
		if e != nil {
			return e
		}
		if e = atomicWrite(*config, data); e != nil {
			return e
		}
		b.dirty = true
		if e = b.commit(path); e != nil {
			return e
		}
	}
	if *check || *source != "" {
		fmt.Printf("Проверено. Профилей %d, анкет %d. Telegram отключён.\n", len(b.Users), len(b.Sheets))
		return nil
	}

	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("BOT_TOKEN"))
	}
	if token == "" || strings.ContainsAny(token, "/ \r\n?#") {
		return errors.New("проверьте TELEGRAM_BOT_TOKEN")
	}
	tg := Telegram{&http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, "https://api.telegram.org/bot" + token + "/"}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if b.restore.bootstrap {
		log.Print("Первый запуск. Ожидаю /restore от владельца в личном чате.")
	}
	log.Printf("Запускаю опрос Telegram. Каталог данных %s", *dir)
	connected := false
	for ctx.Err() == nil {
		b.now = time.Now().In(loc)
		if !b.now.Before(b.restore.until) {
			b.cancelRestore()
		}
		if !b.restore.bootstrap {
			b.schedule()
		}
		if e = b.commit(path); e != nil {
			return e
		}
		if e = b.flush(ctx, tg, *dir, path); e != nil {
			return e
		}
		var batch []Update
		e = tg.call(ctx, "getUpdates", map[string]any{"offset": b.Offset, "timeout": b.pollTimeout(time.Now()), "allowed_updates": []string{"message", "callback_query"}}, nil, &batch)
		if e != nil {
			switch e {
			case apiError(401), apiError(404):
				return fmt.Errorf("проверьте токен Telegram (%w)", e)
			case apiError(409):
				return fmt.Errorf("конфликт Telegram, проверьте второй экземпляр бота и webhook (%w)", e)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
				log.Printf("Не удалось получить обновления (%v). Повторяю запрос.", e)
			}
			continue
		}
		if !connected {
			log.Print("Опрос Telegram работает")
			connected = true
		}
		for _, up := range batch {
			b.now = time.Now().In(loc)
			if e = b.acceptUpdate(ctx, tg, up, *config, path); e != nil {
				return e
			}
			loc = b.now.Location()
			if e = b.commit(path); e != nil {
				return e
			}
			if up.Callback != nil {
				_ = tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": up.Callback.ID}, nil, nil)
			}
		}
	}
	return nil
}
