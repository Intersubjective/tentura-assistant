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
Пришлите фотографии с подписью «Добавь к запросу про сад, первую сделай обложкой» или напишите инструкции позже.
/memory — показать сохранённые факты
/forget N — забыть факт и очистить контекст
/forget all — забыть все факты и очистить контекст
/clear — очистить контекст и сбросить подтверждение
/disconnect — отключить Tentura, стереть локальную переписку и память
/connect — подключить Tentura`
