package personality

import (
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
		card["status"] != "new" || card["photoUrl"] == nil || card["noteTitle"] != "Từ vựng" || card["noteDeleted"] != false {
		t.Fatalf("vocab card: %v", card)
	}
	grid := h.must(t, h.do(t, di, "GET", "/v1/topics/"+topic+"/cards", nil), 200)
	g := grid["groups"].([]any)[0].(map[string]any)
	if g["noteId"] != "vocab" || g["noteTitle"] != "Từ vựng" {
		t.Fatalf("group: %v", g)
	}
	// Required fields and isolation (S7).
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{"id": uuid.NewString(), "word": "x"}), 400)
	h.must(t, h.do(t, bob, "POST", "/v1/topics/"+topic+"/vocab", map[string]any{"id": uuid.NewString(), "word": "x", "meaning": "y"}), 404)
}
