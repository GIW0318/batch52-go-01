package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidKey       = errors.New("invalid config key")
	ErrEmptyPayload     = errors.New("empty config payload")
	ErrPayloadTooLarge  = errors.New("config payload exceeds the limit")
	ErrKeyNotFound      = errors.New("config key not found")
	ErrRevisionNotFound = errors.New("revision not found")
	ErrInvalidConsumer  = errors.New("invalid consumer")
	ErrPinNotFound      = errors.New("pin not found")
	ErrInvalidKeep      = errors.New("keep count must be positive")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"
)

// Revision is one immutable config revision.
type Revision struct {
	Key       string
	Rev       int
	Data      []byte
	Digest    string
	CreatedAt time.Time
}

// Pin records one consumer holding a revision.
type Pin struct {
	Consumer string
	Key      string
	Rev      int
}

// Change is one line-level difference between two revisions.
type Change struct {
	Line int
	Kind string
	Old  string
	New  string
}

// Stats summarises the roller ledger.
type Stats struct {
	Keys      int
	Revisions int
	Pins      int
}

// RollerConfig carries the payload, revision and pin limits.
type RollerConfig struct {
	MaxPayloadBytes int
	MaxRevisions    int
	MaxPins         int
}

type ConfigRevisionRoller struct {
	cfg RollerConfig
}

func NewConfigRevisionRoller(cfg RollerConfig) *ConfigRevisionRoller {
	return &ConfigRevisionRoller{cfg: cfg}
}

func (r *ConfigRevisionRoller) Publish(key string, data []byte) (Revision, error) {
	return Revision{}, errNotImplemented
}

func (r *ConfigRevisionRoller) Head(key string) (Revision, bool) {
	return Revision{}, false
}

func (r *ConfigRevisionRoller) Get(key string, rev int) (Revision, error) {
	return Revision{}, errNotImplemented
}

func (r *ConfigRevisionRoller) Pin(consumer, key string, rev int) error {
	return errNotImplemented
}

func (r *ConfigRevisionRoller) Unpin(consumer, key string) error {
	return errNotImplemented
}

func (r *ConfigRevisionRoller) Rollback(key string, rev int) (Revision, error) {
	return Revision{}, errNotImplemented
}

func (r *ConfigRevisionRoller) Prune(key string, keep int) (int, error) {
	return 0, errNotImplemented
}

func (r *ConfigRevisionRoller) Consumers(key string) []Pin {
	return nil
}

func (r *ConfigRevisionRoller) Diff(key string, a, b int) ([]Change, error) {
	return nil, errNotImplemented
}

func (r *ConfigRevisionRoller) Stats() Stats {
	return Stats{}
}

func (r *ConfigRevisionRoller) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (r *ConfigRevisionRoller) Restore(data []byte) error {
	return errNotImplemented
}
