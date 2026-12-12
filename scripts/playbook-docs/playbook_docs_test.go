package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fixture is the page of playbooks/demo.yml in testdata/<name>.
func fixture(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join("testdata", name)
	out, err := playbookPage(dir, filepath.Join(dir, "playbooks", "demo.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// page writes the files under a fresh collection and returns the page of playbooks/demo.yml.
func page(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		write(t, filepath.Join(dir, name), content)
	}
	out, err := playbookPage(dir, filepath.Join(dir, "playbooks", "demo.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const demoPlay = "---\n# Sets up a demo host.\n# Two lines of header.\n- name: Demo\n  hosts: hosts\n  roles:\n    - demo\n"

// node is the id and class of the node labelled label; it fails unless exactly one node has the label.
func node(t *testing.T, out, label string) (string, string) {
	t.Helper()
	re := regexp.MustCompile(`(?m)^\s*(n\d+)\W+` + regexp.QuoteMeta(label) + `\W+:::(\w+)$`)
	m := re.FindAllStringSubmatch(out, -1)
	if len(m) != 1 {
		t.Fatalf("want one node %q, found %d in:\n%s", label, len(m), out)
	}
	return m[0][1], m[0][2]
}

func hasEdge(out, from, arrow, label, to string) bool {
	if label != "" {
		arrow += `|"` + label + `"|`
	}
	return strings.Contains(out, "\n  "+from+" "+arrow+" "+to+"\n")
}

func TestEachKindIsDetected(t *testing.T) {
	out := fixture(t, "kinds")
	for label, want := range map[string]string{
		"Copy a file": "step", "Refuse a bad host": "refuse", "Refuse a bad value": "refuse",
		"Halt unless told yes": "halt", "Show the plan": "inform", "End this host": "stop",
		"Read a file here": "operator", "Flush": "step",
	} {
		if _, got := node(t, out, label); got != want {
			t.Errorf("%s: kind %s, want %s", label, got, want)
		}
	}
	if strings.Contains(out, "classDef") {
		t.Error("a page defines a class; the website's CSS colours the kinds")
	}
}

func TestEveryStepAndCheckIsOnOnePath(t *testing.T) {
	out := fixture(t, "path")
	var ids []string
	for _, label := range []string{"First", "Refuse", "Stop the dry run here", "Halt", "Second", "Third", "Wait for …"} {
		id, _ := node(t, out, label)
		ids = append(ids, id)
	}
	for i, label := range []string{"", "dry run", "not a dry run", "not a dry run", "", ""} {
		if !hasEdge(out, ids[i], "-->", label, ids[i+1]) {
			t.Errorf("no edge %s -->|%s| %s in:\n%s", ids[i], label, ids[i+1], out)
		}
	}
	if strings.Count(out, "-->") != len(ids)-1 || strings.Contains(out, "some_var") {
		t.Errorf("the path branches, or a raw condition is printed:\n%s", out)
	}
}

func TestBlocksAndIncludesArePhases(t *testing.T) {
	out := fixture(t, "phases")
	for _, want := range []string{
		`subgraph p\d+ \["Prepare the host"\]\n\s+n\d+\["Inside the block"\]:::step\n\s+end`,
		`subgraph p\d+ \["If a task fails"\]\n\s+n\d+\{\{"Say it failed"\}\}:::refuse\n\s+end`,
		`subgraph p\d+ \["Check the network"\]\n\s+subgraph p\d+ \["Probe"\]\n\s+n\d+\["Send a probe"\]:::step\n\s+end\n\s+end`,
		`n\d+\["Run each action"\]:::step`,
	} {
		if !regexp.MustCompile(want).MatchString(out) {
			t.Errorf("no match for %s in:\n%s", want, out)
		}
	}
	inside, _ := node(t, out, "Inside the block")
	failed, _ := node(t, out, "Say it failed")
	if !regexp.MustCompile(`\n  `+inside+` -\.->\|"a task fails"\| n\d+\n`).MatchString(out) || strings.Contains(out, failed+" -") {
		t.Errorf("no dotted edge from the block to its rescue, or the rescue leads on:\n%s", out)
	}
	node(t, out, "Ping every address")
	node(t, out, "Send a probe")
	if _, k := node(t, out, "Probe again"); k != "step" {
		t.Errorf("a file included again is not one step: %s", k)
	}
	if !strings.Contains(out, "From `roles/demo/tasks/main.yml`.\n\nThe demo role.\n") {
		t.Errorf("the role's section lacks its source and header:\n%s", out)
	}
}

func TestPageOpensWithHeaderAndOverview(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml":       "---\n# Sets up a demo host: --limit <host>, `<host>`.\n- name: Demo\n  hosts: hosts\n  roles:\n    - one\n    - role: two\n      vars: {x: 1}\n",
		"roles/one/tasks/main.yml": "---\n- name: A\n  ansible.builtin.command: a\n",
		"roles/two/tasks/main.yml": "---\n- name: B\n  ansible.builtin.command: b\n",
	})
	if !strings.HasPrefix(out, "# The demo playbook\n\nSets up a demo host: `--limit` &lt;host&gt;, `<host>`.\n") {
		t.Errorf("the page doesn't open with its header:\n%s", out)
	}
	overview := "## The roles in order\n\n```mermaid\nflowchart TB\n  r1[\"one\"]:::step\n  r2[\"two\"]:::step\n  r1 --> r2\n```\n"
	if !strings.Contains(out, overview) || strings.Index(out, "\n## one\n") > strings.Index(out, "\n## two\n") {
		t.Errorf("no overview of the roles in order, or the sections are out of order:\n%s", out)
	}
}

func TestIncludeRoleIsTheRoleSection(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml":       "---\n- name: Demo\n  hosts: all\n  tasks:\n    - name: Run it\n      ansible.builtin.include_role:\n        name: one\n        tasks_from: run\n",
		"roles/one/tasks/run.yml":  "---\n- name: Run step\n  ansible.builtin.command: a\n",
		"roles/one/tasks/main.yml": "---\n- name: Main step\n  ansible.builtin.command: a\n",
	})
	node(t, out, "Run step")
	if strings.Contains(out, "Main step") || strings.Contains(out, "The roles in order") {
		t.Errorf("the page doesn't show only the role's tasks_from file:\n%s", out)
	}
}

func TestPlayIncludeResolvesFromThePlaybooksFolder(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml":    "---\n- name: Demo\n  hosts: hosts\n  tasks:\n    - name: Prepare\n      ansible.builtin.include_tasks: prepare.yml\n",
		"playbooks/prepare.yml": "---\n- name: Beside the playbook\n  ansible.builtin.command: true\n",
	})
	node(t, out, "Beside the playbook")
}

func TestPlayIncludeIgnoresAFileOfTheSameNameAtTheCollectionRoot(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml":    "---\n- name: Demo\n  hosts: hosts\n  tasks:\n    - name: Prepare\n      ansible.builtin.import_tasks: prepare.yml\n",
		"playbooks/prepare.yml": "---\n- name: Beside the playbook\n  ansible.builtin.command: true\n",
		"prepare.yml":           "---\n- name: At the root\n  ansible.builtin.command: true\n",
	})
	node(t, out, "Beside the playbook")
	if strings.Contains(out, "At the root") {
		t.Errorf("the page follows the file at the collection root:\n%s", out)
	}
}

func TestMissingIncludeFails(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "playbooks", "demo.yml"), demoPlay)
	write(t, filepath.Join(dir, "roles", "demo", "tasks", "main.yml"), "---\n- name: Gone\n  ansible.builtin.include_tasks: gone.yml\n")
	_, err := playbookPage(dir, filepath.Join(dir, "playbooks", "demo.yml"))
	if err == nil || !strings.Contains(err.Error(), "gone.yml") {
		t.Fatalf("want an error naming gone.yml, got %v", err)
	}
}

func TestTaskWithAShortModuleNameFails(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "playbooks", "demo.yml"), demoPlay)
	write(t, filepath.Join(dir, "roles", "demo", "tasks", "main.yml"), "---\n- name: Stop short\n  fail:\n    msg: no\n- fail:\n    msg: no\n")
	_, err := playbookPage(dir, filepath.Join(dir, "playbooks", "demo.yml"))
	if err == nil || !strings.Contains(err.Error(), "main.yml") || !strings.Contains(err.Error(), `"Stop short"`) {
		t.Fatalf("want an error naming main.yml and the task, got %v", err)
	}
	write(t, filepath.Join(dir, "roles", "demo", "tasks", "main.yml"), "---\n- fail:\n    msg: no\n")
	_, err = playbookPage(dir, filepath.Join(dir, "playbooks", "demo.yml"))
	if err == nil || !strings.Contains(err.Error(), "with keys fail") {
		t.Fatalf("want an error naming the task's keys, got %v", err)
	}
}

func TestIncludeOfTheEntryFileIsOneStep(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml":        demoPlay,
		"roles/demo/tasks/main.yml": "---\n- name: First\n  ansible.builtin.command: a\n- name: Again\n  ansible.builtin.include_tasks: main.yml\n",
	})
	if _, k := node(t, out, "Again"); k != "step" {
		t.Errorf("an include of the entry file is not one step: %s", k)
	}
	node(t, out, "First")
}

func TestConditionOfAnOuterPhaseLabelsTheFirstNestedNode(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml": demoPlay,
		"roles/demo/tasks/main.yml": "---\n- name: First\n  ansible.builtin.command: a\n" +
			"- name: Outer\n  ansible.builtin.include_tasks: outer.yml\n  when: ansible_check_mode\n" +
			"- name: Last\n  ansible.builtin.command: c\n",
		"roles/demo/tasks/outer.yml": "---\n- name: Inner\n  ansible.builtin.include_tasks: inner.yml\n",
		"roles/demo/tasks/inner.yml": "---\n- name: Deep\n  ansible.builtin.command: b\n- name: Deeper\n  ansible.builtin.command: d\n",
	})
	first, _ := node(t, out, "First")
	deep, _ := node(t, out, "Deep")
	deeper, _ := node(t, out, "Deeper")
	last, _ := node(t, out, "Last")
	if !hasEdge(out, first, "-->", "dry run", deep) || !hasEdge(out, deep, "-->", "", deeper) || !hasEdge(out, deeper, "-->", "", last) {
		t.Errorf("the outer condition doesn't label only the first nested node:\n%s", out)
	}
}

func TestEmptyRescueLeavesTheNextEdgeAsItIs(t *testing.T) {
	out := page(t, map[string]string{
		"playbooks/demo.yml": demoPlay,
		"roles/demo/tasks/main.yml": "---\n- name: Guarded\n  block:\n    - name: Inside\n      ansible.builtin.command: a\n  rescue: []\n" +
			"- name: After\n  ansible.builtin.command: b\n",
	})
	inside, _ := node(t, out, "Inside")
	after, _ := node(t, out, "After")
	if !hasEdge(out, inside, "-->", "", after) || strings.Contains(out, "-.->") {
		t.Errorf("the edge into the step after an empty rescue is not a plain arrow:\n%s", out)
	}
}

func TestWritePagesRemovesStalePages(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dir, "playbooks", "demo.yml"), demoPlay)
	write(t, filepath.Join(dir, "roles", "demo", "tasks", "main.yml"), "---\n- name: A\n  ansible.builtin.command: a\n")
	write(t, filepath.Join(out, "old.md"), "old")
	if err := writePages(dir, out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "old.md")); !os.IsNotExist(err) {
		t.Error("a page whose playbook is gone was kept")
	}
	if _, err := os.Stat(filepath.Join(out, "demo.md")); err != nil {
		t.Error(err)
	}
}
