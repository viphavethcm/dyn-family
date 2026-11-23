package store

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Memory is an in-process Store for tests. It applies the same key and
// condition rules as Dynamo.
type Memory struct {
	mu    sync.Mutex
	items map[string]map[string]map[string]types.AttributeValue // pk -> sk -> item
}

// NewMemory returns an empty store.
func NewMemory() *Memory {
	return &Memory{items: map[string]map[string]map[string]types.AttributeValue{}}
}

func (m *Memory) Get(_ context.Context, p Partition, sk string, out any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.items[p.pk][sk]
	if !ok {
		return ErrNotFound
	}
	return attributevalue.UnmarshalMap(item, out)
}

func (m *Memory) Put(_ context.Context, p Partition, sk string, item any, cond Condition) error {
	av, err := encodeItem(p, sk, item)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.check(p, sk, cond); err != nil {
		return err
	}
	if m.items[p.pk] == nil {
		m.items[p.pk] = map[string]map[string]types.AttributeValue{}
	}
	m.items[p.pk][sk] = av
	return nil
}

func (m *Memory) Delete(_ context.Context, p Partition, sk string, cond Condition) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.check(p, sk, cond); err != nil {
		if cond.MustExist && cond.ExpectedVersion == nil {
			return ErrNotFound
		}
		return err
	}
	delete(m.items[p.pk], sk)
	return nil
}

func (m *Memory) Query(_ context.Context, p Partition, skPrefix string, opts QueryOptions) (Page, error) {
	start := ""
	if opts.Cursor != "" {
		sk, err := decodeCursor(p, opts.Cursor)
		if err != nil {
			return Page{}, err
		}
		start = sk
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := m.keys(p, skPrefix)
	if opts.Descending {
		sort.Sort(sort.Reverse(sort.StringSlice(keys)))
	}
	limit := int(clampLimit(opts.Limit))
	var page Page
	for _, sk := range keys {
		if start != "" && ((!opts.Descending && sk <= start) || (opts.Descending && sk >= start)) {
			continue
		}
		if len(page.Items) == limit {
			page.NextCursor = encodeCursor(p, page.Items[len(page.Items)-1])
			break
		}
		page.Items = append(page.Items, m.items[p.pk][sk])
	}
	return page, nil
}

func (m *Memory) Count(_ context.Context, p Partition, skPrefix string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.keys(p, skPrefix)), nil
}

func (m *Memory) keys(p Partition, prefix string) []string {
	var keys []string
	for sk := range m.items[p.pk] {
		if strings.HasPrefix(sk, prefix) {
			keys = append(keys, sk)
		}
	}
	sort.Strings(keys)
	return keys
}

func (m *Memory) check(p Partition, sk string, c Condition) error {
	existing, exists := m.items[p.pk][sk]
	switch {
	case c.MustNotExist && exists:
		return ErrConditionFailed
	case c.ExpectedVersion != nil:
		if !exists {
			return ErrConditionFailed
		}
		n, ok := existing[AttrVersion].(*types.AttributeValueMemberN)
		if !ok || n.Value != strconv.FormatInt(*c.ExpectedVersion, 10) {
			return ErrConditionFailed
		}
	case c.MustExist && !exists:
		return ErrConditionFailed
	}
	return nil
}

func (m *Memory) Transact(_ context.Context, p Partition, ops []TxOp) error {
	if !p.valid() {
		return errors.New("store: empty partition")
	}
	encoded := make([]map[string]types.AttributeValue, len(ops))
	for i, op := range ops {
		if op.Put != nil && !op.Delete && !op.Check {
			av, err := encodeItem(p, op.SK, op.Put)
			if err != nil {
				return err
			}
			encoded[i] = av
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, op := range ops {
		if err := m.check(p, op.SK, op.Cond); err != nil {
			return err
		}
	}
	for i, op := range ops {
		switch {
		case op.Check:
		case op.Delete:
			delete(m.items[p.pk], op.SK)
		default:
			if m.items[p.pk] == nil {
				m.items[p.pk] = map[string]map[string]types.AttributeValue{}
			}
			m.items[p.pk][op.SK] = encoded[i]
		}
	}
	return nil
}
