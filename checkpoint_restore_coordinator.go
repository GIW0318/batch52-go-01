package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrTreeNotFound      = errors.New("process tree not found")
	ErrInvalidLabel      = errors.New("invalid checkpoint label")
	ErrOrphanProcess     = errors.New("process tree contains orphan child")
	ErrInvalidPID        = errors.New("invalid process id")
	ErrTooManyOpenFiles  = errors.New("too many open files in one process")
	ErrTooManyNamespaces = errors.New("too many namespaces in tree")
	ErrImageQuota        = errors.New("checkpoint image quota exceeded")
	ErrImageNotFound     = errors.New("checkpoint image not found")
	ErrInvalidTarget     = errors.New("invalid restore target")
	ErrIncompatible      = errors.New("image incompatible with target")
	ErrSessionNotFound   = errors.New("restore session not found")
	ErrSessionCommitted  = errors.New("restore session already committed")
	ErrSessionQuota      = errors.New("restore session quota exceeded")
	ErrInvalidBind       = errors.New("invalid mount binding")
	ErrBadState          = errors.New("malformed state payload")

	errRestoreAborted = errors.New("restore aborted")
)

// Session states reported by Sessions and by Session.State.
const (
	SessionOpen       = "open"
	SessionCommitted  = "committed"
	SessionRolledBack = "rolled_back"
)

// Config carries the hard caps applied to the coordinator.
type Config struct {
	MaxImages              int
	MaxOpenFilesPerProcess int
	MaxNamespaces          int
	MaxSessions            int
}

// ProcessSpec describes one member of a frozen process tree.
type ProcessSpec struct {
	PID       int
	PPID      int
	Name      string
	OpenFiles []string
	Signals   []string
}

// MountSpec is one external mount declared by a frozen tree.
type MountSpec struct {
	GuestPath string
	HostPath  string
}

// PortSpec declares how a listening endpoint is rebuilt on the target.
type PortSpec struct {
	Port    int
	Proto   string
	Rebuild bool
}

// Tree is a registered process tree that can be checkpointed.
type Tree struct {
	Name       string
	Processes  []ProcessSpec
	Mounts     []MountSpec
	Ports      []PortSpec
	Namespaces []string
}

// Options carries the caller supplied metadata of one checkpoint.
type Options struct {
	Label  string
	Kernel string
	Arch   string
}

// Image is the catalogue record of a stored checkpoint.
type Image struct {
	ID           string
	Tree         string
	Label        string
	Kernel       string
	Arch         string
	ProcessCount int
	CreatedAt    int64
}

// Manifest is the read only view of a stored checkpoint.
type Manifest struct {
	Image      string
	Label      string
	Kernel     string
	Arch       string
	PIDs       []int
	OpenFiles  int
	Mounts     []MountSpec
	Namespaces []string
	Signals    map[string]string
}

// Target describes the environment that will host a restore.
type Target struct {
	Host       string
	Kernel     string
	Arch       string
	BusyPIDs   []int
	AbortAfter int
}

// RestoredProcess maps one source process onto a target process id.
type RestoredProcess struct {
	PID       int
	SourcePID int
	Name      string
}

// Session is one in flight or committed restore.
type Session struct {
	ID        string
	Image     string
	Host      string
	State     string
	Processes []RestoredProcess
}

// CheckpointRestoreCoordinator freezes process trees, stores checkpoint
// images and restores them on a target environment.
type CheckpointRestoreCoordinator struct {
	mu sync.Mutex

	cfg Config
	now int64

	trees map[string]Tree

	images       []Image
	manifests    map[string]Manifest
	processNames map[string][]string
	bindings     map[string]map[string]string

	nextImage   int
	nextSession int

	sessions      map[string]Session
	sessionOrder  []string
	imageSessions map[string]string
}

// NewCheckpointRestoreCoordinator builds a coordinator with the given caps.
func NewCheckpointRestoreCoordinator(cfg Config) *CheckpointRestoreCoordinator {
	return &CheckpointRestoreCoordinator{
		cfg:           cfg,
		nextImage:     1,
		nextSession:   1,
		trees:         make(map[string]Tree),
		manifests:     make(map[string]Manifest),
		processNames:  make(map[string][]string),
		bindings:      make(map[string]map[string]string),
		sessions:      make(map[string]Session),
		imageSessions: make(map[string]string),
	}
}

// SetNow overrides the logical clock used for image creation stamps.
func (c *CheckpointRestoreCoordinator) SetNow(t int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// AddTree registers a process tree under its name.
func (c *CheckpointRestoreCoordinator) AddTree(t Tree) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trees[t.Name] = cloneTree(t)
	return nil
}

// Checkpoint freezes a registered tree and stores its catalogue record.
func (c *CheckpointRestoreCoordinator) Checkpoint(tree string, opts Options) (Image, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	source, ok := c.trees[tree]
	if !ok {
		return Image{}, ErrTreeNotFound
	}
	if strings.TrimSpace(opts.Label) == "" {
		return Image{}, ErrInvalidLabel
	}

	processes, err := orderProcesses(source.Processes)
	if err != nil {
		return Image{}, err
	}
	for _, process := range processes {
		if exceedsLimit(len(process.OpenFiles), c.cfg.MaxOpenFilesPerProcess) {
			return Image{}, ErrTooManyOpenFiles
		}
	}
	if exceedsLimit(len(source.Namespaces), c.cfg.MaxNamespaces) {
		return Image{}, ErrTooManyNamespaces
	}
	for _, mount := range source.Mounts {
		if strings.TrimSpace(mount.GuestPath) == "" {
			return Image{}, ErrInvalidBind
		}
	}
	if atLimit(len(c.images), c.cfg.MaxImages) {
		return Image{}, ErrImageQuota
	}

	id := fmt.Sprintf("img-%d", c.nextImage)
	c.nextImage++

	pids := make([]int, 0, len(processes))
	names := make([]string, 0, len(processes))
	openFiles := 0
	signals := make(map[string]string, len(processes))
	for _, process := range processes {
		pids = append(pids, process.PID)
		names = append(names, process.Name)
		openFiles += len(process.OpenFiles)
		signals[process.Name] = strings.Join(process.Signals, ",")
	}

	image := Image{
		ID:           id,
		Tree:         tree,
		Label:        opts.Label,
		Kernel:       opts.Kernel,
		Arch:         opts.Arch,
		ProcessCount: len(processes),
		CreatedAt:    c.now,
	}
	manifest := Manifest{
		Image:      id,
		Label:      opts.Label,
		Kernel:     opts.Kernel,
		Arch:       opts.Arch,
		PIDs:       pids,
		OpenFiles:  openFiles,
		Mounts:     cloneMounts(source.Mounts),
		Namespaces: cloneStrings(source.Namespaces),
		Signals:    signals,
	}

	c.images = append(c.images, image)
	c.manifests[id] = manifest
	c.processNames[id] = names
	c.bindings[id] = make(map[string]string)
	return image, nil
}

// Inspect returns the stored manifest of one image.
func (c *CheckpointRestoreCoordinator) Inspect(image string) (Manifest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	manifest, ok := c.manifests[image]
	if !ok {
		return Manifest{}, ErrImageNotFound
	}
	return c.manifestViewLocked(manifest), nil
}

// BindMount overrides one guest mount with a host path on the target.
func (c *CheckpointRestoreCoordinator) BindMount(image, guestPath, hostPath string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	manifest, ok := c.manifests[image]
	if !ok {
		return ErrImageNotFound
	}
	if strings.TrimSpace(guestPath) == "" || strings.TrimSpace(hostPath) == "" {
		return ErrInvalidBind
	}

	found := false
	for _, mount := range manifest.Mounts {
		if mount.GuestPath == guestPath {
			found = true
			break
		}
	}
	if !found {
		return ErrInvalidBind
	}

	table := c.bindings[image]
	if table == nil {
		table = make(map[string]string)
		c.bindings[image] = table
	}
	table[guestPath] = hostPath
	return nil
}

// Verify checks that an image is internally consistent and fully bound.
func (c *CheckpointRestoreCoordinator) Verify(image string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	manifest, ok := c.manifests[image]
	if !ok {
		return ErrImageNotFound
	}
	stored, ok := c.imageLocked(image)
	if !ok || stored.ProcessCount != len(manifest.PIDs) || len(c.processNames[image]) != len(manifest.PIDs) {
		return ErrBadState
	}
	seenPIDs := make(map[int]struct{}, len(manifest.PIDs))
	for _, pid := range manifest.PIDs {
		if pid <= 0 {
			return ErrBadState
		}
		if _, exists := seenPIDs[pid]; exists {
			return ErrBadState
		}
		seenPIDs[pid] = struct{}{}
	}

	mounts := make(map[string]struct{}, len(manifest.Mounts))
	for _, mount := range manifest.Mounts {
		if strings.TrimSpace(mount.GuestPath) == "" {
			return ErrInvalidBind
		}
		mounts[mount.GuestPath] = struct{}{}
		if strings.TrimSpace(c.bindings[image][mount.GuestPath]) == "" {
			return ErrInvalidBind
		}
	}
	for guestPath := range c.bindings[image] {
		if _, ok := mounts[guestPath]; !ok {
			return ErrInvalidBind
		}
	}
	return nil
}

// Prune keeps the newest keep images and drops the rest.
func (c *CheckpointRestoreCoordinator) Prune(keep int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if keep < 0 {
		keep = 0
	}
	if keep >= len(c.images) {
		return nil
	}

	firstKept := len(c.images) - keep
	for _, image := range c.images[:firstKept] {
		delete(c.manifests, image.ID)
		delete(c.processNames, image.ID)
		delete(c.bindings, image.ID)
	}
	c.images = append([]Image(nil), c.images[firstKept:]...)
	return nil
}

// RestoreProcess restores an image on the target and returns its session.
func (c *CheckpointRestoreCoordinator) RestoreProcess(image string, target Target) (Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	manifest, ok := c.manifests[image]
	if !ok {
		return Session{}, ErrImageNotFound
	}
	if strings.TrimSpace(target.Host) == "" {
		return Session{}, ErrInvalidTarget
	}
	if target.Kernel != manifest.Kernel || target.Arch != manifest.Arch {
		return Session{}, ErrIncompatible
	}
	if sessionID, ok := c.imageSessions[image]; ok {
		session, found := c.sessions[sessionID]
		if found {
			return cloneSession(session), nil
		}
		delete(c.imageSessions, image)
	}
	if atLimit(len(c.sessions), c.cfg.MaxSessions) {
		return Session{}, ErrSessionQuota
	}

	used := make(map[int]struct{})
	for _, pid := range target.BusyPIDs {
		if pid > 0 {
			used[pid] = struct{}{}
		}
	}
	for _, session := range c.sessions {
		if strings.TrimSpace(session.Host) != strings.TrimSpace(target.Host) {
			continue
		}
		for _, process := range session.Processes {
			if process.PID > 0 {
				used[process.PID] = struct{}{}
			}
		}
	}

	processes := make([]RestoredProcess, 0, len(manifest.PIDs))
	for _, sourcePID := range manifest.PIDs {
		pid := sourcePID
		if pid <= 0 || pidAlreadyUsed(used, pid) {
			pid = nextFreePID(used)
		}
		used[pid] = struct{}{}
		processes = append(processes, RestoredProcess{
			PID:       pid,
			SourcePID: sourcePID,
			Name:      c.processNameLocked(image, sourcePID),
		})

		if target.AbortAfter > 0 && len(processes) >= target.AbortAfter {
			rollbackRestoredProcesses(processes)
			return Session{}, errRestoreAborted
		}
	}

	id := fmt.Sprintf("sess-%d", c.nextSession)
	c.nextSession++
	session := Session{
		ID:        id,
		Image:     image,
		Host:      target.Host,
		State:     SessionOpen,
		Processes: processes,
	}
	c.sessions[id] = session
	c.sessionOrder = append(c.sessionOrder, id)
	c.imageSessions[image] = id
	return cloneSession(session), nil
}

// Rollback undoes one open session.
func (c *CheckpointRestoreCoordinator) Rollback(session string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	current, ok := c.sessions[session]
	if !ok {
		return ErrSessionNotFound
	}
	if current.State == SessionCommitted {
		return ErrSessionCommitted
	}

	rollbackRestoredProcesses(current.Processes)
	delete(c.sessions, session)
	if c.imageSessions[current.Image] == session {
		delete(c.imageSessions, current.Image)
	}
	c.removeSessionOrderLocked(session)
	return nil
}

// Commit freezes one session so it can no longer be rolled back.
func (c *CheckpointRestoreCoordinator) Commit(session string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	current, ok := c.sessions[session]
	if !ok {
		return ErrSessionNotFound
	}
	if current.State == SessionCommitted {
		return nil
	}
	current.State = SessionCommitted
	c.sessions[session] = current
	return nil
}

// Sessions returns a copy of every session that is not rolled back.
func (c *CheckpointRestoreCoordinator) Sessions() []Session {
	c.mu.Lock()
	defer c.mu.Unlock()

	result := make([]Session, 0, len(c.sessions))
	seen := make(map[string]struct{}, len(c.sessions))
	for _, id := range c.sessionOrder {
		session, ok := c.sessions[id]
		if !ok {
			continue
		}
		result = append(result, cloneSession(session))
		seen[id] = struct{}{}
	}
	if len(seen) != len(c.sessions) {
		missing := make([]string, 0, len(c.sessions)-len(seen))
		for id := range c.sessions {
			if _, ok := seen[id]; !ok {
				missing = append(missing, id)
			}
		}
		sort.Strings(missing)
		for _, id := range missing {
			result = append(result, cloneSession(c.sessions[id]))
		}
	}
	return result
}

// Images returns the catalogue records in creation order.
func (c *CheckpointRestoreCoordinator) Images() []Image {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Image(nil), c.images...)
}

// ExportState serialises the image index, binding table and session progress.
func (c *CheckpointRestoreCoordinator) ExportState() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := persistedState{
		NextImage:   c.nextImage,
		NextSession: c.nextSession,
		Now:         c.now,
		Images:      make([]persistedImage, 0, len(c.images)),
		Bindings:    make(map[string]map[string]string, len(c.bindings)),
		Sessions:    make([]Session, 0, len(c.sessions)),
	}
	for _, image := range c.images {
		manifest, ok := c.manifests[image.ID]
		names := c.processNames[image.ID]
		if !ok || len(names) != len(manifest.PIDs) {
			return nil, ErrBadState
		}
		snapshot.Images = append(snapshot.Images, persistedImage{
			Image:        image,
			Manifest:     cloneManifest(manifest),
			ProcessNames: cloneStrings(names),
		})
	}
	for image, table := range c.bindings {
		snapshot.Bindings[image] = cloneBindings(table)
	}
	for _, id := range c.sessionOrder {
		session, ok := c.sessions[id]
		if !ok {
			continue
		}
		snapshot.Sessions = append(snapshot.Sessions, cloneSession(session))
	}
	if len(snapshot.Sessions) != len(c.sessions) {
		seen := make(map[string]struct{}, len(snapshot.Sessions))
		for _, session := range snapshot.Sessions {
			seen[session.ID] = struct{}{}
		}
		missing := make([]string, 0, len(c.sessions)-len(seen))
		for id := range c.sessions {
			if _, ok := seen[id]; !ok {
				missing = append(missing, id)
			}
		}
		sort.Strings(missing)
		for _, id := range missing {
			snapshot.Sessions = append(snapshot.Sessions, cloneSession(c.sessions[id]))
		}
	}

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := stateEnvelope{
		Version:  stateVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

// ImportState replaces the current state with the serialised snapshot.
func (c *CheckpointRestoreCoordinator) ImportState(data []byte) error {
	decoded, err := decodeState(data, c.cfg)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.images = decoded.images
	c.manifests = decoded.manifests
	c.processNames = decoded.processNames
	c.bindings = decoded.bindings
	c.sessions = decoded.sessions
	c.sessionOrder = decoded.sessionOrder
	c.imageSessions = decoded.imageSessions
	c.nextImage = decoded.nextImage
	c.nextSession = decoded.nextSession
	c.now = decoded.now
	return nil
}

const stateVersion = 1

type persistedImage struct {
	Image        Image    `json:"image"`
	Manifest     Manifest `json:"manifest"`
	ProcessNames []string `json:"process_names"`
}

type persistedState struct {
	NextImage   int                          `json:"next_image"`
	NextSession int                          `json:"next_session"`
	Now         int64                        `json:"now"`
	Images      []persistedImage             `json:"images"`
	Bindings    map[string]map[string]string `json:"bindings"`
	Sessions    []Session                    `json:"sessions"`
}

type stateEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type decodedState struct {
	images        []Image
	manifests     map[string]Manifest
	processNames  map[string][]string
	bindings      map[string]map[string]string
	sessions      map[string]Session
	sessionOrder  []string
	imageSessions map[string]string
	nextImage     int
	nextSession   int
	now           int64
}

func decodeState(data []byte, cfg Config) (decodedState, error) {
	var envelope stateEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return decodedState{}, ErrBadState
	}
	if envelope.Version != stateVersion || len(envelope.Payload) == 0 {
		return decodedState{}, ErrBadState
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return decodedState{}, ErrBadState
	}

	var snapshot persistedState
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return decodedState{}, ErrBadState
	}
	if exceedsLimit(len(snapshot.Images), cfg.MaxImages) || exceedsLimit(len(snapshot.Sessions), cfg.MaxSessions) {
		return decodedState{}, ErrBadState
	}

	decoded := decodedState{
		images:        make([]Image, 0, len(snapshot.Images)),
		manifests:     make(map[string]Manifest, len(snapshot.Images)),
		processNames:  make(map[string][]string, len(snapshot.Images)),
		bindings:      make(map[string]map[string]string, len(snapshot.Bindings)),
		sessions:      make(map[string]Session, len(snapshot.Sessions)),
		sessionOrder:  make([]string, 0, len(snapshot.Sessions)),
		imageSessions: make(map[string]string, len(snapshot.Sessions)),
		nextImage:     snapshot.NextImage,
		nextSession:   snapshot.NextSession,
		now:           snapshot.Now,
	}
	if decoded.nextImage < 1 {
		decoded.nextImage = 1
	}
	if decoded.nextSession < 1 {
		decoded.nextSession = 1
	}

	mountGuests := make(map[string]map[string]struct{}, len(snapshot.Images))
	for _, stored := range snapshot.Images {
		image := stored.Image
		manifest := cloneManifest(stored.Manifest)
		names := cloneStrings(stored.ProcessNames)
		if image.ID == "" || manifest.Image != image.ID {
			return decodedState{}, ErrBadState
		}
		if _, exists := decoded.manifests[image.ID]; exists {
			return decodedState{}, ErrBadState
		}
		if image.ProcessCount < 0 || image.ProcessCount != len(manifest.PIDs) ||
			manifest.OpenFiles < 0 || len(names) != len(manifest.PIDs) {
			return decodedState{}, ErrBadState
		}

		seenPIDs := make(map[int]struct{}, len(manifest.PIDs))
		for _, pid := range manifest.PIDs {
			if pid <= 0 {
				return decodedState{}, ErrBadState
			}
			if _, exists := seenPIDs[pid]; exists {
				return decodedState{}, ErrBadState
			}
			seenPIDs[pid] = struct{}{}
		}

		guestSet := make(map[string]struct{}, len(manifest.Mounts))
		for _, mount := range manifest.Mounts {
			if strings.TrimSpace(mount.GuestPath) == "" {
				return decodedState{}, ErrBadState
			}
			guestSet[mount.GuestPath] = struct{}{}
		}
		if manifest.Signals == nil {
			manifest.Signals = make(map[string]string)
		}

		decoded.images = append(decoded.images, image)
		decoded.manifests[image.ID] = manifest
		decoded.processNames[image.ID] = names
		mountGuests[image.ID] = guestSet
	}

	for image, table := range snapshot.Bindings {
		guests, ok := mountGuests[image]
		if !ok {
			return decodedState{}, ErrBadState
		}
		cloned := make(map[string]string, len(table))
		for guestPath, hostPath := range table {
			if _, ok := guests[guestPath]; !ok {
				return decodedState{}, ErrBadState
			}
			if strings.TrimSpace(guestPath) == "" || strings.TrimSpace(hostPath) == "" {
				return decodedState{}, ErrBadState
			}
			cloned[guestPath] = hostPath
		}
		decoded.bindings[image] = cloned
	}

	for _, stored := range snapshot.Sessions {
		session := cloneSession(stored)
		if session.ID == "" || session.Image == "" || strings.TrimSpace(session.Host) == "" {
			return decodedState{}, ErrBadState
		}
		if session.State != SessionOpen && session.State != SessionCommitted {
			return decodedState{}, ErrBadState
		}
		if _, exists := decoded.sessions[session.ID]; exists {
			return decodedState{}, ErrBadState
		}
		if _, exists := decoded.imageSessions[session.Image]; exists {
			return decodedState{}, ErrBadState
		}

		seenPIDs := make(map[int]struct{}, len(session.Processes))
		for _, process := range session.Processes {
			if process.PID <= 0 || process.SourcePID <= 0 {
				return decodedState{}, ErrBadState
			}
			if _, exists := seenPIDs[process.PID]; exists {
				return decodedState{}, ErrBadState
			}
			seenPIDs[process.PID] = struct{}{}
		}

		decoded.sessions[session.ID] = session
		decoded.sessionOrder = append(decoded.sessionOrder, session.ID)
		decoded.imageSessions[session.Image] = session.ID
	}

	for {
		if _, exists := decoded.manifests[fmt.Sprintf("img-%d", decoded.nextImage)]; !exists {
			break
		}
		decoded.nextImage++
	}
	for {
		if _, exists := decoded.sessions[fmt.Sprintf("sess-%d", decoded.nextSession)]; !exists {
			break
		}
		decoded.nextSession++
	}
	return decoded, nil
}

func (c *CheckpointRestoreCoordinator) manifestViewLocked(manifest Manifest) Manifest {
	view := cloneManifest(manifest)
	for i, mount := range view.Mounts {
		if hostPath, ok := c.bindings[manifest.Image][mount.GuestPath]; ok {
			view.Mounts[i].HostPath = hostPath
		}
	}
	return view
}

func (c *CheckpointRestoreCoordinator) imageLocked(image string) (Image, bool) {
	for _, stored := range c.images {
		if stored.ID == image {
			return stored, true
		}
	}
	return Image{}, false
}

func (c *CheckpointRestoreCoordinator) processNameLocked(image string, sourcePID int) string {
	manifest, ok := c.manifests[image]
	if !ok {
		return ""
	}
	names := c.processNames[image]
	for i, pid := range manifest.PIDs {
		if pid == sourcePID && i < len(names) {
			return names[i]
		}
	}
	return ""
}

func (c *CheckpointRestoreCoordinator) removeSessionOrderLocked(session string) {
	for i, id := range c.sessionOrder {
		if id == session {
			copy(c.sessionOrder[i:], c.sessionOrder[i+1:])
			c.sessionOrder = c.sessionOrder[:len(c.sessionOrder)-1]
			return
		}
	}
}

func orderProcesses(processes []ProcessSpec) ([]ProcessSpec, error) {
	byPID := make(map[int]ProcessSpec, len(processes))
	for _, process := range processes {
		if process.PID <= 0 || process.PPID < 0 {
			return nil, ErrInvalidPID
		}
		if _, exists := byPID[process.PID]; exists {
			return nil, ErrInvalidPID
		}
		byPID[process.PID] = cloneProcess(process)
	}

	for _, process := range byPID {
		if process.PPID == 0 {
			continue
		}
		if _, exists := byPID[process.PPID]; !exists {
			return nil, ErrOrphanProcess
		}
	}

	type orderedProcess struct {
		spec  ProcessSpec
		depth int
	}
	depths := make(map[int]int, len(byPID))
	visiting := make(map[int]bool, len(byPID))
	var depthOf func(int) (int, error)
	depthOf = func(pid int) (int, error) {
		if depth, ok := depths[pid]; ok {
			return depth, nil
		}
		if visiting[pid] {
			return 0, ErrInvalidPID
		}
		visiting[pid] = true
		process := byPID[pid]
		depth := 0
		if process.PPID != 0 {
			parentDepth, err := depthOf(process.PPID)
			if err != nil {
				return 0, err
			}
			depth = parentDepth + 1
		}
		delete(visiting, pid)
		depths[pid] = depth
		return depth, nil
	}

	ordered := make([]orderedProcess, 0, len(byPID))
	for pid, process := range byPID {
		depth, err := depthOf(pid)
		if err != nil {
			return nil, err
		}
		ordered = append(ordered, orderedProcess{spec: process, depth: depth})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].depth != ordered[j].depth {
			return ordered[i].depth < ordered[j].depth
		}
		return ordered[i].spec.PID < ordered[j].spec.PID
	})

	result := make([]ProcessSpec, 0, len(ordered))
	for _, process := range ordered {
		result = append(result, process.spec)
	}
	return result, nil
}

func exceedsLimit(value, maximum int) bool {
	return maximum >= 0 && value > maximum
}

func atLimit(value, maximum int) bool {
	return maximum >= 0 && value >= maximum
}

func pidAlreadyUsed(used map[int]struct{}, pid int) bool {
	_, exists := used[pid]
	return exists
}

func nextFreePID(used map[int]struct{}) int {
	for pid := 1; ; pid++ {
		if _, exists := used[pid]; !exists {
			return pid
		}
	}
}

func rollbackRestoredProcesses(processes []RestoredProcess) {
	for i := len(processes) - 1; i >= 0; i-- {
		_ = processes[i]
	}
}

func cloneTree(tree Tree) Tree {
	cloned := tree
	cloned.Processes = make([]ProcessSpec, len(tree.Processes))
	for i, process := range tree.Processes {
		cloned.Processes[i] = cloneProcess(process)
	}
	cloned.Mounts = cloneMounts(tree.Mounts)
	cloned.Ports = append([]PortSpec(nil), tree.Ports...)
	cloned.Namespaces = cloneStrings(tree.Namespaces)
	return cloned
}

func cloneProcess(process ProcessSpec) ProcessSpec {
	cloned := process
	cloned.OpenFiles = cloneStrings(process.OpenFiles)
	cloned.Signals = cloneStrings(process.Signals)
	return cloned
}

func cloneManifest(manifest Manifest) Manifest {
	cloned := manifest
	cloned.PIDs = append([]int(nil), manifest.PIDs...)
	cloned.Mounts = cloneMounts(manifest.Mounts)
	cloned.Namespaces = cloneStrings(manifest.Namespaces)
	if manifest.Signals != nil {
		cloned.Signals = make(map[string]string, len(manifest.Signals))
		for name, signals := range manifest.Signals {
			cloned.Signals[name] = signals
		}
	}
	return cloned
}

func cloneMounts(mounts []MountSpec) []MountSpec {
	return append([]MountSpec(nil), mounts...)
}

func cloneStrings(values []string) []string {
	return append([]string(nil), values...)
}

func cloneBindings(bindings map[string]string) map[string]string {
	if bindings == nil {
		return nil
	}
	cloned := make(map[string]string, len(bindings))
	for guestPath, hostPath := range bindings {
		cloned[guestPath] = hostPath
	}
	return cloned
}

func cloneSession(session Session) Session {
	cloned := session
	cloned.Processes = append([]RestoredProcess(nil), session.Processes...)
	return cloned
}
