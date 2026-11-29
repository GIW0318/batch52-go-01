package task

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"sort"
	"testing"

	impl "gsb/batch52-go-safety-vuln-05"
)

const relationshipNS = `xmlns="http://schemas.openxmlformats.org/package/2006/relationships"`

func buildPackage(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s failed: %v", name, err)
		}
		if _, err := w.Write(files[name]); err != nil {
			t.Fatalf("zip write %s failed: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close failed: %v", err)
	}
	return buf.Bytes()
}

func deflateBytes(t *testing.T, src []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestSpeed)
	if err != nil {
		t.Fatalf("flate writer failed: %v", err)
	}
	if _, err := w.Write(src); err != nil {
		t.Fatalf("flate write failed: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("flate close failed: %v", err)
	}
	return buf.Bytes()
}

func minimalPackage() map[string][]byte {
	return map[string][]byte{
		"[Content_Types].xml": []byte(`<?xml version="1.0"?><Types/>`),
		"_rels/.rels":         []byte(`<?xml version="1.0"?><Relationships ` + relationshipNS + `/>`),
		"word/document.xml":   []byte(`<?xml version="1.0"?><document/>`),
	}
}

func macroPackage(t *testing.T, source []byte) []byte {
	t.Helper()
	files := minimalPackage()
	files["word/_rels/document.xml.rels"] = []byte(`<?xml version="1.0"?><Relationships ` + relationshipNS + `/>`)
	files["word/vbaProject.bin"] = deflateBytes(t, source)
	return buildPackage(t, files)
}

func hasSignal(signals []impl.Signal, code string) bool {
	for _, s := range signals {
		if s.Code == code {
			return true
		}
	}
	return false
}

func countSignals(signals []impl.Signal, code string) int {
	n := 0
	for _, s := range signals {
		if s.Code == code {
			n++
		}
	}
	return n
}

func TestOpenRejectsNonPackage(t *testing.T) {
	a := impl.NewOfficeMacroAnalyzer()

	if _, err := a.Open([]byte("this is not a document package"), impl.Limits{}); !errors.Is(err, impl.ErrInvalidPackage) {
		t.Fatalf("non package error = %v, want ErrInvalidPackage", err)
	}
}

func TestOpenEnforcesPartCountLimit(t *testing.T) {
	files := minimalPackage()
	files["word/one.bin"] = []byte("one")
	files["word/two.bin"] = []byte("two")
	doc := buildPackage(t, files)
	a := impl.NewOfficeMacroAnalyzer()

	if _, err := a.Open(doc, impl.Limits{MaxParts: 3}); !errors.Is(err, impl.ErrPartLimit) {
		t.Fatalf("part count error = %v, want ErrPartLimit", err)
	}
}

func TestOpenEnforcesTotalSizeLimit(t *testing.T) {
	files := minimalPackage()
	files["word/big.bin"] = bytes.Repeat([]byte("A"), 128)
	doc := buildPackage(t, files)
	a := impl.NewOfficeMacroAnalyzer()

	if _, err := a.Open(doc, impl.Limits{MaxTotalBytes: 40}); !errors.Is(err, impl.ErrTotalBudget) {
		t.Fatalf("total size error = %v, want ErrTotalBudget", err)
	}
}

func TestPartsAreSortedByName(t *testing.T) {
	files := minimalPackage()
	files["z.xml"] = []byte("<z/>")
	files["a.xml"] = []byte("<a/>")
	files["m.xml"] = []byte("<m/>")
	doc := buildPackage(t, files)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	parts, err := a.Parts(bundle)
	if err != nil {
		t.Fatalf("Parts failed: %v", err)
	}
	if len(parts) != 6 {
		t.Fatalf("parts = %d, want 6", len(parts))
	}
	want := []string{"[Content_Types].xml", "_rels/.rels", "a.xml", "m.xml", "word/document.xml", "z.xml"}
	for i, name := range want {
		if parts[i].Name != name {
			t.Fatalf("part[%d] = %q, want %q", i, parts[i].Name, name)
		}
	}
}

func TestExtractUnknownPart(t *testing.T) {
	doc := macroPackage(t, []byte("Sub AutoOpen()\nEnd Sub\n"))
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if _, err := a.Extract(bundle, "word/missing.xml"); !errors.Is(err, impl.ErrPartNotFound) {
		t.Fatalf("missing part error = %v, want ErrPartNotFound", err)
	}
}

func TestExtractReturnsDeflateStream(t *testing.T) {
	source := []byte("Sub AutoOpen()\nEnd Sub\n")
	comp := deflateBytes(t, source)
	files := minimalPackage()
	files["word/vbaProject.bin"] = comp
	doc := buildPackage(t, files)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	stream, err := a.Extract(bundle, "word/vbaProject.bin")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if stream.Part != "word/vbaProject.bin" || stream.Encoding != impl.EncodingDeflate {
		t.Fatalf("stream = %+v, want deflate stream of word/vbaProject.bin", stream)
	}
	if stream.Size != int64(len(comp)) || !bytes.Equal(stream.Raw, comp) {
		t.Fatalf("stream payload = %d bytes, want the %d byte compressed payload", len(stream.Raw), len(comp))
	}
}

func TestDecompressInflatesPayload(t *testing.T) {
	source := []byte("Attribute VB_Name = \"Module1\"\nSub Helper()\nEnd Sub\n")
	comp := deflateBytes(t, source)
	a := impl.NewOfficeMacroAnalyzer()

	got, err := a.Decompress(impl.Stream{Name: "macro", Part: "word/vbaProject.bin", Encoding: impl.EncodingDeflate, Raw: comp})
	if err != nil {
		t.Fatalf("Decompress failed: %v", err)
	}
	if !bytes.Equal(got, source) {
		t.Fatalf("decompressed payload = %q, want %q", got, source)
	}
}

func TestRelationsReportInternalEdges(t *testing.T) {
	files := minimalPackage()
	files["word/styles.xml"] = []byte(`<?xml version="1.0"?><styles/>`)
	files["word/_rels/document.xml.rels"] = []byte(`<?xml version="1.0"?><Relationships ` + relationshipNS + `><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`)
	doc := buildPackage(t, files)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	edges, err := a.Relations(bundle)
	if err != nil {
		t.Fatalf("Relations failed: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges = %+v, want 1", edges)
	}
	e := edges[0]
	if e.From != "word/document.xml" || e.To != "word/styles.xml" || e.External {
		t.Fatalf("edge = %+v, want internal word/document.xml -> word/styles.xml", e)
	}
	if e.Kind != "styles" {
		t.Fatalf("edge kind = %q, want styles", e.Kind)
	}
}

func TestRelationsMarkExternalEdges(t *testing.T) {
	files := minimalPackage()
	files["word/_rels/document.xml.rels"] = []byte(`<?xml version="1.0"?><Relationships ` + relationshipNS + `><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate" Target="https://cdn.example/tpl.dotm" TargetMode="External"/></Relationships>`)
	doc := buildPackage(t, files)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	edges, err := a.Relations(bundle)
	if err != nil {
		t.Fatalf("Relations failed: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("edges = %+v, want 1", edges)
	}
	if !edges[0].External || edges[0].To != "https://cdn.example/tpl.dotm" {
		t.Fatalf("edge = %+v, want external target kept verbatim", edges[0])
	}
}

func TestEntryPointsFindsDocumentAutoOpen(t *testing.T) {
	module := []byte("Attribute VB_Name = \"ThisDocument\"\nSub AutoOpen()\n    Shell \"calc.exe\"\nEnd Sub\n")
	a := impl.NewOfficeMacroAnalyzer()

	entries, err := a.EntryPoints(module)
	if err != nil {
		t.Fatalf("EntryPoints failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want 1", entries)
	}
	if entries[0].Name != "AutoOpen" || entries[0].Module != "ThisDocument" || entries[0].Event != "document_open" {
		t.Fatalf("entry = %+v, want AutoOpen in ThisDocument bound to document_open", entries[0])
	}
}

func TestEntryPointsSkipsPlainHelpers(t *testing.T) {
	module := []byte("Attribute VB_Name = \"Module1\"\nSub Helper()\nEnd Sub\nSub FormatCells()\nEnd Sub\n")
	a := impl.NewOfficeMacroAnalyzer()

	entries, err := a.EntryPoints(module)
	if err != nil {
		t.Fatalf("EntryPoints failed: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("entries = %+v, want none for plain helper procedures", entries)
	}
}

func TestScanDedupesRepeatedSignals(t *testing.T) {
	source := []byte("Attribute VB_Name = \"ThisDocument\"\nSub AutoOpen()\n    Shell \"cmd.exe /c whoami\"\n    Shell \"powershell -enc AAAA\"\nEnd Sub\n")
	doc := macroPackage(t, source)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	signals, err := a.Scan(bundle)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if n := countSignals(signals, impl.SignalShellCall); n != 1 {
		t.Fatalf("shell_call signals = %d, want 1 after dedupe", n)
	}
	if n := countSignals(signals, impl.SignalMacroPresent); n != 1 {
		t.Fatalf("macro_present signals = %d, want 1", n)
	}
}

func TestScanReportsShellCall(t *testing.T) {
	source := []byte("Attribute VB_Name = \"ThisDocument\"\nSub AutoOpen()\n    Shell \"calc.exe\"\nEnd Sub\n")
	doc := macroPackage(t, source)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	signals, err := a.Scan(bundle)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	for _, code := range []string{impl.SignalMacroPresent, impl.SignalAutoExec, impl.SignalShellCall} {
		if !hasSignal(signals, code) {
			t.Fatalf("signals = %+v, want %s", signals, code)
		}
	}
	for _, s := range signals {
		if s.Code == impl.SignalShellCall && s.Part != "word/vbaProject.bin" {
			t.Fatalf("shell signal part = %q, want word/vbaProject.bin", s.Part)
		}
	}
}

func TestGradeTakesHighestSeverity(t *testing.T) {
	a := impl.NewOfficeMacroAnalyzer()

	none, err := a.Grade(nil)
	if err != nil {
		t.Fatalf("Grade(nil) failed: %v", err)
	}
	if none != impl.LevelNone {
		t.Fatalf("empty grade = %q, want %q", none, impl.LevelNone)
	}

	medium, err := a.Grade([]impl.Signal{{Code: impl.SignalExternalRef, Severity: impl.LevelLow}, {Code: impl.SignalMacroPresent, Severity: impl.LevelMedium}})
	if err != nil {
		t.Fatalf("Grade medium failed: %v", err)
	}
	if medium != impl.LevelMedium {
		t.Fatalf("grade = %q, want %q", medium, impl.LevelMedium)
	}

	high, err := a.Grade([]impl.Signal{{Code: impl.SignalMacroPresent, Severity: impl.LevelMedium}, {Code: impl.SignalShellCall, Severity: impl.LevelHigh}, {Code: impl.SignalExternalRef, Severity: impl.LevelLow}})
	if err != nil {
		t.Fatalf("Grade high failed: %v", err)
	}
	if high != impl.LevelHigh {
		t.Fatalf("grade = %q, want %q", high, impl.LevelHigh)
	}
}

func TestSnapshotRestoreKeepsBundle(t *testing.T) {
	source := []byte("Attribute VB_Name = \"ThisDocument\"\nSub AutoOpen()\n    Shell \"calc.exe\"\nEnd Sub\n")
	doc := macroPackage(t, source)
	a := impl.NewOfficeMacroAnalyzer()

	bundle, err := a.Open(doc, impl.Limits{})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	signalsBefore, err := a.Scan(bundle)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewOfficeMacroAnalyzer()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	parts, err := restored.Parts(impl.Bundle{ID: bundle.ID})
	if err != nil {
		t.Fatalf("Parts after Restore failed: %v", err)
	}
	if len(parts) != 5 {
		t.Fatalf("restored parts = %d, want 5", len(parts))
	}
	signalsAfter, err := restored.Scan(impl.Bundle{ID: bundle.ID})
	if err != nil {
		t.Fatalf("Scan after Restore failed: %v", err)
	}
	if len(signalsAfter) != len(signalsBefore) {
		t.Fatalf("restored signals = %d, want %d", len(signalsAfter), len(signalsBefore))
	}
	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed snapshot error = %v, want ErrBadSnapshot", err)
	}
}
