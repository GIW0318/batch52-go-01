package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidKey      = errors.New("invalid cursor key")
	ErrInvalidLimit    = errors.New("invalid page limit")
	ErrInvalidConfig   = errors.New("invalid encoder configuration")
	ErrNoSecret        = errors.New("cursor secret is not configured")
	ErrMalformedCursor = errors.New("malformed cursor")
	ErrBadSignature    = errors.New("cursor signature mismatch")
	ErrCursorExpired   = errors.New("cursor expired")
	ErrCursorTooLong   = errors.New("cursor exceeds configured size")
	ErrCursorScope     = errors.New("cursor bound to another collection or direction")
	ErrCursorRevoked   = errors.New("cursor revoked by collection invalidation")
	ErrDuplicateItem   = errors.New("duplicate item")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

const (
	cursorVersion   = 1
	snapshotVersion = 1
	minSecretLength = 16
	minCursorSize   = 64
)

// Key identifies a position in a keyset ordered collection.
type Key struct {
	Collection string
	Sort       string
	ID         string
	Desc       bool
	Generation uint64
	ExpiresAt  time.Time
}

// Item is one stored record.
type Item struct {
	Collection string
	Sort       string
	ID         string
	Payload    string
}

// PageRequest asks for one page after a cursor position.
type PageRequest struct {
	Collection string
	Cursor     string
	Limit      int
	Desc       bool
}

// PageResult carries the page records and the cursor for the next page.
type PageResult struct {
	Items     []Item
	Next      string
	Truncated bool
	Scanned   int
}

// Stats reports encoder counters.
type Stats struct {
	Issued      int64
	Decoded     int64
	Rejected    int64
	Expired     int64
	Invalidated int64
}

type cursorRecord struct {
	Collection string `json:"collection"`
	Generation uint64 `json:"generation"`
	ExpiresAt  int64  `json:"expires_at"`
}

type cursorPayload struct {
	Version    int    `json:"v"`
	Collection string `json:"c"`
	Sort       string `json:"s"`
	ID         string `json:"i"`
	Desc       bool   `json:"d"`
	Generation uint64 `json:"g"`
	ExpiresAt  int64  `json:"e"`
}

// cursorPayloadWire uses pointers so missing fields can be detected.
type cursorPayloadWire struct {
	Version    *int    `json:"v"`
	Collection *string `json:"c"`
	Sort       *string `json:"s"`
	ID         *string `json:"i"`
	Desc       *bool   `json:"d"`
	Generation *uint64 `json:"g"`
	ExpiresAt  *int64  `json:"e"`
}

type snapshotPayload struct {
	Version     int                     `json:"version"`
	Secret      []byte                  `json:"secret"`
	MaxSize     int                     `json:"max_size"`
	PageLimit   int                     `json:"page_limit"`
	TTL         int64                   `json:"ttl"`
	Now         time.Time               `json:"now"`
	Items       map[string][]Item       `json:"items"`
	Generations map[string]uint64       `json:"generations"`
	Issued      map[string]cursorRecord `json:"issued"`
	Stats       Stats                   `json:"stats"`
}

// CursorPageEncoder stores ordered items and encodes signed keyset cursors.
type CursorPageEncoder struct {
	mu          sync.Mutex
	secret      []byte
	maxSize     int
	pageLimit   int
	ttl         time.Duration
	now         time.Time
	items       map[string][]Item
	generations map[string]uint64
	issued      map[string]cursorRecord
	stats       Stats
}

func NewCursorPageEncoder() *CursorPageEncoder {
	return &CursorPageEncoder{
		items:       make(map[string][]Item),
		generations: make(map[string]uint64),
		issued:      make(map[string]cursorRecord),
	}
}

func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

func (e *CursorPageEncoder) lockedNow() time.Time {
	if e.now.IsZero() {
		return time.Now()
	}
	return e.now
}

func (e *CursorPageEncoder) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = now
}

func (e *CursorPageEncoder) SetSecret(secret []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(secret) < minSecretLength {
		return ErrInvalidConfig
	}
	e.secret = append([]byte(nil), secret...)
	return nil
}

func (e *CursorPageEncoder) SetMaxSize(n int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n < minCursorSize {
		return ErrInvalidConfig
	}
	e.maxSize = n
	return nil
}

func (e *CursorPageEncoder) SetPageLimit(n int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n < 1 {
		return ErrInvalidConfig
	}
	e.pageLimit = n
	return nil
}

func (e *CursorPageEncoder) SetTTL(d time.Duration) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d <= 0 {
		return ErrInvalidConfig
	}
	e.ttl = d
	return nil
}

func (e *CursorPageEncoder) Add(item Item) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if isBlank(item.Collection) || isBlank(item.Sort) || isBlank(item.ID) {
		return ErrInvalidKey
	}
	list := e.items[item.Collection]
	idx := sort.Search(len(list), func(i int) bool {
		if list[i].Sort != item.Sort {
			return list[i].Sort > item.Sort
		}
		return list[i].ID >= item.ID
	})
	if idx < len(list) && list[idx].Sort == item.Sort && list[idx].ID == item.ID {
		return ErrDuplicateItem
	}
	list = append(list, Item{})
	copy(list[idx+1:], list[idx:])
	list[idx] = item
	e.items[item.Collection] = list
	return nil
}

func (e *CursorPageEncoder) Count(collection string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.items[collection])
}

func (e *CursorPageEncoder) Encode(k Key) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.encodeLocked(k)
}

func (e *CursorPageEncoder) encodeLocked(k Key) (string, error) {
	if isBlank(k.Collection) || isBlank(k.Sort) || isBlank(k.ID) {
		return "", ErrInvalidKey
	}
	if len(e.secret) == 0 {
		return "", ErrNoSecret
	}
	generation := e.generations[k.Collection]
	var expiresAt int64
	if e.ttl > 0 {
		expiresAt = e.lockedNow().Add(e.ttl).UnixNano()
	}
	payload := cursorPayload{
		Version:    cursorVersion,
		Collection: k.Collection,
		Sort:       k.Sort,
		ID:         k.ID,
		Desc:       k.Desc,
		Generation: generation,
		ExpiresAt:  expiresAt,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, e.secret)
	mac.Write([]byte(body))
	token := body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if e.maxSize > 0 && len(token) > e.maxSize {
		return "", ErrCursorTooLong
	}
	e.issued[token] = cursorRecord{
		Collection: k.Collection,
		Generation: generation,
		ExpiresAt:  expiresAt,
	}
	e.stats.Issued++
	return token, nil
}

func (e *CursorPageEncoder) parseLocked(cursor string, checkExpiry bool) (Key, error) {
	parts := strings.Split(cursor, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Key{}, ErrMalformedCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Key{}, ErrMalformedCursor
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Key{}, ErrMalformedCursor
	}
	if len(e.secret) == 0 {
		return Key{}, ErrNoSecret
	}
	mac := hmac.New(sha256.New, e.secret)
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return Key{}, ErrBadSignature
	}
	var wire cursorPayloadWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Key{}, ErrMalformedCursor
	}
	if wire.Version == nil || *wire.Version != cursorVersion ||
		wire.Collection == nil || wire.Sort == nil || wire.ID == nil ||
		wire.Desc == nil || wire.Generation == nil || wire.ExpiresAt == nil {
		return Key{}, ErrMalformedCursor
	}
	if isBlank(*wire.Collection) || isBlank(*wire.Sort) || isBlank(*wire.ID) {
		return Key{}, ErrMalformedCursor
	}
	key := Key{
		Collection: *wire.Collection,
		Sort:       *wire.Sort,
		ID:         *wire.ID,
		Desc:       *wire.Desc,
		Generation: *wire.Generation,
	}
	if *wire.ExpiresAt != 0 {
		key.ExpiresAt = time.Unix(0, *wire.ExpiresAt).UTC()
		if checkExpiry && !e.lockedNow().Before(key.ExpiresAt) {
			return Key{}, ErrCursorExpired
		}
	}
	return key, nil
}

func (e *CursorPageEncoder) Decode(cursor string) (Key, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	key, err := e.parseLocked(cursor, true)
	if err != nil {
		e.stats.Rejected++
		if errors.Is(err, ErrCursorExpired) {
			e.stats.Expired++
		}
		return Key{}, err
	}
	e.stats.Decoded++
	return key, nil
}

func (e *CursorPageEncoder) Explain(cursor string) (Key, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.parseLocked(cursor, false)
}

// strictlyAfter reports whether the item comes strictly after the key in the
// requested direction. Both comparison segments flip together for descending.
func strictlyAfter(sortKey, id string, k Key, desc bool) bool {
	if desc {
		if sortKey != k.Sort {
			return sortKey < k.Sort
		}
		return id < k.ID
	}
	if sortKey != k.Sort {
		return sortKey > k.Sort
	}
	return id > k.ID
}

func (e *CursorPageEncoder) Page(req PageRequest) (PageResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.Limit <= 0 {
		return PageResult{}, ErrInvalidLimit
	}
	limit := req.Limit
	truncated := false
	if e.pageLimit > 0 && limit > e.pageLimit {
		limit = e.pageLimit
		truncated = true
	}

	var start Key
	hasCursor := req.Cursor != ""
	if hasCursor {
		key, err := e.parseLocked(req.Cursor, true)
		if err != nil {
			return PageResult{}, err
		}
		if key.Collection != req.Collection || key.Desc != req.Desc {
			return PageResult{}, ErrCursorScope
		}
		if key.Generation != e.generations[req.Collection] {
			return PageResult{}, ErrCursorRevoked
		}
		start = key
	}

	list := e.items[req.Collection]
	matched := make([]Item, 0, len(list))
	if req.Desc {
		for i := len(list) - 1; i >= 0; i-- {
			if !hasCursor || strictlyAfter(list[i].Sort, list[i].ID, start, true) {
				matched = append(matched, list[i])
			}
		}
	} else {
		for _, it := range list {
			if !hasCursor || strictlyAfter(it.Sort, it.ID, start, false) {
				matched = append(matched, it)
			}
		}
	}

	take := limit
	if take > len(matched) {
		take = len(matched)
	}
	result := PageResult{
		Items:     append([]Item(nil), matched[:take]...),
		Truncated: truncated,
		Scanned:   take,
	}
	if take < len(matched) {
		last := matched[take-1]
		next, err := e.encodeLocked(Key{
			Collection: req.Collection,
			Sort:       last.Sort,
			ID:         last.ID,
			Desc:       req.Desc,
		})
		if err != nil {
			return PageResult{}, err
		}
		result.Next = next
	}
	return result, nil
}

func (e *CursorPageEncoder) After(collection string, k Key, limit int) ([]Item, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if limit <= 0 {
		return nil, ErrInvalidLimit
	}
	if e.pageLimit > 0 && limit > e.pageLimit {
		limit = e.pageLimit
	}
	list := e.items[collection]
	out := make([]Item, 0, limit)
	if k.Desc {
		for i := len(list) - 1; i >= 0 && len(out) < limit; i-- {
			if strictlyAfter(list[i].Sort, list[i].ID, k, true) {
				out = append(out, list[i])
			}
		}
	} else {
		for _, it := range list {
			if len(out) >= limit {
				break
			}
			if strictlyAfter(it.Sort, it.ID, k, false) {
				out = append(out, it)
			}
		}
	}
	return out, nil
}

func (e *CursorPageEncoder) Invalidate(collection string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.generations[collection]++
	generation := e.generations[collection]
	now := e.lockedNow()
	affected := 0
	for token, rec := range e.issued {
		if rec.Collection != collection || rec.Generation >= generation {
			continue
		}
		if rec.ExpiresAt != 0 && !now.Before(time.Unix(0, rec.ExpiresAt)) {
			continue
		}
		affected++
		delete(e.issued, token)
	}
	e.stats.Invalidated += int64(affected)
	return affected
}

func (e *CursorPageEncoder) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}

func (e *CursorPageEncoder) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	payload := snapshotPayload{
		Version:     snapshotVersion,
		Secret:      append([]byte(nil), e.secret...),
		MaxSize:     e.maxSize,
		PageLimit:   e.pageLimit,
		TTL:         int64(e.ttl),
		Now:         e.now,
		Items:       make(map[string][]Item, len(e.items)),
		Generations: make(map[string]uint64, len(e.generations)),
		Issued:      make(map[string]cursorRecord, len(e.issued)),
		Stats:       e.stats,
	}
	for name, list := range e.items {
		payload.Items[name] = append([]Item(nil), list...)
	}
	for name, gen := range e.generations {
		payload.Generations[name] = gen
	}
	for token, rec := range e.issued {
		payload.Issued[token] = rec
	}
	return json.Marshal(payload)
}

func (e *CursorPageEncoder) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.Secret != nil && len(payload.Secret) < minSecretLength {
		return ErrBadSnapshot
	}
	if payload.MaxSize < 0 || payload.PageLimit < 0 || payload.TTL < 0 {
		return ErrBadSnapshot
	}
	if payload.Items == nil {
		payload.Items = make(map[string][]Item)
	}
	if payload.Generations == nil {
		payload.Generations = make(map[string]uint64)
	}
	if payload.Issued == nil {
		payload.Issued = make(map[string]cursorRecord)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.secret = append([]byte(nil), payload.Secret...)
	e.maxSize = payload.MaxSize
	e.pageLimit = payload.PageLimit
	e.ttl = time.Duration(payload.TTL)
	e.now = payload.Now
	e.items = payload.Items
	e.generations = payload.Generations
	e.issued = payload.Issued
	e.stats = payload.Stats
	return nil
}
