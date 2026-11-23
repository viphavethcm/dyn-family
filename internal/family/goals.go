package family

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Goals ("ước mơ chung", BE-13/BE-14). A goal is FAMILY#<id> / GOAL#<id>;
// each contribution is CONTRIB#<goalId>#<id> with the amount and day only:
// who gave it is never stored, so it can never be shown (GOAL-2.3).
const (
	goalPrefix     = "GOAL#"
	contribPrefix  = "CONTRIB#"
	maxGoalName    = 60
	maxGoalAmount  = 100_000_000_000 // 100 tỷ đồng
	maxMonthsAhead = 120
)

var milestones = []int{25, 50, 75, 100}

// goalItem is what is stored.
type goalItem struct {
	ID          string `dynamodbav:"id"`
	Name        string `dynamodbav:"name"`
	Amount      int64  `dynamodbav:"amount"`
	Saved       int64  `dynamodbav:"saved"`
	TargetMonth string `dynamodbav:"targetMonth"` // YYYY-MM
	PhotoKey    string `dynamodbav:"photoKey"`
	Version     int64  `dynamodbav:"version"`
	CreatedAt   string `dynamodbav:"createdAt"`
	UpdatedAt   string `dynamodbav:"updatedAt"`
}

type contribItem struct {
	ID        string `dynamodbav:"id" json:"id"`
	Amount    int64  `dynamodbav:"amount" json:"amount"`
	Date      string `dynamodbav:"date" json:"date"`
	CreatedAt string `dynamodbav:"createdAt" json:"createdAt"`
}

// Milestone is one of 25/50/75/100 % (GOAL-2.2).
type Milestone struct {
	Percent int  `json:"percent"`
	Reached bool `json:"reached"`
}

// Goal is the API shape (OpenAPI Goal).
type Goal struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Amount      int64       `json:"amount"`
	Saved       int64       `json:"saved"`
	Percent     int         `json:"percent"`
	Milestones  []Milestone `json:"milestones"`
	TargetMonth string      `json:"targetMonth"`
	MonthsLeft  int         `json:"monthsLeft"`
	Overdue     bool        `json:"overdue"`
	// MonthlySuggestion: (amount − saved) / months left, rounded up to the
	// đồng; 0 once reached (GOAL-1.3).
	MonthlySuggestion int64          `json:"monthlySuggestion"`
	PhotoURL          *string        `json:"photoUrl"`
	Contributions     *[]contribItem `json:"contributions,omitempty"`
	Version           int64          `json:"version"`
	CreatedAt         string         `json:"createdAt"`
}

func goalKey(id string) string { return goalPrefix + id }

func contribKey(goalID, id string) string { return contribPrefix + goalID + "#" + id }

func monthIndex(ym string) (int, bool) {
	t, err := time.Parse("2006-01", ym)
	if err != nil {
		return 0, false
	}
	return t.Year()*12 + int(t.Month()) - 1, true
}

func (s *Service) currentMonth() int {
	now := s.Clock.Now().In(clock.Location)
	return now.Year()*12 + int(now.Month()) - 1
}

// Progress per the UAC: percent capped at 100 (GOAL-2.2), months left from
// this month to the target month, suggestion = remaining / months left.
func (s *Service) toGoal(g goalItem) Goal {
	pct := 100
	if g.Saved < g.Amount {
		pct = int(g.Saved * 100 / g.Amount)
	}
	ms := make([]Milestone, len(milestones))
	for i, p := range milestones {
		ms[i] = Milestone{Percent: p, Reached: pct >= p}
	}
	target, _ := monthIndex(g.TargetMonth)
	left := target - s.currentMonth()
	out := Goal{
		ID: g.ID, Name: g.Name, Amount: g.Amount, Saved: g.Saved, Percent: pct, Milestones: ms,
		TargetMonth: g.TargetMonth, MonthsLeft: max(left, 0), Overdue: left < 0, Version: g.Version, CreatedAt: g.CreatedAt,
	}
	if remaining := g.Amount - g.Saved; remaining > 0 {
		months := int64(max(left, 1))
		out.MonthlySuggestion = (remaining + months - 1) / months
	}
	return out
}

func (s *Service) withPhoto(c *gin.Context, g goalItem, out *Goal) {
	if g.PhotoKey == "" || s.Media == nil {
		return
	}
	if url, err := s.Media.PresignGet(c.Request.Context(), g.PhotoKey); err == nil {
		out.PhotoURL = &url
	}
}

// newGoalPhoto hands out an upload slot for one new photo (GOAL-1.1).
func (s *Service) newGoalPhoto(c *gin.Context) {
	key := media.DreamsPrefix + uuid.NewString() + ".jpg"
	up, err := s.Media.PresignUpload(c.Request.Context(), key)
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"photoKey": key, "upload": up})
}

func (s *Service) createGoal(c *gin.Context) {
	var req struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Amount      int64  `json:"amount"`
		TargetMonth string `json:"targetMonth"`
		PhotoKey    string `json:"photoKey"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	target, okMonth := monthIndex(req.TargetMonth)
	switch {
	case uuid.Validate(req.ID) != nil:
		web.Fail(c, apierr.Validation("Mã mục tiêu không hợp lệ."))
		return
	case req.Name == "":
		web.Fail(c, apierr.Validation("Tên mục tiêu không được để trống."))
		return
	case utf8.RuneCountInString(req.Name) > maxGoalName:
		web.Fail(c, apierr.Validation("Tên mục tiêu tối đa 60 ký tự."))
		return
	case req.Amount <= 0 || req.Amount > maxGoalAmount:
		web.Fail(c, apierr.Validation("Số tiền phải lớn hơn 0."))
		return
	case !okMonth || target < s.currentMonth() || target > s.currentMonth()+maxMonthsAhead:
		web.Fail(c, apierr.Validation("Tháng dự kiến không được sớm hơn tháng hiện tại."))
		return
	case !strings.HasPrefix(req.PhotoKey, media.DreamsPrefix) || strings.Contains(req.PhotoKey, ".."):
		web.Fail(c, apierr.Validation("Cần chọn ảnh cho mục tiêu."))
		return
	}
	// The photo is required (PO gap #7) and must really be uploaded.
	if ok, err := s.Media.Exists(c.Request.Context(), req.PhotoKey); err != nil || !ok {
		web.Fail(c, apierr.Validation("Ảnh chưa tải lên xong. Vui lòng thử lại."))
		return
	}
	now := s.now()
	g := goalItem{
		ID: req.ID, Name: req.Name, Amount: req.Amount, TargetMonth: req.TargetMonth, PhotoKey: req.PhotoKey,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	err := s.Store.Put(c.Request.Context(), store.ForFamily(web.Identity(c)), goalKey(g.ID), g, store.Condition{MustNotExist: true})
	if errors.Is(err, store.ErrConditionFailed) {
		web.Fail(c, apierr.IDConflict)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	out := s.toGoal(g)
	s.withPhoto(c, g, &out)
	c.JSON(http.StatusCreated, out)
}

// listGoals: goals still running first, the nearest target month first
// (the Dashboard shows the first one, PO gap #6).
func (s *Service) listGoals(c *gin.Context) {
	page, err := s.Store.Query(c.Request.Context(), store.ForFamily(web.Identity(c)), goalPrefix, store.QueryOptions{Limit: 100})
	if err != nil {
		web.Fail(c, err)
		return
	}
	var items []goalItem
	if err := page.Decode(&items); err != nil {
		web.Fail(c, err)
		return
	}
	goals := []Goal{}
	for _, g := range items {
		out := s.toGoal(g)
		s.withPhoto(c, g, &out)
		goals = append(goals, out)
	}
	sort.SliceStable(goals, func(i, j int) bool {
		a, b := goals[i], goals[j]
		if (a.Percent >= 100) != (b.Percent >= 100) {
			return a.Percent < 100
		}
		return a.TargetMonth < b.TargetMonth
	})
	c.JSON(http.StatusOK, gin.H{"items": goals})
}

func (s *Service) loadGoal(c *gin.Context) (goalItem, bool) {
	var g goalItem
	err := s.Store.Get(c.Request.Context(), store.ForFamily(web.Identity(c)), goalKey(c.Param("id")), &g)
	if errors.Is(err, store.ErrNotFound) {
		web.Fail(c, apierr.NotFound)
		return g, false
	}
	if err != nil {
		web.Fail(c, err)
		return g, false
	}
	return g, true
}

// getGoal returns the goal with its contributions, newest first (GOAL-2.3).
func (s *Service) getGoal(c *gin.Context) {
	g, ok := s.loadGoal(c)
	if !ok {
		return
	}
	var contribs []contribItem
	cursor := ""
	for {
		page, err := s.Store.Query(c.Request.Context(), store.ForFamily(web.Identity(c)),
			contribPrefix+g.ID+"#", store.QueryOptions{Limit: 100, Cursor: cursor})
		if err != nil {
			web.Fail(c, err)
			return
		}
		var batch []contribItem
		if err := page.Decode(&batch); err != nil {
			web.Fail(c, err)
			return
		}
		contribs = append(contribs, batch...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	sort.SliceStable(contribs, func(i, j int) bool { return contribs[i].CreatedAt > contribs[j].CreatedAt })
	if contribs == nil {
		contribs = []contribItem{}
	}
	out := s.toGoal(g)
	out.Contributions = &contribs
	s.withPhoto(c, g, &out)
	c.JSON(http.StatusOK, out)
}

// contribute adds one amount (GOAL-2.1); the id makes a resend harmless.
func (s *Service) contribute(c *gin.Context) {
	var req struct {
		ID     string `json:"id"`
		Amount int64  `json:"amount"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	switch {
	case uuid.Validate(req.ID) != nil:
		web.Fail(c, apierr.Validation("Mã khoản góp không hợp lệ."))
		return
	case req.Amount <= 0 || req.Amount > maxGoalAmount:
		web.Fail(c, apierr.Validation("Số tiền góp phải lớn hơn 0."))
		return
	}
	ctx := c.Request.Context()
	p := store.ForFamily(web.Identity(c))
	for attempt := 0; ; attempt++ {
		g, ok := s.loadGoal(c)
		if !ok {
			return
		}
		var done contribItem
		if s.Store.Get(ctx, p, contribKey(g.ID, req.ID), &done) == nil {
			// Sent again (lost response): counted once.
			out := s.toGoal(g)
			s.withPhoto(c, g, &out)
			c.JSON(http.StatusOK, out)
			return
		}
		now := s.Clock.Now()
		ci := contribItem{ID: req.ID, Amount: req.Amount, Date: clock.Today(s.Clock), CreatedAt: now.UTC().Format(time.RFC3339Nano)}
		next := g
		next.Saved, next.Version, next.UpdatedAt = g.Saved+req.Amount, g.Version+1, s.now()
		err := s.Store.Transact(ctx, p, []store.TxOp{
			{SK: goalKey(g.ID), Put: next, Cond: store.Condition{ExpectedVersion: store.Version(g.Version)}},
			{SK: contribKey(g.ID, ci.ID), Put: ci, Cond: store.Condition{MustNotExist: true}},
		})
		if errors.Is(err, store.ErrConditionFailed) && attempt < 2 {
			continue
		}
		if err != nil {
			web.Fail(c, err)
			return
		}
		out := s.toGoal(next)
		s.withPhoto(c, next, &out)
		c.JSON(http.StatusCreated, out)
		return
	}
}
