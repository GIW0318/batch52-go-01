package task

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPort          = errors.New("invalid port id")
	ErrInvalidVLAN          = errors.New("vlan is not allowed on this guard")
	ErrInvalidRole          = errors.New("invalid port role")
	ErrInvalidPriorityRange = errors.New("invalid allowed priority range")
	ErrMalformedPriority    = errors.New("bridge priority must be a multiple of 4096")
	ErrUnsupportedVersion   = errors.New("unsupported bpdu version")
	ErrUnknownPort          = errors.New("port and vlan combination is not configured")
	ErrPathCostTooLarge     = errors.New("path cost exceeds configured limit")
	ErrRootGuardViolation   = errors.New("superior root bridge on root guarded port")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// PortRole is the spanning tree role of a port inside one VLAN.
type PortRole string

const (
	RoleRoot       PortRole = "root"
	RoleDesignated PortRole = "designated"
	RoleAlternate  PortRole = "alternate"
)

// PortState is the single state a port may hold inside one VLAN.
type PortState string

const (
	StateForwarding   PortState = "forwarding"
	StateBlocking     PortState = "blocking"
	StateInconsistent PortState = "inconsistent"
)

// GuardConfig carries the admission limits shared by every port.
type GuardConfig struct {
	SuppressionWindow time.Duration
	MaxPathCost       int
	VLANs             []int
}

// PortConfig is the per port and per VLAN admission policy.
type PortConfig struct {
	PortID      string
	VLAN        int
	Role        PortRole
	RootGuard   bool
	LoopGuard   bool
	FilterBPDU  bool
	MinPriority int
	MaxPriority int
}

// BPDU is one received bridge protocol data unit.
type BPDU struct {
	PortID       string
	VLAN         int
	Version      int
	BridgeID     string
	Priority     int
	PathCost     int
	RootBridgeID string
	MessageAge   int
	ReceivedAt   time.Time
}

// Verdict is the admission outcome for one received frame.
type Verdict struct {
	PortID string
	VLAN   int
	State  PortState
	Root   string
	Reason string
}

// ChangeRecord is the accounting result of one topology change request.
type ChangeRecord struct {
	PortID string
	VLAN   int
	Count  int
	Gen    int
}

// PortStatus is the readable projection of one port and VLAN pair.
type PortStatus struct {
	PortID      string
	VLAN        int
	Role        PortRole
	State       PortState
	RootBridge  string
	RootGen     int
	ChangeGen   int
	RemainingMs int
}

type portRuntime struct {
	cfg         PortConfig
	state       PortState
	changeGen   int
	changeCount int
	lastChange  time.Time
	windowEnd   time.Time
	hasChange   bool
}

type vlanRuntime struct {
	hasRoot    bool
	rootID     string
	priority   int
	pathCost   int
	bridgeID   string
	messageAge int
	rootGen    int
}

// StpTopologyGuard admits bridge protocol frames and keeps one state machine
// per port and VLAN pair.
type StpTopologyGuard struct {
	cfg     GuardConfig
	allowed map[int]struct{}

	mu    sync.Mutex
	now   time.Time
	roots map[int]*vlanRuntime
	ports map[string]map[int]*portRuntime
}

// NewStpTopologyGuard builds a guard with the given admission limits.
func NewStpTopologyGuard(cfg GuardConfig) *StpTopologyGuard {
	cfg.VLANs = append([]int(nil), cfg.VLANs...)
	g := &StpTopologyGuard{
		cfg:     cfg,
		allowed: make(map[int]struct{}, len(cfg.VLANs)),
		roots:   make(map[int]*vlanRuntime),
		ports:   make(map[string]map[int]*portRuntime),
	}
	for _, vlan := range cfg.VLANs {
		g.allowed[vlan] = struct{}{}
		if _, ok := g.roots[vlan]; !ok {
			g.roots[vlan] = &vlanRuntime{}
		}
	}
	return g
}

// SetNow injects the clock used by Status and SuppressionRemaining.
func (g *StpTopologyGuard) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// ConfigurePort validates and stores the admission policy of one port.
func (g *StpTopologyGuard) ConfigurePort(cfg PortConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if strings.TrimSpace(cfg.PortID) == "" {
		return ErrInvalidPort
	}
	if !validRole(cfg.Role) {
		return ErrInvalidRole
	}
	if _, ok := g.allowed[cfg.VLAN]; !ok {
		return ErrInvalidVLAN
	}
	minPriority, maxPriority := priorityBounds(cfg)
	if minPriority > maxPriority {
		return ErrInvalidPriorityRange
	}

	byVLAN := g.ports[cfg.PortID]
	if byVLAN == nil {
		byVLAN = make(map[int]*portRuntime)
		g.ports[cfg.PortID] = byVLAN
	}
	if existing := byVLAN[cfg.VLAN]; existing != nil {
		existing.cfg = cfg
		return nil
	}
	byVLAN[cfg.VLAN] = &portRuntime{
		cfg:   cfg,
		state: StateBlocking,
	}
	g.ensureRootLocked(cfg.VLAN)
	return nil
}

// Ingest validates a received BPDU and returns the resulting verdict.
func (g *StpTopologyGuard) Ingest(b BPDU, at time.Time) (Verdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.lookupLocked(b.PortID, b.VLAN)
	if !ok {
		return Verdict{PortID: b.PortID, VLAN: b.VLAN}, ErrUnknownPort
	}
	root := g.ensureRootLocked(b.VLAN)

	if entry.cfg.FilterBPDU {
		return Verdict{
			PortID: b.PortID,
			VLAN:   b.VLAN,
			State:  StateBlocking,
			Root:   root.rootID,
			Reason: "filtered",
		}, nil
	}

	if b.Version != 0 && b.Version != 2 && b.Version != 3 {
		return Verdict{PortID: b.PortID, VLAN: b.VLAN}, ErrUnsupportedVersion
	}
	if !validPriority(b.Priority) {
		return Verdict{PortID: b.PortID, VLAN: b.VLAN}, ErrMalformedPriority
	}
	minPriority, maxPriority := priorityBounds(entry.cfg)
	if b.Priority < minPriority || b.Priority > maxPriority {
		return Verdict{PortID: b.PortID, VLAN: b.VLAN}, ErrMalformedPriority
	}
	if b.PathCost < 0 || b.PathCost > g.cfg.MaxPathCost {
		return Verdict{PortID: b.PortID, VLAN: b.VLAN}, ErrPathCostTooLarge
	}

	superior := superiorBPDU(root, b)
	if entry.cfg.RootGuard && root.hasRoot && superior {
		entry.state = StateInconsistent
		return Verdict{
			PortID: b.PortID,
			VLAN:   b.VLAN,
			State:  StateInconsistent,
			Root:   root.rootID,
			Reason: "root guard violation",
		}, ErrRootGuardViolation
	}

	reason := "converged"
	if superior {
		root.hasRoot = true
		root.rootID = b.RootBridgeID
		root.priority = b.Priority
		root.pathCost = b.PathCost
		root.bridgeID = b.BridgeID
		root.messageAge = b.MessageAge
		root.rootGen++
		reason = "superior root"
	}

	if entry.cfg.Role == RoleRoot || entry.cfg.Role == RoleDesignated {
		entry.state = StateForwarding
	} else {
		entry.state = StateBlocking
		if reason == "converged" {
			reason = "alternate role"
		}
	}
	return Verdict{
		PortID: b.PortID,
		VLAN:   b.VLAN,
		State:  entry.state,
		Root:   root.rootID,
		Reason: reason,
	}, nil
}

// Evaluate returns the verdict implied by the stored state.
func (g *StpTopologyGuard) Evaluate(portID string, vlan int) (Verdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.lookupLocked(portID, vlan)
	if !ok {
		return Verdict{PortID: portID, VLAN: vlan}, ErrUnknownPort
	}
	root := g.ensureRootLocked(vlan)
	reason := "blocking"
	switch entry.state {
	case StateForwarding:
		reason = "forwarding"
	case StateInconsistent:
		reason = "root guard violation"
	}
	return Verdict{
		PortID: portID,
		VLAN:   vlan,
		State:  entry.state,
		Root:   root.rootID,
		Reason: reason,
	}, nil
}

// TopologyChange records a topology change and returns its accounting.
func (g *StpTopologyGuard) TopologyChange(portID string, vlan int, at time.Time) (ChangeRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.lookupLocked(portID, vlan)
	if !ok {
		return ChangeRecord{PortID: portID, VLAN: vlan}, ErrUnknownPort
	}

	entry.changeCount++
	window := g.cfg.SuppressionWindow
	if !entry.hasChange {
		entry.hasChange = true
		entry.changeGen++
		entry.state = StateBlocking
		entry.windowEnd = at.Add(window)
	} else if !at.Before(entry.windowEnd) {
		entry.changeGen++
		entry.state = StateForwarding
		entry.windowEnd = at.Add(window)
	}
	entry.lastChange = at

	return ChangeRecord{
		PortID: portID,
		VLAN:   vlan,
		Count:  entry.changeCount,
		Gen:    entry.changeGen,
	}, nil
}

// Status returns the stored state of one port and VLAN pair.
func (g *StpTopologyGuard) Status(portID string, vlan int) (PortStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.lookupLocked(portID, vlan)
	if !ok {
		return PortStatus{}, ErrUnknownPort
	}
	return g.statusLocked(entry, g.now), nil
}

// AllStatus returns every stored port status in a stable order.
func (g *StpTopologyGuard) AllStatus() []PortStatus {
	g.mu.Lock()
	defer g.mu.Unlock()

	statuses := make([]PortStatus, 0, len(g.ports))
	for _, byVLAN := range g.ports {
		for _, entry := range byVLAN {
			statuses = append(statuses, g.statusLocked(entry, g.now))
		}
	}
	sort.Slice(statuses, func(i, j int) bool {
		if statuses[i].PortID != statuses[j].PortID {
			return statuses[i].PortID < statuses[j].PortID
		}
		return statuses[i].VLAN < statuses[j].VLAN
	})
	return statuses
}

// SuppressionRemaining returns the remaining suppression milliseconds.
func (g *StpTopologyGuard) SuppressionRemaining(portID string, vlan int, at time.Time) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.lookupLocked(portID, vlan)
	if !ok {
		return 0, ErrUnknownPort
	}
	return remainingLocked(entry, at, g.cfg.SuppressionWindow), nil
}

// ChangeCount returns how many topology changes were recorded.
func (g *StpTopologyGuard) ChangeCount(portID string, vlan int) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.lookupLocked(portID, vlan)
	if !ok {
		return 0
	}
	return entry.changeCount
}

type snapshotEnvelope struct {
	Version  int    `json:"version"`
	Encoding string `json:"encoding"`
	Payload  string `json:"payload"`
	Checksum string `json:"checksum"`
}

type snapshotRoot struct {
	VLAN       int    `json:"vlan"`
	HasRoot    bool   `json:"has_root"`
	RootID     string `json:"root_id"`
	Priority   int    `json:"priority"`
	PathCost   int    `json:"path_cost"`
	BridgeID   string `json:"bridge_id"`
	MessageAge int    `json:"message_age"`
	RootGen    int    `json:"root_gen"`
}

type snapshotPort struct {
	Config      PortConfig `json:"config"`
	State       PortState  `json:"state"`
	ChangeGen   int        `json:"change_gen"`
	ChangeCount int        `json:"change_count"`
	LastChange  time.Time  `json:"last_change"`
	WindowEnd   time.Time  `json:"window_end"`
	HasChange   bool       `json:"has_change"`
}

type snapshotData struct {
	Version int            `json:"version"`
	Config  GuardConfig    `json:"config"`
	Now     time.Time      `json:"now"`
	Roots   []snapshotRoot `json:"roots"`
	Ports   []snapshotPort `json:"ports"`
}

// Snapshot serialises the whole guard state.
func (g *StpTopologyGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	data := snapshotData{
		Version: 1,
		Config: GuardConfig{
			SuppressionWindow: g.cfg.SuppressionWindow,
			MaxPathCost:       g.cfg.MaxPathCost,
			VLANs:             append([]int(nil), g.cfg.VLANs...),
		},
		Now:   g.now,
		Roots: make([]snapshotRoot, 0, len(g.roots)),
		Ports: make([]snapshotPort, 0),
	}
	vlanIDs := make([]int, 0, len(g.roots))
	for vlan := range g.roots {
		vlanIDs = append(vlanIDs, vlan)
	}
	sort.Ints(vlanIDs)
	for _, vlan := range vlanIDs {
		root := g.roots[vlan]
		data.Roots = append(data.Roots, snapshotRoot{
			VLAN:       vlan,
			HasRoot:    root.hasRoot,
			RootID:     root.rootID,
			Priority:   root.priority,
			PathCost:   root.pathCost,
			BridgeID:   root.bridgeID,
			MessageAge: root.messageAge,
			RootGen:    root.rootGen,
		})
	}

	portIDs := make([]string, 0, len(g.ports))
	for portID := range g.ports {
		portIDs = append(portIDs, portID)
	}
	sort.Strings(portIDs)
	for _, portID := range portIDs {
		byVLAN := g.ports[portID]
		vlans := make([]int, 0, len(byVLAN))
		for vlan := range byVLAN {
			vlans = append(vlans, vlan)
		}
		sort.Ints(vlans)
		for _, vlan := range vlans {
			entry := byVLAN[vlan]
			data.Ports = append(data.Ports, snapshotPort{
				Config:      entry.cfg,
				State:       entry.state,
				ChangeGen:   entry.changeGen,
				ChangeCount: entry.changeCount,
				LastChange:  entry.lastChange,
				WindowEnd:   entry.windowEnd,
				HasChange:   entry.hasChange,
			})
		}
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  1,
		Encoding: "json+base64",
		Payload:  base64.StdEncoding.EncodeToString(payload),
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole guard state from a snapshot payload.
func (g *StpTopologyGuard) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != 1 || envelope.Encoding != "json+base64" {
		return ErrBadSnapshot
	}
	payload, err := base64.StdEncoding.DecodeString(envelope.Payload)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var restored snapshotData
	if err := json.Unmarshal(payload, &restored); err != nil || restored.Version != 1 {
		return ErrBadSnapshot
	}

	cfg, allowed, roots, ports, err := buildSnapshotState(restored)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.cfg = cfg
	g.allowed = allowed
	g.now = restored.Now
	g.roots = roots
	g.ports = ports
	g.mu.Unlock()
	return nil
}

func buildSnapshotState(data snapshotData) (GuardConfig, map[int]struct{}, map[int]*vlanRuntime, map[string]map[int]*portRuntime, error) {
	cfg := GuardConfig{
		SuppressionWindow: data.Config.SuppressionWindow,
		MaxPathCost:       data.Config.MaxPathCost,
		VLANs:             append([]int(nil), data.Config.VLANs...),
	}
	allowed := make(map[int]struct{}, len(cfg.VLANs))
	for _, vlan := range cfg.VLANs {
		allowed[vlan] = struct{}{}
	}

	roots := make(map[int]*vlanRuntime, len(allowed))
	for vlan := range allowed {
		roots[vlan] = &vlanRuntime{}
	}
	seenRoots := make(map[int]struct{}, len(data.Roots))
	for _, root := range data.Roots {
		if _, ok := allowed[root.VLAN]; !ok {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot root vlan not allowed")
		}
		if _, exists := seenRoots[root.VLAN]; exists {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot duplicate root vlan")
		}
		seenRoots[root.VLAN] = struct{}{}
		if root.RootGen < 0 || (root.HasRoot && !validPriority(root.Priority)) || root.PathCost < 0 {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot invalid root")
		}
		roots[root.VLAN] = &vlanRuntime{
			hasRoot:    root.HasRoot,
			rootID:     root.RootID,
			priority:   root.Priority,
			pathCost:   root.PathCost,
			bridgeID:   root.BridgeID,
			messageAge: root.MessageAge,
			rootGen:    root.RootGen,
		}
	}

	ports := make(map[string]map[int]*portRuntime)
	for _, port := range data.Ports {
		if strings.TrimSpace(port.Config.PortID) == "" || !validRole(port.Config.Role) {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot invalid port config")
		}
		if _, ok := allowed[port.Config.VLAN]; !ok {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot port vlan not allowed")
		}
		minPriority, maxPriority := priorityBounds(port.Config)
		if minPriority > maxPriority {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot invalid priority range")
		}
		if !validState(port.State) || port.ChangeGen < 0 || port.ChangeCount < 0 {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot invalid port runtime")
		}
		if _, ok := roots[port.Config.VLAN]; !ok {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot missing root")
		}
		byVLAN := ports[port.Config.PortID]
		if byVLAN == nil {
			byVLAN = make(map[int]*portRuntime)
			ports[port.Config.PortID] = byVLAN
		}
		if _, exists := byVLAN[port.Config.VLAN]; exists {
			return GuardConfig{}, nil, nil, nil, errors.New("snapshot duplicate port")
		}
		byVLAN[port.Config.VLAN] = &portRuntime{
			cfg:         port.Config,
			state:       port.State,
			changeGen:   port.ChangeGen,
			changeCount: port.ChangeCount,
			lastChange:  port.LastChange,
			windowEnd:   port.WindowEnd,
			hasChange:   port.HasChange,
		}
	}
	return cfg, allowed, roots, ports, nil
}

func (g *StpTopologyGuard) lookupLocked(portID string, vlan int) (*portRuntime, bool) {
	byVLAN, ok := g.ports[portID]
	if !ok {
		return nil, false
	}
	entry, ok := byVLAN[vlan]
	return entry, ok
}

func (g *StpTopologyGuard) ensureRootLocked(vlan int) *vlanRuntime {
	root, ok := g.roots[vlan]
	if !ok {
		root = &vlanRuntime{}
		g.roots[vlan] = root
	}
	return root
}

func (g *StpTopologyGuard) statusLocked(entry *portRuntime, at time.Time) PortStatus {
	root := g.ensureRootLocked(entry.cfg.VLAN)
	return PortStatus{
		PortID:      entry.cfg.PortID,
		VLAN:        entry.cfg.VLAN,
		Role:        entry.cfg.Role,
		State:       entry.state,
		RootBridge:  root.rootID,
		RootGen:     root.rootGen,
		ChangeGen:   entry.changeGen,
		RemainingMs: remainingLocked(entry, at, g.cfg.SuppressionWindow),
	}
}

func remainingLocked(entry *portRuntime, at time.Time, window time.Duration) int {
	if !entry.hasChange || !at.Before(entry.windowEnd) {
		return 0
	}
	remaining := entry.windowEnd.Sub(at)
	if remaining > window {
		remaining = window
	}
	if remaining <= 0 {
		return 0
	}
	return int(remaining.Milliseconds())
}

func validRole(role PortRole) bool {
	return role == RoleRoot || role == RoleDesignated || role == RoleAlternate
}

func validState(state PortState) bool {
	return state == StateForwarding || state == StateBlocking || state == StateInconsistent
}

func validPriority(priority int) bool {
	return priority >= 0 && priority <= 61440 && priority%4096 == 0
}

func priorityBounds(cfg PortConfig) (int, int) {
	minPriority := cfg.MinPriority
	maxPriority := cfg.MaxPriority
	if minPriority == 0 && maxPriority == 0 {
		return 0, 61440
	}
	if maxPriority == 0 && minPriority > 0 {
		maxPriority = 61440
	}
	return minPriority, maxPriority
}

func superiorBPDU(root *vlanRuntime, b BPDU) bool {
	if !root.hasRoot {
		return true
	}
	if b.Priority != root.priority {
		return b.Priority < root.priority
	}
	if b.RootBridgeID != root.rootID {
		return b.RootBridgeID < root.rootID
	}
	if b.PathCost != root.pathCost {
		return b.PathCost < root.pathCost
	}
	if b.BridgeID != root.bridgeID {
		return b.BridgeID < root.bridgeID
	}
	return b.MessageAge < root.messageAge
}
