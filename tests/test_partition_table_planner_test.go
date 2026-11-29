package task

import (
	"errors"
	"testing"

	impl "gsb/batch52-go-sys-virt2-05"
)

const partImage = "disk-01.img"

func baseTable() impl.Table {
	return impl.Table{
		Kind:         impl.TableGPT,
		SectorSize:   512,
		Sectors:      1 << 20,
		LastUsable:   1000,
		PrimaryCRC:   0x9e3779b9,
		BackupCRC:    0x9e3779b9,
		AlignSectors: 8,
		Reserved:     []impl.Span{{Start: 0, End: 3}},
	}
}

func newPlanner() *impl.PartitionTablePlanner {
	return impl.NewPartitionTablePlanner()
}

func mustLoad(t *testing.T, p *impl.PartitionTablePlanner, image string, table impl.Table) {
	t.Helper()
	if err := p.Load(image, table); err != nil {
		t.Fatalf("Load(%q) failed: %v", image, err)
	}
}

func mustAdd(t *testing.T, p *impl.PartitionTablePlanner, part impl.Partition) {
	t.Helper()
	if err := p.AddPartition(part); err != nil {
		t.Fatalf("AddPartition(%q) failed: %v", part.ID, err)
	}
}

func TestLoadRejectsUnknownTableType(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	table.Kind = "apm"

	err := p.Load(partImage, table)
	if !errors.Is(err, impl.ErrInvalidTableType) {
		t.Fatalf("Load with apm table error = %v, want ErrInvalidTableType", err)
	}
}

func TestLoadRejectsBadSectorSize(t *testing.T) {
	p := newPlanner()

	table := baseTable()
	table.SectorSize = 1024
	if err := p.Load(partImage, table); !errors.Is(err, impl.ErrInvalidSectorSize) {
		t.Fatalf("Load with 1024 byte sectors error = %v, want ErrInvalidSectorSize", err)
	}

	table = baseTable()
	table.SectorSize = 0
	if err := p.Load(partImage, table); !errors.Is(err, impl.ErrInvalidSectorSize) {
		t.Fatalf("Load with zero sector size error = %v, want ErrInvalidSectorSize", err)
	}
}

func TestLoadRejectsDuplicatePartitionID(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	first := impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "root"}
	second := impl.Partition{ID: "p1", Type: "linux", Start: 30, End: 40, Name: "data"}
	table.Primary = []impl.Partition{first, second}
	table.Backup = []impl.Partition{first, second}

	err := p.Load(partImage, table)
	if !errors.Is(err, impl.ErrDuplicatePartition) {
		t.Fatalf("Load with duplicate ids error = %v, want ErrDuplicatePartition", err)
	}
}

func TestLoadRejectsOverlappingPartitions(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	first := impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 10, Name: "root"}
	second := impl.Partition{ID: "p2", Type: "linux", Start: 5, End: 20, Name: "data"}
	table.Primary = []impl.Partition{first, second}
	table.Backup = []impl.Partition{first, second}

	err := p.Load(partImage, table)
	if !errors.Is(err, impl.ErrOverlap) {
		t.Fatalf("Load with overlapping partitions error = %v, want ErrOverlap", err)
	}
}

func TestLoadRejectsPartitionPastLastUsable(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	part := impl.Partition{ID: "p1", Type: "linux", Start: 900, End: 1200, Name: "root"}
	table.Primary = []impl.Partition{part}
	table.Backup = []impl.Partition{part}

	err := p.Load(partImage, table)
	if !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("Load with partition past last usable sector error = %v, want ErrOutOfRange", err)
	}
}

func TestLoadRejectsOverPartitionLimit(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	table.Kind = impl.TableMBR
	parts := []impl.Partition{
		{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "one"},
		{ID: "p2", Type: "linux", Start: 30, End: 40, Name: "two"},
		{ID: "p3", Type: "linux", Start: 50, End: 60, Name: "three"},
		{ID: "p4", Type: "linux", Start: 70, End: 80, Name: "four"},
		{ID: "p5", Type: "linux", Start: 90, End: 100, Name: "five"},
	}
	table.Primary = parts
	table.Backup = parts

	err := p.Load(partImage, table)
	if !errors.Is(err, impl.ErrPartitionLimit) {
		t.Fatalf("Load with 5 mbr partitions error = %v, want ErrPartitionLimit", err)
	}
}

func TestAlignRoundsUp(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())

	cases := []struct {
		in   int64
		want int64
	}{
		{1, 8},
		{8, 8},
		{9, 16},
		{16, 16},
	}
	for _, c := range cases {
		got, err := p.Align(c.in)
		if err != nil {
			t.Fatalf("Align(%d) failed: %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("Align(%d) = %d, want %d", c.in, got, c.want)
		}
	}
	if _, err := p.Align(0); !errors.Is(err, impl.ErrInvalidAlignment) {
		t.Fatalf("Align(0) error = %v, want ErrInvalidAlignment", err)
	}
	if _, err := p.Align(-4); !errors.Is(err, impl.ErrInvalidAlignment) {
		t.Fatalf("Align(-4) error = %v, want ErrInvalidAlignment", err)
	}
}

func TestAddPartitionRejectsReservedRange(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())

	part := impl.Partition{ID: "p1", Type: "linux", Start: 1, End: 5, Name: "boot"}
	err := p.AddPartition(part)
	if !errors.Is(err, impl.ErrReservedRange) {
		t.Fatalf("AddPartition inside reserved range error = %v, want ErrReservedRange", err)
	}
	if n := len(p.Partitions()); n != 0 {
		t.Fatalf("partition count after rejected add = %d, want 0", n)
	}
}

func TestAddPartitionRejectsDuplicate(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())
	mustAdd(t, p, impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "root"})

	err := p.AddPartition(impl.Partition{ID: "p1", Type: "linux", Start: 30, End: 40, Name: "data"})
	if !errors.Is(err, impl.ErrDuplicatePartition) {
		t.Fatalf("duplicate AddPartition error = %v, want ErrDuplicatePartition", err)
	}
	if n := len(p.Partitions()); n != 1 {
		t.Fatalf("partition count after duplicate add = %d, want 1", n)
	}
}

func TestRemovePartitionRejectsUnknown(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())
	mustAdd(t, p, impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "root"})

	if err := p.RemovePartition("p1"); err != nil {
		t.Fatalf("RemovePartition(p1) failed: %v", err)
	}
	if err := p.RemovePartition("p1"); !errors.Is(err, impl.ErrPartitionNotFound) {
		t.Fatalf("second RemovePartition(p1) error = %v, want ErrPartitionNotFound", err)
	}
	if n := len(p.Partitions()); n != 0 {
		t.Fatalf("partition count after removal = %d, want 0", n)
	}
}

func TestValidateAcceptsConsistentTables(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	part := impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "root"}
	table.Primary = []impl.Partition{part}
	table.Backup = []impl.Partition{part}
	mustLoad(t, p, partImage, table)

	report, err := p.Validate()
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if report.Image != partImage {
		t.Fatalf("report image = %q, want %q", report.Image, partImage)
	}
	if report.Source != impl.SourcePrimary {
		t.Fatalf("report source = %q, want %q", report.Source, impl.SourcePrimary)
	}
	if len(report.Issues) != 0 {
		t.Fatalf("report issues = %+v, want none", report.Issues)
	}
	if !report.PrimaryOK || !report.BackupOK {
		t.Fatalf("report checksum flags = %+v, want both ok", report)
	}
}

func TestValidateRejectsWhenBothChecksumsInvalid(t *testing.T) {
	p := newPlanner()
	table := baseTable()
	table.PrimaryCRC = 0
	table.BackupCRC = 0
	part := impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "root"}
	table.Primary = []impl.Partition{part}
	table.Backup = []impl.Partition{part}
	mustLoad(t, p, partImage, table)

	_, err := p.Validate()
	if !errors.Is(err, impl.ErrTableCorrupt) {
		t.Fatalf("Validate with two invalid checksums error = %v, want ErrTableCorrupt", err)
	}
}

func TestPlanAlignsNewPartitionStart(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())

	layout, err := p.Plan(impl.Layout{
		Image:        partImage,
		AlignSectors: 8,
		Partitions: []impl.Partition{
			{ID: "p1", Type: "linux", Start: 5, End: 100, Name: "root"},
		},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if layout.PlanID == "" {
		t.Fatal("Plan returned an empty plan id")
	}
	if len(layout.Partitions) != 1 {
		t.Fatalf("planned partition count = %d, want 1", len(layout.Partitions))
	}
	if got := layout.Partitions[0].Start; got != 8 {
		t.Fatalf("planned start = %d, want 8", got)
	}
	if got := layout.Partitions[0].End; got != 100 {
		t.Fatalf("planned end = %d, want 100", got)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())
	layout, err := p.Plan(impl.Layout{
		Image:        partImage,
		AlignSectors: 8,
		Partitions: []impl.Partition{
			{ID: "p1", Type: "linux", Start: 8, End: 100, Name: "root"},
		},
	})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	first, err := p.Apply(layout.PlanID)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if first.Wrote != 1 || first.Replayed {
		t.Fatalf("first apply result = %+v, want 1 write and no replay", first)
	}
	if first.Source != impl.SourcePrimary {
		t.Fatalf("first apply source = %q, want %q", first.Source, impl.SourcePrimary)
	}

	second, err := p.Apply(layout.PlanID)
	if err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	if !second.Replayed {
		t.Fatalf("second apply result = %+v, want replayed", second)
	}
	if second.Wrote != first.Wrote {
		t.Fatalf("second apply wrote %d, want %d", second.Wrote, first.Wrote)
	}
}

func TestExportImportKeepsTable(t *testing.T) {
	p := newPlanner()
	mustLoad(t, p, partImage, baseTable())
	mustAdd(t, p, impl.Partition{ID: "p1", Type: "linux", Start: 8, End: 20, Name: "root"})

	data, err := p.ExportState()
	if err != nil {
		t.Fatalf("ExportState failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("ExportState returned an empty payload")
	}

	restored := newPlanner()
	if err := restored.ImportState(data); err != nil {
		t.Fatalf("ImportState failed: %v", err)
	}
	if n := len(restored.Partitions()); n != 1 {
		t.Fatalf("partition count after import = %d, want 1", n)
	}
	err = restored.AddPartition(impl.Partition{ID: "p1", Type: "linux", Start: 30, End: 40, Name: "data"})
	if !errors.Is(err, impl.ErrDuplicatePartition) {
		t.Fatalf("duplicate add after import error = %v, want ErrDuplicatePartition", err)
	}
	report, err := restored.Validate()
	if err != nil {
		t.Fatalf("Validate after import failed: %v", err)
	}
	if report.Source != impl.SourcePrimary {
		t.Fatalf("validate source after import = %q, want %q", report.Source, impl.SourcePrimary)
	}
	if err := restored.ImportState([]byte("truncated")); !errors.Is(err, impl.ErrBadState) {
		t.Fatalf("ImportState with garbage error = %v, want ErrBadState", err)
	}
}
