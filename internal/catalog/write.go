package catalog

import (
	"crypto/rand"
	"maps"
	"strings"
)

// Only reviewed operations get a localized preview. New actions fail closed,
// including ones mislabelled private/outward by the service (e.g. post_close).
var actions = map[string]string{
	"attention_ack":                "Подтвердить просмотр уведомлений",
	"attention_mark_all_seen":      "Отметить все уведомления просмотренными",
	"attention_mark_request_seen":  "Отметить уведомления запроса просмотренными",
	"attention_mark_seen":          "Отметить уведомления просмотренными",
	"attention_mark_unread":        "Отметить уведомления непрочитанными",
	"attention_mark_unseen":        "Отметить уведомления непросмотренными",
	"attention_reconcile":          "Сверить и обновить счётчики запросов",
	"attention_settle":             "Обработать уведомление",
	"attention_undo":               "Вернуть прежнюю отметку уведомления",
	"author_invite_accept":         "Принять приглашение в соавторы",
	"author_invite_create":         "Пригласить в соавторы запроса",
	"author_invite_revert_decline": "Вернуть приглашение в соавторы",
	"availability_set":             "Изменить мою доступность",
	"connect":                      "Установить связь с человеком",
	"context_add":                  "Добавить контекст",
	"discussion_act":               "Выполнить действие в обсуждении",
	"discussion_attach":            "Прикрепить файл к сообщению",
	"discussion_post":              "Отправить или изменить сообщение",
	"fact_attachment_add":          "Прикрепить файл к факту",
	"fact_copy":                    "Скопировать факт",
	"fact_correct":                 "Исправить факт",
	"fact_pin":                     "Закрепить факт",
	"fact_restore":                 "Восстановить версию факта",
	"fact_save":                    "Сохранить факт",
	"fact_set_visibility":          "Изменить видимость факта",
	"feedback_prompt_later":        "Отложить напоминание об отзыве",
	"feedback_prompt_undo":         "Вернуть напоминание об отзыве",
	"field_acknowledge_new":        "Отметить новых людей просмотренными",
	"field_anchors_apply":          "Разместить опорные точки на карте",
	"field_arrange":                "Перестроить расположение на карте",
	"field_favourite_restore":      "Восстановить избранную карту",
	"field_hide":                   "Скрыть на карте",
	"field_pin":                    "Закрепить на карте",
	"field_restore":                "Восстановить карту",
	"field_snapshot_save":          "Сохранить снимок карты",
	"field_tag_magnet_upsert":      "Задать положение магнита метки",
	"field_unhide":                 "Показать на карте",
	"field_unpin":                  "Открепить на карте",
	"forward_mark_read":            "Отметить пересылку прочитанной",
	"forwarding_open":              "Открыть пересылку записи",
	"inbox_removal_undo":           "Вернуть запрос во входящие",
	"inbox_set_status":             "Изменить статус во входящих",
	"invitation_accept":            "Принять приглашение",
	"invitation_create":            "Создать приглашение",
	"invitation_update":            "Изменить приглашение",
	"invites_prepare":              "Подготовить приглашения",
	"joiner_review_acknowledge":    "Отметить предложения просмотренными",
	"noisy_wall_set":               "Изменить показ стены",
	"notification_preferences_set": "Изменить настройки уведомлений",
	"offer_accept":                 "Принять предложение помощи",
	"offer_help":                   "Предложить помощь",
	"offer_role_label_set":         "Задать роль помощника",
	"offered_forward_confirm":      "Подтвердить пересылку",
	"onboarding_resume":            "Продолжить добавление людей, подготовку приглашений и настройку карты",
	"people_add":                   "Добавить людей на карту",
	"person_auto_tag_pref_set":     "Изменить настройки автоматической метки",
	"person_tag_create":            "Создать личную метку",
	"person_tag_members_apply":     "Отметить людей личными метками",
	"person_tag_restore":           "Восстановить метку",
	"person_tag_suggestion_record": "Сохранить ответ о предложенной метке",
	"person_tag_update":            "Изменить метку",
	"person_update":                "Изменить данные человека на моей карте",
	"phantom_add_to_my_map":        "Добавить контакт на мою карту",
	"phantom_hide":                 "Скрыть контакт",
	"phantom_invite_from_shared":   "Пригласить общий контакт",
	"phantom_link":                 "Связать контакт с пользователем",
	"phantom_link_proposal_answer": "Ответить на предложение связать контакт",
	"phantom_unhide":               "Показать контакт",
	"post_attachment_add":          "Прикрепить файл к записи",
	"post_create_request":          "Опубликовать запрос по записи и пригласить выбранных участников",
	"post_draft":                   "Сохранить личный черновик записи",
	"post_mute":                    "Приглушить уведомления записи",
	"post_pin":                     "Закрепить запись",
	"post_publish":                 "Опубликовать запись для указанных получателей",
	"post_return":                  "Вернуться к записи",
	"post_unmute":                  "Включить уведомления записи",
	"post_unpin":                   "Открепить запись",
	"profile_update":               "Изменить мой профиль",
	"questions_unban":              "Вновь разрешить задавать вопросы",
	"request_archive":              "Перенести запрос в архив",
	"request_create_child":         "Создать дочерний запрос",
	"request_draft":                "Сохранить личный черновик запроса",
	"request_edit":                 "Изменить запрос",
	"request_extend":               "Продлить запрос",
	"request_people_seen":          "Отметить участников запроса просмотренными",
	"request_plan_ack":             "Подтвердить ознакомление с планом",
	"request_plan_restore":         "Восстановить предыдущий план как новую версию",
	"request_plan_step_done":       "Изменить отметку выполнения шага",
	"request_publish":              "Опубликовать текущую версию черновика запроса",
	"request_reopen":               "Вновь открыть запрос",
	"request_reuse":                "Создать копию запроса",
	"request_review_act":           "Передать решение по итогам запроса",
	"request_share":                "Поделиться запросом и подготовить приглашения",
	"request_status_set":           "Изменить статус помощи по запросу",
	"request_unarchive":            "Вернуть запрос из архива",
	"request_update":               "Изменить опубликованный запрос",
	"request_update_seen":          "Отметить обновления запроса просмотренными",
	"share_update":                 "Изменить заметку получателю",
	"statement_edit":               "Изменить отзыв",
	"statement_report":             "Сообщить о нарушении в отзыве",
	"statement_submit":             "Оставить отзыв",
	"steward_promote":              "Назначить координатора",
	"tags_apply":                   "Создать или изменить метки и назначить их людям",
	"ties_set":                     "Добавить связь между людьми",
	"unblock":                      "Разблокировать человека",
}

func (t *Tool) Russian() string { return actions[strings.TrimPrefix(t.Name, "tentura_")] }
func (t *Tool) Write() bool {
	return t != nil && !t.Annotations.ReadOnly && !t.Annotations.Destructive && (t.Kind == "private" || t.Kind == "outward") && t.Russian() != ""
}

func (t *Tool) Available() bool { return t.Read() || t.Write() }

// The model never chooses an idempotency key or a server confirmation.
func (t *Tool) Parameters() map[string]any {
	if t.Read() {
		return t.Input
	}
	p := maps.Clone(t.Input)
	props, _ := p["properties"].(map[string]any)
	props = maps.Clone(props)
	delete(props, "operation_id")
	delete(props, "confirm")
	delete(props, "close_post")
	p["properties"] = props
	var required []any
	for _, key := range requiredKeys(p) {
		if key != "operation_id" && key != "confirm" {
			required = append(required, key)
		}
	}
	if len(required) > 0 {
		p["required"] = required
	} else {
		delete(p, "required")
	}
	return p
}

func requiredKeys(p map[string]any) []any { v, _ := p["required"].([]any); return v }
func (t *Tool) Prepare(v map[string]any) bool {
	if !t.Write() || v == nil {
		return false
	}
	for _, k := range []string{"operation_id", "confirm", "close_post"} {
		if _, ok := v[k]; ok {
			return false
		}
	}
	if t.Has("operation_id") {
		v["operation_id"] = rand.Text()
	}
	if t.Has("close_post") {
		v["close_post"] = false
	}
	return t.Allows(v)
}

func (t *Tool) Allows(v map[string]any) bool {
	if !t.Write() || !t.Valid(v) || !safe(v) {
		return false
	}
	if t.Name == "tentura_ties_set" {
		return v["tie_id"] == nil && v["kind"] != nil && v["from_id"] != nil && v["to_id"] != nil
	}
	return true
}

func safe(value any) bool {
	switch x := value.(type) {
	case []any:
		for _, item := range x {
			if !safe(item) {
				return false
			}
		}
	case map[string]any:
		for k, item := range x {
			switch k {
			case "action", "op", "status", "answer", "outcome", "mode":
				s, _ := item.(string)
				for _, part := range strings.Split(strings.ToLower(s), "_") {
					switch part {
					case "cancel", "delete", "block", "remove", "withdraw", "close", "leave", "revoke", "ban", "clear", "decline", "reject", "rejected", "discard":
						return false
					}
				}
			case "close_post", "remove_from_room", "clear_quiet_hours", "clear_snooze":
				if item != false {
					return false
				}
			}
			if !safe(item) {
				return false
			}
		}
	}
	return true
}
