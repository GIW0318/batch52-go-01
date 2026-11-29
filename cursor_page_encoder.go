package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
	return &CursorPageEncoder{}
}

func (e *CursorPageEncoder) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = now
}

func (e *CursorPageEncoder) SetSecret(secret []byte) error {
	return errNotImplemented
}

func (e *CursorPageEncoder) SetMaxSize(n int) error {
	return errNotImplemented
}

func (e *CursorPageEncoder) SetPageLimit(n int) error {
	return errNotImplemented
}

func (e *CursorPageEncoder) SetTTL(d time.Duration) error {
	return errNotImplemented
}

func (e *CursorPageEncoder) Add(item Item) error {
	return errNotImplemented
}

func (e *CursorPageEncoder) Count(collection string) int {
	return 0
}

func (e *CursorPageEncoder) Encode(k Key) (string, error) {
	return "", errNotImplemented
}

func (e *CursorPageEncoder) Decode(cursor string) (Key, error) {
	return Key{}, errNotImplemented
}

func (e *CursorPageEncoder) Page(req PageRequest) (PageResult, error) {
	return PageResult{}, errNotImplemented
}

func (e *CursorPageEncoder) After(collection string, k Key, limit int) ([]Item, error) {
	return nil, errNotImplemented
}

func (e *CursorPageEncoder) Invalidate(collection string) int {
	return 0
}

func (e *CursorPageEncoder) Explain(cursor string) (Key, error) {
	return Key{}, errNotImplemented
}

func (e *CursorPageEncoder) Stats() Stats {
	return Stats{}
}

func (e *CursorPageEncoder) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (e *CursorPageEncoder) Restore(data []byte) error {
	return errNotImplemented
}
