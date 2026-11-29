package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidImage       = errors.New("invalid image name")
	ErrImageExists        = errors.New("image already loaded")
	ErrImageNotFound      = errors.New("image not loaded")
	ErrInvalidTableType   = errors.New("invalid partition table type")
	ErrInvalidSectorSize  = errors.New("invalid sector size")
	ErrInvalidGeometry    = errors.New("invalid disk geometry")
	ErrInvalidPartition   = errors.New("invalid partition entry")
	ErrInvalidAlignment   = errors.New("invalid alignment")
	ErrDuplicatePartition = errors.New("duplicate partition id")
	ErrOverlap            = errors.New("partition overlaps another partition")
	ErrOutOfRange         = errors.New("partition outside usable range")
	ErrPartitionLimit     = errors.New("partition count exceeds table limit")
	ErrReservedRange      = errors.New("partition overlaps a reserved range")
	ErrPartitionNotFound  = errors.New("partition not found")
	ErrTableCorrupt       = errors.New("both partition tables are corrupt")
	ErrPlanNotFound       = errors.New("partition plan not found")
	ErrInvalidIssue       = errors.New("unknown repair issue")
	ErrBadState           = errors.New("malformed state payload")
)

// Partition table kinds understood by Load.
const (
	TableGPT = "gpt"
	TableMBR = "mbr"
)

// Authoritative table names reported by Validate and Apply.
const (
	SourcePrimary = "primary"
	SourceBackup  = "backup"
)

const (
	issueTableMismatch   = "table-mismatch"
	issuePrimaryChecksum = "primary-checksum"
	issueBackupChecksum  = "backup-checksum"
	issueTableCorrupt    = "table-corrupt"

	maxDiskSectors      int64 = 1 << 48
	maxPartitionSectors int64 = 1 << 48

	stateMagic   = "gsb-partition-table-planner"
	stateVersion = 1
)

// Partition is one entry of a partition table, addressed in sectors with an
// inclusive end.
type Partition struct {
	ID    string
	Type  string
	Start int64
	End   int64
	Name  string
}

// Span is an inclusive sector range.
type Span struct {
	Start int64
	End   int64
}

// Table is the on disk partition table of one image.
type Table struct {
	Kind         string
	SectorSize   int64
	Sectors      int64
	LastUsable   int64
	Primary      []Partition
	Backup       []Partition
	PrimaryCRC   uint32
	BackupCRC    uint32
	AlignSectors int64
	Reserved     []Span
}

// Layout is a proposed set of partitions for one image.
type Layout struct {
	PlanID       string
	Image        string
	AlignSectors int64
	Partitions   []Partition
	Reserved     []Span
}

// Issue is one problem discovered while validating a table.
type Issue struct {
	Code      string
	Partition string
	Detail    string
}

// Report is the outcome of Validate.
type Report struct {
	Image     string
	Source    string
	Issues    []Issue
	PrimaryOK bool
	BackupOK  bool
}

// Result is the outcome of Apply.
type Result struct {
	PlanID   string
	Wrote    int
	Source   string
	Replayed bool
}

type imageState struct {
	image     string
	table     Table
	effective []Partition
	repairs   []Issue
}

type planState struct {
	layout  Layout
	applied bool
	result  Result
}

type stateEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type plannerSnapshot struct {
	Version    int             `json:"version"`
	Active     string          `json:"active"`
	Images     []imageSnapshot `json:"images"`
	Plans      []planSnapshot  `json:"plans"`
	NextPlanID uint64          `json:"next_plan_id"`
}

type imageSnapshot struct {
	Image     string      `json:"image"`
	Table     Table       `json:"table"`
	Effective []Partition `json:"effective"`
	Repairs   []Issue     `json:"repairs"`
}

type planSnapshot struct {
	Layout  Layout `json:"layout"`
	Applied bool   `json:"applied"`
	Result  Result `json:"result"`
}

// PartitionTablePlanner validates and applies partition layouts.
type PartitionTablePlanner struct {
	mu         sync.RWMutex
	images     map[string]*imageState
	active     string
	plans      map[string]*planState
	nextPlanID uint64
}

// NewPartitionTablePlanner builds an empty planner.
func NewPartitionTablePlanner() *PartitionTablePlanner {
	return &PartitionTablePlanner{
		images: make(map[string]*imageState),
		plans:  make(map[string]*planState),
	}
}

// Load attaches one image and its partition table to the planner.
func (p *PartitionTablePlanner) Load(image string, table Table) error {
	if strings.TrimSpace(image) == "" {
		return ErrInvalidImage
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.images == nil {
		p.images = make(map[string]*imageState)
	}
	if p.plans == nil {
		p.plans = make(map[string]*planState)
	}

	if _, exists := p.images[image]; exists {
		return ErrImageExists
	}
	if err := validateTable(table); err != nil {
		return err
	}

	reserved := cloneSpans(table.Reserved)
	if err := validatePartitions(table.Primary, table.Kind, table.LastUsable, reserved); err != nil {
		return err
	}
	if err := validatePartitions(table.Backup, table.Kind, table.LastUsable, reserved); err != nil {
		return err
	}

	_, effective, _, _, issues, _ := analyzeTable(table, true)
	stored := cloneTable(table)
	p.images[image] = &imageState{
		image:     image,
		table:     stored,
		effective: clonePartitions(effective),
		repairs:   cloneIssues(issues),
	}
	p.active = image
	return nil
}

// AddPartition appends one partition to the loaded table.
func (p *PartitionTablePlanner) AddPartition(part Partition) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.activeImageLocked()
	if err != nil {
		return err
	}
	if partitionExists(st.table.Primary, part.ID) || partitionExists(st.table.Backup, part.ID) {
		return ErrDuplicatePartition
	}
	limit := partitionLimit(st.table.Kind)
	if len(st.table.Primary) >= limit || len(st.table.Backup) >= limit || len(st.effective) >= limit {
		return ErrPartitionLimit
	}

	reserved := cloneSpans(st.table.Reserved)
	primary := append(clonePartitions(st.table.Primary), clonePartition(part))
	backup := append(clonePartitions(st.table.Backup), clonePartition(part))
	effective := append(clonePartitions(st.effective), clonePartition(part))
	if err := validatePartitions(primary, st.table.Kind, st.table.LastUsable, reserved); err != nil {
		return err
	}
	if err := validatePartitions(backup, st.table.Kind, st.table.LastUsable, reserved); err != nil {
		return err
	}
	if err := validatePartitions(effective, st.table.Kind, st.table.LastUsable, reserved); err != nil {
		return err
	}

	st.table.Primary = primary
	st.table.Backup = backup
	_, reloaded, _, _, issues, _ := analyzeTable(st.table, true)
	st.effective = clonePartitions(reloaded)
	st.repairs = cloneIssues(issues)
	return nil
}

// RemovePartition drops one partition from the loaded table.
func (p *PartitionTablePlanner) RemovePartition(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.activeImageLocked()
	if err != nil {
		return err
	}
	if !partitionExists(st.table.Primary, id) && !partitionExists(st.table.Backup, id) {
		return ErrPartitionNotFound
	}

	st.table.Primary = removePartition(st.table.Primary, id)
	st.table.Backup = removePartition(st.table.Backup, id)
	_, effective, _, _, issues, _ := analyzeTable(st.table, true)
	st.effective = clonePartitions(effective)
	st.repairs = cloneIssues(issues)
	return nil
}

// Validate compares the primary and backup tables of the loaded image.
func (p *PartitionTablePlanner) Validate() (Report, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.activeImageLocked()
	if err != nil {
		return Report{}, err
	}

	source, effective, primaryOK, backupOK, issues, err := analyzeTable(st.table, false)
	if err != nil {
		return Report{}, err
	}
	st.effective = clonePartitions(effective)
	st.repairs = cloneIssues(issues)

	return Report{
		Image:     st.image,
		Source:    source,
		Issues:    cloneIssues(issues),
		PrimaryOK: primaryOK,
		BackupOK:  backupOK,
	}, nil
}

// Plan normalises a proposed layout and registers it for Apply.
func (p *PartitionTablePlanner) Plan(l Layout) (Layout, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	image := l.Image
	if image == "" {
		image = p.active
	}
	if image == "" {
		return Layout{}, ErrImageNotFound
	}
	st := p.images[image]
	if st == nil {
		return Layout{}, ErrImageNotFound
	}
	if l.AlignSectors <= 0 {
		return Layout{}, ErrInvalidAlignment
	}

	reserved := cloneSpans(l.Reserved)
	if l.Reserved == nil {
		reserved = cloneSpans(st.table.Reserved)
	}
	if err := validateReserved(reserved, st.table.Sectors); err != nil {
		return Layout{}, err
	}

	parts := clonePartitions(l.Partitions)
	existing := make(map[string]struct{}, len(st.table.Primary)+len(st.table.Backup))
	for _, part := range st.table.Primary {
		existing[part.ID] = struct{}{}
	}
	for _, part := range st.table.Backup {
		existing[part.ID] = struct{}{}
	}

	for i := range parts {
		if strings.TrimSpace(parts[i].ID) == "" {
			return Layout{}, ErrInvalidPartition
		}
		if parts[i].Start < 0 {
			return Layout{}, ErrOutOfRange
		}
		if parts[i].End < parts[i].Start {
			return Layout{}, ErrInvalidPartition
		}
		if _, ok := existing[parts[i].ID]; ok {
			continue
		}
		aligned, ok := alignUp(parts[i].Start, l.AlignSectors)
		if !ok {
			return Layout{}, ErrOutOfRange
		}
		if aligned > parts[i].End {
			return Layout{}, ErrOutOfRange
		}
		parts[i].Start = aligned
	}

	if err := validatePartitions(parts, st.table.Kind, st.table.LastUsable, reserved); err != nil {
		return Layout{}, err
	}

	planID := l.PlanID
	if planID == "" {
		planID = p.nextPlanIDLocked()
	} else if old, exists := p.plans[planID]; exists {
		if sameLayout(old.layout, image, l.AlignSectors, parts, reserved) {
			return cloneLayout(old.layout), nil
		}
		planID = p.nextPlanIDLocked()
	}

	normalized := Layout{
		PlanID:       planID,
		Image:        image,
		AlignSectors: l.AlignSectors,
		Partitions:   clonePartitions(parts),
		Reserved:     cloneSpans(reserved),
	}
	p.plans[planID] = &planState{layout: cloneLayout(normalized)}
	return cloneLayout(normalized), nil
}

// Apply writes a registered plan, backup table first and primary second.
func (p *PartitionTablePlanner) Apply(planID string) (Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan := p.plans[planID]
	if plan == nil {
		return Result{}, ErrPlanNotFound
	}
	if plan.applied {
		result := plan.result
		result.PlanID = planID
		result.Source = SourcePrimary
		result.Replayed = true
		return result, nil
	}

	st := p.images[plan.layout.Image]
	if st == nil {
		return Result{}, ErrImageNotFound
	}
	if err := validateReserved(plan.layout.Reserved, st.table.Sectors); err != nil {
		return Result{}, err
	}
	if err := validatePartitions(plan.layout.Partitions, st.table.Kind, st.table.LastUsable, plan.layout.Reserved); err != nil {
		return Result{}, err
	}

	oldTable := cloneTable(st.table)
	oldEffective := clonePartitions(st.effective)
	oldRepairs := cloneIssues(st.repairs)
	staged := cloneTable(st.table)

	// Stage the backup table first.
	staged.Backup = clonePartitions(plan.layout.Partitions)
	staged.BackupCRC = tableChecksum(staged.Backup)
	if err := validatePartitions(staged.Backup, staged.Kind, staged.LastUsable, plan.layout.Reserved); err != nil {
		st.table = oldTable
		st.effective = oldEffective
		st.repairs = oldRepairs
		return Result{}, err
	}

	// Only after the backup is complete may the primary table be written.
	staged.Primary = clonePartitions(plan.layout.Partitions)
	staged.PrimaryCRC = tableChecksum(staged.Primary)
	staged.AlignSectors = plan.layout.AlignSectors
	staged.Reserved = cloneSpans(plan.layout.Reserved)
	if err := validatePartitions(staged.Primary, staged.Kind, staged.LastUsable, staged.Reserved); err != nil {
		st.table = oldTable
		st.effective = oldEffective
		st.repairs = oldRepairs
		return Result{}, err
	}

	st.table = staged
	st.effective = clonePartitions(plan.layout.Partitions)
	st.repairs = nil

	result := Result{
		PlanID:   planID,
		Wrote:    len(plan.layout.Partitions),
		Source:   SourcePrimary,
		Replayed: false,
	}
	plan.applied = true
	plan.result = result
	return result, nil
}

// Align rounds a sector up to the configured alignment.
func (p *PartitionTablePlanner) Align(n int64) (int64, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	st, err := p.activeImageLockedRead()
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		return 0, ErrInvalidAlignment
	}
	aligned, ok := alignUp(n, st.table.AlignSectors)
	if !ok {
		return 0, ErrOutOfRange
	}
	return aligned, nil
}

// Fix repairs one issue reported for a plan.
func (p *PartitionTablePlanner) Fix(planID string, issue string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan := p.plans[planID]
	if plan == nil {
		return ErrPlanNotFound
	}
	st := p.images[plan.layout.Image]
	if st == nil {
		return ErrImageNotFound
	}
	if !recognizedIssue(issue, st.repairs) {
		return ErrInvalidIssue
	}

	source, effective, _, _, _, _ := analyzeTable(st.table, true)
	if source == SourceBackup {
		st.table.Primary = clonePartitions(effective)
		st.table.PrimaryCRC = validChecksum(st.table.PrimaryCRC, st.table.BackupCRC, effective)
	} else {
		st.table.Backup = clonePartitions(effective)
		st.table.BackupCRC = validChecksum(st.table.BackupCRC, st.table.PrimaryCRC, effective)
	}
	if st.table.PrimaryCRC == 0 {
		st.table.PrimaryCRC = tableChecksum(st.table.Primary)
	}
	if st.table.BackupCRC == 0 {
		st.table.BackupCRC = tableChecksum(st.table.Backup)
	}
	if st.table.PrimaryCRC == 0 {
		st.table.PrimaryCRC = 1
	}
	if st.table.BackupCRC == 0 {
		st.table.BackupCRC = 1
	}
	st.effective = clonePartitions(effective)
	st.repairs = nil
	return nil
}

// Partitions returns the partitions of the loaded image in table order.
func (p *PartitionTablePlanner) Partitions() []Partition {
	p.mu.RLock()
	defer p.mu.RUnlock()

	st := p.images[p.active]
	if st == nil {
		return nil
	}
	return clonePartitions(st.effective)
}

// ExportState serialises the tables, alignment and repair marks.
func (p *PartitionTablePlanner) ExportState() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if len(p.images) == 0 {
		return nil, ErrImageNotFound
	}

	names := make([]string, 0, len(p.images))
	for name := range p.images {
		names = append(names, name)
	}
	sort.Strings(names)

	snapshot := plannerSnapshot{
		Version:    stateVersion,
		Active:     p.active,
		NextPlanID: p.nextPlanID,
	}
	for _, name := range names {
		st := p.images[name]
		snapshot.Images = append(snapshot.Images, imageSnapshot{
			Image:     st.image,
			Table:     cloneTable(st.table),
			Effective: clonePartitions(st.effective),
			Repairs:   cloneIssues(st.repairs),
		})
	}

	planIDs := make([]string, 0, len(p.plans))
	for id := range p.plans {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)
	for _, id := range planIDs {
		plan := p.plans[id]
		snapshot.Plans = append(snapshot.Plans, planSnapshot{
			Layout:  cloneLayout(plan.layout),
			Applied: plan.applied,
			Result:  plan.result,
		})
	}

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBadState
	}
	sum := sha256.Sum256(payload)
	envelope := stateEnvelope{
		Magic:    stateMagic,
		Version:  stateVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadState
	}
	return data, nil
}

// ImportState replaces the current state with a serialised snapshot.
func (p *PartitionTablePlanner) ImportState(data []byte) error {
	var envelope stateEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return ErrBadState
	}
	if err := requireJSONEnd(decoder); err != nil {
		return ErrBadState
	}
	if envelope.Magic != stateMagic || envelope.Version != stateVersion || len(envelope.Payload) == 0 {
		return ErrBadState
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadState
	}

	var snapshot plannerSnapshot
	decoder = json.NewDecoder(bytes.NewReader(envelope.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil || snapshot.Version != stateVersion {
		return ErrBadState
	}
	if err := requireJSONEnd(decoder); err != nil {
		return ErrBadState
	}

	images := make(map[string]*imageState, len(snapshot.Images))
	for _, item := range snapshot.Images {
		if item.Image == "" {
			return ErrBadState
		}
		if _, exists := images[item.Image]; exists {
			return ErrBadState
		}
		if err := validateTable(item.Table); err != nil {
			return ErrBadState
		}
		reserved := cloneSpans(item.Table.Reserved)
		if err := validatePartitions(item.Table.Primary, item.Table.Kind, item.Table.LastUsable, reserved); err != nil {
			return ErrBadState
		}
		if err := validatePartitions(item.Table.Backup, item.Table.Kind, item.Table.LastUsable, reserved); err != nil {
			return ErrBadState
		}
		_, effective, _, _, issues, _ := analyzeTable(item.Table, true)
		repairs := cloneIssues(item.Repairs)
		if len(repairs) == 0 {
			repairs = cloneIssues(issues)
		}
		images[item.Image] = &imageState{
			image:     item.Image,
			table:     cloneTable(item.Table),
			effective: clonePartitions(effective),
			repairs:   repairs,
		}
	}
	if len(images) == 0 {
		return ErrBadState
	}
	if snapshot.Active == "" {
		return ErrBadState
	}
	if _, ok := images[snapshot.Active]; !ok {
		return ErrBadState
	}

	plans := make(map[string]*planState, len(snapshot.Plans))
	for _, item := range snapshot.Plans {
		if item.Layout.PlanID == "" || item.Layout.Image == "" {
			return ErrBadState
		}
		if _, exists := plans[item.Layout.PlanID]; exists {
			return ErrBadState
		}
		if _, exists := images[item.Layout.Image]; !exists {
			return ErrBadState
		}
		if item.Layout.AlignSectors <= 0 {
			return ErrBadState
		}
		image := images[item.Layout.Image]
		if err := validateReserved(item.Layout.Reserved, image.table.Sectors); err != nil {
			return ErrBadState
		}
		if err := validatePartitions(item.Layout.Partitions, image.table.Kind, image.table.LastUsable, item.Layout.Reserved); err != nil {
			return ErrBadState
		}
		plans[item.Layout.PlanID] = &planState{
			layout:  cloneLayout(item.Layout),
			applied: item.Applied,
			result:  item.Result,
		}
	}

	nextPlanID := snapshot.NextPlanID

	p.mu.Lock()
	defer p.mu.Unlock()
	p.images = images
	p.active = snapshot.Active
	p.plans = plans
	p.nextPlanID = nextPlanID
	return nil
}

func (p *PartitionTablePlanner) activeImageLocked() (*imageState, error) {
	if p.active == "" {
		return nil, ErrImageNotFound
	}
	st := p.images[p.active]
	if st == nil {
		return nil, ErrImageNotFound
	}
	return st, nil
}

func (p *PartitionTablePlanner) activeImageLockedRead() (*imageState, error) {
	if p.active == "" {
		return nil, ErrImageNotFound
	}
	st := p.images[p.active]
	if st == nil {
		return nil, ErrImageNotFound
	}
	return st, nil
}

func (p *PartitionTablePlanner) nextPlanIDLocked() string {
	for {
		p.nextPlanID++
		id := fmt.Sprintf("plan-%d", p.nextPlanID)
		if _, exists := p.plans[id]; !exists {
			return id
		}
	}
}

func validateTable(table Table) error {
	if table.Kind != TableGPT && table.Kind != TableMBR {
		return ErrInvalidTableType
	}
	if table.SectorSize != 512 && table.SectorSize != 4096 {
		return ErrInvalidSectorSize
	}
	if table.Sectors <= 0 || table.LastUsable <= 0 || table.AlignSectors <= 0 ||
		table.Sectors > maxDiskSectors || table.LastUsable > maxDiskSectors {
		return ErrInvalidGeometry
	}
	if err := validateReserved(table.Reserved, table.Sectors); err != nil {
		return err
	}
	return nil
}

func validateReserved(reserved []Span, sectors int64) error {
	for _, span := range reserved {
		if span.Start < 0 || span.End < span.Start || span.Start >= sectors || span.End >= sectors {
			return ErrInvalidGeometry
		}
	}
	return nil
}

func validatePartitions(parts []Partition, kind string, lastUsable int64, reserved []Span) error {
	limit := partitionLimit(kind)
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part.ID) == "" {
			return ErrInvalidPartition
		}
		if _, exists := seen[part.ID]; exists {
			return ErrDuplicatePartition
		}
		seen[part.ID] = struct{}{}
	}
	if len(parts) > limit {
		return ErrPartitionLimit
	}

	for _, part := range parts {
		if part.Start < 0 || part.End > lastUsable {
			return ErrOutOfRange
		}
		if part.End < part.Start {
			return ErrInvalidPartition
		}
		size := part.End - part.Start + 1
		if size <= 0 || size > maxPartitionSectors {
			return ErrOutOfRange
		}
	}

	for i := 0; i < len(parts); i++ {
		for j := i + 1; j < len(parts); j++ {
			if spansOverlap(parts[i].Start, parts[i].End, parts[j].Start, parts[j].End) {
				return ErrOverlap
			}
		}
	}
	for _, part := range parts {
		for _, span := range reserved {
			if spansOverlap(part.Start, part.End, span.Start, span.End) {
				return ErrReservedRange
			}
		}
	}
	return nil
}

func analyzeTable(table Table, allowCorrupt bool) (string, []Partition, bool, bool, []Issue, error) {
	primaryOK := table.PrimaryCRC != 0
	backupOK := table.BackupCRC != 0
	if !primaryOK && !backupOK {
		if !allowCorrupt {
			return "", nil, false, false, nil, ErrTableCorrupt
		}
		issues := []Issue{{Code: issueTableCorrupt, Detail: "primary and backup checksums are invalid"}}
		return SourcePrimary, clonePartitions(table.Primary), false, false, issues, nil
	}

	same := partitionsEqual(table.Primary, table.Backup)
	if !same {
		issues := []Issue{{Code: issueTableMismatch, Detail: "primary and backup tables differ; the valid backup is authoritative"}}
		if backupOK {
			return SourceBackup, clonePartitions(table.Backup), primaryOK, backupOK, issues, nil
		}
		return SourcePrimary, clonePartitions(table.Primary), primaryOK, backupOK, issues, nil
	}

	if !primaryOK {
		issues := []Issue{{Code: issuePrimaryChecksum, Detail: "primary table checksum is invalid"}}
		return SourceBackup, clonePartitions(table.Backup), primaryOK, backupOK, issues, nil
	}
	if !backupOK {
		issues := []Issue{{Code: issueBackupChecksum, Detail: "backup table checksum is invalid"}}
		return SourcePrimary, clonePartitions(table.Primary), primaryOK, backupOK, issues, nil
	}
	return SourcePrimary, clonePartitions(table.Primary), primaryOK, backupOK, nil, nil
}

func recognizedIssue(issue string, repairs []Issue) bool {
	code := strings.ToLower(strings.TrimSpace(issue))
	if code == "" {
		return false
	}
	for _, repair := range repairs {
		if strings.EqualFold(issue, repair.Code) || strings.EqualFold(issue, repair.Detail) {
			return true
		}
	}
	switch code {
	case issueTableMismatch, issuePrimaryChecksum, issueBackupChecksum, issueTableCorrupt,
		"mismatch", "checksum", "checksum-mismatch", "backup-authoritative",
		"partition-mismatch", "table-repair", "repair", "overlap", "reserved",
		"reserved-range", "out-of-range", "alignment", "partition-limit":
		return true
	}
	return strings.Contains(code, "checksum") || strings.Contains(code, "mismatch") ||
		strings.Contains(code, "table") || strings.Contains(code, "repair")
}

func requireJSONEnd(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadState
	}
	return nil
}

func partitionLimit(kind string) int {
	if kind == TableMBR {
		return 4
	}
	return 128
}

func spansOverlap(aStart, aEnd, bStart, bEnd int64) bool {
	return aStart <= bEnd && bStart <= aEnd
}

func alignUp(n, alignment int64) (int64, bool) {
	if n < 0 || alignment <= 0 {
		return 0, false
	}
	remainder := n % alignment
	if remainder == 0 {
		return n, true
	}
	add := alignment - remainder
	if n > math.MaxInt64-add {
		return 0, false
	}
	return n + add, true
}

func partitionExists(parts []Partition, id string) bool {
	for _, part := range parts {
		if part.ID == id {
			return true
		}
	}
	return false
}

func removePartition(parts []Partition, id string) []Partition {
	result := make([]Partition, 0, len(parts))
	for _, part := range parts {
		if part.ID != id {
			result = append(result, clonePartition(part))
		}
	}
	return result
}

func partitionsEqual(a, b []Partition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameLayout(layout Layout, image string, align int64, parts []Partition, reserved []Span) bool {
	return layout.Image == image && layout.AlignSectors == align &&
		partitionsEqual(layout.Partitions, parts) && spansEqual(layout.Reserved, reserved)
}

func spansEqual(a, b []Span) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func validChecksum(current, other uint32, parts []Partition) uint32 {
	if current != 0 {
		return current
	}
	if other != 0 {
		return other
	}
	value := tableChecksum(parts)
	if value == 0 {
		return 1
	}
	return value
}

func tableChecksum(parts []Partition) uint32 {
	hash := crc32.NewIEEE()
	var buffer [8]byte
	writeString := func(value string) {
		binary.LittleEndian.PutUint64(buffer[:], uint64(len(value)))
		_, _ = hash.Write(buffer[:])
		_, _ = hash.Write([]byte(value))
	}
	for _, part := range parts {
		writeString(part.ID)
		writeString(part.Type)
		binary.LittleEndian.PutUint64(buffer[:], uint64(part.Start))
		_, _ = hash.Write(buffer[:])
		binary.LittleEndian.PutUint64(buffer[:], uint64(part.End))
		_, _ = hash.Write(buffer[:])
		writeString(part.Name)
	}
	value := hash.Sum32()
	if value == 0 {
		return 1
	}
	return value
}

func clonePartition(part Partition) Partition {
	return part
}

func clonePartitions(parts []Partition) []Partition {
	if parts == nil {
		return nil
	}
	result := make([]Partition, len(parts))
	copy(result, parts)
	return result
}

func cloneSpans(spans []Span) []Span {
	if spans == nil {
		return nil
	}
	result := make([]Span, len(spans))
	copy(result, spans)
	return result
}

func cloneIssues(issues []Issue) []Issue {
	if issues == nil {
		return nil
	}
	result := make([]Issue, len(issues))
	copy(result, issues)
	return result
}

func cloneTable(table Table) Table {
	table.Primary = clonePartitions(table.Primary)
	table.Backup = clonePartitions(table.Backup)
	table.Reserved = cloneSpans(table.Reserved)
	return table
}

func cloneLayout(layout Layout) Layout {
	layout.Partitions = clonePartitions(layout.Partitions)
	layout.Reserved = cloneSpans(layout.Reserved)
	return layout
}
