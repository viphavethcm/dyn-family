package family

import (
	"errors"
	"net/http"
	"regexp"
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

// Event is a family calendar event, stored once under FAMILY#<id> / EVENT#<id>.
// A yearly event is one item; its occurrences are computed (BE-11).
type Event struct {
	ID        string `dynamodbav:"id" json:"id"`
	Name      string `dynamodbav:"name" json:"name"`
	Date      string `dynamodbav:"date" json:"date"`
	Time      string `dynamodbav:"time,omitempty" json:"time,omitempty"`
	Yearly    bool   `dynamodbav:"yearly" json:"yearly"`
	Remind    bool   `dynamodbav:"remind" json:"remind"`
	Version   int64  `dynamodbav:"version" json:"version"`
	CreatedBy string `dynamodbav:"createdBy" json:"-"`
	CreatedAt string `dynamodbav:"createdAt" json:"createdAt"`
	UpdatedAt string `dynamodbav:"updatedAt" json:"updatedAt"`
}

const (
	eventPrefix      = "EVENT#"
	maxEventName     = 60
	maxRangeDays     = 62
	defaultRangeDays = 30
)

// reminderStart is when in-app reminders of the day appear (§5, DASH-4.1).
var reminderStart = struct{ hour, minute int }{8, 0}

var hhmm = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

type eventInput struct {
	Name   string `json:"name"`
	Date   string `json:"date"`
	Time   string `json:"time"`
	Yearly bool   `json:"yearly"`
	Remind bool   `json:"remind"`
}

type createEventRequest struct {
	ID string `json:"id"`
	eventInput
}

type updateEventRequest struct {
	Version int64 `json:"version"`
	eventInput
}

func (in *eventInput) validate() error {
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "":
		return apierr.Validation("Tên sự kiện không được để trống.")
	case utf8.RuneCountInString(in.Name) > maxEventName:
		return apierr.Validation("Tên sự kiện tối đa 60 ký tự.")
	}
	if _, ok := parseDate(in.Date); !ok {
		return apierr.Validation("Ngày sự kiện không hợp lệ.")
	}
	if in.Time != "" && !hhmm.MatchString(in.Time) {
		return apierr.Validation("Giờ sự kiện không hợp lệ.")
	}
	return nil
}

func eventKey(id string) string { return eventPrefix + id }

func (s *Service) now() string { return s.Clock.Now().Format(time.RFC3339) }

func (s *Service) createEvent(c *gin.Context) {
	var req createEventRequest
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if _, err := uuid.Parse(req.ID); err != nil {
		web.Fail(c, apierr.Validation("Mã sự kiện không hợp lệ."))
		return
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	id := web.Identity(c)
	now := s.now()
	e := Event{
		ID: req.ID, Name: req.Name, Date: req.Date, Time: req.Time, Yearly: req.Yearly, Remind: req.Remind,
		Version: 1, CreatedBy: id.UserID, CreatedAt: now, UpdatedAt: now,
	}
	err := s.Store.Put(c.Request.Context(), store.ForFamily(id), eventKey(e.ID), e, store.Condition{MustNotExist: true})
	if errors.Is(err, store.ErrConditionFailed) {
		web.Fail(c, apierr.IDConflict)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, e)
}

func (s *Service) updateEvent(c *gin.Context) {
	var req updateEventRequest
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if err := req.validate(); err != nil {
		web.Fail(c, err)
		return
	}
	ctx := c.Request.Context()
	p := store.ForFamily(web.Identity(c))
	sk := eventKey(c.Param("id"))
	var cur Event
	if err := s.Store.Get(ctx, p, sk, &cur); err != nil {
		web.Fail(c, notFound(err))
		return
	}
	if cur.Version != req.Version {
		web.Fail(c, apierr.VersionConflict.With("current", cur))
		return
	}
	next := cur
	next.Name, next.Date, next.Time, next.Yearly, next.Remind = req.Name, req.Date, req.Time, req.Yearly, req.Remind
	next.Version, next.UpdatedAt = cur.Version+1, s.now()
	err := s.Store.Put(ctx, p, sk, next, store.Condition{ExpectedVersion: store.Version(cur.Version)})
	if errors.Is(err, store.ErrConditionFailed) {
		if s.Store.Get(ctx, p, sk, &cur) == nil {
			web.Fail(c, apierr.VersionConflict.With("current", cur))
			return
		}
		web.Fail(c, apierr.NotFound)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, next)
}

func (s *Service) deleteEvent(c *gin.Context) {
	err := s.Store.Delete(c.Request.Context(), store.ForFamily(web.Identity(c)), eventKey(c.Param("id")), store.Condition{MustExist: true})
	if err != nil {
		web.Fail(c, notFound(err))
		return
	}
	c.Status(http.StatusNoContent)
}

func notFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return apierr.NotFound
	}
	return err
}

// allEvents reads every event of the caller's family (a family has few).
func (s *Service) allEvents(c *gin.Context) ([]Event, error) {
	var all []Event
	cursor := ""
	for {
		page, err := s.Store.Query(c.Request.Context(), store.ForFamily(web.Identity(c)), eventPrefix, store.QueryOptions{Limit: 100, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		var batch []Event
		if err := page.Decode(&batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

// listEvents: ?month=YYYY-MM (the whole month) or ?from=YYYY-MM-DD&days=N
// (default: today and the next 30 days, DASH-3.5). Yearly events expanded.
func (s *Service) listEvents(c *gin.Context) {
	today := clock.StartOfDay(s.Clock.Now())
	from, to := today, today.AddDate(0, 0, defaultRangeDays)
	if m := c.Query("month"); m != "" {
		start, err := time.ParseInLocation("2006-01", m, clock.Location)
		if err != nil {
			web.Fail(c, apierr.Validation("Tháng không hợp lệ."))
			return
		}
		from, to = start, start.AddDate(0, 1, -1)
	} else if f := c.Query("from"); f != "" {
		start, ok := parseDate(f)
		if !ok {
			web.Fail(c, apierr.Validation("Ngày bắt đầu không hợp lệ."))
			return
		}
		days := defaultRangeDays
		if d := c.Query("days"); d != "" {
			n, err := parsePositive(d)
			if err != nil || n > maxRangeDays {
				web.Fail(c, apierr.Validation("Số ngày phải từ 1 đến 62."))
				return
			}
			days = n
		}
		from, to = start, start.AddDate(0, 0, days)
	}
	events, err := s.allEvents(c)
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"from":  from.Format(clock.DateLayout),
		"to":    to.Format(clock.DateLayout),
		"items": nonNilOcc(Expand(events, from, to, today)),
	})
}

// homeToday: reminders of today, shown from 08:00 Vietnam time to the end of
// the day, to every member, only for events with remind on (DASH-4.1, 4.2);
// plus the nearest upcoming event with its countdown (DASH-3.4).
func (s *Service) homeToday(c *gin.Context) {
	now := s.Clock.Now().In(clock.Location)
	today := clock.StartOfDay(now)
	events, err := s.allEvents(c)
	if err != nil {
		web.Fail(c, err)
		return
	}
	reminders := []Occurrence{}
	start := time.Date(now.Year(), now.Month(), now.Day(), reminderStart.hour, reminderStart.minute, 0, 0, clock.Location)
	if !now.Before(start) {
		for _, o := range Expand(events, today, today, today) {
			if o.Remind {
				reminders = append(reminders, o)
			}
		}
	}
	var next *Occurrence
	// Look one year ahead: every yearly event has an occurrence in that span.
	if upcoming := Expand(events, today, today.AddDate(1, 0, 0), today); len(upcoming) > 0 {
		next = &upcoming[0]
	}
	c.JSON(http.StatusOK, gin.H{"date": today.Format(clock.DateLayout), "reminders": reminders, "next": next})
}

func nonNilOcc(o []Occurrence) []Occurrence {
	if o == nil {
		return []Occurrence{}
	}
	return o
}

func parsePositive(s string) (int, error) {
	n := 0
	if s == "" || len(s) > 3 {
		return 0, errors.New("bad number")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("bad number")
		}
		n = n*10 + int(r-'0')
	}
	if n < 1 {
		return 0, errors.New("bad number")
	}
	return n, nil
}
