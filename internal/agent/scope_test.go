package agent

import (
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"testing"
)

func TestNoBroaderSeenMark(t *testing.T) {
	const global = "tentura_attention_mark_all_seen"
	const local = "tentura_attention_mark_request_seen"
	const single = "tentura_attention_mark_seen"
	list := catalog.List{global: {}, local: {}, single: {}}
	for input, want := range map[string]string{
		"Отметь это уведомление прочитанным":                     "",
		"Пометь новые записи в поле как просмотренные":           "",
		"Отметь все уведомления о новых участниках прочитанными": "",
		"Не отмечай все уведомления прочитанными":                "",
		"mark all notifications from Jane as read":               "",
		"Отметь все уведомления по запросу Книги прочитанными":   local,
		"Отметь все уведомления как прочитанные.":                global,
		"Mark all notifications as read":                         global,
	} {
		got := scopedCatalog(list, input)
		if got[single] == nil || (got[global] != nil) != (want == global) || (got[local] != nil) != (want == local) {
			t.Error(input, got)
		}
	}
	if len(list) != 3 {
		t.Fatal("mutated shared catalog")
	}
}
