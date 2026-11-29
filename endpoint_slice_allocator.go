package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidService      = errors.New("invalid service declaration")
	ErrInvalidSelector     = errors.New("service selector must not be empty")
	ErrInvalidPort         = errors.New("invalid service port")
	ErrPortConflict        = errors.New("port name bound to different numbers")
	ErrServiceExists       = errors.New("service already declared")
	ErrInvalidPod          = errors.New("invalid pod")
	ErrPodNotFound         = errors.New("pod not found")
	ErrServiceNotFound     = errors.New("service not found")
	ErrInvalidLimit        = errors.New("max endpoints per slice must be positive")
	ErrInvalidTopologyMode = errors.New("unknown topology mode")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
	ErrTooManySlices       = errors.New("slice count for one service exceeds the hard limit")
	ErrTooManyEndpoints    = errors.New("endpoint ledger exceeds the hard limit")
)

const (
	TopologyNone = "none"
	TopologyZone = "zone"

	DefaultMaxPerSlice = 100

	// MaxSlicesPerService is the hard cap on published slices per service.
	MaxSlicesPerService = 256
	// MaxEndpointsTotal is the hard cap on ledger endpoints per allocator.
	MaxEndpointsTotal = 65536
)

// Selector carries the label pairs a service matches against pod labels.
type Selector struct {
	MatchLabels map[string]string
}

// Port is one named service port.
type Port struct {
	Name   string
	Number int
}

// Service is the declaration an operator submits for one service.
type Service struct {
	Name      string
	Namespace string
	Selector  Selector
	Ports     []Port
}

// Pod is one backend instance known to the allocator ledger.
type Pod struct {
	UID                  string
	Namespace            string
	Labels               map[string]string
	Zone                 string
	Ready                bool
	Terminating          bool
	TerminationGraceSecs int
}

// Endpoint is one slice member.
type Endpoint struct {
	UID         string
	Zone        string
	Ready       bool
	Terminating bool
}

// Slice is one published endpoint slice of a service.
type Slice struct {
	Name      string
	Service   string
	Zone      string
	Version   int64
	Ports     []Port
	Endpoints []Endpoint
}

// Stats summarises the allocator ledger.
type Stats struct {
	Services  int
	Slices    int
	Endpoints int
}

// AllocatorConfig carries the slice capacity and topology mode defaults.
type AllocatorConfig struct {
	MaxPerSlice  int
	TopologyMode string
}

type serviceState struct {
	decl    Service
	version int64
	topo    string
	slices  []Slice
}

type EndpointSliceAllocator struct {
	mu           sync.Mutex
	maxPerSlice  int
	topologyMode string
	services     map[string]*serviceState
	pods         map[string]Pod
	drained      map[string]bool
}

func NewEndpointSliceAllocator(cfg AllocatorConfig) *EndpointSliceAllocator {
	maxPerSlice := cfg.MaxPerSlice
	if maxPerSlice <= 0 {
		maxPerSlice = DefaultMaxPerSlice
	}
	mode := cfg.TopologyMode
	if mode != TopologyZone {
		mode = TopologyNone
	}
	return &EndpointSliceAllocator{
		maxPerSlice:  maxPerSlice,
		topologyMode: mode,
		services:     make(map[string]*serviceState),
		pods:         make(map[string]Pod),
		drained:      make(map[string]bool),
	}
}

func (a *EndpointSliceAllocator) DeclareService(svc Service) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if strings.TrimSpace(svc.Name) == "" {
		return ErrInvalidService
	}
	if len(svc.Selector.MatchLabels) == 0 {
		return ErrInvalidSelector
	}
	seen := make(map[string]int, len(svc.Ports))
	for _, p := range svc.Ports {
		if p.Number <= 0 {
			return ErrInvalidPort
		}
		if prev, ok := seen[p.Name]; ok && prev != p.Number {
			return ErrPortConflict
		}
		seen[p.Name] = p.Number
	}
	if _, ok := a.services[svc.Name]; ok {
		return ErrServiceExists
	}
	a.services[svc.Name] = &serviceState{decl: svc, topo: a.topologyMode}
	return nil
}

func (a *EndpointSliceAllocator) UpsertPod(pod Pod) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if strings.TrimSpace(pod.UID) == "" || strings.TrimSpace(pod.Namespace) == "" || len(pod.Labels) == 0 {
		return ErrInvalidPod
	}
	if _, ok := a.pods[pod.UID]; !ok && len(a.pods) >= MaxEndpointsTotal {
		return ErrTooManyEndpoints
	}
	a.pods[pod.UID] = pod
	return nil
}

func (a *EndpointSliceAllocator) RemovePod(uid string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.pods, uid)
	delete(a.drained, uid)
	return nil
}

func (a *EndpointSliceAllocator) Drain(uid string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.pods[uid]; !ok {
		return ErrPodNotFound
	}
	a.drained[uid] = true
	return nil
}

func (a *EndpointSliceAllocator) SetMaxPerSlice(n int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if n <= 0 {
		return ErrInvalidLimit
	}
	a.maxPerSlice = n
	return nil
}

func (a *EndpointSliceAllocator) SetTopologyMode(mode string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if mode != TopologyNone && mode != TopologyZone {
		return ErrInvalidTopologyMode
	}
	a.topologyMode = mode
	return nil
}

func hashUID(uid string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(uid))
	return h.Sum64()
}

func selectorMatches(sel Selector, labels map[string]string) bool {
	for k, v := range sel.MatchLabels {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// eligibleLocked reports whether the pod may appear in slices for the service.
func (a *EndpointSliceAllocator) eligibleLocked(st *serviceState, pod Pod) bool {
	if a.drained[pod.UID] || !pod.Ready {
		return false
	}
	if pod.Terminating && pod.TerminationGraceSecs <= 0 {
		return false
	}
	return selectorMatches(st.decl.Selector, pod.Labels)
}

type sliceBucket struct {
	zone   string
	slices [][]string
}

func assignToBucket(b *sliceBucket, uid string, maxPerSlice int) {
	n := len(b.slices)
	if n > 0 {
		start := int(hashUID(uid) % uint64(n))
		for i := 0; i < n; i++ {
			idx := (start + i) % n
			if len(b.slices[idx]) < maxPerSlice {
				b.slices[idx] = append(b.slices[idx], uid)
				return
			}
		}
	}
	b.slices = append(b.slices, []string{uid})
}

func (a *EndpointSliceAllocator) Rebuild(svc string) ([]Slice, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.services[svc]
	if !ok {
		return nil, ErrServiceNotFound
	}

	eligible := make(map[string]Pod)
	uids := make([]string, 0, len(a.pods))
	for uid, pod := range a.pods {
		if a.eligibleLocked(st, pod) {
			eligible[uid] = pod
			uids = append(uids, uid)
		}
	}
	sort.Strings(uids)

	// Seed buckets from the published slices to keep membership stable.
	// A topology mode change invalidates previous assignments.
	prev := st.slices
	if st.topo != a.topologyMode {
		prev = nil
	}
	buckets := make(map[string]*sliceBucket)
	zoneOrder := make([]string, 0)
	bucketFor := func(zone string) *sliceBucket {
		b, ok := buckets[zone]
		if !ok {
			b = &sliceBucket{zone: zone}
			buckets[zone] = b
			zoneOrder = append(zoneOrder, zone)
		}
		return b
	}
	assigned := make(map[string]bool, len(eligible))
	for _, s := range prev {
		zone := ""
		if a.topologyMode == TopologyZone {
			zone = s.Zone
		}
		b := bucketFor(zone)
		var kept []string
		for _, ep := range s.Endpoints {
			pod, ok := eligible[ep.UID]
			if !ok || assigned[ep.UID] {
				continue
			}
			if a.topologyMode == TopologyZone && pod.Zone != zone {
				continue
			}
			kept = append(kept, ep.UID)
			assigned[ep.UID] = true
		}
		if kept != nil {
			b.slices = append(b.slices, kept)
		}
	}

	// Enforce the capacity cap: evict overflow members and reassign them.
	var overflow []string
	for _, b := range buckets {
		for i, members := range b.slices {
			if len(members) > a.maxPerSlice {
				sorted := append([]string(nil), members...)
				sort.Strings(sorted)
				keep := make(map[string]bool, a.maxPerSlice)
				for _, uid := range sorted[:a.maxPerSlice] {
					keep[uid] = true
				}
				trimmed := members[:0]
				for _, uid := range members {
					if keep[uid] {
						trimmed = append(trimmed, uid)
					} else {
						overflow = append(overflow, uid)
						delete(assigned, uid)
					}
				}
				b.slices[i] = trimmed
			}
		}
	}
	sort.Strings(overflow)

	pending := overflow
	for _, uid := range uids {
		if !assigned[uid] {
			pending = append(pending, uid)
		}
	}
	for _, uid := range pending {
		if assigned[uid] {
			continue
		}
		zone := ""
		if a.topologyMode == TopologyZone {
			zone = eligible[uid].Zone
		}
		assignToBucket(bucketFor(zone), uid, a.maxPerSlice)
		assigned[uid] = true
	}

	total := 0
	for _, b := range buckets {
		for _, members := range b.slices {
			if len(members) > 0 {
				total++
			}
		}
	}
	if total > MaxSlicesPerService {
		return nil, ErrTooManySlices
	}

	sort.Strings(zoneOrder)
	version := st.version + 1
	out := make([]Slice, 0, total)
	idx := 0
	for _, zone := range zoneOrder {
		b := buckets[zone]
		for _, members := range b.slices {
			if len(members) == 0 {
				continue
			}
			sorted := append([]string(nil), members...)
			sort.Strings(sorted)
			eps := make([]Endpoint, 0, len(sorted))
			for _, uid := range sorted {
				pod := eligible[uid]
				eps = append(eps, Endpoint{
					UID:         uid,
					Zone:        pod.Zone,
					Ready:       pod.Ready,
					Terminating: pod.Terminating,
				})
			}
			sliceZone := ""
			if a.topologyMode == TopologyZone {
				sliceZone = zone
			}
			out = append(out, Slice{
				Name:      fmt.Sprintf("%s-%d", svc, idx),
				Service:   svc,
				Zone:      sliceZone,
				Version:   version,
				Ports:     append([]Port(nil), st.decl.Ports...),
				Endpoints: eps,
			})
			idx++
		}
	}

	st.version = version
	st.topo = a.topologyMode
	st.slices = out
	return copySlices(out), nil
}

func copySlices(in []Slice) []Slice {
	out := make([]Slice, len(in))
	for i, s := range in {
		out[i] = s
		out[i].Ports = append([]Port(nil), s.Ports...)
		out[i].Endpoints = append([]Endpoint(nil), s.Endpoints...)
	}
	return out
}

func (a *EndpointSliceAllocator) Slices(svc string) []Slice {
	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.services[svc]
	if !ok {
		return nil
	}
	return copySlices(st.slices)
}

func (a *EndpointSliceAllocator) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()

	stats := Stats{Services: len(a.services)}
	for _, st := range a.services {
		stats.Slices += len(st.slices)
		for _, s := range st.slices {
			stats.Endpoints += len(s.Endpoints)
		}
	}
	return stats
}

type serviceSnapshot struct {
	Decl    Service `json:"decl"`
	Version int64   `json:"version"`
	Topo    string  `json:"topo"`
	Slices  []Slice `json:"slices"`
}

type snapshotPayload struct {
	MaxPerSlice  int                        `json:"maxPerSlice"`
	TopologyMode string                     `json:"topologyMode"`
	Services     map[string]serviceSnapshot `json:"services"`
	Pods         map[string]Pod             `json:"pods"`
	Drained      map[string]bool            `json:"drained"`
}

func (a *EndpointSliceAllocator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := snapshotPayload{
		MaxPerSlice:  a.maxPerSlice,
		TopologyMode: a.topologyMode,
		Services:     make(map[string]serviceSnapshot, len(a.services)),
		Pods:         make(map[string]Pod, len(a.pods)),
		Drained:      make(map[string]bool, len(a.drained)),
	}
	for name, st := range a.services {
		payload.Services[name] = serviceSnapshot{
			Decl:    st.decl,
			Version: st.version,
			Topo:    st.topo,
			Slices:  copySlices(st.slices),
		}
	}
	for uid, pod := range a.pods {
		payload.Pods[uid] = pod
	}
	for uid := range a.drained {
		payload.Drained[uid] = true
	}
	return json.Marshal(payload)
}

func (a *EndpointSliceAllocator) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.MaxPerSlice <= 0 ||
		(payload.TopologyMode != TopologyNone && payload.TopologyMode != TopologyZone) ||
		payload.Services == nil || payload.Pods == nil || payload.Drained == nil {
		return ErrBadSnapshot
	}
	for name, ss := range payload.Services {
		if strings.TrimSpace(name) == "" || len(ss.Decl.Selector.MatchLabels) == 0 {
			return ErrBadSnapshot
		}
	}

	services := make(map[string]*serviceState, len(payload.Services))
	for name, ss := range payload.Services {
		services[name] = &serviceState{
			decl:    ss.Decl,
			version: ss.Version,
			topo:    ss.Topo,
			slices:  copySlices(ss.Slices),
		}
	}
	pods := make(map[string]Pod, len(payload.Pods))
	for uid, pod := range payload.Pods {
		pods[uid] = pod
	}
	drained := make(map[string]bool, len(payload.Drained))
	for uid := range payload.Drained {
		drained[uid] = true
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.maxPerSlice = payload.MaxPerSlice
	a.topologyMode = payload.TopologyMode
	a.services = services
	a.pods = pods
	a.drained = drained
	return nil
}
