package app

import "strings"

type language bool

func locale(code string) language {
	base, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(code, "_", "-")), "-")
	switch base {
	case "ru", "uk", "be", "kk":
		return true
	}
	return false
}
func (l language) tr(en, ru string) string {
	if l {
		return ru
	}
	return en
}

const helpRU = `Помогу найти людей и запросы, проверить активность или подготовить запрос. Можно и просто поговорить.
Для изменений попрошу подтвердить действие кнопкой. Удаление и другие необратимые действия доступны только в приложении.
/memory — показать сохранённые факты
/forget N — забыть факт и очистить контекст
/forget all — забыть все факты и очистить контекст
/clear — очистить контекст и сбросить подтверждение
/disconnect — отключить Tentura, стереть локальную переписку и память
/connect — подключить Tentura`

// Translate only known options within their own fields. User-authored text,
// including names and messages that happen to match an enum, stays verbatim.
var notificationCategoriesRU = map[string]string{
	"asksOfMe": "просьбы ко мне", "unblocksMe": "можно продолжить работу", "coordination": "координация", "connections": "связи", "ambient": "фоновые события", "postsSharedWithMe": "присланные записи",
}
var optionRU = map[string]map[string]string{
	"surface": {"myWork": "моя работа", "activity": "активность", "fieldPersonLinks": "связи людей на карте"},
	"kind":    {"resolved": "решено", "dismissed": "скрыто", "statement": "отзыв", "response": "ответ", "know_each_other": "знакомы", "from_vouches_to": "первый поручается за второго", "to_vouches_from": "второй поручается за первого"},
	"action": {
		"set_limited": "ограничить доступность", "pause": "приостановить", "resume": "возобновить",
		"react": "поставить реакцию", "poll_create": "создать опрос", "poll_vote": "проголосовать", "baton_create": "создать эстафету", "baton_update": "изменить эстафету", "baton_respond": "ответить на эстафету", "baton_partner_respond": "ответить как партнёр", "baton_select": "выбрать участника эстафеты", "mark_read": "отметить прочитанным", "now_line": "обновить строку текущего состояния", "semantic_done": "отметить выполнение",
		"outcome": "указать итог", "story": "рассказать об итогах", "split": "распределить доли", "acknowledge": "подтвердить ознакомление", "mark": "отметить", "support": "поддержать", "done": "отметить выполнение", "skip": "пропустить",
	},
	"scope":           {"discussion": "обсуждение", "questions": "вопросы", "unpinned_only": "только незакреплённые", "all": "все"},
	"poll_type":       {"single": "один ответ", "multiple": "несколько ответов", "range": "диапазон"},
	"mode":            {"by_tags": "по меткам", "gather": "собрать вместе"},
	"status":          {"needsMe": "требует моего участия", "watching": "наблюдаю", "enough_help": "помощи достаточно", "open": "открыт", "needs_more_help": "нужна ещё помощь"},
	"push_categories": notificationCategoriesRU, "email_categories": notificationCategoriesRU,
	"muted_in_app_event_classes": {"coordination_churn": "изменения координации", "request_progress": "ход запроса"},
	"email_digest":               {"off": "выключен", "daily": "ежедневно", "weekly": "еженедельно"},
	"locale":                     {"en": "английский", "ru": "русский"},
	"outcome":                    {"created": "создано", "unknown": "неизвестно", "none": "нет", "accepted": "принято", "skipped": "пропущено", "disabled": "выключено", "enabled": "включено", "done": "выполнено", "notDone": "не выполнено", "cantJudge": "не могу оценить"},
	"op":                         {"add": "добавить", "keep": "оставить"},
	"answer":                     {"confirm": "подтвердить"},
	"hero_icon_id":               {"gear": "шестерёнка", "sparkle": "искра", "sun": "солнце", "heart": "сердце", "music": "музыка", "none": "без значка"},
	"hero_color_id":              {"blue": "синий", "green": "зелёный", "orange": "оранжевый", "purple": "фиолетовый", "yellow": "жёлтый", "none": "без цвета"},
	"attribution":                {"named": "с именем", "anonymous": "анонимно"},
}
