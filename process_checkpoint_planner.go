package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrBadPID            = errors.New("invalid process id")
	ErrProcessNotFound   = errors.New("process not registered")
	ErrDuplicateResource = errors.New("duplicate resource id")
	ErrBadResource       = errors.New("invalid resource")
	ErrResourceLimit     = errors.New("resource count limit exceeded")
	ErrImageLimit        = errors.New("image count limit exceeded")
	ErrImageNotFound     = errors.New("image not found")
	ErrMissingDependency = errors.New("resource dependency is missing")
	ErrDependencyCycle   = errors.New("resource dependency cycle")
	ErrBadTarget         = errors.New("invalid restore target")
	ErrTargetConflict    = errors.New("restore target has conflicts")
	ErrBadLimits         = errors.New("invalid planner limits")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	ResourceNamespace = "namespace"
	ResourceMount     = "mount"
	ResourceFile      = "file"
	ResourceSocket    = "socket"
	ResourceMap       = "map"

	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"

	IssueEmptyImage        = "empty-image"
	IssueMissingDependency = "missing-dependency"
	IssueDependencyCycle   = "dependency-cycle"

	snapshotVersion = 1
)

// Resource is one process-held resource recorded in a checkpoint image.
type Resource struct {
	ID        string
	Kind      string
	Path      string
	Port      int
	FD        int
	Digest    string
	DependsOn []string
}

// Limits carries the per-image resource cap and the retained image cap.
type Limits struct {
	MaxResourcesPerImage int
	MaxImages            int
}

// Image is one immutable checkpoint of a process resource list.
type Image struct {
	ID        string
	PID       string
	CreatedAt time.Time
	Pinned    bool
	Resources []Resource
}

// Target describes the environment a checkpoint is restored into.
type Target struct {
	ID            string
	OccupiedPorts []int
	OccupiedPaths []string
	ExistingIDs   []string
}

// Conflict marks one target-side collision found while planning.
type Conflict struct {
	Kind   string
	Ref    string
	Detail string
}

// RestorePlan is the ordered restore sequence together with detected conflicts.
type RestorePlan struct {
	ImageID   string
	TargetID  string
	Order     []string
	Conflicts []Conflict
}

// Session is one live restore attempt.
type Session struct {
	ID        string
	ImageID   string
	TargetID  string
	StartedAt time.Time
}

// Issue is one consistency problem reported by Verify.
type Issue struct {
	Code       string
	ResourceID string
	Detail     string
}

// Change is one resource difference reported by Diff.
type Change struct {
	Kind       string
	ResourceID string
	Detail     string
}

// Stats is a snapshot of the planner counters.
type Stats struct {
	Images        int
	Resources     int
	ConflictPlans int
	Restores      int
	Pruned        int
}

type contentBlob struct {
	data []byte
}

type restoredHandle struct {
	id         int
	resourceID string
	content    *contentBlob
	mapping    map[string]string
}

type restoreSession struct {
	Session
	handles []restoredHandle
}

type snapshotPayload struct {
	Version     int                   `json:"version"`
	Limits      Limits                `json:"limits"`
	NextImage   int                   `json:"next_image"`
	NextSession int                   `json:"next_session"`
	Processes   map[string][]Resource `json:"processes"`
	Images      []Image               `json:"images"`
	Sessions    []Session             `json:"sessions"`
	Stats       Stats                 `json:"stats"`
}

// ProcessCheckpointPlanner captures process resources and plans their restore order.
type ProcessCheckpointPlanner struct {
	mu sync.Mutex

	cfg         Limits
	processes   map[string][]Resource
	images      []Image
	nextImage   int
	sessions    []restoreSession
	nextSession int
	nextHandle  int
	contents    map[string]*contentBlob
	conflicts   int
	pruned      int
}

func NewProcessCheckpointPlanner(l Limits) *ProcessCheckpointPlanner {
	if l.MaxResourcesPerImage < 0 {
		l.MaxResourcesPerImage = 0
	}
	if l.MaxImages < 0 {
		l.MaxImages = 0
	}
	return &ProcessCheckpointPlanner{
		cfg:         l,
		processes:   make(map[string][]Resource),
		nextImage:   1,
		nextSession: 1,
		nextHandle:  1,
		contents:    make(map[string]*contentBlob),
	}
}

func (p *ProcessCheckpointPlanner) SetLimits(l Limits) error {
	if l.MaxResourcesPerImage < 0 || l.MaxImages < 0 {
		return ErrBadLimits
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = l
	return nil
}

func (p *ProcessCheckpointPlanner) RegisterProcess(pid string, resources []Resource) error {
	if strings.TrimSpace(pid) == "" {
		return ErrBadPID
	}
	if err := validateResourceList(resources); err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()
	p.processes[pid] = cloneResources(resources)
	return nil
}

func (p *ProcessCheckpointPlanner) Capture(pid string, at time.Time) (Image, error) {
	if strings.TrimSpace(pid) == "" {
		return Image{}, ErrBadPID
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	resources, ok := p.processes[pid]
	if !ok {
		return Image{}, ErrProcessNotFound
	}
	if len(resources) > p.cfg.MaxResourcesPerImage {
		return Image{}, ErrResourceLimit
	}
	if len(p.images) >= p.cfg.MaxImages {
		return Image{}, ErrImageLimit
	}
	if err := checkDependencies(resources); err != nil {
		return Image{}, err
	}

	stored := cloneResources(resources)
	sort.Slice(stored, func(i, j int) bool { return stored[i].ID < stored[j].ID })
	image := Image{
		ID:        "img-" + strconv.Itoa(p.nextImage),
		PID:       pid,
		CreatedAt: at,
		Resources: stored,
	}
	p.nextImage++
	p.images = append(p.images, image)
	return cloneImage(image), nil
}

func (p *ProcessCheckpointPlanner) Resources(imageID string) ([]Resource, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	img := p.findImageLocked(imageID)
	if img == nil {
		return nil, ErrImageNotFound
	}
	return cloneResources(img.Resources), nil
}

func (p *ProcessCheckpointPlanner) Plan(imageID string, target Target) (RestorePlan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	img := p.findImageLocked(imageID)
	if img == nil {
		return RestorePlan{}, ErrImageNotFound
	}
	if strings.TrimSpace(target.ID) == "" {
		return RestorePlan{}, ErrBadTarget
	}

	plan, err := buildPlanLocked(img, target)
	if err != nil {
		return RestorePlan{}, err
	}
	if len(plan.Conflicts) != 0 {
		p.conflicts++
	}
	return plan, nil
}

func (p *ProcessCheckpointPlanner) Restore(imageID string, target Target) (Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	img := p.findImageLocked(imageID)
	if img == nil {
		return Session{}, ErrImageNotFound
	}
	if strings.TrimSpace(target.ID) == "" {
		return Session{}, ErrBadTarget
	}

	plan, err := buildPlanLocked(img, target)
	if err != nil {
		return Session{}, err
	}
	if len(plan.Conflicts) != 0 {
		return Session{}, ErrTargetConflict
	}

	session := Session{
		ID:        "sess-" + strconv.Itoa(p.nextSession),
		ImageID:   img.ID,
		TargetID:  target.ID,
		StartedAt: time.Now(),
	}
	p.nextSession++

	record := restoreSession{Session: session}
	byID := resourcesByID(img.Resources)
	for _, resourceID := range plan.Order {
		resource := byID[resourceID]
		blob := p.contents[resource.Digest]
		if blob == nil {
			blob = &contentBlob{data: []byte(resource.Digest)}
			p.contents[resource.Digest] = blob
		}
		handle := restoredHandle{
			id:         p.nextHandle,
			resourceID: resource.ID,
			content:    blob,
			mapping:    map[string]string{resource.ID: resource.Digest},
		}
		p.nextHandle++
		record.handles = append(record.handles, handle)
	}
	p.sessions = append(p.sessions, record)
	return session, nil
}

func (p *ProcessCheckpointPlanner) Verify(imageID string) ([]Issue, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	img := p.findImageLocked(imageID)
	if img == nil {
		return nil, ErrImageNotFound
	}
	if len(img.Resources) == 0 {
		return []Issue{{Code: IssueEmptyImage, Detail: "image contains no resources"}}, nil
	}

	byID := make(map[string]Resource, len(img.Resources))
	for _, resource := range img.Resources {
		byID[resource.ID] = resource
	}

	issues := make([]Issue, 0)
	for _, resource := range img.Resources {
		for _, dependency := range resource.DependsOn {
			if _, ok := byID[dependency]; !ok {
				issues = append(issues, Issue{
					Code:       IssueMissingDependency,
					ResourceID: resource.ID,
					Detail:     fmt.Sprintf("resource %s depends on missing resource %s", resource.ID, dependency),
				})
			}
		}
	}

	cyclic := cyclicResources(img.Resources)
	for _, resource := range img.Resources {
		if cyclic[resource.ID] {
			issues = append(issues, Issue{
				Code:       IssueDependencyCycle,
				ResourceID: resource.ID,
				Detail:     fmt.Sprintf("resource %s participates in a dependency cycle", resource.ID),
			})
		}
	}
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].ResourceID != issues[j].ResourceID {
			return issues[i].ResourceID < issues[j].ResourceID
		}
		if issues[i].Code != issues[j].Code {
			return issues[i].Code < issues[j].Code
		}
		return issues[i].Detail < issues[j].Detail
	})
	return issues, nil
}

func (p *ProcessCheckpointPlanner) Diff(a, b string) ([]Change, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	left := p.findImageLocked(a)
	if left == nil {
		return nil, ErrImageNotFound
	}
	right := p.findImageLocked(b)
	if right == nil {
		return nil, ErrImageNotFound
	}

	leftByID := resourcesByID(left.Resources)
	rightByID := resourcesByID(right.Resources)
	ids := make(map[string]struct{}, len(leftByID)+len(rightByID))
	for id := range leftByID {
		ids[id] = struct{}{}
	}
	for id := range rightByID {
		ids[id] = struct{}{}
	}
	sortedIDs := make([]string, 0, len(ids))
	for id := range ids {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	changes := make([]Change, 0)
	for _, id := range sortedIDs {
		before, inBefore := leftByID[id]
		after, inAfter := rightByID[id]
		switch {
		case !inBefore:
			changes = append(changes, Change{Kind: ChangeAdded, ResourceID: id, Detail: "resource added"})
		case !inAfter:
			changes = append(changes, Change{Kind: ChangeRemoved, ResourceID: id, Detail: "resource removed"})
		case resourceContentChanged(before, after):
			changes = append(changes, Change{Kind: ChangeChanged, ResourceID: id, Detail: "resource changed"})
		}
	}
	return changes, nil
}

func (p *ProcessCheckpointPlanner) Prune(keep int) int {
	if keep < 0 {
		keep = 0
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	cutoff := len(p.images) - keep
	if cutoff <= 0 {
		return 0
	}

	referenced := make(map[string]struct{}, len(p.sessions))
	for _, session := range p.sessions {
		referenced[session.ImageID] = struct{}{}
	}

	kept := make([]Image, 0, len(p.images))
	removed := 0
	for i, image := range p.images {
		if i < cutoff {
			if _, inUse := referenced[image.ID]; !inUse && !image.Pinned {
				removed++
				continue
			}
		}
		kept = append(kept, image)
	}
	p.images = kept
	p.pruned += removed
	return removed
}

func (p *ProcessCheckpointPlanner) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statsLocked()
}

func (p *ProcessCheckpointPlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	processes := make(map[string][]Resource, len(p.processes))
	for pid, resources := range p.processes {
		processes[pid] = cloneResources(resources)
	}
	images := make([]Image, len(p.images))
	for i, image := range p.images {
		images[i] = cloneImage(image)
	}
	sessions := make([]Session, len(p.sessions))
	for i, session := range p.sessions {
		sessions[i] = session.Session
	}

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Limits:      p.cfg,
		NextImage:   p.nextImage,
		NextSession: p.nextSession,
		Processes:   processes,
		Images:      images,
		Sessions:    sessions,
		Stats:       p.statsLocked(),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (p *ProcessCheckpointPlanner) LoadSnapshot(data []byte) error {
	var payload snapshotPayload
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.Limits.MaxResourcesPerImage < 0 || payload.Limits.MaxImages < 0 {
		return ErrBadSnapshot
	}
	if payload.NextImage < 0 || payload.NextSession < 0 {
		return ErrBadSnapshot
	}
	if payload.Stats.Images < 0 || payload.Stats.Resources < 0 || payload.Stats.ConflictPlans < 0 || payload.Stats.Restores < 0 || payload.Stats.Pruned < 0 {
		return ErrBadSnapshot
	}
	if payload.Processes == nil {
		return ErrBadSnapshot
	}

	processes := make(map[string][]Resource, len(payload.Processes))
	for pid, resources := range payload.Processes {
		if strings.TrimSpace(pid) == "" || validateResourceList(resources) != nil {
			return ErrBadSnapshot
		}
		processes[pid] = cloneResources(resources)
	}

	images := make([]Image, len(payload.Images))
	imageIDs := make(map[string]struct{}, len(payload.Images))
	maxImageNumber := 0
	for i, image := range payload.Images {
		if strings.TrimSpace(image.ID) == "" || strings.TrimSpace(image.PID) == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := imageIDs[image.ID]; duplicate {
			return ErrBadSnapshot
		}
		if validateResourceList(image.Resources) != nil {
			return ErrBadSnapshot
		}
		imageIDs[image.ID] = struct{}{}
		images[i] = cloneImage(image)
		sort.Slice(images[i].Resources, func(a, b int) bool {
			return images[i].Resources[a].ID < images[i].Resources[b].ID
		})
		if n := numericSuffix(image.ID, "img-"); n > maxImageNumber {
			maxImageNumber = n
		}
	}

	sessions := make([]restoreSession, len(payload.Sessions))
	sessionIDs := make(map[string]struct{}, len(payload.Sessions))
	maxSessionNumber := 0
	for i, session := range payload.Sessions {
		if strings.TrimSpace(session.ID) == "" || strings.TrimSpace(session.TargetID) == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := sessionIDs[session.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, ok := imageIDs[session.ImageID]; !ok {
			return ErrBadSnapshot
		}
		sessionIDs[session.ID] = struct{}{}
		sessions[i] = restoreSession{Session: session}
		if n := numericSuffix(session.ID, "sess-"); n > maxSessionNumber {
			maxSessionNumber = n
		}
	}

	nextImage := payload.NextImage
	if nextImage < maxImageNumber+1 {
		nextImage = maxImageNumber + 1
	}
	if nextImage < 1 {
		nextImage = 1
	}
	nextSession := payload.NextSession
	if nextSession < maxSessionNumber+1 {
		nextSession = maxSessionNumber + 1
	}
	if nextSession < 1 {
		nextSession = 1
	}

	conflicts := payload.Stats.ConflictPlans
	pruned := payload.Stats.Pruned

	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = payload.Limits
	p.processes = processes
	p.images = images
	p.nextImage = nextImage
	p.sessions = sessions
	p.nextSession = nextSession
	p.nextHandle = 1
	p.contents = make(map[string]*contentBlob)
	p.conflicts = conflicts
	p.pruned = pruned
	return nil
}

func (p *ProcessCheckpointPlanner) findImageLocked(imageID string) *Image {
	for i := range p.images {
		if p.images[i].ID == imageID {
			return &p.images[i]
		}
	}
	return nil
}

func (p *ProcessCheckpointPlanner) initLocked() {
	if p.processes == nil {
		p.processes = make(map[string][]Resource)
	}
	if p.nextImage < 1 {
		p.nextImage = 1
	}
	if p.nextSession < 1 {
		p.nextSession = 1
	}
	if p.nextHandle < 1 {
		p.nextHandle = 1
	}
	if p.contents == nil {
		p.contents = make(map[string]*contentBlob)
	}
}

func (p *ProcessCheckpointPlanner) statsLocked() Stats {
	resourceCount := 0
	for _, image := range p.images {
		resourceCount += len(image.Resources)
	}
	return Stats{
		Images:        len(p.images),
		Resources:     resourceCount,
		ConflictPlans: p.conflicts,
		Restores:      len(p.sessions),
		Pruned:        p.pruned,
	}
}

func validateResourceList(resources []Resource) error {
	seen := make(map[string]struct{}, len(resources))
	for _, resource := range resources {
		if strings.TrimSpace(resource.ID) == "" {
			return ErrBadResource
		}
		if _, duplicate := seen[resource.ID]; duplicate {
			return ErrDuplicateResource
		}
		seen[resource.ID] = struct{}{}

		switch resource.Kind {
		case ResourceNamespace, ResourceMount, ResourceFile, ResourceMap:
			if strings.TrimSpace(resource.Path) == "" {
				return ErrBadResource
			}
		case ResourceSocket:
			if resource.Port < 1 || resource.Port > 65535 {
				return ErrBadResource
			}
		default:
			return ErrBadResource
		}
		if strings.TrimSpace(resource.Digest) == "" {
			return ErrBadResource
		}
	}
	return nil
}

func checkDependencies(resources []Resource) error {
	_, err := dependencyOrder(resources)
	return err
}

func dependencyOrder(resources []Resource) ([]string, error) {
	byID := make(map[string]Resource, len(resources))
	for _, resource := range resources {
		byID[resource.ID] = resource
	}

	indegree := make(map[string]int, len(resources))
	dependents := make(map[string][]string, len(resources))
	for _, resource := range resources {
		for _, dependency := range resource.DependsOn {
			if _, ok := byID[dependency]; !ok {
				return nil, ErrMissingDependency
			}
			indegree[resource.ID]++
			dependents[dependency] = append(dependents[dependency], resource.ID)
		}
	}

	ready := make([]string, 0, len(resources))
	for _, resource := range resources {
		if indegree[resource.ID] == 0 {
			ready = append(ready, resource.ID)
		}
	}

	order := make([]string, 0, len(resources))
	for len(ready) != 0 {
		best := 0
		for i := 1; i < len(ready); i++ {
			if readyBefore(ready[i], ready[best], byID) {
				best = i
			}
		}
		id := ready[best]
		ready = append(ready[:best], ready[best+1:]...)
		order = append(order, id)

		for _, dependent := range dependents[id] {
			indegree[dependent]--
			if indegree[dependent] == 0 {
				ready = append(ready, dependent)
			}
		}
	}
	if len(order) != len(resources) {
		return nil, ErrDependencyCycle
	}
	return order, nil
}

func readyBefore(a, b string, byID map[string]Resource) bool {
	ra, rb := byID[a], byID[b]
	ka, kb := kindRank(ra.Kind), kindRank(rb.Kind)
	if ka != kb {
		return ka < kb
	}
	return a < b
}

func kindRank(kind string) int {
	switch kind {
	case ResourceNamespace:
		return 0
	case ResourceMount:
		return 1
	case ResourceFile:
		return 2
	case ResourceMap:
		return 3
	case ResourceSocket:
		return 4
	default:
		return 5
	}
}

func buildPlanLocked(img *Image, target Target) (RestorePlan, error) {
	order, err := dependencyOrder(img.Resources)
	if err != nil {
		return RestorePlan{}, err
	}

	occupiedPorts := make(map[int]struct{}, len(target.OccupiedPorts))
	for _, port := range target.OccupiedPorts {
		occupiedPorts[port] = struct{}{}
	}
	occupiedPaths := make(map[string]struct{}, len(target.OccupiedPaths))
	for _, path := range target.OccupiedPaths {
		occupiedPaths[path] = struct{}{}
	}
	existingIDs := make(map[string]struct{}, len(target.ExistingIDs))
	for _, id := range target.ExistingIDs {
		existingIDs[id] = struct{}{}
	}
	byID := resourcesByID(img.Resources)

	conflicts := make([]Conflict, 0)
	for _, id := range order {
		resource := byID[id]
		if resource.Kind == ResourceSocket {
			if _, occupied := occupiedPorts[resource.Port]; occupied {
				conflicts = append(conflicts, Conflict{
					Kind:   "port",
					Ref:    strconv.Itoa(resource.Port),
					Detail: fmt.Sprintf("port %d required by resource %s is occupied on target %s", resource.Port, resource.ID, target.ID),
				})
			}
		}
		if resource.Path != "" {
			if _, occupied := occupiedPaths[resource.Path]; occupied {
				conflicts = append(conflicts, Conflict{
					Kind:   "path",
					Ref:    resource.Path,
					Detail: fmt.Sprintf("path %s required by resource %s is occupied on target %s", resource.Path, resource.ID, target.ID),
				})
			}
		}
		if _, occupied := existingIDs[resource.ID]; occupied {
			conflicts = append(conflicts, Conflict{
				Kind:   "id",
				Ref:    resource.ID,
				Detail: fmt.Sprintf("resource id %s already exists on target %s", resource.ID, target.ID),
			})
		}
	}

	return RestorePlan{
		ImageID:   img.ID,
		TargetID:  target.ID,
		Order:     order,
		Conflicts: conflicts,
	}, nil
}

func resourcesByID(resources []Resource) map[string]Resource {
	byID := make(map[string]Resource, len(resources))
	for _, resource := range resources {
		byID[resource.ID] = resource
	}
	return byID
}

func resourceContentChanged(a, b Resource) bool {
	return a.Digest != b.Digest || a.Kind != b.Kind || a.Path != b.Path || a.Port != b.Port
}

func cyclicResources(resources []Resource) map[string]bool {
	byID := make(map[string]Resource, len(resources))
	for _, resource := range resources {
		byID[resource.ID] = resource
	}

	index := make(map[string]int, len(resources))
	low := make(map[string]int, len(resources))
	onStack := make(map[string]bool, len(resources))
	stack := make([]string, 0, len(resources))
	cyclic := make(map[string]bool)
	nextIndex := 0

	var strongConnect func(string)
	strongConnect = func(id string) {
		index[id] = nextIndex
		low[id] = nextIndex
		nextIndex++
		stack = append(stack, id)
		onStack[id] = true

		for _, dependency := range byID[id].DependsOn {
			if _, ok := byID[dependency]; !ok {
				continue
			}
			dependencyIndex, visited := index[dependency]
			if !visited {
				strongConnect(dependency)
				if low[dependency] < low[id] {
					low[id] = low[dependency]
				}
			} else if onStack[dependency] && dependencyIndex < low[id] {
				low[id] = dependencyIndex
			}
		}

		if low[id] != index[id] {
			return
		}

		component := make([]string, 0)
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last] = false
			component = append(component, last)
			if last == id {
				break
			}
		}
		if len(component) > 1 {
			for _, member := range component {
				cyclic[member] = true
			}
			return
		}
		for _, dependency := range byID[id].DependsOn {
			if dependency == id {
				cyclic[id] = true
				break
			}
		}
	}

	for _, resource := range resources {
		if _, visited := index[resource.ID]; !visited {
			strongConnect(resource.ID)
		}
	}
	return cyclic
}

func cloneResource(resource Resource) Resource {
	cloned := resource
	if resource.DependsOn != nil {
		cloned.DependsOn = append([]string(nil), resource.DependsOn...)
	}
	return cloned
}

func cloneResources(resources []Resource) []Resource {
	if resources == nil {
		return nil
	}
	cloned := make([]Resource, len(resources))
	for i, resource := range resources {
		cloned[i] = cloneResource(resource)
	}
	return cloned
}

func cloneImage(image Image) Image {
	cloned := image
	cloned.Resources = cloneResources(image.Resources)
	return cloned
}

func numericSuffix(id, prefix string) int {
	if !strings.HasPrefix(id, prefix) {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
	if err != nil || n < 0 {
		return 0
	}
	return n
}
