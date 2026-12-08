// Package predicatecatalog describes executable predicates linked by Studio hosts.
package predicatecatalog

import (
	"fmt"
	rangefilter "github.com/viant/datly/runtime/predicate"
	"github.com/viant/datly/typecatalog"
	x "github.com/viant/x"
	xpredicate "github.com/viant/xdatly/predicate"
	"github.com/viant/xunsafe"
	"reflect"
	"sort"
	"strings"
)

type Package struct {
	Alias string
	Path  string
	Types []reflect.Type
	// AuthorizationTypes limits the governed Security catalog while keeping
	// every linked Type available to compile DQL. Nil preserves legacy behavior.
	AuthorizationTypes []string
}

// Describer optionally supplies static documentation for a predicate.
// Description must be safe on a fresh zero-value receiver, without dependencies
// or side effects. Both value and pointer receivers are supported.
type Describer interface {
	Description() string
}

type Descriptor struct {
	Description string
	Alias       string
	Package     string
	TypeName    string
}

// FilterDescriptor describes a linked, ordinary Go predicate in Reader Builder.
type FilterDescriptor struct {
	Handler     string `json:"handler"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	InputType   string `json:"inputType,omitempty"`
}

type Catalog struct {
	entries     map[string]Descriptor
	filters     []FilterDescriptor
	runtimeOnly map[string]bool
	types       *typecatalog.Catalog
}

// RuntimeTypes returns detached package authority retaining executable Go types.
func (c *Catalog) RuntimeTypes() (*typecatalog.Catalog, error) {
	if c == nil {
		return typecatalog.NewCatalog(), nil
	}
	return c.types.Clone()
}

func New(packages ...Package) (*Catalog, error) {
	result := &Catalog{entries: map[string]Descriptor{}, runtimeOnly: map[string]bool{}, types: typecatalog.NewCatalog()}
	for _, pkg := range packages {
		path := strings.TrimSpace(pkg.Path)
		if path == "" {
			return nil, fmt.Errorf("predicate package path is required")
		}
		alias := strings.TrimSpace(pkg.Alias)
		var authorizationTypes map[string]bool
		if pkg.AuthorizationTypes != nil {
			authorizationTypes = map[string]bool{}
			for _, name := range pkg.AuthorizationTypes {
				name = strings.TrimSpace(name)
				if name == "" || authorizationTypes[name] {
					return nil, fmt.Errorf("invalid authorization predicate type in %s", path)
				}
				authorizationTypes[name] = true
			}
		}
		types := pkg.Types
		if types == nil {
			types = linkedPredicateTypes(path)
			if len(types) == 0 {
				return nil, fmt.Errorf("predicate package %s has no linked handler types", path)
			}
		}
		for _, typ := range types {
			for typ != nil && typ.Kind() == reflect.Pointer {
				typ = typ.Elem()
			}
			if typ == nil || typ.Name() == "" {
				return nil, fmt.Errorf("predicate package %s contains an unnamed type", path)
			}
			key := path + "#" + typ.Name()
			if _, exists := result.entries[key]; exists || result.runtimeOnly[key] {
				return nil, fmt.Errorf("duplicate predicate link %s.%s", path, typ.Name())
			}
			if authorizationTypes == nil || authorizationTypes[typ.Name()] {
				result.entries[key] = Descriptor{Alias: alias, Package: path, TypeName: typ.Name(), Description: description(typ)}
				delete(authorizationTypes, typ.Name())
			} else {
				result.runtimeOnly[key] = true
				if isHandler(typ) {
					filter := FilterDescriptor{Handler: path + "." + typ.Name(), Label: typ.Name(), Description: description(typ)}
					if typ == reflect.TypeFor[rangefilter.DateRange]() {
						filter.Label = "Date range"
						input := reflect.TypeFor[rangefilter.DateRangeInput]()
						filter.InputType = "*" + input.PkgPath() + "." + input.Name()
						filter.Description = "Use DateColumn for dates or TimeColumn for timestamps. Optional arguments are Alias, PartitionColumn, Mode, MaxDuration, and TimeZone."
					}
					result.filters = append(result.filters, filter)
				}
			}
			if err := result.types.Register(typecatalog.TypeOriginPackage, x.NewType(typ, x.WithPkgPath(path))); err != nil {
				return nil, err
			}
		}
		for name := range authorizationTypes {
			return nil, fmt.Errorf("authorization predicate %s.%s is not linked", path, name)
		}
	}
	sort.Slice(result.filters, func(i, j int) bool {
		return result.filters[i].Handler < result.filters[j].Handler
	})
	return result, nil
}

// Filters returns ordinary handler metadata prepared at startup.
func (c *Catalog) Filters() []FilterDescriptor {
	if c == nil {
		return nil
	}
	return append([]FilterDescriptor(nil), c.filters...)
}

func isHandler(typ reflect.Type) bool {
	if typ.Kind() == reflect.Interface {
		return false
	}
	pointer := reflect.PointerTo(typ)
	return pointer.Implements(reflect.TypeFor[xpredicate.Handler]()) ||
		pointer.Implements(reflect.TypeFor[xpredicate.VariadicHandler]())
}

// linkedPredicateTypes selects already-linked implementations from one trusted
// package path. Package discovery/linking remains an explicit AST/build step;
// this never registers a type or makes source-only declarations executable.
func linkedPredicateTypes(packagePath string) []reflect.Type {
	seen := map[reflect.Type]bool{}
	var result []reflect.Type
	for _, typ := range xunsafe.PackageTypes(packagePath) {
		for typ != nil && typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ == nil || typ.PkgPath() != packagePath || typ.Name() == "" || seen[typ] {
			continue
		}
		if !isHandler(typ) {
			continue
		}
		seen[typ] = true
		result = append(result, typ)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name() < result[j].Name() })
	return result
}

func (c *Catalog) Contains(packagePath, typeName string) bool {
	if c == nil {
		return false
	}
	_, ok := c.entries[strings.TrimSpace(packagePath)+"#"+strings.TrimSpace(typeName)]
	return ok
}

func (c *Catalog) Descriptors() []Descriptor {
	if c == nil {
		return nil
	}
	result := make([]Descriptor, 0, len(c.entries))
	for _, entry := range c.entries {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Package == result[j].Package {
			return result[i].TypeName < result[j].TypeName
		}
		return result[i].Package < result[j].Package
	})
	return result
}

func description(typ reflect.Type) string {
	if !reflect.PointerTo(typ).Implements(reflect.TypeFor[Describer]()) {
		return ""
	}
	return strings.TrimSpace(reflect.New(typ).Interface().(Describer).Description())
}

// RuntimeOnly identifies types explicitly retained outside the governed
// authorization catalog by the host's AuthorizationTypes declaration.
func (c *Catalog) RuntimeOnly(packagePath, typeName string) bool {
	return c != nil && c.runtimeOnly[packagePath+"#"+typeName]
}
