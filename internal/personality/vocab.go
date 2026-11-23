package personality

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Vocabulary cards (BE-18, CARD-3.1/3.2). A vocabulary card belongs to a
// topic but to no note: it is stored with the pseudo note id "vocab", so the
// topic's card grid shows it in one "Từ vựng" group and reviews treat it
// like any card. Front = the word, WhatToDo = the meaning.
const (
	vocabNoteID     = "vocab"
	vocabGroupTitle = "Từ vựng"
	kindNote        = "note"
	kindVocab       = "vocab"
)

func kindOf(c cardItem) string {
	if c.Kind == kindVocab {
		return kindVocab
	}
	return kindNote
}

// photoURL signs a short read of a vocabulary picture. Signing is local
// (no network call), so it is cheap for every card of a grid page.
func (s *Service) photoURL(key *string) *string {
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

type vocabInput struct {
	ID                 string  `json:"id"`
	Word               string  `json:"word"`
	Phonetic           *string `json:"phonetic"`
	Meaning            string  `json:"meaning"`
	Example            *string `json:"example"`
	ExampleTranslation *string `json:"exampleTranslation"`
	PhotoKey           *string `json:"photoKey"`
}

func (in *vocabInput) validate() error {
	in.Word, in.Meaning = strings.TrimSpace(in.Word), strings.TrimSpace(in.Meaning)
	in.Phonetic, in.Example, in.ExampleTranslation = optional(in.Phonetic), optional(in.Example), optional(in.ExampleTranslation)
	in.PhotoKey = optional(in.PhotoKey)
	switch {
	case uuid.Validate(in.ID) != nil:
		return apierr.Validation("Mã thẻ không hợp lệ.")
	case in.Word == "":
		return apierr.Validation("Từ không được để trống.")
	case in.Meaning == "":
		return apierr.Validation("Nghĩa không được để trống.")
	case utf8.RuneCountInString(in.Word) > 100:
		return apierr.Validation("Từ tối đa 100 ký tự.")
	case utf8.RuneCountInString(in.Meaning) > 300:
		return apierr.Validation("Nghĩa tối đa 300 ký tự.")
	case in.Phonetic != nil && utf8.RuneCountInString(*in.Phonetic) > 100:
		return apierr.Validation("Phiên âm tối đa 100 ký tự.")
	case in.Example != nil && utf8.RuneCountInString(*in.Example) > 500:
		return apierr.Validation("Câu ví dụ tối đa 500 ký tự.")
	case in.ExampleTranslation != nil && utf8.RuneCountInString(*in.ExampleTranslation) > 500:
		return apierr.Validation("Câu dịch tối đa 500 ký tự.")
	case in.PhotoKey != nil && (!strings.HasPrefix(*in.PhotoKey, media.VocabPrefix) || strings.Contains(*in.PhotoKey, "..")):
		return apierr.Validation("Ảnh không hợp lệ.")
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
	ctx := c.Request.Context()
	if req.PhotoKey != nil {
		if exists, err := s.Media.Exists(ctx, *req.PhotoKey); err != nil || !exists {
			web.Fail(c, apierr.Validation("Ảnh chưa tải lên xong. Vui lòng thử lại."))
			return
		}
	}
	now := s.Clock.Now().Format(time.RFC3339)
	card := cardItem{
		ID: req.ID, TopicID: topic.ID, NoteID: vocabNoteID, Front: req.Word, WhatToDo: req.Meaning,
		Kind: kindVocab, Phonetic: req.Phonetic, Example: req.Example, ExampleTranslation: req.ExampleTranslation,
		PhotoKey: req.PhotoKey, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	p := store.ForUser(web.Identity(c))
	err := s.Store.Transact(ctx, p, []store.TxOp{
		{SK: cardRefPrefix + card.ID, Put: cardRef{TopicID: card.TopicID, NoteID: card.NoteID}, Cond: store.Condition{MustNotExist: true}},
		{SK: cardKey(card), Put: card, Cond: store.Condition{MustNotExist: true}},
		{SK: topicKey(topic.ID), Check: true, Cond: store.Condition{MustExist: true}},
	})
	if errors.Is(err, store.ErrConditionFailed) {
		web.Fail(c, apierr.IDConflict)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, s.toCard(card, s.noteTitle(c, vocabNoteID)))
}
