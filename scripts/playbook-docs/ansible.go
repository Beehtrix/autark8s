package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type kind string

const (
	step     kind = "step"
	refuse   kind = "refuse"
	halt     kind = "halt"
	inform   kind = "inform"
	stop     kind = "stop"
	operator kind = "operator"
)

// item is a task, or a phase: a named block or an included task file.
type item struct {
	label string
	kind  kind
	when  string // the condition as an edge label; empty when it has none or it doesn't read clearly
	phase *phase
}

type phase struct {
	title  string
	items  []item
	rescue []item
	always []item
}

// unit is one section of a page: a role, or a play's own tasks.
type unit struct {
	name   string
	source string // the task file it starts from, relative to the collection
	header string
	items  []item
}

// headerComment is the comment at the top of a YAML file, after `---`, without its `#`.
func headerComment(data []byte) string {
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if line == "---" && len(lines) == 0 {
			continue
		}
		if !strings.HasPrefix(line, "#") {
			break
		}
		lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "#"), " "))
	}
	return strings.Join(lines, "\n")
}

func readYAML(path string, v any) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return data, nil
}

// playbookUnits reads a playbook: its header and its units in the order they run.
func playbookUnits(dir, path string) (string, []unit, error) {
	var plays []map[string]any
	data, err := readYAML(path, &plays)
	if err != nil {
		return "", nil, err
	}
	var units []unit
	for _, play := range plays {
		for _, key := range []string{"pre_tasks", "roles", "tasks", "post_tasks"} {
			list, _ := play[key].([]any)
			if len(list) == 0 {
				continue
			}
			var add []unit
			if key == "roles" {
				add, err = roleUnits(dir, list)
			} else {
				add, err = taskUnits(dir, path, str(play["name"]), list)
			}
			if err != nil {
				return "", nil, err
			}
			units = append(units, add...)
		}
	}
	return headerComment(data), units, nil
}

func roleUnits(dir string, roles []any) ([]unit, error) {
	var units []unit
	for _, r := range roles {
		name := str(r)
		if m, ok := r.(map[string]any); ok {
			name = str(m["role"]) + str(m["name"])
		}
		u, err := roleUnit(dir, name, "main")
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, nil
}

// taskUnits makes a play's tasks one unit, or a unit per role when every task only runs a role.
func taskUnits(dir, playbook, play string, tasks []any) ([]unit, error) {
	var calls []map[string]any
	for _, t := range tasks {
		m, _ := t.(map[string]any)
		args, ok := moduleArgs(m, "include_role", "import_role")
		if !ok {
			base := filepath.Dir(playbook)
			l := loader{tasksDir: base, seen: map[string]bool{}}
			items, err := l.tasks(tasks, playbook, base)
			return []unit{{name: play, items: items}}, err
		}
		calls = append(calls, args)
	}
	var roles []unit
	for _, args := range calls {
		from := str(args["tasks_from"])
		if from == "" {
			from = "main"
		}
		u, err := roleUnit(dir, str(args["name"]), from)
		if err != nil {
			return nil, err
		}
		roles = append(roles, u)
	}
	return roles, nil
}

func roleUnit(dir, name, from string) (unit, error) {
	tasksDir := filepath.Join(dir, "roles", name, "tasks")
	path := filepath.Join(tasksDir, strings.TrimSuffix(from, ".yml")+".yml")
	l := loader{tasksDir: tasksDir, seen: map[string]bool{path: true}}
	items, data, err := l.file(path)
	if err != nil {
		return unit{}, err
	}
	rel, _ := filepath.Rel(dir, path)
	return unit{name: name, source: filepath.ToSlash(rel), header: headerComment(data), items: items}, nil
}

// loader reads the task files of one role, following includes. A file included again is one node.
type loader struct {
	tasksDir string
	seen     map[string]bool // the files loaded so far, the entry file included
}

func (l *loader) file(path string) ([]item, []byte, error) {
	var list []any
	data, err := readYAML(path, &list)
	if err != nil {
		return nil, nil, err
	}
	items, err := l.tasks(list, path, filepath.Dir(path))
	return items, data, err
}

func (l *loader) tasks(list []any, file, dir string) ([]item, error) {
	var items []item
	for _, t := range list {
		m, ok := t.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("a task is not a mapping: %v", t)
		}
		it, err := l.task(m, file, dir)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, nil
}

func (l *loader) task(t map[string]any, file, dir string) (item, error) {
	name := str(t["name"])
	when := whenLabel(t["when"])
	if block, ok := t["block"].([]any); ok {
		p := &phase{title: name}
		var err error
		if p.items, err = l.tasks(block, file, dir); err != nil {
			return item{}, err
		}
		if list, ok := t["rescue"].([]any); ok {
			if p.rescue, err = l.tasks(list, file, dir); err != nil {
				return item{}, err
			}
		}
		if list, ok := t["always"].([]any); ok {
			if p.always, err = l.tasks(list, file, dir); err != nil {
				return item{}, err
			}
		}
		return item{when: when, phase: p}, nil
	}
	module, short := moduleName(t)
	if _, local := t["local_action"]; module == "" && !local {
		return item{}, fmt.Errorf("%s: the task %s has no module written by its full name, such as ansible.builtin.command", file, describeTask(t))
	}
	if name == "" {
		name = module
	}
	if target, ok := includeTarget(t, module, short); ok {
		path, err := l.resolve(target, dir)
		if err != nil {
			return item{}, fmt.Errorf("%s: %w", name, err)
		}
		if l.seen[path] {
			return item{label: name, kind: step, when: when}, nil
		}
		l.seen[path] = true
		items, _, err := l.file(path)
		if err != nil {
			return item{}, err
		}
		return item{when: when, phase: &phase{title: name, items: items}}, nil
	}
	return item{label: name, kind: taskKind(t, module, short), when: when}, nil
}

// includeTarget is the file an include_tasks or import_tasks names, unless the name is templated.
func includeTarget(t map[string]any, module, short string) (string, bool) {
	if short != "include_tasks" && short != "import_tasks" {
		return "", false
	}
	target := str(t[module])
	if m, ok := t[module].(map[string]any); ok {
		target = str(m["file"])
	}
	return target, target != "" && !strings.Contains(target, "{{")
}

func (l *loader) resolve(target, dir string) (string, error) {
	for _, d := range []string{dir, l.tasksDir} {
		path := filepath.Join(d, target)
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("includes %s, which is in neither %s nor %s", target, dir, l.tasksDir)
}

// describeTask names a task by its name, or by its keys when it has none.
func describeTask(t map[string]any) string {
	if name := str(t["name"]); name != "" {
		return fmt.Sprintf("%q", name)
	}
	var keys []string
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return "with keys " + strings.Join(keys, ", ")
}

// moduleName is the task's module, as its full name and its short name: its one key with a dot, as the collection writes every module by its full name.
func moduleName(t map[string]any) (full, short string) {
	var keys []string
	for k := range t {
		if strings.Contains(k, ".") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "", ""
	}
	sort.Strings(keys)
	return keys[0], keys[0][strings.LastIndex(keys[0], ".")+1:]
}

// moduleArgs is the task's arguments when its module is one of shorts.
func moduleArgs(t map[string]any, shorts ...string) (map[string]any, bool) {
	full, short := moduleName(t)
	for _, s := range shorts {
		if short == s {
			args, _ := t[full].(map[string]any)
			return args, true
		}
	}
	return nil, false
}

func taskKind(t map[string]any, module, short string) kind {
	switch short {
	case "fail", "assert":
		if strings.Contains(fmt.Sprint(t[module], t["when"]), "autark8s_yes") {
			return halt
		}
		return refuse
	case "meta":
		switch str(t[module]) {
		case "end_host", "end_play", "end_role":
			return stop
		}
	case "debug":
		return inform
	}
	switch str(t["delegate_to"]) {
	case "localhost", "127.0.0.1":
		return operator
	}
	if _, ok := t["local_action"]; ok {
		return operator
	}
	return step
}

// whenLabel names the conditions that read clearly: whether the run is a dry run.
func whenLabel(v any) string {
	if list, ok := v.([]any); ok && len(list) == 1 {
		v = list[0]
	}
	switch strings.Join(strings.Fields(str(v)), " ") {
	case "ansible_check_mode", "ansible_check_mode | bool":
		return "dry run"
	case "not ansible_check_mode", "not ansible_check_mode | bool":
		return "not a dry run"
	}
	return ""
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
