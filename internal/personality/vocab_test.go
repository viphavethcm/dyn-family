package personality

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// CARD-3.1/3.2: a word with phonetic, meaning, example, translation and a
// picture; it sits in the topic's "Từ vựng" group and is a new card.
func TestCARD31_VocabularyCard(t *testing.T) {
	h := newHarness(t)
	topic := h.topic(t, di, "Tiếng Anh")
	slot := h.must(t, h.do(t, di, "POST", "/v1/vocab/photos", nil), 201)
	key := slot["photoKey"].(string)

	body := map[string]any{
		"id": uuid.NewString(), "word": " resilient ", "phonetic": "/rɪˈzɪliənt/", "meaning": "kiên cường",
		"example": "She is resilient.", "exampleTranslation": "Cô ấy rất kiên cường.", "photoKey": key,
	}
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", body), 400) // not uploaded yet
	h.media.MarkUploaded(key)
	card := h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", body), 201)
	if card["kind"] != "vocab" || card["front"] != "resilient" || card["whatToDo"] != "kiên cường" ||
		card["state"] != "new" || card["photoUrl"] == nil || card["noteId"] != nil || card["noteDeleted"] != false {
		t.Fatalf("vocab card: %v", card)
	}
	grid := h.must(t, h.do(t, di, "GET", "/v1/topics/"+topic+"/cards", nil), 200)
	if grid["totalCount"] != float64(1) {
		t.Fatalf("grid: %v", grid)
	}
	// Editing a word: new meaning and translation, picture kept, then removed.
	id := card["id"].(string)
	edit := map[string]any{
		"version": card["version"], "front": "resilient", "whatToDo": "bền bỉ", "phonetic": "/rɪˈzɪliənt/",
		"example": "She is resilient.", "exampleTranslation": "Cô ấy bền bỉ.", "photoKey": card["photoKey"],
	}
	edited := h.must(t, h.do(t, di, "PUT", "/v1/cards/"+id, edit), 200)
	if edited["whatToDo"] != "bền bỉ" || edited["exampleTranslation"] != "Cô ấy bền bỉ." || edited["photoUrl"] == nil {
		t.Fatalf("edited: %v", edited)
	}
	edit["version"], edit["photoKey"] = edited["version"], "vocab/not-uploaded.jpg"
	h.must(t, h.do(t, di, "PUT", "/v1/cards/"+id, edit), 400)
	edit["photoKey"] = nil
	if got := h.must(t, h.do(t, di, "PUT", "/v1/cards/"+id, edit), 200); got["photoUrl"] != nil {
		t.Fatalf("picture not removed: %v", got)
	}
	if ok, _ := h.media.Exists(context.Background(), key); ok {
		t.Fatal("removed picture still in the bucket")
	}
	// Deleting a word card deletes its picture too.
	slot2 := h.must(t, h.do(t, di, "POST", "/v1/vocab/photos", nil), 201)
	key2 := slot2["photoKey"].(string)
	h.media.MarkUploaded(key2)
	word := h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{
		"id": uuid.NewString(), "word": "brave", "meaning": "dũng cảm", "photoKey": key2,
	}), 201)
	h.must(t, h.do(t, di, "DELETE", "/v1/cards/"+word["id"].(string), nil), 204)
	if ok, _ := h.media.Exists(context.Background(), key2); ok {
		t.Fatal("deleted card's picture still in the bucket")
	}
	// A pronunciation MP3: uploaded first, signed on read, deleted with the card.
	sound := h.must(t, h.do(t, di, "POST", "/v1/vocab/sounds", nil), 201)
	soundKey := sound["soundKey"].(string)
	said := map[string]any{"id": uuid.NewString(), "word": "hello", "meaning": "greeting", "soundKey": soundKey}
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", said), 400) // not uploaded yet
	h.media.MarkUploaded(soundKey)
	spoken := h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", said), 201)
	if spoken["soundUrl"] == nil || spoken["soundKey"] != soundKey {
		t.Fatalf("sound: %v", spoken)
	}
	h.must(t, h.do(t, di, "DELETE", "/v1/cards/"+spoken["id"].(string), nil), 204)
	if ok, _ := h.media.Exists(context.Background(), soundKey); ok {
		t.Fatal("deleted card's sound still in the bucket")
	}
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{
		"id": uuid.NewString(), "word": "x", "meaning": "y", "soundKey": "vocab/not-a-sound.jpg",
	}), 400)

	// Part of speech and the Vietnamese meaning; one meaning is enough.
	viOnly := h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{
		"id": uuid.NewString(), "word": "run", "partOfSpeech": "verb", "meaningVi": "chạy",
	}), 201)
	if viOnly["partOfSpeech"] != "verb" || viOnly["meaningVi"] != "chạy" || viOnly["whatToDo"] != "" {
		t.Fatalf("vi-only word: %v", viOnly)
	}
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{
		"id": uuid.NewString(), "word": "run", "partOfSpeech": "noun-ish", "meaning": "x",
	}), 400)
	// Required fields and isolation (S7).
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{"id": uuid.NewString(), "word": "x"}), 400)
	h.must(t, h.do(t, bob, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{"id": uuid.NewString(), "word": "x", "meaning": "y"}), 404)
}
