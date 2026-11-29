package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid ledger config")
	ErrInvalidContent  = errors.New("invalid content id")
	ErrInvalidKey      = errors.New("invalid key id")
	ErrInvalidTime     = errors.New("invalid timestamp")
	ErrInvalidEpoch    = errors.New("invalid epoch id")
	ErrEpochExists     = errors.New("epoch id already registered")
	ErrEpochConflict   = errors.New("epoch boundary conflicts with an existing one")
	ErrEpochNotFound   = errors.New("epoch not found")
	ErrEpochRevoked    = errors.New("epoch already revoked")
	ErrInvalidSegment  = errors.New("invalid segment range")
	ErrSegmentExists   = errors.New("segment index already registered")
	ErrSegmentOverlap  = errors.New("segment overlaps another segment")
	ErrSegmentNotFound = errors.New("segment not found")
	ErrInvalidWindow   = errors.New("invalid license window")
	ErrNoEpoch         = errors.New("no epoch covers the requested window")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// LedgerConfig fixes the number of live epochs kept per content.
type LedgerConfig struct {
	MaxEpochsPerContent int
}

// Epoch is one key generation of a content item.
type Epoch struct {
	ID        int64
	ContentID string
	KeyID     string
	NotBefore int64
	Revoked   bool
	Retired   bool
}

// Segment is one shard of the content timeline.
type Segment struct {
	ContentID string
	Index     int
	StartMs   int64
	EndMs     int64
	Open      bool
}

// Coverage is one span of a segment annotated with the epoch it needs.
type Coverage struct {
	SegmentIndex int
	EpochID      int64
	StartMs      int64
	EndMs        int64
	Decryptable  bool
}

// License is the usable window and the epochs a client needs.
type License struct {
	ContentID string
	StartMs   int64
	EndMs     int64
	EpochIDs  []int64
}

// PlanRange is one span that must be re-encrypted to the target epoch.
type PlanRange struct {
	SegmentIndex int
	StartMs      int64
	EndMs        int64
	FromEpoch    int64
	ToEpoch      int64
}

// Plan is the ordered re-encryption work list for one content item.
type Plan struct {
	ContentID string
	Target    int64
	Ranges    []PlanRange
}

// LedgerStats aggregates one content item.
type LedgerStats struct {
	Epochs    int
	Active    int
	Retired   int
	Revoked   int
	Segments  int
	Pieces    int
	Uncovered int
}

type contentLedger struct {
	epochs   []Epoch
	segments []Segment
}

// KeyRotationLedger stores the epoch and segment tables under one lock so
// readers never observe a partially applied mutation.
type KeyRotationLedger struct {
	mu      sync.RWMutex
	cfg     LedgerConfig
	content map[string]*contentLedger
}

const snapshotVersion = 1

type snapshotContent struct {
	ContentID string    `json:"content_id"`
	Epochs    []Epoch   `json:"epochs"`
	Segments  []Segment `json:"segments"`
}

type snapshotPayload struct {
	Version  int               `json:"version"`
	Config   LedgerConfig      `json:"config"`
	Contents []snapshotContent `json:"contents"`
}

func NewKeyRotationLedger(cfg LedgerConfig) (*KeyRotationLedger, error) {
	if cfg.MaxEpochsPerContent <= 0 {
		return nil, ErrInvalidConfig
	}
	return &KeyRotationLedger{
		cfg:     cfg,
		content: make(map[string]*contentLedger),
	}, nil
}

func validID(id string) bool {
	return strings.TrimSpace(id) != ""
}

func (l *KeyRotationLedger) AddEpoch(contentID string, epochID int64, keyID string, notBefore int64) error {
	if !validID(contentID) {
		return ErrInvalidContent
	}
	if !validID(keyID) {
		return ErrInvalidKey
	}
	if notBefore < 0 {
		return ErrInvalidTime
	}
	if epochID <= 0 {
		return ErrInvalidEpoch
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	c := l.content[contentID]
	if c == nil {
		c = &contentLedger{}
		l.content[contentID] = c
	}
	for _, epoch := range c.epochs {
		if epoch.ID == epochID {
			return ErrEpochExists
		}
		if epoch.NotBefore == notBefore {
			return ErrEpochConflict
		}
	}

	epoch := Epoch{
		ID:        epochID,
		ContentID: contentID,
		KeyID:     keyID,
		NotBefore: notBefore,
	}
	c.epochs = append(c.epochs, epoch)
	sortEpochs(c.epochs)
	enforceEpochCap(c, l.cfg.MaxEpochsPerContent)
	return nil
}

func (l *KeyRotationLedger) Rotate(contentID, keyID string, at int64) (int64, error) {
	if !validID(contentID) {
		return 0, ErrInvalidContent
	}
	if !validID(keyID) {
		return 0, ErrInvalidKey
	}
	if at < 0 {
		return 0, ErrInvalidTime
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	c := l.content[contentID]
	if c == nil || len(c.epochs) == 0 {
		return 0, ErrNoEpoch
	}
	lastBoundary := c.epochs[len(c.epochs)-1].NotBefore
	if at <= lastBoundary {
		return 0, ErrEpochConflict
	}

	var maxID int64
	for _, epoch := range c.epochs {
		if epoch.ID > maxID {
			maxID = epoch.ID
		}
	}
	if maxID == math.MaxInt64 {
		return 0, ErrInvalidEpoch
	}
	newID := maxID + 1

	c.epochs = append(c.epochs, Epoch{
		ID:        newID,
		ContentID: contentID,
		KeyID:     keyID,
		NotBefore: at,
	})
	sortEpochs(c.epochs)
	enforceEpochCap(c, l.cfg.MaxEpochsPerContent)

	// A rotation in the middle of an open shard seals the bytes already written
	// up to the rotation boundary. CloseSegment extends it with the new portion.
	for i := range c.segments {
		segment := &c.segments[i]
		if segment.Open && segment.StartMs < at && segment.EndMs < at {
			segment.EndMs = at
		}
	}
	return newID, nil
}

func (l *KeyRotationLedger) EpochAt(contentID string, at int64) (Epoch, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c := l.content[contentID]
	if c == nil {
		return Epoch{}, false
	}
	index := epochIndexAt(c.epochs, at)
	if index < 0 {
		return Epoch{}, false
	}
	return c.epochs[index], true
}

func (l *KeyRotationLedger) Epochs(contentID string) []Epoch {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c := l.content[contentID]
	if c == nil {
		return []Epoch{}
	}
	out := make([]Epoch, len(c.epochs))
	copy(out, c.epochs)
	return out
}

func (l *KeyRotationLedger) AddSegment(contentID string, index int, startMs, endMs int64) error {
	if !validID(contentID) {
		return ErrInvalidContent
	}
	if index < 0 || startMs < 0 || endMs <= startMs {
		return ErrInvalidSegment
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	c := l.content[contentID]
	if c == nil {
		c = &contentLedger{}
		l.content[contentID] = c
	}
	if err := validateNewSegment(c, index, startMs, endMs); err != nil {
		return err
	}

	c.segments = append(c.segments, Segment{
		ContentID: contentID,
		Index:     index,
		StartMs:   startMs,
		EndMs:     endMs,
	})
	sortSegments(c.segments)
	return nil
}

func (l *KeyRotationLedger) OpenSegment(contentID string, index int, startMs int64) error {
	if !validID(contentID) {
		return ErrInvalidContent
	}
	if index < 0 || startMs < 0 {
		return ErrInvalidSegment
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	c := l.content[contentID]
	if c == nil {
		c = &contentLedger{}
		l.content[contentID] = c
	}
	if err := validateOpenSegment(c, index, startMs); err != nil {
		return err
	}

	c.segments = append(c.segments, Segment{
		ContentID: contentID,
		Index:     index,
		StartMs:   startMs,
		EndMs:     startMs,
		Open:      true,
	})
	sortSegments(c.segments)
	return nil
}

func (l *KeyRotationLedger) CloseSegment(contentID string, index int, endMs int64) error {
	if !validID(contentID) {
		return ErrInvalidContent
	}
	if index < 0 || endMs < 0 {
		return ErrInvalidSegment
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	c := l.content[contentID]
	if c == nil {
		return ErrSegmentNotFound
	}
	segmentIndex := segmentIndexByIndex(c.segments, index)
	if segmentIndex < 0 {
		return ErrSegmentNotFound
	}
	segment := &c.segments[segmentIndex]
	if !segment.Open || endMs <= segment.StartMs || endMs < segment.EndMs {
		return ErrInvalidSegment
	}
	for i := range c.segments {
		if i == segmentIndex {
			continue
		}
		other := &c.segments[i]
		if intervalsOverlap(segment.StartMs, endMs, other.StartMs, segmentEffectiveEnd(*other)) {
			return ErrSegmentOverlap
		}
	}
	segment.EndMs = endMs
	segment.Open = false
	return nil
}

func (l *KeyRotationLedger) SegmentCoverage(contentID string) ([]Coverage, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c := l.content[contentID]
	if c == nil {
		return []Coverage{}, nil
	}
	return coverageFor(c), nil
}

func (l *KeyRotationLedger) LicenseWindow(contentID string, startMs, endMs int64) (License, error) {
	if startMs < 0 || endMs <= startMs {
		return License{}, ErrInvalidWindow
	}

	l.mu.RLock()
	defer l.mu.RUnlock()

	c := l.content[contentID]
	if c == nil || len(c.epochs) == 0 {
		return License{}, ErrNoEpoch
	}
	index := epochIndexAt(c.epochs, startMs)
	if index < 0 {
		return License{}, ErrNoEpoch
	}
	if c.epochs[index].Revoked {
		return License{}, ErrEpochRevoked
	}

	windowEnd := endMs
	if index+1 < len(c.epochs) && c.epochs[index+1].NotBefore < windowEnd {
		windowEnd = c.epochs[index+1].NotBefore
	}
	if windowEnd <= startMs {
		return License{}, ErrNoEpoch
	}

	epochIDs := make([]int64, 0, 1)
	for i, epoch := range c.epochs {
		nextBoundary := int64(math.MaxInt64)
		if i+1 < len(c.epochs) {
			nextBoundary = c.epochs[i+1].NotBefore
		}
		if epoch.NotBefore < windowEnd && nextBoundary > startMs {
			epochIDs = append(epochIDs, epoch.ID)
		}
	}
	return License{
		ContentID: contentID,
		StartMs:   startMs,
		EndMs:     windowEnd,
		EpochIDs:  epochIDs,
	}, nil
}

func (l *KeyRotationLedger) Revoke(contentID string, epochID int64) error {
	if !validID(contentID) {
		return ErrInvalidContent
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	c := l.content[contentID]
	if c == nil {
		return ErrEpochNotFound
	}
	index := epochIndexByID(c.epochs, epochID)
	if index < 0 {
		return ErrEpochNotFound
	}
	if c.epochs[index].Revoked {
		return ErrEpochRevoked
	}
	c.epochs[index].Revoked = true
	return nil
}

func (l *KeyRotationLedger) ReencryptPlan(contentID string, targetEpoch int64) (Plan, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c := l.content[contentID]
	if c == nil {
		return Plan{}, ErrEpochNotFound
	}
	targetIndex := epochIndexByID(c.epochs, targetEpoch)
	if targetIndex < 0 {
		return Plan{}, ErrEpochNotFound
	}
	if c.epochs[targetIndex].Revoked {
		return Plan{}, ErrEpochRevoked
	}

	ranges := make([]PlanRange, 0)
	for _, piece := range coverageFor(c) {
		if piece.EpochID == 0 || piece.EpochID == targetEpoch {
			continue
		}
		ranges = append(ranges, PlanRange{
			SegmentIndex: piece.SegmentIndex,
			StartMs:      piece.StartMs,
			EndMs:        piece.EndMs,
			FromEpoch:    piece.EpochID,
			ToEpoch:      targetEpoch,
		})
	}
	sort.SliceStable(ranges, func(i, j int) bool {
		if ranges[i].StartMs != ranges[j].StartMs {
			return ranges[i].StartMs < ranges[j].StartMs
		}
		if ranges[i].SegmentIndex != ranges[j].SegmentIndex {
			return ranges[i].SegmentIndex < ranges[j].SegmentIndex
		}
		return ranges[i].EndMs < ranges[j].EndMs
	})
	return Plan{ContentID: contentID, Target: targetEpoch, Ranges: ranges}, nil
}

func (l *KeyRotationLedger) Stats(contentID string) LedgerStats {
	l.mu.RLock()
	defer l.mu.RUnlock()

	c := l.content[contentID]
	if c == nil {
		return LedgerStats{}
	}
	stats := LedgerStats{
		Epochs:   len(c.epochs),
		Segments: len(c.segments),
	}
	for _, epoch := range c.epochs {
		if epoch.Retired {
			stats.Retired++
		} else {
			stats.Active++
		}
		if epoch.Revoked {
			stats.Revoked++
		}
	}
	coverage := coverageFor(c)
	stats.Pieces = len(coverage)
	for _, piece := range coverage {
		if piece.EpochID == 0 {
			stats.Uncovered++
		}
	}
	return stats
}

func (l *KeyRotationLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	payload := snapshotPayload{
		Version: snapshotVersion,
		Config:  l.cfg,
	}
	contentIDs := make([]string, 0, len(l.content))
	for contentID := range l.content {
		contentIDs = append(contentIDs, contentID)
	}
	sort.Strings(contentIDs)
	for _, contentID := range contentIDs {
		c := l.content[contentID]
		epochs := append([]Epoch(nil), c.epochs...)
		segments := append([]Segment(nil), c.segments...)
		sortEpochs(epochs)
		sortSegments(segments)
		payload.Contents = append(payload.Contents, snapshotContent{
			ContentID: contentID,
			Epochs:    epochs,
			Segments:  segments,
		})
	}
	l.mu.RUnlock()

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (l *KeyRotationLedger) Restore(data []byte) error {
	var payload snapshotPayload
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Config.MaxEpochsPerContent <= 0 {
		return ErrBadSnapshot
	}

	content := make(map[string]*contentLedger, len(payload.Contents))
	seenContent := make(map[string]struct{}, len(payload.Contents))
	for _, item := range payload.Contents {
		if !validID(item.ContentID) {
			return ErrBadSnapshot
		}
		if _, exists := seenContent[item.ContentID]; exists {
			return ErrBadSnapshot
		}
		seenContent[item.ContentID] = struct{}{}

		c := &contentLedger{
			epochs:   append([]Epoch(nil), item.Epochs...),
			segments: append([]Segment(nil), item.Segments...),
		}
		sortEpochs(c.epochs)
		sortSegments(c.segments)

		seenEpochs := make(map[int64]struct{}, len(c.epochs))
		seenBoundaries := make(map[int64]struct{}, len(c.epochs))
		for i := range c.epochs {
			epoch := &c.epochs[i]
			if epoch.ContentID != item.ContentID ||
				epoch.ID <= 0 ||
				!validID(epoch.KeyID) ||
				epoch.NotBefore < 0 {
				return ErrBadSnapshot
			}
			if _, exists := seenEpochs[epoch.ID]; exists {
				return ErrBadSnapshot
			}
			if _, exists := seenBoundaries[epoch.NotBefore]; exists {
				return ErrBadSnapshot
			}
			seenEpochs[epoch.ID] = struct{}{}
			seenBoundaries[epoch.NotBefore] = struct{}{}
		}
		if activeEpochCount(c.epochs) > payload.Config.MaxEpochsPerContent {
			return ErrBadSnapshot
		}

		seenSegments := make(map[int]struct{}, len(c.segments))
		for i := range c.segments {
			segment := &c.segments[i]
			if segment.ContentID != item.ContentID ||
				segment.Index < 0 ||
				segment.StartMs < 0 ||
				segment.EndMs < segment.StartMs ||
				(!segment.Open && segment.EndMs <= segment.StartMs) {
				return ErrBadSnapshot
			}
			if _, exists := seenSegments[segment.Index]; exists {
				return ErrBadSnapshot
			}
			seenSegments[segment.Index] = struct{}{}
			for j := 0; j < i; j++ {
				other := c.segments[j]
				if segment.StartMs == other.StartMs {
					return ErrBadSnapshot
				}
				if intervalsOverlap(
					segment.StartMs,
					segmentEffectiveEnd(*segment),
					other.StartMs,
					segmentEffectiveEnd(other),
				) {
					return ErrBadSnapshot
				}
			}
		}
		content[item.ContentID] = c
	}

	l.mu.Lock()
	l.cfg = payload.Config
	l.content = content
	l.mu.Unlock()
	return nil
}

func sortEpochs(epochs []Epoch) {
	sort.Slice(epochs, func(i, j int) bool {
		if epochs[i].NotBefore != epochs[j].NotBefore {
			return epochs[i].NotBefore < epochs[j].NotBefore
		}
		return epochs[i].ID < epochs[j].ID
	})
}

func sortSegments(segments []Segment) {
	sort.Slice(segments, func(i, j int) bool {
		if segments[i].Index != segments[j].Index {
			return segments[i].Index < segments[j].Index
		}
		return segments[i].StartMs < segments[j].StartMs
	})
}

func epochIndexAt(epochs []Epoch, at int64) int {
	index := sort.Search(len(epochs), func(i int) bool {
		return epochs[i].NotBefore > at
	}) - 1
	return index
}

func epochIndexByID(epochs []Epoch, epochID int64) int {
	for i := range epochs {
		if epochs[i].ID == epochID {
			return i
		}
	}
	return -1
}

func segmentIndexByIndex(segments []Segment, index int) int {
	for i := range segments {
		if segments[i].Index == index {
			return i
		}
	}
	return -1
}

func activeEpochCount(epochs []Epoch) int {
	count := 0
	for _, epoch := range epochs {
		if !epoch.Retired {
			count++
		}
	}
	return count
}

func enforceEpochCap(c *contentLedger, maxEpochs int) {
	for activeEpochCount(c.epochs) > maxEpochs {
		for i := range c.epochs {
			if !c.epochs[i].Retired {
				c.epochs[i].Retired = true
				break
			}
		}
	}
}

func segmentEffectiveEnd(segment Segment) int64 {
	return segment.EndMs
}

func intervalsOverlap(aStart, aEnd, bStart, bEnd int64) bool {
	return aStart < bEnd && bStart < aEnd
}

func validateNewSegment(c *contentLedger, index int, startMs, endMs int64) error {
	for _, segment := range c.segments {
		if segment.Index == index {
			return ErrSegmentExists
		}
	}
	for _, segment := range c.segments {
		if segment.Open && startMs == segment.StartMs {
			return ErrSegmentOverlap
		}
		if intervalsOverlap(startMs, endMs, segment.StartMs, segmentEffectiveEnd(segment)) {
			return ErrSegmentOverlap
		}
	}
	return nil
}

func validateOpenSegment(c *contentLedger, index int, startMs int64) error {
	for _, segment := range c.segments {
		if segment.Index == index {
			return ErrSegmentExists
		}
	}
	for _, segment := range c.segments {
		end := segmentEffectiveEnd(segment)
		if startMs == segment.StartMs || (startMs > segment.StartMs && startMs < end) {
			return ErrSegmentOverlap
		}
	}
	return nil
}

func coverageFor(c *contentLedger) []Coverage {
	if len(c.segments) == 0 {
		return []Coverage{}
	}
	segments := append([]Segment(nil), c.segments...)
	sortSegments(segments)
	coverage := make([]Coverage, 0)
	for _, segment := range segments {
		end := segmentEffectiveEnd(segment)
		if end <= segment.StartMs {
			continue
		}
		position := segment.StartMs
		for position < end {
			epochIndex := epochIndexAt(c.epochs, position)
			if epochIndex < 0 {
				pieceEnd := end
				if len(c.epochs) > 0 && c.epochs[0].NotBefore < pieceEnd {
					pieceEnd = c.epochs[0].NotBefore
				}
				coverage = append(coverage, Coverage{
					SegmentIndex: segment.Index,
					StartMs:      position,
					EndMs:        pieceEnd,
					Decryptable:  false,
				})
				position = pieceEnd
				continue
			}

			pieceEnd := end
			if epochIndex+1 < len(c.epochs) && c.epochs[epochIndex+1].NotBefore < pieceEnd {
				pieceEnd = c.epochs[epochIndex+1].NotBefore
			}
			epoch := c.epochs[epochIndex]
			coverage = append(coverage, Coverage{
				SegmentIndex: segment.Index,
				EpochID:      epoch.ID,
				StartMs:      position,
				EndMs:        pieceEnd,
				Decryptable:  !epoch.Revoked,
			})
			position = pieceEnd
		}
	}
	return coverage
}
