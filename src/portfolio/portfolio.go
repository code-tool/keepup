package portfolio

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	SourcePackage = "package"
	SourceHelm    = "helm"
	SourceStatic  = "static"

	EnvironmentProd    = "prod"
	EnvironmentNonProd = "non-prod"

	defaultsName       = "defaults"
	defaultHoursPerDay = 8
)

var environments = []string{EnvironmentProd, EnvironmentNonProd}

type Object struct {
	Name                string
	Environment         string
	Source              string
	Key                 string
	Count               *float64
	MaintenancesPerYear float64
	HoursPerObject      float64
	AutomationFactor    float64
}

func (o Object) AnnualHoursPerObject() float64 {
	return o.MaintenancesPerYear * o.HoursPerObject * o.AutomationFactor
}

// Key identifies a counted (package or helm) object
type Key struct {
	Source, Key, Environment string
}

type Team struct {
	Team         string
	CapacityDays float64
	HoursPerDay  float64
	Objects      []Object
	Excluded     map[Key]bool
}

func (t Team) CapacityHours() float64 {
	return t.CapacityDays * t.HoursPerDay
}

// Defaults are the shared norms, used where a team catalog says nothing
type Defaults struct {
	CapacityDays float64
	HoursPerDay  float64
	Objects      map[Key]Object
}

func (d Defaults) CapacityHours() float64 {
	return d.CapacityDays * d.HoursPerDay
}

type Portfolio struct {
	Teams    []Team
	Defaults *Defaults
}

type norm struct {
	Name                string   `yaml:"name"`
	Environment         string   `yaml:"environment"`
	Source              string   `yaml:"source"`
	Key                 string   `yaml:"key"`
	Count               *float64 `yaml:"count"`
	MaintenancesPerYear *float64 `yaml:"maintenances_per_year"`
	HoursPerObject      *float64 `yaml:"hours_per_object"`
	AutomationFactor    *float64 `yaml:"automation_factor"`
}

type exclusion struct {
	Source      string `yaml:"source"`
	Key         string `yaml:"key"`
	Environment string `yaml:"environment"`
	Reason      string `yaml:"reason"`
}

type defaultsFile struct {
	CapacityDays float64 `yaml:"capacity_days"`
	HoursPerDay  float64 `yaml:"hours_per_day"`
	Objects      []norm  `yaml:"objects"`
}

type teamFile struct {
	Team         string      `yaml:"team"`
	CapacityDays *float64    `yaml:"capacity_days"`
	HoursPerDay  float64     `yaml:"hours_per_day"`
	Objects      []norm      `yaml:"objects"`
	Exclude      []exclusion `yaml:"exclude"`
}

type problems []error

func (p *problems) add(format string, args ...any) {
	*p = append(*p, fmt.Errorf(format, args...))
}

func decode(data []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("empty catalog")
		}
		return err
	}
	return nil
}

func ParseDefaults(data []byte) (*Defaults, error) {
	var f defaultsFile
	if err := decode(data, &f); err != nil {
		return nil, err
	}

	var errs problems
	checkCapacity(&errs, f.CapacityDays, f.HoursPerDay)
	for i, n := range f.Objects {
		if n.Source == SourceStatic {
			errs.add("objects[%d] (%s): source %q is not allowed in defaults", i, n.Name, SourceStatic)
		}
	}
	d := &Defaults{CapacityDays: f.CapacityDays, HoursPerDay: f.HoursPerDay, Objects: make(map[Key]Object)}
	if d.HoursPerDay == 0 {
		d.HoursPerDay = defaultHoursPerDay
	}
	for _, o := range resolve(&errs, f.Objects, nil, nil) {
		d.Objects[Key{o.Source, o.Key, o.Environment}] = o
	}
	return d, errors.Join(errs...)
}

// Parse reads a team catalog; defaults may be nil
func Parse(data []byte, defaults *Defaults) (Team, error) {
	var f teamFile
	if err := decode(data, &f); err != nil {
		return Team{}, err
	}

	var errs problems
	if strings.TrimSpace(f.Team) == "" {
		errs.add("team is required")
	}
	if len(f.Objects) == 0 && defaults == nil {
		errs.add("objects: at least one object is required")
	}

	t := Team{Team: strings.ToLower(strings.TrimSpace(f.Team)), HoursPerDay: f.HoursPerDay}
	if f.CapacityDays != nil {
		t.CapacityDays = *f.CapacityDays
	}
	checkCapacity(&errs, t.CapacityDays, t.HoursPerDay)

	var shared map[Key]Object
	if defaults != nil {
		shared = defaults.Objects
		if f.CapacityDays == nil {
			t.CapacityDays = defaults.CapacityDays
		}
		if t.HoursPerDay == 0 {
			t.HoursPerDay = defaults.HoursPerDay
		}
	}
	if t.HoursPerDay == 0 {
		t.HoursPerDay = defaultHoursPerDay
	}

	listed := make(map[Key]bool)
	for _, n := range f.Objects {
		listed[Key{n.Source, n.Key, n.Environment}] = true
	}
	excluded := checkExclusions(&errs, f.Exclude, listed)
	t.Objects = resolve(&errs, f.Objects, excluded, shared)
	t.Excluded = expandExclusions(excluded, listed)
	return t, errors.Join(errs...)
}

func checkCapacity(errs *problems, days, hours float64) {
	if days < 0 {
		errs.add("capacity_days must be >= 0")
	}
	if hours < 0 {
		errs.add("hours_per_day must be > 0")
	}
}

func checkExclusions(errs *problems, exclude []exclusion, listed map[Key]bool) map[Key]bool {
	excluded := make(map[Key]bool)
	for i, e := range exclude {
		where := fmt.Sprintf("exclude[%d] (%s)", i, e.Key)
		if e.Source != SourcePackage && e.Source != SourceHelm {
			errs.add("%s: source %q must be %q or %q", where, e.Source, SourcePackage, SourceHelm)
		}
		if strings.TrimSpace(e.Key) == "" {
			errs.add("%s: key is required", where)
		}
		if e.Environment != "" && !validEnvironment(e.Environment) {
			errs.add("%s: environment %q must be %q or %q", where, e.Environment, EnvironmentProd, EnvironmentNonProd)
		}
		k := Key{e.Source, e.Key, e.Environment}
		if excluded[k] {
			errs.add("%s: duplicate", where)
		}
		if listed[k] {
			errs.add("%s: also listed in objects", where)
		}
		excluded[k] = true
	}
	return excluded
}

// expandExclusions applies an exclusion without environment to every environment that has no own entry
func expandExclusions(excluded, listed map[Key]bool) map[Key]bool {
	res := make(map[Key]bool)
	for k := range excluded {
		if k.Environment != "" {
			res[k] = true
			continue
		}
		for _, env := range environments {
			envKey := Key{k.Source, k.Key, env}
			if !listed[envKey] {
				res[envKey] = true
			}
		}
	}
	return res
}

// resolve validates entries, expands the ones without environment and fills missing fields:
// entry -> same key without environment -> shared norm
func resolve(errs *problems, entries []norm, excluded map[Key]bool, shared map[Key]Object) []Object {
	index := make(map[Key]int)
	for i, n := range entries {
		id := Key{n.Source, n.Key, n.Environment}
		if n.Source == SourceStatic {
			id.Key = n.Name
		}
		if prev, ok := index[id]; ok {
			errs.add("objects[%d] (%s): duplicates objects[%d]", i, n.Name, prev)
		} else {
			index[id] = i
		}
	}

	var res []Object
	for i, n := range entries {
		label := n.Name
		if label == "" {
			label = n.Key
		}
		where := fmt.Sprintf("objects[%d] (%s)", i, label)
		if !checkEntry(errs, where, n) {
			continue
		}

		if n.Source == SourceStatic {
			o := n.object(n.Environment)
			checkNorm(errs, where, o)
			res = append(res, o)
			continue
		}

		envs := []string{n.Environment}
		if n.Environment == "" {
			envs = environments
		}
		for _, env := range envs {
			k := Key{n.Source, n.Key, env}
			merged := n
			if n.Environment == "" {
				if _, ok := index[k]; ok || excluded[k] {
					continue
				}
			} else if base, ok := index[Key{n.Source, n.Key, ""}]; ok {
				merged = merged.inherit(entries[base])
			}
			if def, ok := shared[k]; ok {
				merged = merged.inherit(normOf(def))
			}
			o := merged.object(env)
			checkNorm(errs, where+" "+env, o)
			res = append(res, o)
		}
	}
	return res
}

func checkEntry(errs *problems, where string, n norm) bool {
	before := len(*errs)
	if (n.Environment != "" || n.Source == SourceStatic) && !validEnvironment(n.Environment) {
		errs.add("%s: environment %q must be %q or %q", where, n.Environment, EnvironmentProd, EnvironmentNonProd)
	}
	switch n.Source {
	case SourcePackage, SourceHelm:
		if strings.TrimSpace(n.Key) == "" {
			errs.add("%s: key is required for source %q", where, n.Source)
		}
		if n.Count != nil {
			errs.add("%s: count is only allowed for source %q", where, SourceStatic)
		}
	case SourceStatic:
		if n.Count == nil {
			errs.add("%s: count is required for source %q", where, SourceStatic)
		} else if *n.Count < 0 {
			errs.add("%s: count must be >= 0", where)
		}
	default:
		errs.add("%s: source %q must be %q, %q or %q", where, n.Source, SourcePackage, SourceHelm, SourceStatic)
	}
	return len(*errs) == before
}

func checkNorm(errs *problems, where string, o Object) {
	if strings.TrimSpace(o.Name) == "" {
		errs.add("%s: name is required", where)
	}
	if o.MaintenancesPerYear <= 0 {
		errs.add("%s: maintenances_per_year must be > 0", where)
	}
	if o.HoursPerObject <= 0 {
		errs.add("%s: hours_per_object must be > 0", where)
	}
	if o.AutomationFactor <= 0 {
		errs.add("%s: automation_factor must be > 0", where)
	}
}

func validEnvironment(env string) bool {
	return env == EnvironmentProd || env == EnvironmentNonProd
}

func (n norm) inherit(base norm) norm {
	if n.Name == "" {
		n.Name = base.Name
	}
	if n.MaintenancesPerYear == nil {
		n.MaintenancesPerYear = base.MaintenancesPerYear
	}
	if n.HoursPerObject == nil {
		n.HoursPerObject = base.HoursPerObject
	}
	if n.AutomationFactor == nil {
		n.AutomationFactor = base.AutomationFactor
	}
	return n
}

func normOf(o Object) norm {
	return norm{
		Name:                o.Name,
		MaintenancesPerYear: &o.MaintenancesPerYear,
		HoursPerObject:      &o.HoursPerObject,
		AutomationFactor:    &o.AutomationFactor,
	}
}

func (n norm) object(env string) Object {
	value := func(v *float64) float64 {
		if v == nil {
			return 0
		}
		return *v
	}
	return Object{
		Name:                n.Name,
		Environment:         env,
		Source:              n.Source,
		Key:                 n.Key,
		Count:               n.Count,
		MaintenancesPerYear: value(n.MaintenancesPerYear),
		HoursPerObject:      value(n.HoursPerObject),
		AutomationFactor:    value(n.AutomationFactor),
	}
}

func isYAML(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

// LoadDir reads <team>.yaml catalogs and the optional defaults.yaml
func LoadDir(dir string) (*Portfolio, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var teamPaths []string
	defaultsPath := ""
	for _, e := range entries {
		name := e.Name()
		// skip ConfigMap internals: ..data, ..<timestamp>
		if strings.HasPrefix(name, ".") || !isYAML(name) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			continue
		}
		if strings.TrimSuffix(name, filepath.Ext(name)) != defaultsName {
			teamPaths = append(teamPaths, path)
			continue
		}
		if defaultsPath != "" {
			return nil, fmt.Errorf("%s: defaults are already defined in %s", path, defaultsPath)
		}
		defaultsPath = path
	}

	p := &Portfolio{}
	if defaultsPath != "" {
		data, err := os.ReadFile(defaultsPath)
		if err != nil {
			return nil, err
		}
		if p.Defaults, err = ParseDefaults(data); err != nil {
			return nil, fmt.Errorf("%s: %w", defaultsPath, err)
		}
	}

	files := make(map[string]string)
	for _, path := range teamPaths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		t, err := Parse(data, p.Defaults)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if prev, ok := files[t.Team]; ok {
			return nil, fmt.Errorf("%s: team %q is already defined in %s", path, t.Team, prev)
		}
		files[t.Team] = path
		p.Teams = append(p.Teams, t)
	}

	if len(p.Teams) == 0 && p.Defaults == nil {
		return nil, fmt.Errorf("no team catalogs (*.yaml) found in %s", dir)
	}
	sort.Slice(p.Teams, func(i, j int) bool { return p.Teams[i].Team < p.Teams[j].Team })
	return p, nil
}
