# telegram-schedule

Проект: `/home/ignat/telegram-notify/telegram-schedule`.

Персональный сервис напоминаний, расписания и todo с доставкой в Telegram и доступом для агентов через MCP.

Один Go-бинарник (~15–20 МБ RAM): SQLite, планировщик, Telegram-бот (long polling), MCP-сервер (Streamable HTTP на `127.0.0.1`).

## Возможности

- **Напоминания**: разовые и привязанные к задачам/событиям. В Telegram приходят с кнопками «Готово», «+10 мин», «+1 час», «Завтра», «Понятно».
- **Задачи (todo)**: срок (дедлайн; дата без времени = конец дня по Москве), приоритет, заметка, напоминание, повторение (daily/weekly/monthly/yearly — следующая копия создаётся при завершении).
- **События**: интервал или «весь день», напоминание за N минут, повторение (следующее событие создаётся при наступлении текущего; пропущенные за время простоя не досоздаются).
- **Кнопки бота**: «📅 Сегодня», «🗓 Ближайшие 7 дней», «✅ Todo», «➕ Добавить» (задача / событие / напоминание).
  Примеры ввода: `завтра 10:00 врач`, `через 2 часа выключить духовку`, `купить хлеб` (без срока), `20.12 весь день отпуск`, `ежедневно зарядка 09:00`, `еженедельно в пятницу 18:00 планёрка`.
- **Управление из Telegram**: в списках у пунктов есть кнопки «✅ N» (быстро выполнить задачу) и «⚙️ N» (открыть карточку). В карточке задачи: выполнить/вернуть, изменить название, заметку, срок, напоминание, повтор (кнопками), приоритет (циклически), удалить с подтверждением. В карточке события: название, заметка, начало, конец, напоминание (пресеты 5/15/30 мин, 1/2 ч, день), повтор, отмена с подтверждением. В карточке напоминания: текст и время (для самостоятельных), перенос +10 мин/+1 час/Завтра, удаление. Редактирование текстовых полей и дат идёт через диалог с парсером (`завтра 18:00`, `через 2 часа`, `20.12`, `убрать` для очистки).
- **Авторство карточек**: карточки, созданные через MCP, принадлежат агенту (сессии OpenCode). Агент может изменять/выполнять/удалять только свои карточки; карточки пользователя и других агентов ему недоступны для изменения (но видны в списках с `can_edit: false`). Пользователь в Telegram управляет всеми карточками.
- **Отображение автора в Telegram**: у карточек агентов в списках и напоминаниях показывается `🤖 «Название сессии»`, в карточке — строка «🤖 Создано агентом: …». Название сессии берётся из локального API OpenCode (`GET /api/session/{id}` по `sessionID` из MCP `_meta`), с кэшем и запасным вариантом из сохранённого снимка; если OpenCode недоступен — «Агент OpenCode».
- **MCP-инструменты** (сервер `telegram-schedule`): `add_reminder`, `add_task`, `add_event`, `update_event`, `update_task`, `update_reminder`, `list_agenda`, `list_todos`, `complete_task`, `delete_task`, `snooze_reminder`, `cancel_reminder`, `cancel_event`, `get_now`.
  Мутирующие инструменты проверяют владельца карточки: агент может менять только созданное им самим; иначе возвращается ошибка `access denied`. В ответах списков есть `owner_type` (`user`/`agent`), `owner_label` и `can_edit`. MCP-сервер не возвращает `instructions`, поэтому не добавляет ничего в системные промпты агентов.

## Тесты

```sh
make test        # все тесты
make test-race   # с детектором гонок
make build       # bin/telegram-schedule
```

Тесты не обращаются к настоящему Telegram и OpenCode: используются локальная заглушка Bot API (`internal/telegramtest`), фейковый резолвер названий сессий (`internal/opencode/opencodetest`), временная SQLite и управляемые часы. `internal/app` содержит сквозной тест: запуск сервиса → `/start` → MCP `add_reminder` → доставка в Telegram → остановка. Покрыты ownership (свой/чужой/пользовательский), миграция старой БД, наследование владельца повторениями, карточки, кнопки и диалоги редактирования в Telegram.

## Конфигурация

Переменные окружения (в systemd читаются из `~/.config/telegram-schedule/env`, права `600`):

| Переменная | Обязательно | По умолчанию | Описание |
|---|---|---|---|
| `TELEGRAM_BOT_TOKEN` | да | — | токен бота от @BotFather |
| `TELEGRAM_CHAT_ID` | нет | привязка по первому `/start` | единственный разрешённый чат |
| `MCP_TOKEN` | да | — | Bearer-токен для `/mcp` |
| `LISTEN_ADDR` | нет | `127.0.0.1:8787` | адрес MCP-сервера |
| `DB_PATH` | нет | `~/.local/share/telegram-schedule/schedule.db` | файл SQLite |
| `TZ` | нет | `Europe/Moscow` | часовой пояс отображения и расчёта дат |
| `TICK_INTERVAL` | нет | `5s` | период тика планировщика |
| `OPENCODE_SERVICE_FILE` | нет | `~/.local/state/opencode/service.json` | файл с URL и паролем локального API OpenCode для получения названий сессий |

## Запуск и эксплуатация

```sh
make build
systemctl --user daemon-reload
systemctl --user enable --now telegram-schedule.service
systemctl --user status telegram-schedule.service
journalctl --user -u telegram-schedule.service -f
```

Юнит: `~/.config/systemd/user/telegram-schedule.service`. Для работы без активной сессии включён `loginctl enable-linger`. Бэкап: `sqlite3 ~/.local/share/telegram-schedule/schedule.db ".backup backup.db"`.

## Подключение агентов OpenCode

Сервер добавлен глобально в `~/.config/opencode/opencode.json` как remote MCP `telegram-schedule` (`http://127.0.0.1:8787/mcp`, Bearer-токен, `oauth: false`, `protocol: "legacy"`). В Code Mode инструменты доступны как `tools["telegram-schedule"].*` (например, `tools["telegram-schedule"].add_reminder`).

Проверка: `opencode mcp list` → `telegram-schedule connected`.

## API MCP

Эндпоинт: `POST http://127.0.0.1:8787/mcp` (Streamable HTTP, заголовок `Authorization: Bearer <MCP_TOKEN>`). Health: `GET /healthz`. Наружу порт не открывается.
