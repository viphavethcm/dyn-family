package personality

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Keys inside the user's partition USER#<id> (docs/BACKEND_BRIEF.md).
const (
	topicPrefix     = "TOPIC#"
	topicNamePrefix = "TOPICNAME#"
	maxTopicName    = 40
)

// Topic is stored as TOPIC#<id>. Counts are not stored: they are counted from
// the note and card items on read, so they always match the data (KNOW-1.2).
type Topic struct {
	ID        string `dynamodbav:"id" json:"id"`
	Name      string `dynamodbav:"name" json:"name"`
	NoteCount int    `dynamodbav:"-" json:"noteCount"`
	CardCount int    `dynamodbav:"-" json:"cardCount"`
	CreatedAt string `dynamodbav:"createdAt" json:"createdAt"`
	UpdatedAt string `dynamodbav:"updatedAt" json:"updatedAt"`
}

type topicName struct {
	TopicID string `dynamodbav:"topicId"`
}

// nameKey makes "Java", " java " and "JAVA" the same name (KNOW-1.1).
func nameKey(name string) string { return strings.ToLower(norm.NFC.String(strings.TrimSpace(name))) }

func topicKey(id string) string { return topicPrefix + id }

func (s *Service) now() string { return s.Clock.Now().Format(time.RFC3339) }

func (s *Service) createTopic(c *gin.Context) {
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if _, err := uuid.Parse(req.ID); err != nil {
		web.Fail(c, apierr.Validation("Mã chủ đề không hợp lệ."))
		return
	}
	name := norm.NFC.String(strings.TrimSpace(req.Name))
	switch {
	case name == "":
		web.Fail(c, apierr.Validation("Tên chủ đề không được để trống."))
		return
	case utf8.RuneCountInString(name) > maxTopicName:
		web.Fail(c, apierr.Validation("Tên chủ đề tối đa 40 ký tự."))
		return
	}
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	now := s.now()
	t := Topic{ID: req.ID, Name: name, CreatedAt: now, UpdatedAt: now}
	err := s.Store.Transact(ctx, p, []store.TxOp{
		{SK: topicKey(t.ID), Put: t, Cond: store.Condition{MustNotExist: true}},
		{SK: topicNamePrefix + nameKey(name), Put: topicName{TopicID: t.ID}, Cond: store.Condition{MustNotExist: true}},
	})
	if errors.Is(err, store.ErrConditionFailed) {
		var taken topicName
		if s.Store.Get(ctx, p, topicNamePrefix+nameKey(name), &taken) == nil {
			web.Fail(c, apierr.TopicNameTaken)
			return
		}
		web.Fail(c, apierr.IDConflict)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, t)
}

func (s *Service) listTopics(c *gin.Context) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var topics []Topic
	if err := queryAll(c, s.Store, p, topicPrefix, &topics); err != nil {
		web.Fail(c, err)
		return
	}
	for i := range topics {
		notes, err := s.Store.Count(ctx, p, notePrefixForTopic(topics[i].ID))
		if err != nil {
			web.Fail(c, err)
			return
		}
		cards, err := s.Store.Count(ctx, p, cardPrefixForTopic(topics[i].ID))
		if err != nil {
			web.Fail(c, err)
			return
		}
		topics[i].NoteCount, topics[i].CardCount = notes, cards
	}
	sort.SliceStable(topics, func(i, j int) bool { return nameKey(topics[i].Name) < nameKey(topics[j].Name) })
	if topics == nil {
		topics = []Topic{}
	}
	c.JSON(http.StatusOK, gin.H{"items": topics})
}

// requireTopic answers 404 TOPIC_NOT_FOUND when the topic does not exist for
// this user (KNOW-1.5).
func (s *Service) requireTopic(c *gin.Context, id string) (Topic, bool) {
	var t Topic
	if err := s.Store.Get(c.Request.Context(), store.ForUser(web.Identity(c)), topicKey(id), &t); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			web.Fail(c, apierr.TopicNotFound)
		} else {
			web.Fail(c, err)
		}
		return Topic{}, false
	}
	return t, true
}

// queryAll reads every item under a prefix of the caller's partition.
func queryAll(c *gin.Context, st store.Store, p store.Partition, prefix string, out any) error {
	cursor := ""
	var pages []store.Page
	for {
		page, err := st.Query(c.Request.Context(), p, prefix, store.QueryOptions{Limit: 100, Cursor: cursor})
		if err != nil {
			return err
		}
		pages = append(pages, page)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	merged := store.Page{}
	for _, pg := range pages {
		merged.Items = append(merged.Items, pg.Items...)
	}
	return merged.Decode(out)
}
