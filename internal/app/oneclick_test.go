package app

import "testing"

func TestPlainConfirmationAndSpokenLanguage(t *testing.T) {
	if !plainConfirmation("Confirm the action “Publish”.") || plainConfirmation("The outward text contains a stored contact detail. Confirm the action “Publish”.") || plainConfirmation("") {
		t.Fatal("challenge misread")
	}
	var tr turn
	tr.hearLanguage("поставь обложку")
	if tr.Speaks != "ru" || !bool(tr.language) {
		t.Fatal("Russian not followed")
	}
	tr.hearLanguage("👍")
	if tr.Speaks != "ru" {
		t.Fatal("emoji changed language")
	}
	tr.hearLanguage("thanks")
	if tr.Speaks != "" {
		t.Fatal("still Russian")
	}
}
