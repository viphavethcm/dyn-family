package personality

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/web"
)

// Vocabulary cards (BE-18, CARD-3.1/3.2). A vocabulary card belongs to a
// topic and, when made from a note ("Flashcard mới" > Từ vựng), to that
// note too; reviews treat it like any card.
// Front = the word, WhatToDo = the meaning.
const (
	kindNote  = "note"
	kindVocab = "vocab"
)

func kindOf(c cardItem) string {
	if c.Kind == kindVocab {
		return kindVocab
	}
	return kindNote
}

// dropMedia deletes vocabulary pictures and pronunciations nothing refers
// to any more (a deleted card, a replaced or removed file; Di 26-27/11).
// Best effort: the data change already happened, a leftover object only
// costs storage.
func (s *Service) dropMedia(c *gin.Context, keys ...*string) {
	for _, key := range keys {
		if key == nil || s.Media == nil ||
			!(strings.HasPrefix(*key, media.VocabPrefix) || strings.HasPrefix(*key, media.SoundPrefix)) {
			continue
		}
		if err := s.Media.Delete(c.Request.Context(), *key); err != nil {
			web.Logger(c).Warn("vocabulary media not deleted", "err", err)
		}
	}
}

// replaced reports whether a card's media key changed from cur to next.
func replaced(cur, next *string) bool {
	return cur != nil && (next == nil || *next != *cur)
}

// signedURL signs a short read of a vocabulary picture or pronunciation. Signing is local
// (no network call), so it is cheap for every card of a grid page.
func (s *Service) signedURL(key *string) *string {
	if key == nil || *key == "" || s.Media == nil {
		return nil
	}
	url, err := s.Media.PresignGet(context.Background(), *key)
	if err != nil {
		return nil
	}
	return &url
}

func (s *Service) newVocabPhoto(c *gin.Context) {
	key := media.VocabPrefix + uuid.NewString() + ".jpg"
	up, err := s.Media.PresignUpload(c.Request.Context(), key)
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"photoKey": key, "upload": up})
}

// newVocabSound reserves a key for a word's pronunciation (an MP3 of at
// most 5 MB) and signs its upload; the card refers to it by soundKey.
func (s *Service) newVocabSound(c *gin.Context) {
	key := media.SoundPrefix + uuid.NewString() + ".mp3"
	up, err := s.Media.PresignUpload(c.Request.Context(), key)
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"soundKey": key, "upload": up})
}

// wordClasses are the parts of speech a word card can have (Di, 26/11).
var wordClasses = []string{"noun", "verb", "adj", "adv", "pron", "prep", "conj", "interj", "phrase"}

type vocabInput struct {
	ID                 string  `json:"id"`
	Word               string  `json:"word"`
	Phonetic           *string `json:"phonetic"`
	Meaning            string  `json:"meaning"`
	Example            *string `json:"example"`
	ExampleTranslation *string `json:"exampleTranslation"`
	PhotoKey           *string `json:"photoKey"`
	// PartOfSpeech: one of wordClasses (optional). Meaning is the English
	// meaning, MeaningVi the Vietnamese one; at least one is needed.
	PartOfSpeech *string `json:"partOfSpeech"`
	MeaningVi    *string `json:"meaningVi"`
	// SoundKey: the pronunciation from POST /v1/vocab/sounds (optional).
	SoundKey *string `json:"soundKey"`
	// NoteID links the word to a note of the same topic (optional).
	NoteID *string `json:"noteId"`
}

func (in *vocabInput) validate() error {
	in.Word, in.Meaning = strings.TrimSpace(in.Word), strings.TrimSpace(in.Meaning)
	in.Phonetic, in.Example, in.ExampleTranslation = optional(in.Phonetic), optional(in.Example), optional(in.ExampleTranslation)
	in.PhotoKey, in.NoteID = optional(in.PhotoKey), optional(in.NoteID)
	in.PartOfSpeech, in.MeaningVi = optional(in.PartOfSpeech), optional(in.MeaningVi)
	in.SoundKey = optional(in.SoundKey)
	switch {
	case uuid.Validate(in.ID) != nil:
		return apierr.Validation("Mã thẻ không hợp lệ.")
	case in.Word == "":
		return apierr.Validation("Từ không được để trống.")
	case in.Meaning == "" && in.MeaningVi == nil:
		return apierr.Validation("Cần nghĩa Tiếng Anh hoặc nghĩa Tiếng Việt.")
	case in.MeaningVi != nil && utf8.RuneCountInString(*in.MeaningVi) > 300:
		return apierr.Validation("Nghĩa Tiếng Việt tối đa 300 ký tự.")
	case in.PartOfSpeech != nil && !slices.Contains(wordClasses, *in.PartOfSpeech):
		return apierr.Validation("Loại từ không hợp lệ.")
	case utf8.RuneCountInString(in.Word) > 100:
		return apierr.Validation("Từ tối đa 100 ký tự.")
	case utf8.RuneCountInString(in.Meaning) > 300:
		return apierr.Validation("Nghĩa Tiếng Anh tối đa 300 ký tự.")
	case in.Phonetic != nil && utf8.RuneCountInString(*in.Phonetic) > 100:
		return apierr.Validation("Phiên âm tối đa 100 ký tự.")
	case in.Example != nil && utf8.RuneCountInString(*in.Example) > 500:
		return apierr.Validation("Câu ví dụ tối đa 500 ký tự.")
	case in.ExampleTranslation != nil && utf8.RuneCountInString(*in.ExampleTranslation) > 500:
		return apierr.Validation("Câu dịch tối đa 500 ký tự.")
	case in.PhotoKey != nil && (!strings.HasPrefix(*in.PhotoKey, media.VocabPrefix) || strings.Contains(*in.PhotoKey, "..")):
		return apierr.Validation("Ảnh không hợp lệ.")
	case in.SoundKey != nil && (!strings.HasPrefix(*in.SoundKey, media.SoundPrefix) ||
		!strings.HasSuffix(*in.SoundKey, ".mp3") || strings.Contains(*in.SoundKey, "..")):
		return apierr.Validation("File âm thanh không hợp lệ.")
	}
	return nil
}

// createVocab adds a word to a topic (CARD-3.1); it starts as a new card.
func (s *Service) createVocab(c *gin.Context) {
	var req vocabInput
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	topic, ok := s.requireTopic(c, c.Param("id"))
	if !ok {
		return
	}
	noteID, ok := s.noteForCard(c, req.NoteID, topic.ID)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if req.PhotoKey != nil {
		if exists, err := s.Media.Exists(ctx, *req.PhotoKey); err != nil || !exists {
			web.Fail(c, apierr.Validation("Ảnh chưa tải lên xong. Vui lòng thử lại."))
			return
		}
	}
	if req.SoundKey != nil {
		if exists, err := s.Media.Exists(ctx, *req.SoundKey); err != nil || !exists {
			web.Fail(c, apierr.Validation("File âm thanh chưa tải lên xong. Vui lòng thử lại."))
			return
		}
	}
	now := s.Clock.Now()
	card := cardItem{
		ID: req.ID, TopicID: topic.ID, NoteID: noteID, SortKey: newSortKey(now), Front: req.Word, WhatToDo: req.Meaning,
		Kind: kindVocab, Phonetic: req.Phonetic, Example: req.Example, ExampleTranslation: req.ExampleTranslation,
		PhotoKey: req.PhotoKey, PartOfSpeech: req.PartOfSpeech, MeaningVi: req.MeaningVi, SoundKey: req.SoundKey, Version: 1, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}
	if s.putNewCard(c, card) {
		c.JSON(http.StatusCreated, s.toCard(card, s.titles(c)))
	}
}
