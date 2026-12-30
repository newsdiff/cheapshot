package step

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
)

// pagesText holds the words of the runner that stand on a written page, but for the labels in the diagram.
//
//go:embed pages.tmpl
var pagesText string

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"names": func(names []string) string { return "`" + strings.Join(names, "`, `") + "`" },
}).Parse(pagesText))

func fillPage(name string, data any) (string, error) {
	var out strings.Builder
	err := pages.ExecuteTemplate(&out, name, data)
	return out.String(), err
}

// WriteProjectFile writes a file that is part of a project, for every reader of it.
func WriteProjectFile(path, text string) error {
	return os.WriteFile(path, []byte(text), 0o644) //nolint:gosec // a project is there to be read
}

func (t *tally) testPage(path, page string, err error) {
	if err == nil {
		have, readErr := os.ReadFile(path)
		switch isWritten := readErr == nil && string(have) == page; {
		case isWritten:
		case t.isWriting:
			err = WriteProjectFile(path, page)
		default:
			err = errors.New("it is not what `cheapshot test --write` would write now")
		}
	}
	t.add(kindPages, path, err)
}

type pageStep struct {
	*workStep
	Number int
	Link   string // to the prompt or the layout, from the page
	Reads  []string
	Calls  *rule   // the rule of the step, or the one that prepares its input
	HeldTo []*rule // the rules that the checks of its prompt name
}

// page describes the workflow in the words of its own files.
func (w *workflow) page() (string, error) {
	page := struct {
		Name, Decides, About string
		Steps                []pageStep
	}{Name: filepath.Base(w.dir), Decides: strings.TrimSpace(w.set.Decides), About: strings.TrimSpace(w.set.About)}
	for i := range w.set.Steps {
		s := &w.set.Steps[i]
		link, err := filepath.Rel(w.dir, s.at)
		if s.at != "" && err != nil {
			return "", err
		}
		page.Steps = append(page.Steps, pageStep{s, i + 1, filepath.ToSlash(link), w.reads(s), w.rules[s.function()], s.heldTo()})
	}
	return fillPage("page", page)
}

// heldTo returns the rules that the checks of the step's prompt name.
func (s *workStep) heldTo() (rules []*rule) {
	for _, form := range slices.Sorted(maps.Keys(s.forms)) {
		for _, c := range s.forms[form].checks {
			isListed := func(r *rule) bool { return r.function == c.rule.function && r.script.path == c.rule.script.path }
			if c.rule != nil && !slices.ContainsFunc(rules, isListed) {
				rules = append(rules, c.rule)
			}
		}
	}
	return rules
}

const (
	diagramStart = "<!-- diagram: start -->"
	diagramEnd   = "<!-- diagram: end -->"
)

// withDiagram returns the project's front page with the diagram of the pipeline as it is now.
func withDiagram(path string, entries []entry) (string, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	head, rest, hasStart := strings.Cut(string(text), diagramStart)
	_, tail, hasEnd := strings.Cut(rest, diagramEnd)
	if !hasStart || !hasEnd {
		return "", fmt.Errorf("it has no lines %s and %s for the diagram", diagramStart, diagramEnd)
	}
	legend, err := fillPage("legend", nil)
	return head + diagramStart + "\n" + drawPipeline(entries) + "\n\n" + legend + "\n" + diagramEnd + tail, err
}

// label escapes what would end a label, and what Mermaid reads as marks of its own.
var label = strings.NewReplacer(`"`, "#quot;", "<", "#lt;", ">", "#gt;", "#", "#35;", "\n", " ").Replace

// workflowTitles returns the name of each workflow by its path, or the path itself where two share the name.
func workflowTitles(entries []entry) map[string]string {
	folders, titles := workflowsOf(entries), make(map[string]string)
	for _, folder := range folders {
		name := filepath.Base(folder)
		isShared := slices.ContainsFunc(folders, func(other string) bool { return other != folder && filepath.Base(other) == name })
		if titles[folder] = name; isShared {
			titles[folder] = folder
		}
	}
	return titles
}

// asking returns the steps that a model does.
func (w *workflow) asking() (steps []*workStep) {
	for i := range w.set.Steps {
		if s := &w.set.Steps[i]; s.Prompt != "" {
			steps = append(steps, s)
		}
	}
	return steps
}

// drawPipeline draws private work and each step a model does as a box, without a frame around a workflow or a chain: frames
// widen the drawing, and a page shrinks one that is wider than its column. A workflow that asks no model is one box, so that
// the order never hides it. It leads from each box to the next but for two workflows that merely stand one after the other
// in the list.
func drawPipeline(entries []entry) string {
	var boxes, arrows strings.Builder
	count := 0
	titles := workflowTitles(entries)
	var open []string // the boxes that lead to the next one: the last, then those from which an entry was passed by
	onlyWhen := ""    // the label of the arrows to the next box, when it begins an entry with a condition
	box := func(shape, text string) {
		count++
		id := fmt.Sprintf("N%d", count)
		fmt.Fprintf(&boxes, "  "+id+shape+"\n", text)
		for i, from := range open {
			on := onlyWhen
			if on == "" && i > 0 {
				on = `|"otherwise"|`
			}
			fmt.Fprintf(&arrows, "  %s -->%s %s\n", from, on, id)
		}
		open, onlyWhen = []string{id}, ""
	}
	for i := range entries {
		e := &entries[i]
		if i > 0 && !e.follows(&entries[i-1]) {
			open = nil
		}
		if e.joined == nil {
			box(`["%s"]:::private`, label(e.Private))
			continue
		}
		before := open
		if e.OnlyWhen != "" {
			onlyWhen = `|"only when ` + label(e.OnlyWhen) + `"|`
		}
		for j, w := range e.joined.workflows {
			asking := w.asking()
			for _, s := range asking {
				box(`(["%s"]):::model`, "<b>"+label(s.Prompt)+"</b><br/>"+label(s.Title))
			}
			if len(asking) == 0 {
				box(`["%s<br/><i>no work of a model</i>"]`, label(titles[e.folders()[j]]))
			}
		}
		if e.OnlyWhen != "" {
			open = append(open, before...)
		}
	}
	return "```mermaid\nflowchart TB\n" + boxes.String() + "\n" + arrows.String() + `
  classDef model fill:#dbe9ff,stroke:#3b6fb6,color:#1a1a1a
  classDef private stroke-dasharray: 5 5
` + "```"
}
