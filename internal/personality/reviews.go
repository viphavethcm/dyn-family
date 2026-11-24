package personality

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Reviews (BE-08) and the per-day counts behind the streak (BE-09, BE-19).
// The app computes the queue and the schedule itself so review works
// offline (UAC §"Quy tắc lịch ôn"); the server applies the same rules when
// a grade arrives, keeps what it replaced so the latest grade can be undone
// (REV-2.3), and counts cards reviewed per Vietnam day.
const (
	reviewPrefix = "REVIEW#"
	dayPrefix    = "DAY#"
	maxStep      = 7
	historyDays  = 70
	// Undo only ever needs the latest grade; old review records expire.
	reviewTTL = 30 * 24 * time.Hour
)

// intervals[step] in days: steps 1..7 = 1, 3, 7, 14, 30, 60, 120.
var intervals = [...]int{0, 1, 3, 7, 14, 30, 60, 120}

// Grade results.
const (
	resultGood  = "good"  // "Đã thuộc"
	resultAgain = "again" // "Chưa thuộc"
)

// nextStep applies the 2-level rule table:
// new + good → step 2; new + again → step 1; old + good → step+1 (max 7);
// old + again → step 1.
func nextStep(step int, result string) int {
	switch {
	case result == resultAgain:
		return 1
	case step == 0:
		return 2
	case step >= maxStep:
		return maxStep
	default:
		return step + 1
	}
}

// schedule is the part of a card a review changes.
type schedule struct {
	Step            int     `dynamodbav:"step"`
	IntervalDays    *int    `dynamodbav:"intervalDays"`
	NextReviewDate  *string `dynamodbav:"nextReviewDate"`
	LastReviewedAt  *string `dynamodbav:"lastReviewedAt"`
	FirstReviewedAt *string `dynamodbav:"firstReviewedAt"`
	LastReviewID    *string `dynamodbav:"lastReviewId"`
}

func scheduleOf(c cardItem) schedule {
	return schedule{c.Step, c.IntervalDays, c.NextReviewDate, c.LastReviewedAt, c.FirstReviewedAt, c.LastReviewID}
}

func (sc schedule) applyTo(c *cardItem) {
	c.Step, c.IntervalDays, c.NextReviewDate = sc.Step, sc.IntervalDays, sc.NextReviewDate
	c.LastReviewedAt, c.FirstReviewedAt, c.LastReviewID = sc.LastReviewedAt, sc.FirstReviewedAt, sc.LastReviewID
}

// reviewItem is REVIEW#<id>: one grade and the schedule it replaced.
type reviewItem struct {
	ID        string   `dynamodbav:"id"`
	CardID    string   `dynamodbav:"cardId"`
	Result    string   `dynamodbav:"result"`
	Date      string   `dynamodbav:"date"`
	Prev      schedule `dynamodbav:"prev"`
	ExpiresAt int64    `dynamodbav:"expiresAt"`
}

// dayItem is DAY#<YYYY-MM-DD>: cards graded that Vietnam day.
type dayItem struct {
	Date  string `dynamodbav:"date" json:"date"`
	Count int    `dynamodbav:"count" json:"count"`
	Good  int    `dynamodbav:"good" json:"good"`
	Again int    `dynamodbav:"again" json:"again"`
	// NewCount: cards opened for the first time that day; the daily cap of
	// 10 new cards is 10 − NewCount (REV-1.5, R1-21.5).
	NewCount int   `dynamodbav:"newCount" json:"newCount"`
	Version  int64 `dynamodbav:"version" json:"-"`
}

func addDays(day string, n int) string {
	t, err := time.ParseInLocation(clock.DateLayout, day, clock.Location)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format(clock.DateLayout)
}

// grade returns the card's schedule after a grade given on reviewDay.
func grade(cur schedule, result, reviewedAt, reviewDay, reviewID string) schedule {
	step := nextStep(cur.Step, result)
	interval := intervals[step]
	next := addDays(reviewDay, interval)
	first := cur.FirstReviewedAt
	if first == nil {
		first = &reviewedAt
	}
	return schedule{
		Step: step, IntervalDays: &interval, NextReviewDate: &next,
		LastReviewedAt: &reviewedAt, FirstReviewedAt: first, LastReviewID: &reviewID,
	}
}

// dayOp reads DAY#<day> and returns the transaction op that adds delta.
func (s *Service) dayOp(c *gin.Context, p store.Partition, day string, result string, delta, newDelta int) (store.TxOp, error) {
	var d dayItem
	cond := store.Condition{MustNotExist: true}
	err := s.Store.Get(c.Request.Context(), p, dayPrefix+day, &d)
	switch {
	case err == nil:
		cond = store.Condition{ExpectedVersion: store.Version(d.Version)}
	case errors.Is(err, store.ErrNotFound):
		d = dayItem{Date: day}
	default:
		return store.TxOp{}, err
	}
	d.Count += delta
	if result == resultGood {
		d.Good += delta
	} else {
		d.Again += delta
	}
	d.NewCount += newDelta
	d.Count, d.Good, d.Again, d.NewCount = max(d.Count, 0), max(d.Good, 0), max(d.Again, 0), max(d.NewCount, 0)
	d.Version++
	return store.TxOp{SK: dayPrefix + day, Put: d, Cond: cond}, nil
}

// createReview records one grade (REV-1.4, REV-1.6). Sending the same
// review id again returns the card without grading twice.
func (s *Service) createReview(c *gin.Context) {
	var req struct {
		ID         string `json:"id"`
		CardID     string `json:"cardId"`
		Result     string `json:"result"`
		ReviewedAt string `json:"reviewedAt"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	at, err := time.Parse(time.RFC3339, req.ReviewedAt)
	switch {
	case uuid.Validate(req.ID) != nil:
		web.Fail(c, apierr.Validation("Mã lần chấm không hợp lệ."))
		return
	case req.Result != resultGood && req.Result != resultAgain:
		web.Fail(c, apierr.Validation("Kết quả chấm phải là good hoặc again."))
		return
	case err != nil || at.After(s.Clock.Now().Add(10*time.Minute)) || at.Before(s.Clock.Now().AddDate(0, 0, -30)):
		web.Fail(c, apierr.Validation("Thời điểm chấm không hợp lệ."))
		return
	}
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	reviewedAt := at.In(clock.Location).Format(time.RFC3339)
	day := at.In(clock.Location).Format(clock.DateLayout)

	// Retry once if the card or the day counter moved under us.
	for attempt := 0; ; attempt++ {
		var done reviewItem
		if s.Store.Get(ctx, p, reviewPrefix+req.ID, &done) == nil {
			if card, ok := s.loadCard(c, req.CardID); ok {
				c.JSON(http.StatusOK, s.toCard(card, s.titles(c)))
			}
			return
		}
		cur, ok := s.loadCard(c, req.CardID)
		if !ok {
			return
		}
		next := cur
		grade(scheduleOf(cur), req.Result, reviewedAt, day, req.ID).applyTo(&next)
		next.UpdatedAt = s.now()
		next.reindex(p)
		opened := 0
		if cur.FirstReviewedAt == nil {
			opened = 1
		}
		dayOp, err := s.dayOp(c, p, day, req.Result, 1, opened)
		if err != nil {
			web.Fail(c, err)
			return
		}
		err = s.Store.Transact(ctx, p, []store.TxOp{
			// The text version guards against a concurrent edit; a review
			// does not change it, so the app's card edits stay valid.
			{SK: cardKey(next), Put: next, Cond: store.Condition{ExpectedVersion: store.Version(cur.Version)}},
			{SK: reviewPrefix + req.ID, Put: reviewItem{
				ID: req.ID, CardID: cur.ID, Result: req.Result, Date: day, Prev: scheduleOf(cur),
				ExpiresAt: s.Clock.Now().Add(reviewTTL).Unix(),
			}, Cond: store.Condition{MustNotExist: true}},
			dayOp,
		})
		if errors.Is(err, store.ErrConditionFailed) && attempt == 0 {
			continue
		}
		if err != nil {
			web.Fail(c, err)
			return
		}
		c.JSON(http.StatusCreated, s.toCard(next, s.titles(c)))
		return
	}
}

// undoReview puts the card back to its schedule before the grade and
// removes the grade from its day (REV-2.1..2.3). Only the card's latest
// grade can be undone.
func (s *Service) undoReview(c *gin.Context) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	id := c.Param("id")
	var r reviewItem
	if err := s.Store.Get(ctx, p, reviewPrefix+id, &r); err != nil {
		web.Fail(c, notFound(err))
		return
	}
	cur, ok := s.loadCard(c, r.CardID)
	if !ok {
		return
	}
	if cur.LastReviewID == nil || *cur.LastReviewID != id {
		web.Fail(c, apierr.ReviewNotLatest)
		return
	}
	next := cur
	r.Prev.applyTo(&next)
	next.UpdatedAt = s.now()
	next.reindex(p)
	unopened := 0
	if r.Prev.FirstReviewedAt == nil {
		unopened = -1
	}
	dayOp, err := s.dayOp(c, p, r.Date, r.Result, -1, unopened)
	if err != nil {
		web.Fail(c, err)
		return
	}
	err = s.Store.Transact(ctx, p, []store.TxOp{
		{SK: cardKey(next), Put: next, Cond: store.Condition{ExpectedVersion: store.Version(cur.Version)}},
		{SK: reviewPrefix + id, Delete: true, Cond: store.Condition{MustExist: true}},
		dayOp,
	})
	if errors.Is(err, store.ErrConditionFailed) {
		web.Fail(c, apierr.ReviewNotLatest)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, s.toCard(next, s.titles(c)))
}

// reviewHistory lists cards graded per day for the last `days` days
// (default 70), oldest first. The app derives the streak from it.
func (s *Service) reviewHistory(c *gin.Context) {
	days := historyDays
	if v := c.Query("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 400 {
			web.Fail(c, apierr.Validation("Số ngày phải từ 1 đến 400."))
			return
		}
		days = n
	}
	today := clock.Today(s.Clock)
	from := addDays(today, -(days - 1))
	var all []dayItem
	if err := queryAll(c, s.Store, store.ForUser(web.Identity(c)), dayPrefix, &all); err != nil {
		web.Fail(c, err)
		return
	}
	out := []dayItem{}
	for _, d := range all {
		if d.Date >= from && d.Date <= today && d.Count > 0 {
			out = append(out, d)
		}
	}
	c.JSON(http.StatusOK, gin.H{"today": today, "days": out})
}
