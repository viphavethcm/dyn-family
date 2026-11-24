package personality

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Review queue and overview (R1 BE-21). Everything is read from the sparse
// index gsi1 (bucket REV#<topic>): due cards are the key range
// "D#…" up to today, new cards the head of "N#…". Nothing scans every card
// (R1-21.6). The same functions build the queue and the counts, so
// totalToReview always equals the queue length (R1-21.3).
const (
	newPerDay = 10 // new cards per day for the whole account (REV-1.5)
	// streakMinimum and restPerWeek: STRK-1.1, STRK-1.2.
	streakMinimum = 5
	restPerWeek   = 2
)

// newRoom is how many new cards may still be opened today: 10 minus the new
// cards first graded today (Vietnam day; resets at midnight, R1-21.5).
func (s *Service) newRoom(ctx context.Context, p store.Partition, today string) (int, error) {
	var d dayItem
	err := s.Store.Get(ctx, p, dayPrefix+today, &d)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return 0, err
	}
	return max(newPerDay-d.NewCount, 0), nil
}

// topicDue lists a topic's due cards, the longest overdue first.
func (s *Service) topicDue(ctx context.Context, p store.Partition, topicID, today string) ([]cardItem, error) {
	raw, err := s.Store.QueryIndex(ctx, p, store.IndexQuery{Bucket: reviewBucket(topicID), From: "D#", To: "D#" + today + "#~"})
	if err != nil {
		return nil, err
	}
	var out []cardItem
	return out, attributevalue.UnmarshalListOfMaps(raw, &out)
}

// topicNew lists up to limit new cards of a topic, oldest first.
func (s *Service) topicNew(ctx context.Context, p store.Partition, topicID string, limit int) ([]cardItem, error) {
	if limit <= 0 {
		return nil, nil
	}
	raw, err := s.Store.QueryIndex(ctx, p, store.IndexQuery{Bucket: reviewBucket(topicID), From: "N#", To: "N#~", Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	var out []cardItem
	return out, attributevalue.UnmarshalListOfMaps(raw, &out)
}

// topicReviewCount = due cards of the topic + its new cards still within
// today's cap (R1-21.2). Only counts are read for the due part.
func (s *Service) topicReviewCount(ctx context.Context, p store.Partition, topicID, today string, room int) (int, error) {
	due, err := s.Store.CountIndex(ctx, p, store.IndexQuery{Bucket: reviewBucket(topicID), From: "D#", To: "D#" + today + "#~"})
	if err != nil {
		return 0, err
	}
	fresh, err := s.topicNew(ctx, p, topicID, room)
	if err != nil {
		return 0, err
	}
	return due + len(fresh), nil
}

// queue builds today's queue: due cards, the longest overdue first, then new
// cards oldest first within the cap. topicIDs: one topic (R1-21.4) or all.
func (s *Service) queue(ctx context.Context, p store.Partition, topicIDs []string, today string) ([]cardItem, error) {
	room, err := s.newRoom(ctx, p, today)
	if err != nil {
		return nil, err
	}
	var due, fresh []cardItem
	for _, id := range topicIDs {
		d, err := s.topicDue(ctx, p, id, today)
		if err != nil {
			return nil, err
		}
		due = append(due, d...)
		n, err := s.topicNew(ctx, p, id, room)
		if err != nil {
			return nil, err
		}
		fresh = append(fresh, n...)
	}
	sort.SliceStable(due, func(i, j int) bool {
		a, b := *due[i].NextReviewDate, *due[j].NextReviewDate
		if a != b {
			return a < b
		}
		return due[i].SortKey < due[j].SortKey
	})
	sort.SliceStable(fresh, func(i, j int) bool { return fresh[i].SortKey < fresh[j].SortKey })
	if len(fresh) > room {
		fresh = fresh[:room]
	}
	return append(due, fresh...), nil
}

func (s *Service) topicIDs(c *gin.Context) ([]string, error) {
	var topics []Topic
	if err := queryAll(c, s.Store, store.ForUser(web.Identity(c)), topicPrefix, &topics); err != nil {
		return nil, err
	}
	ids := make([]string, len(topics))
	for i, t := range topics {
		ids[i] = t.ID
	}
	return ids, nil
}

// reviewQueue: GET /review/queue[?topicId=] (R1-21.3, R1-21.4).
func (s *Service) reviewQueue(c *gin.Context) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	var ids []string
	if id := c.Query("topicId"); id != "" {
		if _, ok := s.requireTopic(c, id); !ok {
			return
		}
		ids = []string{id}
	} else {
		var err error
		if ids, err = s.topicIDs(c); err != nil {
			web.Fail(c, err)
			return
		}
	}
	q, err := s.queue(ctx, p, ids, clock.Today(s.Clock))
	if err != nil {
		web.Fail(c, err)
		return
	}
	titles := s.titles(c)
	items := make([]Card, len(q))
	for i, ci := range q {
		items[i] = s.toCard(ci, titles)
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": len(items)})
}

// TopicReview is one topic's number for Phòng riêng.
type TopicReview struct {
	TopicID     string `json:"topicId"`
	ReviewCount int    `json:"reviewCount"`
}

// Streak is the streak with rest days (STRK-1.1..1.4).
type Streak struct {
	Days              int  `json:"days"`
	RestLeftThisWeek  int  `json:"restLeftThisWeek"`
	RestUsedYesterday bool `json:"restUsedYesterday"`
	TodayCount        int  `json:"todayCount"`
}

// computeStreak: a day with ≥ 5 cards adds one; a missed day while the
// streak runs uses a rest day (2 per week from Monday); with none left the
// streak goes back to 0. Today only adds once it reaches 5.
func computeStreak(counts map[string]int, today string) Streak {
	t, err := time.ParseInLocation(clock.DateLayout, today, clock.Location)
	if err != nil {
		return Streak{RestLeftThisWeek: restPerWeek}
	}
	week := func(d time.Time) string {
		wd := (int(d.Weekday()) + 6) % 7 // Monday = 0
		return d.AddDate(0, 0, -wd).Format(clock.DateLayout)
	}
	var first string
	for d := range counts {
		if first == "" || d < first {
			first = d
		}
	}
	streak := 0
	rest := map[string]int{}
	restYesterday := false
	yesterday := t.AddDate(0, 0, -1)
	if first != "" {
		d, _ := time.ParseInLocation(clock.DateLayout, first, clock.Location)
		for !d.After(yesterday) {
			key := d.Format(clock.DateLayout)
			isYesterday := key == yesterday.Format(clock.DateLayout)
			switch {
			case counts[key] >= streakMinimum:
				streak++
			case streak > 0 && rest[week(d)] < restPerWeek:
				rest[week(d)]++
				if isYesterday {
					restYesterday = true
				}
			default:
				streak = 0
			}
			d = d.AddDate(0, 0, 1)
		}
	}
	if counts[today] >= streakMinimum {
		streak++
	}
	return Streak{
		Days: streak, RestLeftThisWeek: restPerWeek - rest[week(t)], RestUsedYesterday: restYesterday,
		TodayCount: counts[today],
	}
}

func (s *Service) streak(c *gin.Context, today string) (Streak, error) {
	var days []dayItem
	if err := queryAll(c, s.Store, store.ForUser(web.Identity(c)), dayPrefix, &days); err != nil {
		return Streak{}, err
	}
	from := addDays(today, -(historyDays - 1))
	counts := map[string]int{}
	for _, d := range days {
		if d.Date >= from && d.Date <= today {
			counts[d.Date] = d.Count
		}
	}
	return computeStreak(counts, today), nil
}

// reviewOverview: GET /review/overview — the head of Phòng riêng in one call
// (R1-21.1): total to review (= the "Ôn tất cả" queue), streak and every
// topic's count.
func (s *Service) reviewOverview(c *gin.Context) {
	ctx := c.Request.Context()
	p := store.ForUser(web.Identity(c))
	today := clock.Today(s.Clock)
	ids, err := s.topicIDs(c)
	if err != nil {
		web.Fail(c, err)
		return
	}
	room, err := s.newRoom(ctx, p, today)
	if err != nil {
		web.Fail(c, err)
		return
	}
	topics := make([]TopicReview, 0, len(ids))
	totalDue, totalNew := 0, 0
	for _, id := range ids {
		due, err := s.Store.CountIndex(ctx, p, store.IndexQuery{Bucket: reviewBucket(id), From: "D#", To: "D#" + today + "#~"})
		if err != nil {
			web.Fail(c, err)
			return
		}
		fresh, err := s.topicNew(ctx, p, id, room)
		if err != nil {
			web.Fail(c, err)
			return
		}
		topics = append(topics, TopicReview{TopicID: id, ReviewCount: due + len(fresh)})
		totalDue += due
		totalNew += len(fresh)
	}
	st, err := s.streak(c, today)
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"date": today, "totalToReview": totalDue + min(totalNew, room), "newRoom": room,
		"streak": st, "topics": topics,
	})
}
