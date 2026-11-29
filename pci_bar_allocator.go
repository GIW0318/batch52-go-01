package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrBadWindowKind    = errors.New("invalid window kind")
	ErrBadWindow        = errors.New("invalid window geometry")
	ErrWindowExists     = errors.New("window already exists on bus")
	ErrWindowOverlap    = errors.New("window overlaps another window")
	ErrWindowLimit      = errors.New("window count limit exceeded")
	ErrNoWindow         = errors.New("bus has no usable window")
	ErrBadDevice        = errors.New("invalid device")
	ErrDeviceExists     = errors.New("device already known")
	ErrDeviceNotFound   = errors.New("device not found")
	ErrNoBars           = errors.New("device declares no bars")
	ErrBadBar           = errors.New("invalid bar")
	ErrTooManyBars      = errors.New("bar count limit exceeded")
	ErrDeviceBusy       = errors.New("device still has an allocation")
	ErrNotAllocated     = errors.New("device has no allocation")
	ErrAlreadyAllocated = errors.New("device already allocated")
	ErrNoSpace          = errors.New("no room for device bars")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

const (
	Window32     = "mem32"
	Window64     = "mem64"
	Window32Pref = "pref32"
	Window64Pref = "pref64"
)

// Config carries the hard limits of one allocator.
type Config struct {
	MaxWindows       int
	MaxBarsPerDevice int
	MaxAddress       uint64
}

// Window is one bus address window reserved for BAR allocations.
type Window struct {
	Kind  string
	Start uint64
	Size  uint64
}

// Bar is one base address register declared by a device.
type Bar struct {
	Index    int
	Size     uint64
	Width    int
	Prefetch bool
}

// Device is a hot-pluggable endpoint with one or more base address registers.
type Device struct {
	ID     string
	Bus    string
	Bridge string
	Fixed  bool
	Bars   []Bar
}

// BarPlacement is the address assigned to one bar.
type BarPlacement struct {
	Index   int
	Address uint64
	Size    uint64
	Kind    string
}

// Assignment is the complete bar placement of one device.
type Assignment struct {
	DeviceID string
	Bus      string
	Bars     []BarPlacement
}

// Stats is a snapshot of the allocator counters.
type Stats struct {
	Buses     int
	Windows   int
	Devices   int
	Allocated int
	Failed    int
}

// PciBarAllocator assigns aligned bus addresses to device bars.
type PciBarAllocator struct {
	cfg Config
}

func NewPciBarAllocator(cfg Config) *PciBarAllocator {
	return &PciBarAllocator{cfg: cfg}
}

func (a *PciBarAllocator) AddDevice(dev Device) error {
	return errNotImplemented
}

func (a *PciBarAllocator) RemoveDevice(id string) error {
	return errNotImplemented
}

func (a *PciBarAllocator) Attach(bus string, dev Device) (Assignment, error) {
	return Assignment{}, errNotImplemented
}

func (a *PciBarAllocator) Detach(id string) (Assignment, error) {
	return Assignment{}, errNotImplemented
}

func (a *PciBarAllocator) Allocate(id string) (Assignment, error) {
	return Assignment{}, errNotImplemented
}

func (a *PciBarAllocator) Release(id string) error {
	return errNotImplemented
}

func (a *PciBarAllocator) Windows(bus string) []Window {
	return nil
}

func (a *PciBarAllocator) SetWindow(bus, kind string, start, size uint64) error {
	return errNotImplemented
}

func (a *PciBarAllocator) Rebalance(bus string) ([]Assignment, error) {
	return nil, errNotImplemented
}

func (a *PciBarAllocator) Stats() Stats {
	return Stats{}
}

func (a *PciBarAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

func (a *PciBarAllocator) Restore(data []byte) error {
	return errNotImplemented
}
