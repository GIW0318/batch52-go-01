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

const (
	MaxPartitions        = 32
	MaxFilesPerPartition = 512
	MaxPlanEntries       = 256
	MaxReaders           = 64
	MinTargetSize        = 1
	MaxTargetSize        = int64(1) << 40
	DefaultTargetSize    = int64(128) << 20
)

var (
	ErrPartitionExists   = errors.New("partition already registered")
	ErrPartitionLimit    = errors.New("partition limit exceeded")
	ErrUnknownPartition  = errors.New("unknown partition")
	ErrInvalidPartition  = errors.New("invalid partition name")
	ErrInvalidFile       = errors.New("invalid file id")
	ErrInvalidFileSize   = errors.New("invalid file size")
	ErrDuplicateFile     = errors.New("duplicate file id")
	ErrUnknownFile       = errors.New("unknown file id")
	ErrFileLimit         = errors.New("file limit exceeded")
	ErrInvalidBudget     = errors.New("invalid compaction budget")
	ErrInvalidTargetSize = errors.New("invalid target size")
	ErrPlanLimit         = errors.New("plan entry limit exceeded")
	ErrNoFiles           = errors.New("partition has no files")
	ErrPlanNotFound      = errors.New("unknown plan")
	ErrPlanStale         = errors.New("plan file set changed")
	ErrPlanCancelled     = errors.New("plan already cancelled")
	ErrPlanApplied       = errors.New("plan already applied")
	ErrReaderLimit       = errors.New("reader limit exceeded")
	ErrNoReaders         = errors.New("no readers to close")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// FileID identifies one data file.
type FileID string

// Partition is one registered table partition.
type Partition struct {
	Name string
}

// FileMeta is one file of a partition.
type FileMeta struct {
	ID         FileID
	Partition  string
	Size       int64
	Generation int
}

// Budget caps one compaction plan.
type Budget struct {
	MaxBytes int64
	MaxFiles int
}

// Group is one bin of files rewritten together.
type Group struct {
	Files []FileID
	Size  int64
	Large bool
}

// Plan is one compaction plan.
type Plan struct {
	ID         string
	Partition  string
	Groups     []Group
	Uncovered  []FileID
	Bytes      int64
	Files      int
	Generation int
	SetVersion int
}

// Result is the outcome of applying one plan.
type Result struct {
	PlanID      string
	Applied     bool
	Groups      int
	FilesBefore int
	FilesAfter  int
	Bytes       int64
	Generation  int
}

type planStatus uint8

const (
	planPending planStatus = iota
	planCancelled
	planApplied
)

type planRecord struct {
	plan   Plan
	status planStatus
	result Result
}

type partitionState struct {
	name        string
	generation  int
	files       map[FileID]FileMeta
	readers     map[int]int
	readerTotal int
	readerStack []int
	oldFiles    map[int]map[FileID]FileMeta
}

// PartitionCompactionPlanner owns partitions, files and in-flight plans.
type PartitionCompactionPlanner struct {
	mu         sync.Mutex
	target     int64
	setVersion int
	partitions map[string]*partitionState
	files      map[FileID]string
	plans      map[string]*planRecord
	planSeq    int
}

// NewPartitionCompactionPlanner creates an empty planner.
func NewPartitionCompactionPlanner() *PartitionCompactionPlanner {
	return &PartitionCompactionPlanner{
		target:     DefaultTargetSize,
		partitions: make(map[string]*partitionState),
		files:      make(map[FileID]string),
		plans:      make(map[string]*planRecord),
	}
}

// RegisterPartition registers one partition.
func (p *PartitionCompactionPlanner) RegisterPartition(part Partition) error {
	name := strings.TrimSpace(part.Name)
	if name == "" {
		return ErrInvalidPartition
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.partitions[name]; ok {
		return ErrPartitionExists
	}
	if len(p.partitions) >= MaxPartitions {
		return ErrPartitionLimit
	}
	p.partitions[name] = &partitionState{
		name:     name,
		files:    make(map[FileID]FileMeta),
		readers:  make(map[int]int),
		oldFiles: make(map[int]map[FileID]FileMeta),
	}
	return nil
}

// AddFile registers one file of a partition.
func (p *PartitionCompactionPlanner) AddFile(f FileMeta) error {
	partition := strings.TrimSpace(f.Partition)

	p.mu.Lock()
	defer p.mu.Unlock()

	part, ok := p.partitions[partition]
	if !ok {
		return ErrUnknownPartition
	}
	if strings.TrimSpace(string(f.ID)) == "" {
		return ErrInvalidFile
	}
	if f.Size <= 0 {
		return ErrInvalidFileSize
	}
	if _, ok := p.files[f.ID]; ok {
		return ErrDuplicateFile
	}
	if len(part.files) >= MaxFilesPerPartition {
		return ErrFileLimit
	}

	f.Partition = partition
	f.Generation = part.generation
	part.files[f.ID] = f
	p.files[f.ID] = partition
	p.setVersion++
	return nil
}

// RemoveFile removes one file from whichever partition owns it.
func (p *PartitionCompactionPlanner) RemoveFile(f FileID) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	partition, ok := p.files[f]
	if !ok {
		return ErrUnknownFile
	}
	part := p.partitions[partition]
	delete(part.files, f)
	delete(p.files, f)
	p.setVersion++
	return nil
}

// Plan builds one compaction plan for a partition under a budget.
func (p *PartitionCompactionPlanner) Plan(partition string, budget Budget) (Plan, error) {
	partition = strings.TrimSpace(partition)

	p.mu.Lock()
	defer p.mu.Unlock()

	part, ok := p.partitions[partition]
	if !ok {
		return Plan{}, ErrUnknownPartition
	}
	if budget.MaxBytes <= 0 || budget.MaxFiles <= 0 {
		return Plan{}, ErrInvalidBudget
	}
	if len(part.files) == 0 {
		return Plan{}, ErrNoFiles
	}

	files := make([]FileMeta, 0, len(part.files))
	for _, f := range part.files {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ID < files[j].ID })

	groups, uncovered, bytes, fileCount, err := packFiles(files, p.target, budget)
	if err != nil {
		return Plan{}, err
	}

	p.planSeq++
	plan := Plan{
		ID:         fmt.Sprintf("plan-%d", p.planSeq),
		Partition:  partition,
		Groups:     groups,
		Uncovered:  uncovered,
		Bytes:      bytes,
		Files:      fileCount,
		Generation: part.generation,
		SetVersion: p.setVersion,
	}
	p.plans[plan.ID] = &planRecord{plan: clonePlan(plan), status: planPending}
	return clonePlan(plan), nil
}

func packFiles(files []FileMeta, target int64, budget Budget) ([]Group, []FileID, int64, int, error) {
	var groups []Group
	var current []FileID
	var currentSize int64
	remainingBytes := budget.MaxBytes
	remainingFiles := budget.MaxFiles

	flush := func() error {
		if len(current) == 0 {
			return nil
		}
		if len(groups) >= MaxPlanEntries {
			return ErrPlanLimit
		}
		groups = append(groups, Group{
			Files: append([]FileID(nil), current...),
			Size:  currentSize,
		})
		current = nil
		currentSize = 0
		return nil
	}

	index := 0
	for index < len(files) {
		f := files[index]
		if f.Size > target {
			if len(current) > 0 {
				if err := flush(); err != nil {
					return nil, nil, 0, 0, err
				}
				continue
			}
			if remainingFiles < 1 || f.Size > remainingBytes {
				break
			}
			if len(groups) >= MaxPlanEntries {
				return nil, nil, 0, 0, ErrPlanLimit
			}
			groups = append(groups, Group{Files: []FileID{f.ID}, Size: f.Size, Large: true})
			remainingBytes -= f.Size
			remainingFiles--
			index++
			continue
		}

		if len(current) == 0 {
			if remainingFiles < 1 || f.Size > remainingBytes {
				break
			}
			current = append(current, f.ID)
			currentSize = f.Size
			remainingBytes -= f.Size
			remainingFiles--
			index++
			continue
		}

		if currentSize+f.Size <= target {
			if remainingFiles < 1 || f.Size > remainingBytes {
				if err := flush(); err != nil {
					return nil, nil, 0, 0, err
				}
				break
			}
			current = append(current, f.ID)
			currentSize += f.Size
			remainingBytes -= f.Size
			remainingFiles--
			index++
			continue
		}

		if err := flush(); err != nil {
			return nil, nil, 0, 0, err
		}
	}
	if err := flush(); err != nil {
		return nil, nil, 0, 0, err
	}

	uncovered := make([]FileID, 0, len(files)-index)
	for _, f := range files[index:] {
		uncovered = append(uncovered, f.ID)
	}

	var totalBytes int64
	var totalFiles int
	for _, group := range groups {
		totalBytes += group.Size
		totalFiles += len(group.Files)
	}
	return groups, uncovered, totalBytes, totalFiles, nil
}

// Apply executes one plan and switches files to a new generation.
func (p *PartitionCompactionPlanner) Apply(planID string) (Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	record, ok := p.plans[planID]
	if !ok {
		return Result{}, ErrPlanNotFound
	}
	switch record.status {
	case planApplied:
		return record.result, nil
	case planCancelled:
		return Result{}, ErrPlanCancelled
	}

	plan := record.plan
	part, ok := p.partitions[plan.Partition]
	if !ok || plan.SetVersion != p.setVersion || plan.Generation != part.generation {
		return Result{}, ErrPlanStale
	}

	seen := make(map[FileID]struct{}, plan.Files)
	for _, group := range plan.Groups {
		for _, id := range group.Files {
			if _, duplicate := seen[id]; duplicate {
				return Result{}, ErrPlanStale
			}
			if _, exists := part.files[id]; !exists {
				return Result{}, ErrPlanStale
			}
			seen[id] = struct{}{}
		}
	}

	filesBefore := len(part.files)
	oldGeneration := part.generation
	newGeneration := oldGeneration + 1

	// Keep an immutable copy of the old view before any current file is replaced.
	oldView := cloneFileMap(part.files)
	for groupIndex, group := range plan.Groups {
		var groupSize int64
		for _, id := range group.Files {
			groupSize += part.files[id].Size
			delete(part.files, id)
			delete(p.files, id)
		}

		newID := p.replacementIDLocked(plan.ID, groupIndex)
		newFile := FileMeta{
			ID:         newID,
			Partition:  plan.Partition,
			Size:       groupSize,
			Generation: newGeneration,
		}
		part.files[newID] = newFile
		p.files[newID] = plan.Partition
	}

	part.generation = newGeneration
	if part.readers[oldGeneration] > 0 {
		part.oldFiles[oldGeneration] = oldView
	} else {
		delete(part.oldFiles, oldGeneration)
	}
	p.setVersion++

	result := Result{
		PlanID:      plan.ID,
		Applied:     true,
		Groups:      len(plan.Groups),
		FilesBefore: filesBefore,
		FilesAfter:  len(part.files),
		Bytes:       plan.Bytes,
		Generation:  newGeneration,
	}
	record.status = planApplied
	record.result = result
	return result, nil
}

func (p *PartitionCompactionPlanner) replacementIDLocked(planID string, groupIndex int) FileID {
	base := fmt.Sprintf("%s-g%d", planID, groupIndex)
	id := FileID(base)
	for suffix := 1; ; suffix++ {
		if _, exists := p.files[id]; !exists {
			return id
		}
		id = FileID(fmt.Sprintf("%s-%d", base, suffix))
	}
}

// Cancel marks one pending plan as cancelled.
func (p *PartitionCompactionPlanner) Cancel(planID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	record, ok := p.plans[planID]
	if !ok {
		return ErrPlanNotFound
	}
	switch record.status {
	case planApplied:
		return ErrPlanApplied
	case planCancelled:
		return nil
	default:
		record.status = planCancelled
		return nil
	}
}

// Readers reports how many readers are pinned on a partition.
func (p *PartitionCompactionPlanner) Readers(partition string) (int, error) {
	partition = strings.TrimSpace(partition)

	p.mu.Lock()
	defer p.mu.Unlock()

	part, ok := p.partitions[partition]
	if !ok {
		return 0, ErrUnknownPartition
	}
	return part.readerTotal, nil
}

// OpenReader pins one reader on a partition.
func (p *PartitionCompactionPlanner) OpenReader(partition string) error {
	partition = strings.TrimSpace(partition)

	p.mu.Lock()
	defer p.mu.Unlock()

	part, ok := p.partitions[partition]
	if !ok {
		return ErrUnknownPartition
	}
	if part.readerTotal >= MaxReaders {
		return ErrReaderLimit
	}
	part.readers[part.generation]++
	part.readerTotal++
	part.readerStack = append(part.readerStack, part.generation)
	return nil
}

// CloseReader releases one reader of a partition.
func (p *PartitionCompactionPlanner) CloseReader(partition string) error {
	partition = strings.TrimSpace(partition)

	p.mu.Lock()
	defer p.mu.Unlock()

	part, ok := p.partitions[partition]
	if !ok {
		return ErrUnknownPartition
	}
	if part.readerTotal == 0 {
		return ErrNoReaders
	}

	generation := part.generation
	if n := len(part.readerStack); n > 0 {
		generation = part.readerStack[n-1]
		part.readerStack = part.readerStack[:n-1]
	}
	if part.readers[generation] > 0 {
		part.readers[generation]--
		if part.readers[generation] == 0 {
			delete(part.readers, generation)
			if generation != part.generation {
				delete(part.oldFiles, generation)
			}
		}
	}
	part.readerTotal--
	return nil
}

// SetTargetSize sets the target output file size.
func (p *PartitionCompactionPlanner) SetTargetSize(n int64) error {
	if n < MinTargetSize || n > MaxTargetSize {
		return ErrInvalidTargetSize
	}

	p.mu.Lock()
	p.target = n
	p.mu.Unlock()
	return nil
}

// Generation reports the current generation of a partition.
func (p *PartitionCompactionPlanner) Generation(partition string) (int, error) {
	partition = strings.TrimSpace(partition)

	p.mu.Lock()
	defer p.mu.Unlock()

	part, ok := p.partitions[partition]
	if !ok {
		return 0, ErrUnknownPartition
	}
	return part.generation, nil
}

const (
	snapshotMagic   = "partition-compaction-planner"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string `json:"magic"`
	Version  int    `json:"version"`
	Payload  []byte `json:"payload"`
	Checksum string `json:"checksum"`
}

type snapshotFile struct {
	ID         string `json:"id"`
	Size       int64  `json:"size"`
	Generation int    `json:"generation"`
}

type snapshotReader struct {
	Generation int `json:"generation"`
	Count      int `json:"count"`
}

type snapshotOldGeneration struct {
	Generation int            `json:"generation"`
	Files      []snapshotFile `json:"files"`
}

type snapshotPartition struct {
	Name           string                  `json:"name"`
	Generation     int                     `json:"generation"`
	Files          []snapshotFile          `json:"files"`
	Readers        []snapshotReader        `json:"readers"`
	ReaderStack    []int                   `json:"reader_stack"`
	OldGenerations []snapshotOldGeneration `json:"old_generations"`
}

type snapshotPlan struct {
	Plan   Plan   `json:"plan"`
	Status string `json:"status"`
	Result Result `json:"result"`
}

type snapshotPayload struct {
	Target     int64               `json:"target"`
	SetVersion int                 `json:"set_version"`
	PlanSeq    int                 `json:"plan_seq"`
	Partitions []snapshotPartition `json:"partitions"`
	Plans      []snapshotPlan      `json:"plans"`
}

// Snapshot serialises partitions, files, generations and in-flight plans.
func (p *PartitionCompactionPlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	payload := snapshotPayload{
		Target:     p.target,
		SetVersion: p.setVersion,
		PlanSeq:    p.planSeq,
	}

	partitionNames := make([]string, 0, len(p.partitions))
	for name := range p.partitions {
		partitionNames = append(partitionNames, name)
	}
	sort.Strings(partitionNames)
	for _, name := range partitionNames {
		part := p.partitions[name]
		item := snapshotPartition{
			Name:       part.name,
			Generation: part.generation,
		}

		fileIDs := make([]FileID, 0, len(part.files))
		for id := range part.files {
			fileIDs = append(fileIDs, id)
		}
		sort.Slice(fileIDs, func(i, j int) bool { return fileIDs[i] < fileIDs[j] })
		for _, id := range fileIDs {
			f := part.files[id]
			item.Files = append(item.Files, snapshotFile{ID: string(f.ID), Size: f.Size, Generation: f.Generation})
		}

		readerGenerations := make([]int, 0, len(part.readers))
		for generation := range part.readers {
			readerGenerations = append(readerGenerations, generation)
		}
		sort.Ints(readerGenerations)
		for _, generation := range readerGenerations {
			item.Readers = append(item.Readers, snapshotReader{
				Generation: generation,
				Count:      part.readers[generation],
			})
		}
		item.ReaderStack = append([]int(nil), part.readerStack...)

		oldGenerations := make([]int, 0, len(part.oldFiles))
		for generation := range part.oldFiles {
			oldGenerations = append(oldGenerations, generation)
		}
		sort.Ints(oldGenerations)
		for _, generation := range oldGenerations {
			old := snapshotOldGeneration{Generation: generation}
			oldFiles := part.oldFiles[generation]
			oldIDs := make([]FileID, 0, len(oldFiles))
			for id := range oldFiles {
				oldIDs = append(oldIDs, id)
			}
			sort.Slice(oldIDs, func(i, j int) bool { return oldIDs[i] < oldIDs[j] })
			for _, id := range oldIDs {
				f := oldFiles[id]
				old.Files = append(old.Files, snapshotFile{ID: string(f.ID), Size: f.Size, Generation: f.Generation})
			}
			item.OldGenerations = append(item.OldGenerations, old)
		}
		payload.Partitions = append(payload.Partitions, item)
	}

	planIDs := make([]string, 0, len(p.plans))
	for id := range p.plans {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)
	for _, id := range planIDs {
		record := p.plans[id]
		payload.Plans = append(payload.Plans, snapshotPlan{
			Plan:   clonePlan(record.plan),
			Status: record.status.String(),
			Result: record.result,
		})
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  raw,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces partitions, files and plans from a snapshot.
func (p *PartitionCompactionPlanner) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Target < MinTargetSize || payload.Target > MaxTargetSize || payload.SetVersion < 0 || payload.PlanSeq < 0 {
		return ErrBadSnapshot
	}
	if len(payload.Partitions) > MaxPartitions {
		return ErrBadSnapshot
	}

	partitions := make(map[string]*partitionState, len(payload.Partitions))
	globalFiles := make(map[FileID]string)
	for _, item := range payload.Partitions {
		if item.Name == "" || item.Name != strings.TrimSpace(item.Name) || item.Generation < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := partitions[item.Name]; duplicate {
			return ErrBadSnapshot
		}
		if len(item.Files) > MaxFilesPerPartition {
			return ErrBadSnapshot
		}

		part := &partitionState{
			name:       item.Name,
			generation: item.Generation,
			files:      make(map[FileID]FileMeta, len(item.Files)),
			readers:    make(map[int]int),
			oldFiles:   make(map[int]map[FileID]FileMeta),
		}
		for _, sf := range item.Files {
			id := FileID(sf.ID)
			if strings.TrimSpace(sf.ID) == "" || sf.Size <= 0 || sf.Generation < 0 || sf.Generation > item.Generation {
				return ErrBadSnapshot
			}
			if _, duplicate := part.files[id]; duplicate {
				return ErrBadSnapshot
			}
			if _, duplicate := globalFiles[id]; duplicate {
				return ErrBadSnapshot
			}
			part.files[id] = FileMeta{ID: id, Partition: item.Name, Size: sf.Size, Generation: sf.Generation}
			globalFiles[id] = item.Name
		}

		for _, reader := range item.Readers {
			if reader.Generation < 0 || reader.Generation > item.Generation || reader.Count <= 0 {
				return ErrBadSnapshot
			}
			if _, duplicate := part.readers[reader.Generation]; duplicate {
				return ErrBadSnapshot
			}
			part.readers[reader.Generation] = reader.Count
			part.readerTotal += reader.Count
		}
		if part.readerTotal > MaxReaders {
			return ErrBadSnapshot
		}
		if len(item.ReaderStack) != part.readerTotal {
			return ErrBadSnapshot
		}
		stackCounts := make(map[int]int)
		for _, generation := range item.ReaderStack {
			if generation < 0 || generation > item.Generation {
				return ErrBadSnapshot
			}
			stackCounts[generation]++
		}
		if len(stackCounts) != len(part.readers) {
			return ErrBadSnapshot
		}
		for generation, count := range part.readers {
			if stackCounts[generation] != count {
				return ErrBadSnapshot
			}
		}
		part.readerStack = append([]int(nil), item.ReaderStack...)

		for _, old := range item.OldGenerations {
			if old.Generation < 0 || old.Generation >= item.Generation {
				return ErrBadSnapshot
			}
			if _, duplicate := part.oldFiles[old.Generation]; duplicate {
				return ErrBadSnapshot
			}
			oldSet := make(map[FileID]FileMeta, len(old.Files))
			for _, sf := range old.Files {
				id := FileID(sf.ID)
				if strings.TrimSpace(sf.ID) == "" || sf.Size <= 0 || sf.Generation < 0 || sf.Generation > old.Generation {
					return ErrBadSnapshot
				}
				if _, duplicate := oldSet[id]; duplicate {
					return ErrBadSnapshot
				}
				oldSet[id] = FileMeta{ID: id, Partition: item.Name, Size: sf.Size, Generation: sf.Generation}
			}
			part.oldFiles[old.Generation] = oldSet
		}
		partitions[item.Name] = part
	}

	plans := make(map[string]*planRecord, len(payload.Plans))
	maxPlanSeq := payload.PlanSeq
	for _, item := range payload.Plans {
		plan := clonePlan(item.Plan)
		if plan.ID == "" || len(plan.Groups) > MaxPlanEntries || plan.Bytes < 0 || plan.Files < 0 || plan.Generation < 0 || plan.SetVersion < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := plans[plan.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, ok := partitions[plan.Partition]; !ok {
			return ErrBadSnapshot
		}
		status, ok := parsePlanStatus(item.Status)
		if !ok {
			return ErrBadSnapshot
		}

		seen := make(map[FileID]struct{})
		var fileCount int
		var byteCount int64
		for _, group := range plan.Groups {
			if len(group.Files) == 0 || group.Size <= 0 {
				return ErrBadSnapshot
			}
			for _, id := range group.Files {
				if strings.TrimSpace(string(id)) == "" {
					return ErrBadSnapshot
				}
				if _, duplicate := seen[id]; duplicate {
					return ErrBadSnapshot
				}
				seen[id] = struct{}{}
			}
			fileCount += len(group.Files)
			byteCount += group.Size
		}
		for _, id := range plan.Uncovered {
			if strings.TrimSpace(string(id)) == "" {
				return ErrBadSnapshot
			}
			if _, duplicate := seen[id]; duplicate {
				return ErrBadSnapshot
			}
			seen[id] = struct{}{}
		}
		if fileCount != plan.Files || byteCount != plan.Bytes {
			return ErrBadSnapshot
		}

		if number, ok := planSequenceNumber(plan.ID); ok && number > maxPlanSeq {
			maxPlanSeq = number
		}
		plans[plan.ID] = &planRecord{plan: plan, status: status, result: item.Result}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.target = payload.Target
	p.setVersion = payload.SetVersion
	p.planSeq = maxPlanSeq
	p.partitions = partitions
	p.files = globalFiles
	p.plans = plans
	return nil
}

func (s planStatus) String() string {
	switch s {
	case planPending:
		return "pending"
	case planCancelled:
		return "cancelled"
	case planApplied:
		return "applied"
	default:
		return "unknown"
	}
}

func parsePlanStatus(value string) (planStatus, bool) {
	switch value {
	case "pending":
		return planPending, true
	case "cancelled":
		return planCancelled, true
	case "applied":
		return planApplied, true
	default:
		return 0, false
	}
}

func planSequenceNumber(id string) (int, bool) {
	var number int
	if _, err := fmt.Sscanf(id, "plan-%d", &number); err != nil {
		return 0, false
	}
	if fmt.Sprintf("plan-%d", number) != id {
		return 0, false
	}
	return number, true
}

func clonePlan(plan Plan) Plan {
	clone := plan
	clone.Groups = make([]Group, len(plan.Groups))
	for i, group := range plan.Groups {
		clone.Groups[i] = group
		clone.Groups[i].Files = append([]FileID(nil), group.Files...)
	}
	clone.Uncovered = append([]FileID(nil), plan.Uncovered...)
	return clone
}

func cloneFileMap(files map[FileID]FileMeta) map[FileID]FileMeta {
	clone := make(map[FileID]FileMeta, len(files))
	for id, file := range files {
		clone[id] = file
	}
	return clone
}
