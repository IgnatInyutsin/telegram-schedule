package bot

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ignat/telegram-schedule/internal/parser"
	"github.com/ignat/telegram-schedule/internal/store"
	"github.com/ignat/telegram-schedule/internal/telegram"
)

var reTimeOnlyInput = regexp.MustCompile(`^(?:в\s+|к\s+)?(\d{1,2}):(\d{2})$`)

// parseWhen parses a date/time expression without a title (edit prompts).
// The parser expects a non-empty title, so a dummy word is appended.
func parseWhen(text string, now time.Time, loc *time.Location) (parser.Result, error) {
	return parser.Parse(strings.TrimSpace(text)+" x", now, loc)
}

type editState struct {
	MessageID int64
	Kind      string // "t", "e", "r"
	ID        int64
	Field     string
	Origin    string
}

func (b *Bot) setEditState(chatID int64, st editState) {
	b.editMu.Lock()
	defer b.editMu.Unlock()
	b.editStates[chatID] = &st
}

func (b *Bot) getEditState(chatID int64) *editState {
	b.editMu.Lock()
	defer b.editMu.Unlock()
	st := b.editStates[chatID]
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

func (b *Bot) clearEditState(chatID int64) {
	b.editMu.Lock()
	defer b.editMu.Unlock()
	delete(b.editStates, chatID)
}

func (b *Bot) hasEditState(chatID int64) bool {
	b.editMu.Lock()
	defer b.editMu.Unlock()
	return b.editStates[chatID] != nil
}

func editPrompt(kind, field string) string {
	switch kind + ":" + field {
	case "t:title":
		return "Введите новое название задачи:"
	case "t:notes":
		return "Введите заметку к задаче (или «убрать», чтобы очистить):"
	case "t:due":
		return "Введите новый срок задачи.\nПримеры: «завтра 18:00», «20.12», «через 2 часа».\nЧтобы убрать срок, отправьте «убрать»."
	case "t:remind":
		return "Введите время напоминания.\nПримеры: «завтра 9:00», «через 2 часа».\nЧтобы убрать напоминание, отправьте «убрать»."
	case "e:title":
		return "Введите новое название события:"
	case "e:notes":
		return "Введите заметку к событию (или «убрать», чтобы очистить):"
	case "e:start":
		return "Введите новое начало события.\nПримеры: «завтра 10:00», «20.12 15:00», «20.12» (весь день)."
	case "e:end":
		return "Введите новый конец события (позже начала).\nПример: «завтра 11:00».\nЕсли указать только время (например «11:30»), оно будет в тот же день, что и начало события.\nЧтобы убрать конец, отправьте «убрать»."
	case "r:text":
		return "Введите новый текст напоминания:"
	case "r:time":
		return "Введите новое время напоминания (в будущем).\nПримеры: «через 30 минут», «завтра 9:00»."
	}
	return "Введите новое значение:"
}

func isClearWord(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "убрать", "нет", "без срока", "без напоминания", "без конца", "-":
		return true
	}
	return false
}

func (b *Bot) editTextMessage(ctx context.Context, chatID, messageID int64, text string, markup any) error {
	return b.editTextMessageMode(ctx, chatID, messageID, text, markup, "")
}

func (b *Bot) editTextMessageMode(ctx context.Context, chatID, messageID int64, text string, markup any, parseMode string) error {
	eCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var err error
	if parseMode == "HTML" {
		err = b.api.EditMessageTextHTML(eCtx, chatID, messageID, text, markup)
	} else {
		err = b.api.EditMessageText(eCtx, chatID, messageID, text, markup)
	}
	if err != nil {
		b.opts.Logger.Warn("editMessageText failed", "error", err)
	}
	return nil
}

func (b *Bot) handleEditInput(ctx context.Context, chatID int64, text string) (bool, error) {
	st := b.getEditState(chatID)
	if st == nil {
		return false, nil
	}
	if strings.EqualFold(strings.TrimSpace(text), "/cancel") || text == btnCancel {
		b.clearEditState(chatID)
		return true, b.restoreCardAfterEdit(ctx, chatID, st)
	}
	if err := b.applyEdit(*st, text); err != nil {
		prompt := "Не получилось: " + capitalize(err.Error()) + ".\nПопробуйте ещё раз или нажмите «Отмена»."
		markup := &telegram.InlineKeyboardMarkup{InlineKeyboard: [][]telegram.InlineKeyboardButton{
			{btn("✖️ Отмена", fmt.Sprintf("card:%s:%d:%s", st.Kind, st.ID, safeOrigin(st.Origin)))},
		}}
		b.editTextMessage(ctx, chatID, st.MessageID, prompt, markup)
		return true, nil
	}
	b.clearEditState(chatID)
	return true, b.restoreCardAfterEdit(ctx, chatID, st)
}

func (b *Bot) restoreCardAfterEdit(ctx context.Context, chatID int64, st *editState) error {
	editText := func(text string, markup any, parseMode string) error {
		return b.editTextMessageMode(ctx, chatID, st.MessageID, text, markup, parseMode)
	}
	answer := func(string) error { return nil }
	_, err := b.editEntityCard(ctx, editText, st.Kind, st.ID, st.Origin, answer)
	return err
}

func (b *Bot) applyEdit(st editState, text string) error {
	now := b.now()
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	clear := isClearWord(trimmed)

	switch st.Kind {
	case "t":
		switch st.Field {
		case "title":
			if trimmed == "" {
				return fmt.Errorf("название не может быть пустым")
			}
			_, err := b.st.UpdateTask(st.ID, store.TaskPatch{Title: &trimmed}, now)
			return err
		case "notes":
			notes := trimmed
			if clear {
				notes = ""
			}
			_, err := b.st.UpdateTask(st.ID, store.TaskPatch{Notes: &notes}, now)
			return err
		case "due":
			if lower == "убрать" || lower == "нет" || lower == "без срока" || lower == "-" {
				f := false
				_, err := b.st.UpdateTask(st.ID, store.TaskPatch{
					DueAt:       store.OptionalTime{Set: true, Value: nil},
					DueDateOnly: &f,
				}, now)
				return err
			}
			p, err := parseWhen(text, now, b.loc)
			if err != nil {
				return err
			}
			if p.At == nil {
				return fmt.Errorf("не понял срок; примеры: «завтра 18:00», «20.12», «через 2 часа»")
			}
			if err := validateParsedAt(p, now, b.loc); err != nil {
				return err
			}
			dateOnly := p.DateOnly
			_, err = b.st.UpdateTask(st.ID, store.TaskPatch{
				DueAt:       store.OptionalTime{Set: true, Value: p.At},
				DueDateOnly: &dateOnly,
			}, now)
			return err
		case "remind":
			if clear {
				_, err := b.st.UpdateTask(st.ID, store.TaskPatch{RemindAt: store.OptionalTime{Set: true, Value: nil}}, now)
				return err
			}
			p, err := parseWhen(text, now, b.loc)
			if err != nil {
				return err
			}
			if p.At == nil || p.DateOnly {
				return fmt.Errorf("укажите время, например «завтра 9:00» или «через 2 часа»")
			}
			if err := validateParsedAt(p, now, b.loc); err != nil {
				return err
			}
			_, err = b.st.UpdateTask(st.ID, store.TaskPatch{RemindAt: store.OptionalTime{Set: true, Value: p.At}}, now)
			return err
		}

	case "e":
		switch st.Field {
		case "title":
			if trimmed == "" {
				return fmt.Errorf("название не может быть пустым")
			}
			_, err := b.st.UpdateEvent(st.ID, store.EventPatch{Title: &trimmed}, now)
			return err
		case "notes":
			notes := trimmed
			if clear {
				notes = ""
			}
			_, err := b.st.UpdateEvent(st.ID, store.EventPatch{Notes: &notes}, now)
			return err
		case "start":
			p, err := parseWhen(text, now, b.loc)
			if err != nil {
				return err
			}
			if p.At == nil {
				return fmt.Errorf("не понял время; примеры: «завтра 10:00», «20.12 15:00», «20.12»")
			}
			if err := validateParsedAt(p, now, b.loc); err != nil {
				return err
			}
			allDay := p.DateOnly || p.AllDay
			_, err = b.st.UpdateEvent(st.ID, store.EventPatch{StartAt: p.At, AllDay: &allDay}, now)
			return err
		case "end":
			if clear {
				_, err := b.st.UpdateEvent(st.ID, store.EventPatch{EndAt: store.OptionalTime{Set: true, Value: nil}}, now)
				return err
			}
			ev, err := b.st.GetEvent(st.ID)
			if err != nil {
				return err
			}
			// Time without a date means the same calendar day as the event start.
			if sm := reTimeOnlyInput.FindStringSubmatch(trimmed); sm != nil {
				h, _ := strconv.Atoi(sm[1])
				min, _ := strconv.Atoi(sm[2])
				if h > 23 || min > 59 {
					return fmt.Errorf("некорректное время: %s", strings.TrimSpace(text))
				}
				if ev.AllDay {
					return fmt.Errorf("для события весь день укажите дату окончания, например «25.12»")
				}
				end := localDateTimeAt(localDateOnly(ev.StartAt, b.loc), h, min, b.loc)
				_, err = b.st.UpdateEvent(st.ID, store.EventPatch{EndAt: store.OptionalTime{Set: true, Value: &end}}, now)
				return err
			}
			p, err := parseWhen(text, now, b.loc)
			if err != nil {
				return err
			}
			if p.At == nil {
				return fmt.Errorf("не понял время; пример: «завтра 11:00»")
			}
			_, err = b.st.UpdateEvent(st.ID, store.EventPatch{EndAt: store.OptionalTime{Set: true, Value: p.At}}, now)
			return err
		}

	case "r":
		switch st.Field {
		case "text":
			if trimmed == "" {
				return fmt.Errorf("текст не может быть пустым")
			}
			_, err := b.st.UpdateReminder(st.ID, store.ReminderPatch{Text: &trimmed}, now)
			return err
		case "time":
			p, err := parseWhen(text, now, b.loc)
			if err != nil {
				return err
			}
			if p.At == nil || p.DateOnly {
				return fmt.Errorf("укажите время, например «через 30 минут» или «завтра 9:00»")
			}
			if err := validateParsedAt(p, now, b.loc); err != nil {
				return err
			}
			_, err = b.st.UpdateReminder(st.ID, store.ReminderPatch{FireAt: p.At}, now)
			return err
		}
	}
	return errors.New("неизвестное поле")
}
