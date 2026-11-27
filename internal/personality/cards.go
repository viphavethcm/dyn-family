package personality

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Cards (R1: BE-22, BE-23). Items in the user's partition:
//
//	CARD#<topic>#<sortKey>#<card>  the card; sortKey = creation time, so a
//	                               topic's cards read in creation order and
//	                               get a stable number (R1-23.3)
//	CARDREF#<card>                 points at the card's key (find by id)
//	NCARD#<note>#<card>            marker: the card is linked to that note;
//	                               counted for the note's "N thẻ"
//
// A card belongs to exactly one topic; the note link is optional and can
// change (R1-22.5). The card also files itself in the sparse index gsi1
// under bucket REV#<topic> (see reindex) so review counts and queues never
// scan every card (R1-21.6).
const (
	cardPrefix     = "CARD#"
	cardRefPrefix  = "CARDREF#"
	noteCardPrefix = "NCARD#"
	learnedDays    = 7 // "đã thuộc" from an interval of 7 days (§3)
	maxListLimit   = 200
)

// cardItem is what is stored.
type cardItem struct {
	ID       string  `dynamodbav:"id"`
	TopicID  string  `dynamodbav:"topicId"`
	NoteID   string  `dynamodbav:"noteId"`
	SortKey  string  `dynamodbav:"sortKey"`
	Front    string  `dynamodbav:"front"`
	WhatToDo string  `dynamodbav:"whatToDo"`
	Keywords *string `dynamodbav:"keywords"`
	Pitfalls *string `dynamodbav:"pitfalls"` // shown as "Note" (R1)
	// Optional longer parts of a question card's back (Di, 27/11).
	Explanation    *string `dynamodbav:"explanation,omitempty"`
	HowItWorks     *string `dynamodbav:"howItWorks,omitempty"`
	Risks          *string `dynamodbav:"risks,omitempty"`
	Step           int     `dynamodbav:"step"`
	IntervalDays   *int    `dynamodbav:"intervalDays"`
	NextReviewDate *string `dynamodbav:"nextReviewDate"`
	LastReviewedAt *string `dynamodbav:"lastReviewedAt"`
	// FirstReviewedAt: new cards count against the daily cap (REV-1.5).
	FirstReviewedAt *string `dynamodbav:"firstReviewedAt"`
	// LastReviewID: only the latest grade can be undone (REV-2.3).
	LastReviewID *string `dynamodbav:"lastReviewId"`
	// Vocabulary cards (BE-18): Front is the word, WhatToDo the meaning.
	Kind     string  `dynamodbav:"kind,omitempty"`
	Phonetic *string `dynamodbav:"phonetic,omitempty"`
	Example  *string `dynamodbav:"example,omitempty"`
	// Grammar: a free note on how the word is used, shown in red on the
	// back (Di, 27/11; replaced the example translation).
	Grammar  *string `dynamodbav:"grammar,omitempty"`
	PhotoKey *string `dynamodbav:"photoKey,omitempty"`
	// PartOfSpeech is one of wordClasses; MeaningVi the Vietnamese meaning
	// (WhatToDo holds the English one) (Di, 26/11).
	PartOfSpeech *string `dynamodbav:"partOfSpeech,omitempty"`
	MeaningVi    *string `dynamodbav:"meaningVi,omitempty"`
	// SoundKey is the word's pronunciation MP3 under soundtext/ (Di, 27/11).
	SoundKey  *string `dynamodbav:"soundKey,omitempty"`
	Version   int64   `dynamodbav:"version"`
	CreatedAt string  `dynamodbav:"createdAt"`
	UpdatedAt string  `dynamodbav:"updatedAt"`
	// Sparse review index (gsi1).
	IndexPK string `dynamodbav:"gsi1pk,omitempty"`
	IndexSK string `dynamodbav:"gsi1sk,omitempty"`
}

// cardRef is CARDREF#<card>.
type cardRef struct {
	TopicID string `dynamodbav:"topicId"`
	Key     string `dynamodbav:"key"`
}

type noteCardMarker struct {
	CardID string `dynamodbav:"cardId"`
}

func cardPrefixForTopic(topicID string) string { return cardPrefix + topicID + "#" }
func cardKey(c cardItem) string                { return cardPrefixForTopic(c.TopicID) + c.SortKey + "#" + c.ID }
func noteCardKey(noteID, cardID string) string { return noteCardPrefix + noteID + "#" + cardID }
func noteCardPrefixFor(noteID string) string   { return noteCardPrefix + noteID + "#" }

// reviewBucket is the gsi1 bucket of a topic's cards.
func reviewBucket(topicID string) string { return "REV#" + topicID }

// reindex files the card in the index: new cards by creation order
// ("N#…"), reviewed cards by next review day ("D#…"), so "due today" is a
// key range and "next new cards" is the head of the N# range.
func (c *cardItem) reindex(p store.Partition) {
	c.IndexPK = store.IndexKey(p, reviewBucket(c.TopicID))
	if c.Step == 0 || c.NextReviewDate == nil {
		c.IndexSK = "N#" + c.SortKey + "#" + c.ID
	} else {
		c.IndexSK = "D#" + *c.NextReviewDate + "#" + c.ID
	}
}

// Card states (R1-23.2, §3): new = never reviewed; due = reviewed and the
// next review is today or earlier; done = interval ≥ 7 days ("đã thuộc");
// learning = the rest.
const (
	stateNew      = "new"
	stateDue      = "due"
	stateDone     = "done"
	stateLearning = "learning"
)

func stateOf(c cardItem, today string) string {
	switch {
	case c.Step == 0:
		return stateNew
	case c.NextReviewDate != nil && *c.NextReviewDate <= today:
		return stateDue
	case c.IntervalDays != nil && *c.IntervalDays >= learnedDays:
		return stateDone
	default:
		return stateLearning
	}
}

// Card is the API shape (OpenAPI Card).
type Card struct {
	ID string `json:"id"`
	// Number is the card's place in its topic by creation (R1-23.3); 0 when
	// the response is not a topic list.
	Number      int     `json:"number,omitempty"`
	TopicID     string  `json:"topicId"`
	NoteID      *string `json:"noteId"`
	NoteTitle   *string `json:"noteTitle"`
	NoteDeleted bool    `json:"noteDeleted"`
	Front       string  `json:"front"`
	WhatToDo    string  `json:"whatToDo"`
	Keywords    *string `json:"keywords"`
	Pitfalls    *string `json:"pitfalls"`
	Explanation *string `json:"explanation"`
	HowItWorks  *string `json:"howItWorks"`
	Risks       *string `json:"risks"`
	// State is new, due, done or learning; Status/Due are kept for older apps.
	State           string  `json:"state"`
	Status          string  `json:"status"`
	Due             bool    `json:"due"`
	Step            int     `json:"step"`
	IntervalDays    *int    `json:"intervalDays"`
	NextReviewDate  *string `json:"nextReviewDate"`
	LastReviewedAt  *string `json:"lastReviewedAt"`
	FirstReviewedAt *string `json:"firstReviewedAt"`
	LastReviewID    *string `json:"lastReviewId"`
	Kind            string  `json:"kind"`
	Phonetic        *string `json:"phonetic"`
	Example         *string `json:"example"`
	Grammar         *string `json:"grammar"`
	PhotoURL        *string `json:"photoUrl"`
	// PhotoKey is sent back unchanged by an edit that keeps the picture.
	PhotoKey     *string `json:"photoKey"`
	PartOfSpeech *string `json:"partOfSpeech"`
	MeaningVi    *string `json:"meaningVi"`
	// SoundURL is a presigned GET of the pronunciation (15 minutes);
	// SoundKey is sent back unchanged by an edit that keeps it.
	SoundURL  *string `json:"soundUrl"`
	SoundKey  *string `json:"soundKey"`
	Version   int64   `json:"version"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
}

// noteTitles resolves note titles once per request.
type noteTitles struct {
	s     *Service
	c     *gin.Context
	cache map[string]*string
}

func (s *Service) titles(c *gin.Context) *noteTitles {
	return &noteTitles{s: s, c: c, cache: map[string]*string{}}
}

// of returns the title, or nil when the note is gone.
func (t *noteTitles) of(noteID string) *string {
	if v, ok := t.cache[noteID]; ok {
		return v
	}
	var n noteItem
	var title *string
	if t.s.Store.Get(t.c.Request.Context(), store.ForUser(web.Identity(t.c)), noteKey(noteID), &n) == nil {
		title = &n.Title
	}
	t.cache[noteID] = title
	return title
}

func (s *Service) toCard(c cardItem, titles *noteTitles) Card {
	today := clock.Today(s.Clock)
	state := stateOf(c, today)
	status := "learning"
	switch {
	case c.Step == 0:
		status = "new"
	case c.IntervalDays != nil && *c.IntervalDays >= learnedDays:
		status = "learned"
	}
	out := Card{
		ID: c.ID, TopicID: c.TopicID, Front: c.Front, WhatToDo: c.WhatToDo, Keywords: c.Keywords, Pitfalls: c.Pitfalls,
		Explanation: c.Explanation, HowItWorks: c.HowItWorks, Risks: c.Risks,
		State: state, Status: status, Due: state == stateDue, Step: c.Step, IntervalDays: c.IntervalDays,
		NextReviewDate: c.NextReviewDate, LastReviewedAt: c.LastReviewedAt, FirstReviewedAt: c.FirstReviewedAt,
		LastReviewID: c.LastReviewID, Kind: kindOf(c), Phonetic: c.Phonetic, Example: c.Example,
		Grammar: c.Grammar, PhotoURL: s.signedURL(c.PhotoKey), PhotoKey: c.PhotoKey,
		PartOfSpeech: c.PartOfSpeech, MeaningVi: c.MeaningVi,
		SoundURL: s.signedURL(c.SoundKey), SoundKey: c.SoundKey,
		Version: c.Version, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
	// R1-22.6: no note ever (noteId null) vs. the note was deleted.
	if c.NoteID != "" {
		id := c.NoteID
		out.NoteID = &id
		out.NoteTitle = titles.of(c.NoteID)
		out.NoteDeleted = out.NoteTitle == nil
	}
	return out
}

type cardInput struct {
	Front    string  `json:"front"`
	WhatToDo string  `json:"whatToDo"`
	Keywords *string `json:"keywords"`
	Pitfalls *string `json:"pitfalls"`
	// Giải thích, Cách hoạt động, Rủi ro: optional (Di, 27/11).
	Explanation *string `json:"explanation"`
	HowItWorks  *string `json:"howItWorks"`
	Risks       *string `json:"risks"`
	NoteID      *string `json:"noteId"`
}

// maxLongPart caps Giải thích, Cách hoạt động and Rủi ro.
const maxLongPart = 2000

func optional(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

// validate: front and "Đáp án" (whatToDo, once "Làm gì") required; keywords,
// Note, Giải thích, Cách hoạt động and Rủi ro optional (R1-22.3, Di 27/11).
func (in *cardInput) validate() error {
	in.Front, in.WhatToDo = strings.TrimSpace(in.Front), strings.TrimSpace(in.WhatToDo)
	in.Keywords, in.Pitfalls, in.NoteID = optional(in.Keywords), optional(in.Pitfalls), optional(in.NoteID)
	in.Explanation, in.HowItWorks, in.Risks = optional(in.Explanation), optional(in.HowItWorks), optional(in.Risks)
	switch {
	case in.Front == "":
		return apierr.Validation("Mặt trước không được để trống.")
	case in.WhatToDo == "":
		return apierr.Validation("Phần \"Đáp án\" không được để trống.")
	case utf8.RuneCountInString(in.Front) > 300:
		return apierr.Validation("Mặt trước tối đa 300 ký tự.")
	case utf8.RuneCountInString(in.WhatToDo) > 1000:
		return apierr.Validation("Phần \"Đáp án\" tối đa 1000 ký tự.")
	case in.Keywords != nil && utf8.RuneCountInString(*in.Keywords) > 300:
		return apierr.Validation("Từ khóa tối đa 300 ký tự.")
	case in.Pitfalls != nil && utf8.RuneCountInString(*in.Pitfalls) > 1000:
		return apierr.Validation("Phần \"Note\" tối đa 1000 ký tự.")
	case in.Explanation != nil && utf8.RuneCountInString(*in.Explanation) > maxLongPart:
		return apierr.Validation("Phần \"Giải thích\" tối đa 2000 ký tự.")
	case in.HowItWorks != nil && utf8.RuneCountInString(*in.HowItWorks) > maxLongPart:
		return apierr.Validation("Phần \"Cách hoạt động\" tối đa 2000 ký tự.")
	case in.Risks != nil && utf8.RuneCountInString(*in.Risks) > maxLongPart:
		return apierr.Validation("Phần \"Rủi ro\" tối đa 2000 ký tự.")
	}
	return nil
}

// noteForCard checks an optional note link: it must exist and be in the
// card's topic (R1-22.4).
func (s *Service) noteForCard(c *gin.Context, noteID *string, topicID string) (string, bool) {
	if noteID == nil {
		return "", true
	}
	var n noteItem
	if err := s.Store.Get(c.Request.Context(), store.ForUser(web.Identity(c)), noteKey(*noteID), &n); err != nil {
		web.Fail(c, apierr.Validation("Ghi chú gắn với thẻ không tồn tại."))
		return "", false
	}
	if n.TopicID != topicID {
		web.Fail(c, apierr.Validation("Ghi chú gắn với thẻ phải cùng chủ đề."))
		return "", false
	}
	return n.ID, true
}

func newSortKey(t time.Time) string { return t.UTC().Format(sortKeyLayout) }

// putNewCard writes card, ref, optional note marker and the topic check.
func (s *Service) putNewCard(c *gin.Context, card cardItem) bool {
	p := store.ForUser(web.Identity(c))
	card.reindex(p)
	ops := []store.TxOp{
		{SK: cardRefPrefix + card.ID, Put: cardRef{TopicID: card.TopicID, Key: cardKey(card)}, Cond: store.Condition{MustNotExist: true}},
		{SK: cardKey(card), Put: card, Cond: store.Condition{MustNotExist: true}},
		{SK: topicKey(card.TopicID), Check: true, Cond: store.Condition{MustExist: true}},
	}
	if card.NoteID != "" {
		ops = append(ops, store.TxOp{SK: noteCardKey(card.NoteID, card.ID), Put: noteCardMarker{CardID: card.ID}})
	}
	err := s.Store.Transact(c.Request.Context(), p, ops)
	if errors.Is(err, store.ErrConditionFailed) {
		web.Fail(c, apierr.IDConflict)
		return false
	}
	if err != nil {
		web.Fail(c, err)
		return false
	}
	return true
}

func (s *Service) newCard(c *gin.Context, topicID string, req cardInput, id string) {
	noteID, ok := s.noteForCard(c, req.NoteID, topicID)
	if !ok {
		return
	}
	now := s.Clock.Now()
	card := cardItem{
		ID: id, TopicID: topicID, NoteID: noteID, SortKey: newSortKey(now), Front: req.Front, WhatToDo: req.WhatToDo,
		Keywords: req.Keywords, Pitfalls: req.Pitfalls, Version: 1,
		Explanation: req.Explanation, HowItWorks: req.HowItWorks, Risks: req.Risks,
		CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}
	if s.putNewCard(c, card) {
		c.JSON(http.StatusCreated, s.toCard(card, s.titles(c)))
	}
}

type createCardRequest struct {
	ID string `json:"id"`
	cardInput
}

func decodeCreateCard(c *gin.Context) (createCardRequest, bool) {
	var req createCardRequest
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return req, false
	}
	if _, err := uuid.Parse(req.ID); err != nil {
		web.Fail(c, apierr.Validation("Mã thẻ không hợp lệ."))
		return req, false
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return req, false
	}
	return req, true
}

// createTopicCard: POST /topics/{id}/cards, the note is optional (R1-22.2).
func (s *Service) createTopicCard(c *gin.Context) {
	req, ok := decodeCreateCard(c)
	if !ok {
		return
	}
	topic, ok := s.requireTopic(c, c.Param("id"))
	if !ok {
		return
	}
	s.newCard(c, topic.ID, req.cardInput, req.ID)
}

// createCard: POST /notes/{id}/cards, the topic comes from the note (CARD-1.1).
func (s *Service) createCard(c *gin.Context) {
	req, ok := decodeCreateCard(c)
	if !ok {
		return
	}
	var note noteItem
	if err := s.Store.Get(c.Request.Context(), store.ForUser(web.Identity(c)), noteKey(c.Param("id")), &note); err != nil {
		web.Fail(c, notFound(err))
		return
	}
	req.NoteID = &note.ID
	s.newCard(c, note.TopicID, req.cardInput, req.ID)
}

// loadCard finds a card by id, or answers 404.
func (s *Service) loadCard(c *gin.Context, id string) (cardItem, bool) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var ref cardRef
	if err := s.Store.Get(ctx, p, cardRefPrefix+id, &ref); err != nil {
		web.Fail(c, notFound(err))
		return cardItem{}, false
	}
	var card cardItem
	if err := s.Store.Get(ctx, p, ref.Key, &card); err != nil {
		web.Fail(c, notFound(err))
		return cardItem{}, false
	}
	return card, true
}

// updateCard edits the text and may change or remove the note link
// (R1-22.5); the review schedule is untouched.
func (s *Service) updateCard(c *gin.Context) {
	var req struct {
		Version int64 `json:"version"`
		cardInput
		// Vocabulary cards only (front = word, whatToDo = meaning). PUT
		// replaces them: null photoKey removes the picture.
		Phonetic     *string `json:"phonetic"`
		Example      *string `json:"example"`
		Grammar      *string `json:"grammar"`
		PhotoKey     *string `json:"photoKey"`
		PartOfSpeech *string `json:"partOfSpeech"`
		MeaningVi    *string `json:"meaningVi"`
		SoundKey     *string `json:"soundKey"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	cur, ok := s.loadCard(c, c.Param("id"))
	if !ok {
		return
	}
	vocab := kindOf(cur) == kindVocab
	var word vocabInput
	if vocab {
		word = vocabInput{
			ID: cur.ID, Word: req.Front, Meaning: req.WhatToDo, Phonetic: req.Phonetic, Example: req.Example,
			Grammar: req.Grammar, PhotoKey: req.PhotoKey,
			PartOfSpeech: req.PartOfSpeech, MeaningVi: req.MeaningVi, SoundKey: req.SoundKey,
		}
		if err := word.validate(); err != nil {
			web.Fail(c, err)
			return
		}
		req.Front, req.WhatToDo, req.NoteID = word.Word, word.Meaning, optional(req.NoteID)
	} else if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	titles := s.titles(c)
	if cur.Version != req.Version {
		web.Fail(c, apierr.VersionConflict.With("current", s.toCard(cur, titles)))
		return
	}
	noteID := cur.NoteID
	// Keeping a link to a deleted note is allowed (R1-22.6); a new link is checked.
	if req.NoteID == nil {
		noteID = ""
	} else if *req.NoteID != cur.NoteID {
		if noteID, ok = s.noteForCard(c, req.NoteID, cur.TopicID); !ok {
			return
		}
	}
	// A new picture or pronunciation must be uploaded already.
	if vocab && word.PhotoKey != nil && (cur.PhotoKey == nil || *cur.PhotoKey != *word.PhotoKey) {
		if exists, err := s.Media.Exists(c.Request.Context(), *word.PhotoKey); err != nil || !exists {
			web.Fail(c, apierr.Validation("Ảnh chưa tải lên xong. Vui lòng thử lại."))
			return
		}
	}
	if vocab && word.SoundKey != nil && (cur.SoundKey == nil || *cur.SoundKey != *word.SoundKey) {
		if exists, err := s.Media.Exists(c.Request.Context(), *word.SoundKey); err != nil || !exists {
			web.Fail(c, apierr.Validation("File âm thanh chưa tải lên xong. Vui lòng thử lại."))
			return
		}
	}
	p := store.ForUser(web.Identity(c))
	next := cur
	next.Front, next.WhatToDo = req.Front, req.WhatToDo
	if vocab {
		next.Phonetic, next.Example, next.Grammar, next.PhotoKey =
			word.Phonetic, word.Example, word.Grammar, word.PhotoKey
		next.PartOfSpeech, next.MeaningVi, next.SoundKey = word.PartOfSpeech, word.MeaningVi, word.SoundKey
	} else {
		next.Keywords, next.Pitfalls = req.Keywords, req.Pitfalls
		next.Explanation, next.HowItWorks, next.Risks = req.Explanation, req.HowItWorks, req.Risks
	}
	next.NoteID, next.Version, next.UpdatedAt = noteID, cur.Version+1, s.now()
	next.reindex(p)
	ops := []store.TxOp{{SK: cardKey(next), Put: next, Cond: store.Condition{ExpectedVersion: store.Version(cur.Version)}}}
	if cur.NoteID != next.NoteID {
		if cur.NoteID != "" {
			ops = append(ops, store.TxOp{SK: noteCardKey(cur.NoteID, cur.ID), Delete: true})
		}
		if next.NoteID != "" {
			ops = append(ops, store.TxOp{SK: noteCardKey(next.NoteID, next.ID), Put: noteCardMarker{CardID: next.ID}})
		}
	}
	err := s.Store.Transact(c.Request.Context(), p, ops)
	if errors.Is(err, store.ErrConditionFailed) {
		if latest, ok := s.loadCard(c, cur.ID); ok {
			web.Fail(c, apierr.VersionConflict.With("current", s.toCard(latest, titles)))
		}
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	if replaced(cur.PhotoKey, next.PhotoKey) {
		s.dropMedia(c, cur.PhotoKey)
	}
	if replaced(cur.SoundKey, next.SoundKey) {
		s.dropMedia(c, cur.SoundKey)
	}
	c.JSON(http.StatusOK, s.toCard(next, titles))
}

func (s *Service) deleteCard(c *gin.Context) {
	card, ok := s.loadCard(c, c.Param("id"))
	if !ok {
		return
	}
	ops := []store.TxOp{
		{SK: cardKey(card), Delete: true, Cond: store.Condition{MustExist: true}},
		{SK: cardRefPrefix + card.ID, Delete: true},
	}
	if card.NoteID != "" {
		ops = append(ops, store.TxOp{SK: noteCardKey(card.NoteID, card.ID), Delete: true})
	}
	if err := s.Store.Transact(c.Request.Context(), store.ForUser(web.Identity(c)), ops); err != nil {
		web.Fail(c, notFound(err))
		return
	}
	s.dropMedia(c, card.PhotoKey, card.SoundKey)
	c.Status(http.StatusNoContent)
}

// parseStates reads status=due,new,done (OR). Empty = all (R1-23.1).
func parseStates(raw string) (map[string]bool, error) {
	if strings.TrimSpace(raw) == "" || raw == "all" {
		return nil, nil
	}
	out := map[string]bool{}
	for _, v := range strings.Split(raw, ",") {
		switch v = strings.TrimSpace(v); v {
		case stateDue, stateNew, stateDone:
			out[v] = true
		case "learned": // MVP 1 name
			out[stateDone] = true
		default:
			return nil, apierr.Validation("Bộ lọc trạng thái không hợp lệ.")
		}
	}
	return out, nil
}

func encodeOffset(n int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(n)))
}

func decodeOffset(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || !strings.HasPrefix(string(raw), "o:") {
		return 0, apierr.InvalidCursor
	}
	n, err := strconv.Atoi(string(raw[2:]))
	if err != nil || n < 0 {
		return 0, apierr.InvalidCursor
	}
	return n, nil
}

// listCards: the topic's cards, flat, in creation order with a stable
// number, filtered by states (OR), with totalCount and shownCount
// (R1-23.1..23.5).
func (s *Service) listCards(c *gin.Context) {
	topic, ok := s.requireTopic(c, c.Param("id"))
	if !ok {
		return
	}
	states, err := parseStates(c.Query("status"))
	if err != nil {
		web.Fail(c, err)
		return
	}
	limit := 100
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxListLimit {
			web.Fail(c, apierr.Validation("Số mục mỗi trang phải từ 1 đến 200."))
			return
		}
		limit = n
	}
	offset, err := decodeOffset(c.Query("cursor"))
	if err != nil {
		web.Fail(c, err)
		return
	}
	var all []cardItem
	if err := queryAll(c, s.Store, store.ForUser(web.Identity(c)), cardPrefixForTopic(topic.ID), &all); err != nil {
		web.Fail(c, err)
		return
	}
	today := clock.Today(s.Clock)
	titles := s.titles(c)
	var shown []Card
	for i, ci := range all {
		if states != nil && !states[stateOf(ci, today)] {
			continue
		}
		card := s.toCard(ci, titles)
		card.Number = i + 1
		shown = append(shown, card)
	}
	page := []Card{}
	next := ""
	if offset < len(shown) {
		end := min(offset+limit, len(shown))
		page = shown[offset:end]
		if end < len(shown) {
			next = encodeOffset(end)
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"items": page, "totalCount": len(all), "shownCount": len(shown), "nextCursor": nullable(next),
	})
}
