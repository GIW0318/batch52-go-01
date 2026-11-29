package task

import (
	"errors"
	"strings"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidVersion        = errors.New("invalid version")
	ErrDuplicateID           = errors.New("duplicate manifest id")
	ErrTooManyManifests      = errors.New("manifest count limit exceeded")
	ErrTooManyDeps           = errors.New("dependency count limit exceeded")
	ErrManifestNotFound      = errors.New("manifest not found")
	ErrUnsatisfiedDependency = errors.New("unsatisfied dependency")
	ErrManifestConflict      = errors.New("manifest conflict")
	ErrDependencyCycle       = errors.New("dependency cycle")
	ErrInvalidConfig         = errors.New("invalid validator config")
)

// ValidatorConfig bounds one resolver run.
type ValidatorConfig struct {
	MaxManifests  int
	MaxDepsPerMod int
}

// Dependency is one version range requirement. An empty Min or Max leaves that
// side of the range open.
type Dependency struct {
	ID       string
	Min      string
	Max      string
	Optional bool
}

// Manifest is one registered mod together with its declarations.
type Manifest struct {
	ID        string
	Version   string
	Deps      []Dependency
	Conflicts []string
	Replaces  []string
}

// Conflict is one normalised conflicting pair, always stored with A < B.
type Conflict struct {
	A string
	B string
}

// CycleError reports every member that takes part in a dependency cycle.
type CycleError struct {
	Members []string
}

func (e *CycleError) Error() string {
	return "dependency cycle: " + strings.Join(e.Members, ",")
}

// Resolution is the outcome of one successful resolve run.
type Resolution struct {
	Generation    int
	Order         []string
	Enabled       []string
	Versions      map[string]string
	UnmetOptional []string
	Suppressed    []string
}

// ModManifestValidator adjudicates one collection of mod manifests.
type ModManifestValidator struct {
	cfg ValidatorConfig
}

func NewModManifestValidator(cfg ValidatorConfig) *ModManifestValidator {
	return &ModManifestValidator{cfg: cfg}
}

func (v *ModManifestValidator) AddManifest(m Manifest) error { return errNotImplemented }

func (v *ModManifestValidator) RemoveManifest(id string) error { return errNotImplemented }

func (v *ModManifestValidator) ManifestCount() int { return 0 }

func (v *ModManifestValidator) SetEnabled(id string, enabled bool) error {
	return errNotImplemented
}

func (v *ModManifestValidator) Resolve() (*Resolution, error) { return nil, errNotImplemented }

func (v *ModManifestValidator) Order() ([]string, error) { return nil, errNotImplemented }

func (v *ModManifestValidator) Conflicts() []Conflict { return nil }

func (v *ModManifestValidator) Explain(id string) string { return "" }

func (v *ModManifestValidator) EnableSet() []string { return nil }

func (v *ModManifestValidator) Snapshot() ([]byte, error) { return nil, errNotImplemented }

func (v *ModManifestValidator) Restore(data []byte) error { return errNotImplemented }

func CompareVersions(a, b string) int { return 0 }
