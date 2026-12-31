package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

// Collect display values only from MCP results in this turn, never from model
// prose. Do not copy the whole read result into a persisted approval.
type names map[string]string

func display(v any) string {
	if m, ok := v.(map[string]any); ok {
		v = m["text"]
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// A nearby title in a record with several references may describe a different target.
func onlyID(m map[string]any, field string) bool {
	for k := range m {
		if k != field && (strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "Id")) {
			return false
		}
	}
	return true
}

func (n names) index(value any) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			n.index(item)
		}
	case map[string]any:
		for key, x := range v {
			n.index(x)
			if key != "id" && !strings.HasSuffix(key, "_id") && !strings.HasSuffix(key, "Id") {
				continue
			}
			id, _ := x.(string)
			if id == "" {
				continue
			}
			prefix := strings.TrimSuffix(strings.TrimSuffix(key, "id"), "Id")
			fields := []string{prefix + "title", prefix + "display_name", prefix + "name", prefix + "Name", prefix + "Title"}
			if key == "post_id" {
				fields = append(fields, "rootExcerpt")
			}
			if key == "id" || v["id"] == id || (v["id"] == nil && onlyID(v, key)) {
				fields = append(fields, "title", "displayName", "display_name", "name", "contact_name", "label", "summary", "body", "text")
			}
			for _, field := range fields {
				if s := display(v[field]); s != "" && s != id {
					if prev, ok := n[id]; ok && prev != s {
						n[id] = ""
					} else {
						n[id] = s
					}
					break
				}
			}
		}
	}
}

var labels = map[string]string{
	"action_id":                  "Действие",
	"arrange":                    "Расстановка",
	"base_revision":              "Исходная версия",
	"base_revision_id":           "Исходная версия",
	"baton_id":                   "Эстафета",
	"candidates":                 "Кандидаты",
	"card_id":                    "Карточка",
	"clear_quiet_hours":          "Сбросить тихие часы",
	"clear_snooze":               "Сбросить отсрочку",
	"client_key":                 "Ключ клиента",
	"cursor":                     "Страница",
	"email":                      "Почта",
	"email_categories":           "Категории писем",
	"external_draft":             "Внешний черновик",
	"from_auto_kind":             "Вид связи",
	"from_beacon_id":             "Исходный маяк",
	"invite":                     "Пригласить",
	"inviter_user_id":            "Пригласил",
	"item_key":                   "Элемент",
	"key":                        "Ключ",
	"length":                     "Длина",
	"lock_screen_safe":           "Безопасно на экране блокировки",
	"merge_id":                   "Объединение",
	"mime_type":                  "Тип файла",
	"muted_in_app_event_classes": "Отключённые уведомления",
	"offset":                     "Смещение",
	"pct":                        "Процент",
	"pending_id":                 "Ожидает решения",
	"personId":                   "Человек",
	"personIds":                  "Люди",
	"post":                       "Запись",
	"preview_token":              "Предпросмотр",
	"proposal_ids":               "Предложения",
	"push_categories":            "Категории уведомлений",
	"quiet_hours_end":            "Конец тихих часов",
	"quiet_hours_start":          "Начало тихих часов",
	"quoted_fact_id":             "Цитируемый факт",
	"quoted_fact_revision_seq":   "Версия факта",
	"receipt_id":                 "Уведомление",
	"receipt_ids":                "Уведомления",
	"run_key":                    "Запуск",
	"source":                     "Источник",
	"source_message_id":          "Исходное сообщение",
	"statement_review_digest":    "Сводка",
	"step_times":                 "Время шагов",
	"tagId":                      "Метка",
	"tagIds":                     "Метки",
	"target_operation_id":        "Операция",
	"tie_id":                     "Связь",
	"tier":                       "Уровень",
	"tz_offset_minutes":          "Часовой пояс в минутах",
	"undo_token":                 "Предыдущее действие",
	"upto_seq":                   "До номера",
	"xUnits":                     "Координата X",
	"yUnits":                     "Координата Y",
	"name":                       "Имя или название",
	"display_name":               "Отображаемое имя",
	"title":                      "Заголовок",
	"description":                "Описание",
	"note":                       "Заметка",
	"text":                       "Текст",
	"body":                       "Сообщение",
	"bio":                        "О себе",
	"handle":                     "Псевдоним",
	"discoverability":            "Можно найти в поиске",
	"contact_name":               "Имя контакта",
	"addressee_name":             "Кому",
	"emails":                     "Адреса почты",
	"emoji":                      "Эмодзи",
	"color":                      "Цвет",
	"glyph":                      "Значок",
	"person_id":                  "Человек",
	"request_id":                 "Запрос",
	"tag_id":                     "Метка",
	"recipient_id":               "Кому",
	"recipient_ids":              "Получатели",
	"recipients":                 "Получатели",
	"person_ids":                 "Люди",
	"user_id":                    "Пользователь",
	"post_id":                    "Запись",
	"subject_id":                 "О ком",
	"message_id":                 "Сообщение",
	"status":                     "Статус",
	"action":                     "Действие",
	"done":                       "Готово",
	"start_at":                   "Начало",
	"end_at":                     "Конец",
	"deadline_date":              "Срок",
	"comment":                    "Комментарий",
	"invitees":                   "Приглашённые",
	"reason":                     "Причина",
	"visibility":                 "Видимость",
	"message":                    "Сообщение",
	"fact_id":                    "Факт",
	"score":                      "Оценка",
	"private_note":               "Личная заметка",
	"role_label":                 "Роль",
	"question":                   "Вопрос",
	"enabled":                    "Включить",
	"tags":                       "Метки",
	"context":                    "Контекст",
	"op":                         "Действие",
	"ops":                        "Действия",
	"items":                      "Элементы",
	"mode":                       "Режим",
	"kind":                       "Тип",
	"accept":                     "Принять",
	"address_label":              "Адрес",
	"lifetime_hours":             "Срок в часах",
	"dry_run":                    "Только проверка",
	"parent_request_id":          "Родительский запрос",
	"source_request_id":          "Исходный запрос",
	"target_id":                  "Цель",
	"target_kind":                "Тип цели",
	"hero_icon_id":               "Значок",
	"hero_color_id":              "Цвет",
	"from_id":                    "От кого",
	"to_id":                      "Кому",
	"on":                         "Включить",
	"scope":                      "Раздел",
	"answer":                     "Ответ",
	"id":                         "Объект",
	"ids":                        "Объекты",
	"step_id":                    "Шаг",
	"steps":                      "Шаги",
	"position":                   "Положение",
	"expires_at":                 "Действует до",
	"poll_type":                  "Тип опроса",
	"variants":                   "Варианты ответа",
	"mentions":                   "Упоминания",
	"limit":                      "Количество",
	"lat":                        "Широта",
	"long":                       "Долгота",
	"locale":                     "Язык",
	"partner_user_id":            "Партнёр",
	"snooze_until":               "Отложить до",
	"revision_id":                "Версия",
	"invite_id":                  "Приглашение",
	"phantom_id":                 "Контакт",
	"snapshot_id":                "Снимок",
	"statement_id":               "Отзыв",
	"attachment_id":              "Вложение",
	"attachment_ids":             "Вложения",
	"reply_to_message_id":        "Ответ на сообщение",
	"fact_ids":                   "Факты",
	"forward_policy":             "Пересылка",
	"expected_epoch":             "Версия",
	"base_revision_seq":          "Исходная версия",
	"from_seq":                   "Из версии",
	"outcome":                    "Итог",
	"attribution":                "Подпись",
	"include_outcomes":           "Включить итоги",
	"is_anonymous":               "Анонимно",
	"copy_plan":                  "Скопировать план",
	"is_discoverable":            "Показывать в поиске",
	"is_limited":                 "Ограничить",
	"can_help":                   "Могу помочь",
	"allow_revote":               "Можно переголосовать",
	"preapprove":                 "Разрешить заранее",
	"muted_until":                "Без уведомлений до",
	"positions":                  "Положения",
	"x_units":                    "Координата X",
	"y_units":                    "Координата Y",
	"url":                        "Ссылка",
	"photo":                      "Фото",
	"file":                       "Файл",
	"rows":                       "Строки",
	"notes":                      "Заметки",
	"groups":                     "Группы",
	"standby":                    "В резерве",
	"email_digest":               "Дайджест на почту",
	"show_in_filters":            "Показывать в фильтрах",
	"split":                      "Разделение",
	"split_id":                   "Разделение",
	"window_id":                  "Период",
	"ordinal":                    "Номер",
	"ord":                        "Номер",
	"owner_ids":                  "Владельцы",
	"peer_ids":                   "Связанные люди",
	"resume_on":                  "Возобновить",
	"decision_id":                "Решение",
	"surface":                    "Раздел",
	"since":                      "Начиная с",
	"time":                       "Время",
	"limit_hours":                "Лимит часов",
	"schedule":                   "Расписание",
	"until":                      "До",
	"variant_ids":                "Варианты",
	"polling_id":                 "Опрос",
	"promote":                    "Повысить",
	"plan":                       "План",
	"show":                       "Показывать",
}

func (t *turn) describe(key string, value any) (string, bool) {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var lines []string
		for _, k := range keys {
			switch k {
			case "operation_id", "confirm", "close_post":
				continue
			case "base64":
				return "", false
			}
			label := strings.ReplaceAll(strings.TrimSuffix(strings.TrimSuffix(k, "_id"), "_ids"), "_", " ")
			if label == "id" || label == "ids" {
				label = "target"
			}
			if t.language {
				label = labels[k]
				if label == "" {
					label = "Параметр «" + strings.ReplaceAll(k, "_", " ") + "»"
				}
			}
			s, ok := t.describe(k, v[k])
			if !ok {
				return "", false
			}
			lines = append(lines, label+": "+s)
		}
		return strings.Join(lines, "\n"), true
	case []any:
		var ss []string
		for _, x := range v {
			s, ok := t.describe(key, x)
			if !ok {
				return "", false
			}
			ss = append(ss, s)
		}
		return "[" + strings.Join(ss, "; ") + "]", true
	case nil:
		return t.tr("not set", "не задано"), true
	case bool:
		if v {
			return t.tr("yes", "да"), true
		}
		return t.tr("no", "нет"), true
	case string:
		if key == "recipients" || key == "id" || key == "ids" || strings.HasSuffix(key, "Id") || strings.HasSuffix(key, "Ids") || strings.HasSuffix(key, "_ids") || (strings.HasSuffix(key, "_id") && !strings.HasPrefix(key, "hero_")) || strings.HasSuffix(key, "_token") || strings.HasSuffix(key, "_digest") || key == "cursor" || strings.HasSuffix(key, "_key") || key == "key" {
			if v = t.names[v]; v == "" {
				return "", false
			}
		}
		if t.language {
			if label := optionRU[key][v]; label != "" {
				return label, true
			}
		}
		return fmt.Sprintf("%q", v), true
	default:
		b, err := json.Marshal(v)
		return string(b), err == nil
	}
}

func (t *turn) offerAction(p agent.Proposal) error {
	tool := t.list[p.Tool]
	if tool == nil {
		return tentura.ErrUnauthorized
	}
	if !tool.Allows(p.Args) || p.Args["confirm"] != nil {
		return t.useApp()
	}
	if reason, err := t.checkPost(&p); err != nil {
		return err
	} else if reason != "" {
		return t.say(reason)
	}
	// Offer rows identify the helper only by userId. Resolve missing
	// preview labels from fresh reads, not from remembered names.
	if p.Tool == "tentura_offer_accept" || p.Tool == "tentura_statement_submit" || p.Tool == "tentura_offer_help" || p.Tool == "tentura_discussion_post" {
		for _, key := range []string{"user_id", "subject_id", "request_id"} {
			id, _ := p.Args[key].(string)
			if _, known := t.names[id]; id == "" || known {
				continue
			}
			tool, arg := "tentura_person_get", "person_id"
			if key == "request_id" {
				tool, arg = "tentura_request_get", key
			}
			if t.list[tool].Read() {
				if _, err := t.modelRead(t.ctx, tool, map[string]any{arg: id}); err != nil {
					return err
				}
			}
		}
	}
	body, ok := t.describe("", p.Args)
	if !ok || len(utf16.Encode([]rune(body))) > 3400 {
		return t.say(t.tr("I couldn't verify every target by name or fit the full preview. Specify one person or title, or use the Tentura app. Nothing changed.", "Не удалось проверить все имена и названия или уместить весь текст. Укажите одного человека или точное название либо используйте приложение Tentura. Ничего не изменено."))
	}
	p.Title = t.tr(tool.Title, tool.Russian())
	p.Description = body
	if personal(tool) {
		t.Pending = nil
		if err := t.save(); err != nil {
			return err
		}
		return t.executeAction(&approval{Proposal: p})
	}
	return t.prompt(approval{Proposal: p})
}

func (t *turn) useApp() error {
	return t.say(t.tr("Please do this in the Tentura app. I cannot perform this action.", "Выполните это действие в приложении Tentura. Бот его не выполняет."))
}

func (t *turn) executeAction(p *approval) error {
	tool := t.list[p.Proposal.Tool]
	if tool == nil {
		return tentura.ErrUnauthorized
	}
	args := p.Proposal.Args
	if p.Confirmation != "" {
		if !tool.Has("confirm") {
			return t.useApp()
		}
		args["confirm"] = true
		args["operation_id"] = p.Confirmation
	}
	if !tool.Allows(args) {
		return t.useApp()
	}
	r, err := t.write(tool.Name, args)
	if err != nil {
		return err
	}
	if r.Code == "confirmation_required" && p.Confirmation == "" && r.Operation != "" && tool.Has("confirm") {
		p.Confirmation = r.Operation
		if plainConfirmation(r.Summary) {
			return t.executeAction(p)
		}
		return t.prompt(*p)
	}
	if r.Code != "" {
		return t.actionError(r.Code)
	}
	if err := t.say(t.tr("Done: ", "Готово: ") + p.Proposal.Title + "\n" + p.Proposal.Description); err != nil {
		return err
	}
	done := p.Proposal.Tool + ": " + p.Proposal.Title + " " + p.Proposal.Description
	if r.ID != "" {
		done += ", request_id " + r.ID
	}
	if r.PostID != "" {
		t.reference("post", r.PostID, display(args["body"]), true)
		if p.Proposal.Tool == "tentura_post_draft" {
			t.Draft = t.Recent[len(t.Recent)-1]
		}
		done += ", post_id " + r.PostID
	}
	return t.followUp(done)
}

func (t *turn) actionError(code string) error {
	switch {
	case strings.Contains(code, "scope"), strings.Contains(code, "unauthorized"), strings.Contains(code, "permission"):
		return tentura.ErrUnauthorized
	case strings.Contains(code, "not_found"), strings.Contains(code, "forbidden"):
		return errNotFound
	case strings.Contains(code, "conflict"), strings.Contains(code, "stale"), strings.Contains(code, "expired"):
		return t.say(t.tr("This version is out of date. Review the current data in Tentura.", "Данные устарели. Проверьте текущую версию в Tentura."))
	case strings.Contains(code, "limit"):
		return t.say(t.tr("Tentura's limit was reached. Check the amount or try later.", "Достигнут лимит Tentura. Проверьте количество или попробуйте позже."))
	}
	return t.say(t.tr("Tentura did not confirm the change. Check the fields and permissions in the app before trying again.", "Tentura не подтвердила изменение. Перед повтором проверьте поля и права в приложении."))
}
