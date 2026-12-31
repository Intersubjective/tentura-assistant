package agent

import "testing"

func TestPostWord(t *testing.T) {
	for _, s := range []string{"создай пост", "в посте про сад", "new post", "опубликуй посты"} {
		if !postWord.MatchString(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{"поставь фото", "после обеда", "постоянно", "создай запрос"} {
		if postWord.MatchString(s) {
			t.Error(s)
		}
	}
}
