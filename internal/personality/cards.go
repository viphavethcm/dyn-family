package personality

import (
	"errors"
	"net/http"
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

const (
	topicCardPrefix = "TCARD#"
	cardRefPrefix   = "CARDREF#"
	learnedDays     = 7 // "đã thuộc" from an interval of 7 days (§3)
)

// cardItem is TCARD#<topic>#<note>#<card>: grouped by source note so the
// topic grid reads in one query (BE-10). The note id stays when the note is
// deleted, so the card keeps its link (CARD-1.4).
type cardItem struct {
	ID             string  `dynamodbav:"id"`
	TopicID        string  `dynamodbav:"topicId"`
	NoteID         string  `dynamodbav:"noteId"`
	Front          string  `dynamodbav:"front"`
	WhatToDo       string  `dynamodbav:"whatToDo"`
	Keywords       *string `dynamodbav:"keywords"`
	Pitfalls       *string `dynamodbav:"pitfalls"`
	Step           int     `dynamodbav:"step"`
	IntervalDays   *int    `dynamodbav:"intervalDays"`
	NextReviewDate *string `dynamodbav:"nextReviewDate"`
	LastReviewedAt *string `dynamodbav:"lastReviewedAt"`
	// FirstReviewedAt: the app caps new cards at 10 per day (REV-1.5).
	FirstReviewedAt *string `dynamodbav:"firstReviewedAt"`
	// LastReviewID: only the latest grade can be undone (REV-2.3).
	LastReviewID *string `dynamodbav:"lastReviewId"`
	// Vocabulary cards (BE-18): Front is the word, WhatToDo the meaning.
	Kind               string  `dynamodbav:"kind,omitempty"`
	Phonetic           *string `dynamodbav:"phonetic,omitempty"`
	Example            *string `dynamodbav:"example,omitempty"`
	ExampleTranslation *string `dynamodbav:"exampleTranslation,omitempty"`
	PhotoKey           *string `dynamodbav:"photoKey,omitempty"`
	Version            int64   `dynamodbav:"version"`
	CreatedAt          string  `dynamodbav:"createdAt"`
	UpdatedAt          string  `dynamodbav:"updatedAt"`
}

// cardRef is CARDREF#<card>: finds a card by id for PUT/DELETE /cards/{id}.
type cardRef struct {
	TopicID string `dynamodbav:"topicId"`
	NoteID  string `dynamodbav:"noteId"`
}

// Card is the API shape (OpenAPI Card).
type Card struct {
	ID              string  `json:"id"`
	TopicID         string  `json:"topicId"`
	NoteID          string  `json:"noteId"`
	NoteTitle       *string `json:"noteTitle"`
	NoteDeleted     bool    `json:"noteDeleted"`
	Front           string  `json:"front"`
	WhatToDo        string  `json:"whatToDo"`
	Keywords        *string `json:"keywords"`
	Pitfalls        *string `json:"pitfalls"`
	Status          string  `json:"status"`
	Due             bool    `json:"due"`
	Step            int     `json:"step"`
	IntervalDays    *int    `json:"intervalDays"`
	NextReviewDate  *string `json:"nextReviewDate"`
	LastReviewedAt  *string `json:"lastReviewedAt"`
	FirstReviewedAt *string `json:"firstReviewedAt"`
	LastReviewID    *string `json:"lastReviewId"`
	// "note" or "vocab" (BE-18) and the vocabulary fields.
	Kind               string  `json:"kind"`
	Phonetic           *string `json:"phonetic"`
	Example            *string `json:"example"`
	ExampleTranslation *string `json:"exampleTranslation"`
	PhotoURL           *string `json:"photoUrl"`
	Version            int64   `json:"version"`
	CreatedAt          string  `json:"createdAt"`
	UpdatedAt          string  `json:"updatedAt"`
}

func cardPrefixForTopic(topicID string) string { return topicCardPrefix + topicID + "#" }
func cardPrefixForNote(topicID, noteID string) string {
	return cardPrefixForTopic(topicID) + noteID + "#"
}
func cardKey(c cardItem) string { return cardPrefixForNote(c.TopicID, c.NoteID) + c.ID }

// status per §3: new = never reviewed; learned = interval ≥ 7 days;
// due = reviewed at least once and the next review is today or earlier.
func status(c cardItem, today string) (string, bool) {
	if c.Step == 0 {
		return "new", false
	}
	due := c.NextReviewDate != nil && *c.NextReviewDate <= today
	if c.IntervalDays != nil && *c.IntervalDays >= learnedDays {
		return "learned", due
	}
	return "learning", due
}

func (s *Service) toCard(c cardItem, noteTitle *string) Card {
	st, due := status(c, clock.Today(s.Clock))
	return Card{
		ID: c.ID, TopicID: c.TopicID, NoteID: c.NoteID, NoteTitle: noteTitle, NoteDeleted: noteTitle == nil,
		Front: c.Front, WhatToDo: c.WhatToDo, Keywords: c.Keywords, Pitfalls: c.Pitfalls,
		Status: st, Due: due, Step: c.Step, IntervalDays: c.IntervalDays, NextReviewDate: c.NextReviewDate,
		LastReviewedAt: c.LastReviewedAt, FirstReviewedAt: c.FirstReviewedAt, LastReviewID: c.LastReviewID, Version: c.Version,
		Kind: kindOf(c), Phonetic: c.Phonetic, Example: c.Example, ExampleTranslation: c.ExampleTranslation, PhotoURL: s.photoURL(c.PhotoKey), CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

type cardInput struct {
	Front    string  `json:"front"`
	WhatToDo string  `json:"whatToDo"`
	Keywords *string `json:"keywords"`
	Pitfalls *string `json:"pitfalls"`
}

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

// validate: front and "Làm gì" required, keywords and pitfalls optional (CARD-1.2).
func (in *cardInput) validate() error {
	in.Front, in.WhatToDo = strings.TrimSpace(in.Front), strings.TrimSpace(in.WhatToDo)
	in.Keywords, in.Pitfalls = optional(in.Keywords), optional(in.Pitfalls)
	switch {
	case in.Front == "":
		return apierr.Validation("Mặt trước không được để trống.")
	case in.WhatToDo == "":
		return apierr.Validation("Phần \"Làm gì\" không được để trống.")
	case utf8.RuneCountInString(in.Front) > 300:
		return apierr.Validation("Mặt trước tối đa 300 ký tự.")
	case utf8.RuneCountInString(in.WhatToDo) > 1000:
		return apierr.Validation("Phần \"Làm gì\" tối đa 1000 ký tự.")
	case in.Keywords != nil && utf8.RuneCountInString(*in.Keywords) > 300:
		return apierr.Validation("Từ khóa tối đa 300 ký tự.")
	case in.Pitfalls != nil && utf8.RuneCountInString(*in.Pitfalls) > 1000:
		return apierr.Validation("Phần \"Bẫy\" tối đa 1000 ký tự.")
	}
	return nil
}

// createCard: the topic comes from the source note (CARD-1.1); a new card is
// "new" (CARD-1.5); call again for the next card of the same note (CARD-1.3).
func (s *Service) createCard(c *gin.Context) {
	var req struct {
		ID string `json:"id"`
		cardInput
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if _, err := uuid.Parse(req.ID); err != nil {
		web.Fail(c, apierr.Validation("Mã thẻ không hợp lệ."))
		return
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var note noteItem
	if err := s.Store.Get(ctx, p, noteKey(c.Param("id")), &note); err != nil {
		web.Fail(c, notFound(err))
		return
	}
	now := s.Clock.Now().Format(time.RFC3339)
	card := cardItem{
		ID: req.ID, TopicID: note.TopicID, NoteID: note.ID, Front: req.Front, WhatToDo: req.WhatToDo,
		Keywords: req.Keywords, Pitfalls: req.Pitfalls, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	err := s.Store.Transact(ctx, p, []store.TxOp{
		{SK: cardRefPrefix + card.ID, Put: cardRef{TopicID: card.TopicID, NoteID: card.NoteID}, Cond: store.Condition{MustNotExist: true}},
		{SK: cardKey(card), Put: card, Cond: store.Condition{MustNotExist: true}},
		{SK: noteKey(note.ID), Check: true, Cond: store.Condition{MustExist: true}},
	})
	if errors.Is(err, store.ErrConditionFailed) {
		web.Fail(c, apierr.IDConflict)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	title := note.Title
	c.JSON(http.StatusCreated, s.toCard(card, &title))
}

// loadCard finds a card by id, or answers 404.
func (s *Service) loadCard(c *gin.Context) (cardItem, bool) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var ref cardRef
	if err := s.Store.Get(ctx, p, cardRefPrefix+c.Param("id"), &ref); err != nil {
		web.Fail(c, notFound(err))
		return cardItem{}, false
	}
	var card cardItem
	if err := s.Store.Get(ctx, p, cardPrefixForNote(ref.TopicID, ref.NoteID)+c.Param("id"), &card); err != nil {
		web.Fail(c, notFound(err))
		return cardItem{}, false
	}
	return card, true
}

func (s *Service) noteTitle(c *gin.Context, noteID string) *string {
	if noteID == vocabNoteID {
		title := vocabGroupTitle
		return &title
	}
	var n noteItem
	if s.Store.Get(c.Request.Context(), store.ForUser(web.Identity(c)), noteKey(noteID), &n) != nil {
		return nil
	}
	return &n.Title
}

// updateCard edits the text; the review schedule is untouched.
func (s *Service) updateCard(c *gin.Context) {
	var req struct {
		Version int64 `json:"version"`
		cardInput
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	cur, ok := s.loadCard(c)
	if !ok {
		return
	}
	if cur.Version != req.Version {
		web.Fail(c, apierr.VersionConflict.With("current", s.toCard(cur, s.noteTitle(c, cur.NoteID))))
		return
	}
	next := cur
	next.Front, next.WhatToDo, next.Keywords, next.Pitfalls = req.Front, req.WhatToDo, req.Keywords, req.Pitfalls
	next.Version, next.UpdatedAt = cur.Version+1, s.now()
	err := s.Store.Put(c.Request.Context(), store.ForUser(web.Identity(c)), cardKey(next), next, store.Condition{ExpectedVersion: store.Version(cur.Version)})
	if errors.Is(err, store.ErrConditionFailed) {
		if latest, ok := s.loadCard(c); ok {
			web.Fail(c, apierr.VersionConflict.With("current", s.toCard(latest, s.noteTitle(c, latest.NoteID))))
		}
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, s.toCard(next, s.noteTitle(c, next.NoteID)))
}

func (s *Service) deleteCard(c *gin.Context) {
	card, ok := s.loadCard(c)
	if !ok {
		return
	}
	err := s.Store.Transact(c.Request.Context(), store.ForUser(web.Identity(c)), []store.TxOp{
		{SK: cardKey(card), Delete: true, Cond: store.Condition{MustExist: true}},
		{SK: cardRefPrefix + card.ID, Delete: true},
	})
	if err != nil {
		web.Fail(c, notFound(err))
		return
	}
	c.Status(http.StatusNoContent)
}

// CardGroup is the cards of one source note (CARD-2.1).
type CardGroup struct {
	NoteID      string  `json:"noteId"`
	NoteTitle   *string `json:"noteTitle"`
	NoteDeleted bool    `json:"noteDeleted"`
	CardCount   int     `json:"cardCount"`
	Cards       []Card  `json:"cards"`
}

// listCards: the topic's cards filtered by status (CARD-2.2), grouped by
// source note (CARD-2.1), paged by cursor (CARD-2.4). A group can continue on
// the next page with the same noteId.
func (s *Service) listCards(c *gin.Context) {
	topic, ok := s.requireTopic(c, c.Param("id"))
	if !ok {
		return
	}
	filter := c.DefaultQuery("status", "all")
	if filter != "all" && filter != "due" && filter != "new" && filter != "learned" {
		web.Fail(c, apierr.Validation("Bộ lọc trạng thái không hợp lệ."))
		return
	}
	limit, err := parseLimit(c.Query("limit"))
	if err != nil {
		web.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	today := clock.Today(s.Clock)
	match := func(ci cardItem) bool {
		st, due := status(ci, today)
		switch filter {
		case "due":
			return due
		case "new":
			return st == "new"
		case "learned":
			return st == "learned"
		}
		return true
	}

	var picked []cardItem
	cursor := c.Query("cursor")
	for int32(len(picked)) < limit {
		page, err := s.Store.Query(ctx, p, cardPrefixForTopic(topic.ID), store.QueryOptions{Limit: limit - int32(len(picked)), Cursor: cursor})
		if err != nil {
			web.Fail(c, err)
			return
		}
		var batch []cardItem
		if err := page.Decode(&batch); err != nil {
			web.Fail(c, err)
			return
		}
		for _, ci := range batch {
			if match(ci) {
				picked = append(picked, ci)
			}
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}

	titles := map[string]*string{}
	groups := []CardGroup{}
	for _, ci := range picked {
		if len(groups) == 0 || groups[len(groups)-1].NoteID != ci.NoteID {
			if _, seen := titles[ci.NoteID]; !seen {
				titles[ci.NoteID] = s.noteTitle(c, ci.NoteID)
			}
			var all []cardItem
			page, err := s.Store.Query(ctx, p, cardPrefixForNote(topic.ID, ci.NoteID), store.QueryOptions{Limit: 100})
			if err != nil {
				web.Fail(c, err)
				return
			}
			if err := page.Decode(&all); err != nil {
				web.Fail(c, err)
				return
			}
			count := 0
			for _, a := range all {
				if match(a) {
					count++
				}
			}
			groups = append(groups, CardGroup{
				NoteID: ci.NoteID, NoteTitle: titles[ci.NoteID], NoteDeleted: titles[ci.NoteID] == nil,
				CardCount: count, Cards: []Card{},
			})
		}
		g := &groups[len(groups)-1]
		g.Cards = append(g.Cards, s.toCard(ci, g.NoteTitle))
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups, "nextCursor": nullable(cursor)})
}
