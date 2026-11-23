package personality

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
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

const (
	notePrefix        = "NOTE#"
	topicNotePrefix   = "TNOTE#"
	maxBlocks         = 200
	maxBlockText      = 1000
	maxNoteTitle      = 120
	previewLength     = 160
	maxCompressedSize = 350 * 1024 // stays under the 400 KB DynamoDB item limit
	sortKeyLayout     = "20060102T150405.000000Z"
)

// Block types. "trap" is the peach "Bẫy" callout of the note artboard.
var blockTypes = map[string]bool{
	"paragraph": true, "heading": true, "bullet": true, "numbered": true,
	"quote": true, "code": true, "todo": true, "trap": true,
}

// Block is one content block. Text may carry **bold** spans (artboard).
type Block struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Text    string `json:"text"`
	Level   int    `json:"level,omitempty"`
	Checked *bool  `json:"checked,omitempty"`
}

// noteItem is NOTE#<id>: blocks are stored gzip-compressed so a 200-block
// note fits one item (NOTE-1.4; decision in docs/BACKEND_BRIEF.md).
type noteItem struct {
	ID        string `dynamodbav:"id"`
	TopicID   string `dynamodbav:"topicId"`
	Title     string `dynamodbav:"title"`
	BlocksZ   []byte `dynamodbav:"blocksZ"`
	Date      string `dynamodbav:"date"`
	SortKey   string `dynamodbav:"sortKey"`
	Version   int64  `dynamodbav:"version"`
	CreatedAt string `dynamodbav:"createdAt"`
	UpdatedAt string `dynamodbav:"updatedAt"`
}

// NoteSummary is TNOTE#<topic>#<sortKey>#<id>: what the topic's note list
// shows, newest first, without loading the blocks (KNOW-1.4).
type NoteSummary struct {
	ID        string `dynamodbav:"id" json:"id"`
	TopicID   string `dynamodbav:"topicId" json:"topicId"`
	Title     string `dynamodbav:"title" json:"title"`
	Preview   string `dynamodbav:"preview" json:"preview"`
	Date      string `dynamodbav:"date" json:"date"`
	CardCount int    `dynamodbav:"-" json:"cardCount"`
	Version   int64  `dynamodbav:"version" json:"version"`
	CreatedAt string `dynamodbav:"createdAt" json:"createdAt"`
	UpdatedAt string `dynamodbav:"updatedAt" json:"updatedAt"`
}

// Note is the full note returned by the API.
type Note struct {
	ID        string  `json:"id"`
	TopicID   string  `json:"topicId"`
	Title     string  `json:"title"`
	Date      string  `json:"date"`
	Blocks    []Block `json:"blocks"`
	CardCount int     `json:"cardCount"`
	Version   int64   `json:"version"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
}

func noteKey(id string) string                 { return notePrefix + id }
func notePrefixForTopic(topicID string) string { return topicNotePrefix + topicID + "#" }
func noteSummaryKey(n noteItem) string {
	return notePrefixForTopic(n.TopicID) + n.SortKey + "#" + n.ID
}

type noteInput struct {
	Title  string  `json:"title"`
	Blocks []Block `json:"blocks"`
}

func (in *noteInput) validate() error {
	in.Title = strings.TrimSpace(in.Title)
	switch {
	case in.Title == "":
		return apierr.Validation("Tiêu đề ghi chú không được để trống.")
	case utf8.RuneCountInString(in.Title) > maxNoteTitle:
		return apierr.Validation("Tiêu đề ghi chú tối đa 120 ký tự.")
	case len(in.Blocks) > maxBlocks:
		return apierr.Validation("Ghi chú tối đa 200 khối.")
	}
	if in.Blocks == nil {
		in.Blocks = []Block{}
	}
	for _, b := range in.Blocks {
		if _, err := uuid.Parse(b.ID); err != nil || !blockTypes[b.Type] {
			return apierr.Validation("Nội dung ghi chú không hợp lệ.")
		}
		if utf8.RuneCountInString(b.Text) > maxBlockText {
			return apierr.Validation("Mỗi khối tối đa 1000 ký tự.")
		}
		if (b.Level != 0 && (b.Type != "heading" || b.Level < 1 || b.Level > 3)) || (b.Checked != nil && b.Type != "todo") {
			return apierr.Validation("Nội dung ghi chú không hợp lệ.")
		}
	}
	return nil
}

func compressBlocks(blocks []Block) ([]byte, error) {
	raw, err := json.Marshal(blocks)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > maxCompressedSize {
		return nil, apierr.PayloadTooLarge
	}
	return buf.Bytes(), nil
}

func decompressBlocks(z []byte) ([]Block, error) {
	zr, err := gzip.NewReader(bytes.NewReader(z))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	var blocks []Block
	return blocks, json.Unmarshal(raw, &blocks)
}

// preview is plain text from the first blocks, long enough for two lines.
func preview(blocks []Block) string {
	var b strings.Builder
	for _, bl := range blocks {
		t := strings.TrimSpace(strings.ReplaceAll(bl.Text, "**", ""))
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		b.WriteString(t)
		if utf8.RuneCountInString(b.String()) >= previewLength {
			break
		}
	}
	r := []rune(b.String())
	if len(r) > previewLength {
		r = append(r[:previewLength-1], '…')
	}
	return string(r)
}

func summaryOf(n noteItem, blocks []Block) NoteSummary {
	return NoteSummary{
		ID: n.ID, TopicID: n.TopicID, Title: n.Title, Preview: preview(blocks), Date: n.Date,
		Version: n.Version, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
}

func (s *Service) createNote(c *gin.Context) {
	var req struct {
		ID string `json:"id"`
		noteInput
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if _, err := uuid.Parse(req.ID); err != nil {
		web.Fail(c, apierr.Validation("Mã ghi chú không hợp lệ."))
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
	z, err := compressBlocks(req.Blocks)
	if err != nil {
		web.Fail(c, err)
		return
	}
	now := s.Clock.Now()
	n := noteItem{
		ID: req.ID, TopicID: topic.ID, Title: req.Title, BlocksZ: z,
		Date: now.In(clock.Location).Format(clock.DateLayout), SortKey: now.UTC().Format(sortKeyLayout),
		Version: 1, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
	}
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	err = s.Store.Transact(ctx, p, []store.TxOp{
		{SK: noteKey(n.ID), Put: n, Cond: store.Condition{MustNotExist: true}},
		{SK: noteSummaryKey(n), Put: summaryOf(n, req.Blocks)},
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
	c.JSON(http.StatusCreated, s.fullNote(n, req.Blocks, 0))
}

func (s *Service) fullNote(n noteItem, blocks []Block, cardCount int) Note {
	return Note{
		ID: n.ID, TopicID: n.TopicID, Title: n.Title, Date: n.Date, Blocks: blocks, CardCount: cardCount,
		Version: n.Version, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
}

// loadNote returns the note and its card count, or answers 404.
func (s *Service) loadNote(c *gin.Context, id string) (noteItem, []Block, int, bool) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var n noteItem
	if err := s.Store.Get(ctx, p, noteKey(id), &n); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			web.Fail(c, apierr.NotFound)
		} else {
			web.Fail(c, err)
		}
		return noteItem{}, nil, 0, false
	}
	blocks, err := decompressBlocks(n.BlocksZ)
	if err != nil {
		web.Fail(c, err)
		return noteItem{}, nil, 0, false
	}
	cards, err := s.Store.Count(ctx, p, cardPrefixForNote(n.TopicID, n.ID))
	if err != nil {
		web.Fail(c, err)
		return noteItem{}, nil, 0, false
	}
	return n, blocks, cards, true
}

func (s *Service) getNote(c *gin.Context) {
	n, blocks, cards, ok := s.loadNote(c, c.Param("id"))
	if !ok {
		return
	}
	c.JSON(http.StatusOK, s.fullNote(n, blocks, cards))
}

// updateNote replaces title and blocks; a stale version gets 409 with the
// current note and nothing is overwritten (NOTE-1.5).
func (s *Service) updateNote(c *gin.Context) {
	var req struct {
		Version int64 `json:"version"`
		noteInput
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	cur, curBlocks, cards, ok := s.loadNote(c, c.Param("id"))
	if !ok {
		return
	}
	if cur.Version != req.Version {
		web.Fail(c, apierr.VersionConflict.With("current", s.fullNote(cur, curBlocks, cards)))
		return
	}
	z, err := compressBlocks(req.Blocks)
	if err != nil {
		web.Fail(c, err)
		return
	}
	next := cur
	next.Title, next.BlocksZ, next.Version, next.UpdatedAt = req.Title, z, cur.Version+1, s.now()
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	err = s.Store.Transact(ctx, p, []store.TxOp{
		{SK: noteKey(next.ID), Put: next, Cond: store.Condition{ExpectedVersion: store.Version(cur.Version)}},
		{SK: noteSummaryKey(next), Put: summaryOf(next, req.Blocks)},
	})
	if errors.Is(err, store.ErrConditionFailed) {
		if latest, blocks, cards, ok := s.loadNote(c, next.ID); ok {
			web.Fail(c, apierr.VersionConflict.With("current", s.fullNote(latest, blocks, cards)))
		}
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, s.fullNote(next, req.Blocks, cards))
}

// deleteNote removes the note; its cards stay and later show "Ghi chú nguồn
// đã bị xoá" (CARD-1.4).
func (s *Service) deleteNote(c *gin.Context) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var n noteItem
	if err := s.Store.Get(ctx, p, noteKey(c.Param("id")), &n); err != nil {
		web.Fail(c, notFound(err))
		return
	}
	err := s.Store.Transact(ctx, p, []store.TxOp{
		{SK: noteKey(n.ID), Delete: true, Cond: store.Condition{MustExist: true}},
		{SK: noteSummaryKey(n), Delete: true},
	})
	if err != nil {
		web.Fail(c, notFound(err))
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Service) listNotes(c *gin.Context) {
	topic, ok := s.requireTopic(c, c.Param("id"))
	if !ok {
		return
	}
	limit, err := parseLimit(c.Query("limit"))
	if err != nil {
		web.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	page, err := s.Store.Query(ctx, p, notePrefixForTopic(topic.ID), store.QueryOptions{Limit: limit, Cursor: c.Query("cursor"), Descending: true})
	if err != nil {
		web.Fail(c, err)
		return
	}
	var items []NoteSummary
	if err := page.Decode(&items); err != nil {
		web.Fail(c, err)
		return
	}
	for i := range items {
		n, err := s.Store.Count(ctx, p, cardPrefixForNote(topic.ID, items[i].ID))
		if err != nil {
			web.Fail(c, err)
			return
		}
		items[i].CardCount = n
	}
	if items == nil {
		items = []NoteSummary{}
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "nextCursor": nullable(page.NextCursor)})
}

func notFound(err error) error {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConditionFailed) {
		return apierr.NotFound
	}
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func parseLimit(s string) (int32, error) {
	if s == "" {
		return 50, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 100 {
		return 0, apierr.Validation("Số mục mỗi trang phải từ 1 đến 100.")
	}
	return int32(n), nil
}
