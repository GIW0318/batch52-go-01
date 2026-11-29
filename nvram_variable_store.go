package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrStoreNotFound       = errors.New("variable store not found")
	ErrStoreExists         = errors.New("variable store already defined")
	ErrInvalidStoreID      = errors.New("invalid variable store id")
	ErrInvalidStoreSize    = errors.New("invalid variable store size")
	ErrStoreQuota          = errors.New("variable store quota exceeded")
	ErrVariableNotFound    = errors.New("variable not found")
	ErrInvalidVariable     = errors.New("invalid variable")
	ErrVariableTooLarge    = errors.New("variable data too large")
	ErrVariableQuota       = errors.New("variable count quota exceeded")
	ErrStoreFull           = errors.New("variable store is full")
	ErrAttributeConflict   = errors.New("variable attribute conflict")
	ErrSignatureInvalid    = errors.New("signature verification failed")
	ErrCounterNotMonotonic = errors.New("authentication counter not monotonic")
	ErrTimeNotMonotonic    = errors.New("authentication timestamp not monotonic")
	ErrInvalidTime         = errors.New("invalid timestamp")
	ErrBadState            = errors.New("malformed state payload")
)

// Attributes are the UEFI style flags attached to one firmware variable.
type Attributes struct {
	NonVolatile   bool
	BootService   bool
	RuntimeAccess bool
	Authenticated bool
	TimeBased     bool
}

// Variable is one firmware variable inside a store.
type Variable struct {
	GUID      string
	Name      string
	Data      []byte
	Attr      Attributes
	Counter   int64
	Timestamp int64
}

// Signature is the caller supplied authentication envelope.
type Signature struct {
	Valid bool
	KeyID string
}

// Filter narrows an enumeration of one store.
type Filter struct {
	GUID        string
	NamePrefix  string
	RuntimeOnly bool
}

// Config carries the hard caps enforced by the store.
type Config struct {
	MaxStores        int
	MaxVariables     int
	MaxVariableBytes int
}

type variableKey struct {
	guid string
	name string
}

type variableSlot struct {
	variable  Variable
	deleted   bool
	committed bool
}

type variableStore struct {
	id    string
	size  int
	used  int
	slots []*variableSlot
	live  map[variableKey]*variableSlot
}

// NvramVariableStore manages non volatile firmware variables for guests.
type NvramVariableStore struct {
	mu     sync.RWMutex
	cfg    Config
	stores map[string]*variableStore
	now    int64
}

// NewNvramVariableStore builds a store manager with the given caps.
func NewNvramVariableStore(cfg Config) *NvramVariableStore {
	return &NvramVariableStore{
		cfg:    cfg,
		stores: make(map[string]*variableStore),
	}
}

// DefineStore creates a variable store of the requested byte size.
func (s *NvramVariableStore) DefineStore(id string, size int) error {
	if strings.TrimSpace(id) == "" {
		return ErrInvalidStoreID
	}
	if size <= 0 {
		return ErrInvalidStoreSize
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.stores[id]; ok {
		return ErrStoreExists
	}
	if len(s.stores) >= s.cfg.MaxStores {
		return ErrStoreQuota
	}

	s.stores[id] = &variableStore{
		id:   id,
		size: size,
		live: make(map[variableKey]*variableSlot),
	}
	return nil
}

// Get returns one variable addressed by vendor guid and name.
func (s *NvramVariableStore) Get(store, guid, name string) (Variable, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st, err := s.storeLocked(store)
	if err != nil {
		return Variable{}, err
	}
	if !validVariableKey(guid, name) {
		return Variable{}, ErrVariableNotFound
	}

	slot, ok := st.live[variableKey{guid: guid, name: name}]
	if !ok || slot.deleted || !slot.committed {
		return Variable{}, ErrVariableNotFound
	}
	return cloneVariable(slot.variable), nil
}

// Set writes a plain variable, merging attributes with any existing entry.
func (s *NvramVariableStore) Set(store string, v Variable) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.storeLocked(store)
	if err != nil {
		return err
	}
	if !validVariableKey(v.GUID, v.Name) {
		return ErrInvalidVariable
	}
	if v.Attr.Authenticated || v.Attr.TimeBased {
		return ErrAttributeConflict
	}
	if v.Timestamp < 0 {
		return ErrInvalidTime
	}
	if len(v.Data) > s.cfg.MaxVariableBytes {
		return ErrVariableTooLarge
	}

	key := variableKey{guid: v.GUID, name: v.Name}
	if slot, ok := st.live[key]; ok {
		if slot.variable.Attr.Authenticated || slot.variable.Attr.TimeBased {
			return ErrAttributeConflict
		}
		oldLen := len(slot.variable.Data)
		if !st.canReplace(oldLen, len(v.Data)) {
			return ErrStoreFull
		}

		stored := cloneVariable(v)
		stored.Attr = mergeAttributes(slot.variable.Attr, v.Attr)
		slot.variable = stored
		st.used += len(v.Data) - oldLen
		return nil
	}

	// A tombstone retains authentication history until it is reclaimed.
	if st.keyHasAuthenticatedHistory(key) {
		return ErrAttributeConflict
	}
	if len(st.slots) >= s.cfg.MaxVariables {
		return ErrVariableQuota
	}
	if !st.hasRoomFor(len(v.Data)) {
		return ErrStoreFull
	}

	slot := &variableSlot{
		variable:  cloneVariable(v),
		committed: true,
	}
	st.slots = append(st.slots, slot)
	st.live[key] = slot
	st.used += len(v.Data)
	return nil
}

// Delete marks one variable for later space reclamation.
func (s *NvramVariableStore) Delete(store, guid, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.storeLocked(store)
	if err != nil {
		return err
	}
	if !validVariableKey(guid, name) {
		return ErrInvalidVariable
	}

	key := variableKey{guid: guid, name: name}
	slot, ok := st.live[key]
	if !ok || slot.deleted || !slot.committed {
		return ErrVariableNotFound
	}
	slot.deleted = true
	delete(st.live, key)
	return nil
}

// Enumerate lists the variables of one store that match the filter.
func (s *NvramVariableStore) Enumerate(store string, filter Filter) ([]Variable, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st, err := s.storeLocked(store)
	if err != nil {
		return nil, err
	}

	result := make([]Variable, 0, len(st.live))
	for _, slot := range st.slots {
		if slot.deleted || !slot.committed {
			continue
		}
		v := slot.variable
		if filter.GUID != "" && v.GUID != filter.GUID {
			continue
		}
		if filter.NamePrefix != "" && !strings.HasPrefix(v.Name, filter.NamePrefix) {
			continue
		}
		if filter.RuntimeOnly && !v.Attr.RuntimeAccess {
			continue
		}
		result = append(result, cloneVariable(v))
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].GUID != result[j].GUID {
			return result[i].GUID < result[j].GUID
		}
		return result[i].Name < result[j].Name
	})
	return result, nil
}

// AuthUpdate applies an authenticated update guarded by a signature.
func (s *NvramVariableStore) AuthUpdate(store string, v Variable, sig Signature) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.storeLocked(store)
	if err != nil {
		return err
	}
	if !sig.Valid {
		return ErrSignatureInvalid
	}
	if !validVariableKey(v.GUID, v.Name) {
		return ErrInvalidVariable
	}
	if !v.Attr.Authenticated && !v.Attr.TimeBased {
		return ErrAttributeConflict
	}
	if v.Timestamp < 0 {
		return ErrInvalidTime
	}
	if len(v.Data) > s.cfg.MaxVariableBytes {
		return ErrVariableTooLarge
	}

	key := variableKey{guid: v.GUID, name: v.Name}
	existing := st.live[key]
	attrs := v.Attr
	if existing != nil {
		attrs = mergeAttributes(existing.variable.Attr, v.Attr)
	}

	if attrs.TimeBased {
		latest := st.latestTimestamp(key)
		if v.Timestamp <= latest || v.Timestamp <= s.now {
			return ErrTimeNotMonotonic
		}
	} else if v.Counter <= st.latestCounter(key) {
		return ErrCounterNotMonotonic
	}

	stored := cloneVariable(v)
	stored.Attr = attrs
	if existing != nil {
		oldLen := len(existing.variable.Data)
		if !st.canReplace(oldLen, len(v.Data)) {
			return ErrStoreFull
		}
		existing.variable = stored
		st.used += len(v.Data) - oldLen
		return nil
	}

	if len(st.slots) >= s.cfg.MaxVariables {
		return ErrVariableQuota
	}
	if !st.hasRoomFor(len(v.Data)) {
		return ErrStoreFull
	}

	slot := &variableSlot{
		variable:  stored,
		committed: true,
	}
	st.slots = append(st.slots, slot)
	st.live[key] = slot
	st.used += len(v.Data)
	return nil
}

// Reclaim frees the slots of deleted or uncommitted variables.
func (s *NvramVariableStore) Reclaim(store string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.storeLocked(store)
	if err != nil {
		return 0, err
	}

	kept := make([]*variableSlot, 0, len(st.slots))
	live := make(map[variableKey]*variableSlot, len(st.live))
	reclaimed := 0
	for _, slot := range st.slots {
		if slot.deleted || !slot.committed {
			st.used -= len(slot.variable.Data)
			reclaimed++
			continue
		}
		kept = append(kept, slot)
		key := variableKey{guid: slot.variable.GUID, name: slot.variable.Name}
		live[key] = slot
	}
	if st.used < 0 {
		st.used = 0
	}
	st.slots = kept
	st.live = live
	return reclaimed, nil
}

// SetTime overrides the logical clock used by time based authentication.
func (s *NvramVariableStore) SetTime(t int64) error {
	if t < 0 {
		return ErrInvalidTime
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if t < s.now {
		return ErrInvalidTime
	}
	s.now = t
	return nil
}

// Stores lists the defined store identifiers.
func (s *NvramVariableStore) Stores() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]string, 0, len(s.stores))
	for id := range s.stores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

type stateEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type statePayload struct {
	Time   int64        `json:"time"`
	Stores []stateStore `json:"stores"`
}

type stateStore struct {
	ID    string      `json:"id"`
	Size  int         `json:"size"`
	Slots []stateSlot `json:"slots"`
}

type stateSlot struct {
	Variable  Variable `json:"variable"`
	Deleted   bool     `json:"deleted"`
	Committed bool     `json:"committed"`
}

const (
	stateMagic   = "gsb-nvram-state"
	stateVersion = 1
)

// ExportState serialises stores, variables, counters and deletion marks.
func (s *NvramVariableStore) ExportState() ([]byte, error) {
	s.mu.RLock()
	payload := statePayload{
		Time:   s.now,
		Stores: make([]stateStore, 0, len(s.stores)),
	}
	ids := make([]string, 0, len(s.stores))
	for id := range s.stores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		st := s.stores[id]
		ss := stateStore{
			ID:    st.id,
			Size:  st.size,
			Slots: make([]stateSlot, 0, len(st.slots)),
		}
		for _, slot := range st.slots {
			ss.Slots = append(ss.Slots, stateSlot{
				Variable:  cloneVariable(slot.variable),
				Deleted:   slot.deleted,
				Committed: slot.committed,
			})
		}
		payload.Stores = append(payload.Stores, ss)
	}
	s.mu.RUnlock()

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payloadBytes)
	envelope := stateEnvelope{
		Magic:    stateMagic,
		Version:  stateVersion,
		Payload:  payloadBytes,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// ImportState replaces the current state with a serialised snapshot.
func (s *NvramVariableStore) ImportState(data []byte) error {
	var envelope stateEnvelope
	if len(data) == 0 || json.Unmarshal(data, &envelope) != nil {
		return ErrBadState
	}
	if envelope.Magic != stateMagic || envelope.Version != stateVersion || len(envelope.Payload) == 0 {
		return ErrBadState
	}
	want, err := hex.DecodeString(envelope.Checksum)
	if err != nil {
		return ErrBadState
	}
	sum := sha256.Sum256(envelope.Payload)
	if !bytes.Equal(want, sum[:]) {
		return ErrBadState
	}

	var payload statePayload
	if json.Unmarshal(envelope.Payload, &payload) != nil || payload.Time < 0 {
		return ErrBadState
	}
	if len(payload.Stores) > s.cfg.MaxStores {
		return ErrBadState
	}

	stores := make(map[string]*variableStore, len(payload.Stores))
	for _, ss := range payload.Stores {
		if strings.TrimSpace(ss.ID) == "" || ss.Size <= 0 {
			return ErrBadState
		}
		if _, exists := stores[ss.ID]; exists {
			return ErrBadState
		}
		if len(ss.Slots) > s.cfg.MaxVariables {
			return ErrBadState
		}

		st := &variableStore{
			id:   ss.ID,
			size: ss.Size,
			live: make(map[variableKey]*variableSlot),
		}
		for _, ps := range ss.Slots {
			v := cloneVariable(ps.Variable)
			if !validVariableKey(v.GUID, v.Name) || v.Timestamp < 0 {
				return ErrBadState
			}
			if len(v.Data) > s.cfg.MaxVariableBytes || len(v.Data) > st.size-st.used {
				return ErrBadState
			}

			slot := &variableSlot{
				variable:  v,
				deleted:   ps.Deleted,
				committed: ps.Committed,
			}
			st.used += len(v.Data)
			st.slots = append(st.slots, slot)
			if slot.committed && !slot.deleted {
				key := variableKey{guid: v.GUID, name: v.Name}
				if _, exists := st.live[key]; exists {
					return ErrBadState
				}
				st.live[key] = slot
			}
		}
		stores[ss.ID] = st
	}

	s.mu.Lock()
	s.stores = stores
	s.now = payload.Time
	s.mu.Unlock()
	return nil
}

func (s *NvramVariableStore) storeLocked(id string) (*variableStore, error) {
	st, ok := s.stores[id]
	if !ok {
		return nil, ErrStoreNotFound
	}
	return st, nil
}

func (st *variableStore) hasRoomFor(size int) bool {
	return st.used <= st.size && size <= st.size-st.used
}

func (st *variableStore) canReplace(oldSize, newSize int) bool {
	if newSize <= oldSize {
		return true
	}
	return st.hasRoomFor(newSize - oldSize)
}

func (st *variableStore) latestCounter(key variableKey) int64 {
	var latest int64
	for _, slot := range st.slots {
		if slot.variable.GUID == key.guid && slot.variable.Name == key.name && slot.variable.Counter > latest {
			latest = slot.variable.Counter
		}
	}
	return latest
}

func (st *variableStore) latestTimestamp(key variableKey) int64 {
	var latest int64
	for _, slot := range st.slots {
		if slot.variable.GUID == key.guid && slot.variable.Name == key.name && slot.variable.Timestamp > latest {
			latest = slot.variable.Timestamp
		}
	}
	return latest
}

func (st *variableStore) keyHasAuthenticatedHistory(key variableKey) bool {
	for _, slot := range st.slots {
		if slot.variable.GUID != key.guid || slot.variable.Name != key.name {
			continue
		}
		if slot.variable.Attr.Authenticated || slot.variable.Attr.TimeBased {
			return true
		}
	}
	return false
}

func validVariableKey(guid, name string) bool {
	return strings.TrimSpace(guid) != "" && strings.TrimSpace(name) != ""
}

func mergeAttributes(a, b Attributes) Attributes {
	return Attributes{
		NonVolatile:   a.NonVolatile || b.NonVolatile,
		BootService:   a.BootService || b.BootService,
		RuntimeAccess: a.RuntimeAccess || b.RuntimeAccess,
		Authenticated: a.Authenticated || b.Authenticated,
		TimeBased:     a.TimeBased || b.TimeBased,
	}
}

func cloneVariable(v Variable) Variable {
	if v.Data != nil {
		data := make([]byte, len(v.Data))
		copy(data, v.Data)
		v.Data = data
	}
	return v
}
