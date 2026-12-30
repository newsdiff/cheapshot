package step

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// figures are what a ranking page says of each profile on one form of a prompt, as a cell of the project's page has it.
type figures map[string]string

type rankedForm struct{ page, form string } // the prompt's page, by its path from the project's folder

func (f figures) of(profile string) string {
	if said, ok := f[profile]; ok {
		return said
	}
	return "–"
}

var linkPattern = regexp.MustCompile(`\]\(([^)]*)\)$`)

// readOverview reads the table of the project's ranking page, nil when there is none.
func readOverview(root string) (map[rankedForm]figures, error) {
	page, err := os.ReadFile(filepath.Join(root, RankingFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	const ownColumns = 3 // workflow, prompt, form
	found := make(map[rankedForm]figures)
	var header []string
	for line := range strings.Lines(string(page)) {
		cells := cellsOf(line)
		if len(cells) <= ownColumns {
			continue
		}
		link := linkPattern.FindStringSubmatch(cells[1])
		if link == nil {
			header = cells
			continue
		}
		row := make(figures)
		for i := ownColumns; i < min(len(cells), len(header)); i++ {
			profile, _, _ := strings.Cut(header[i], "<br>") // its settings follow
			row[profile] = strings.Trim(cells[i], "*")
		}
		found[rankedForm{filepath.FromSlash(link[1]), cells[2]}] = row
	}
	return found, err
}

// readFigures reads the tables of a prompt's ranking page, by form.
func readFigures(page string) map[string]figures {
	found := make(map[string]figures)
	var form string
	var header []string
	for line := range strings.Lines(page) {
		if heading, ok := strings.CutPrefix(line, "## Form: "); ok {
			form, _, _ = strings.Cut(heading, " — ")
			found[form] = make(figures)
		}
		cells := cellsOf(line)
		if len(cells) > 0 && cells[0] == "Profile" {
			header = cells
			continue
		}
		cell := func(name string) string {
			if i := slices.Index(header, name); i >= 0 && i < len(cells) {
				return cells[i]
			}
			return ""
		}
		passed, spread := cell("Cases passed"), cell("Spread")
		switch {
		case form == "" || passed == "":
		case spread == "–": // the reason why there are no figures
			found[form][cells[0]] = passed
		default:
			found[form][cells[0]] = fmt.Sprintf("%s (%s), %s", passed, spread, cell("Median time"))
		}
	}
	return found
}

// cellsOf returns nil for a line that is no row of a table.
func cellsOf(line string) []string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "| ") {
		return nil
	}
	const bar = "\x00"
	cells := strings.Split(strings.Trim(strings.ReplaceAll(line, `\|`, bar), "|"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], bar, "|"))
	}
	return cells
}

// compareRanking says where the ranking page of a prompt is behind the prompt or its test cases, and where the project's
// page has other figures. marks holds the pack of each form by the form's heading.
func (t *tally) compareRanking(path string, marks map[string]string) {
	text, err := os.ReadFile(path)
	if err != nil {
		return // never measured
	}
	page, name := string(text), t.name(path)
	for _, heading := range slices.Sorted(maps.Keys(marks)) {
		_, after, isThere := strings.Cut(page, "## "+heading)
		line, _, _ := strings.Cut(after, "\n")
		switch {
		case !isThere:
			fmt.Fprintf(&t.said, "NOTICE %s is behind its prompt: it has no figures for %s. Write it with cheapshot rank --write\n", name, heading)
		case !strings.HasSuffix(line, marks[heading]):
			fmt.Fprintf(&t.said, "NOTICE %s is behind its test cases: they are %s now, and its figures for %s are of others. Write it with cheapshot rank --write\n", name, marks[heading], heading)
		}
	}
	if t.overview != nil {
		t.compareOverview(name, readFigures(page))
	}
}

func (t *tally) compareOverview(name string, own map[string]figures) {
	forms := slices.Collect(maps.Keys(own))
	for at := range t.overview {
		if at.page == name && own[at.form] == nil {
			forms = append(forms, at.form)
		}
	}
	slices.Sort(forms)
	for _, form := range forms {
		there, here := t.overview[rankedForm{name, form}], own[form]
		all := make(figures)
		maps.Copy(all, here)
		maps.Copy(all, there)
		var differing []string
		for _, profile := range slices.Sorted(maps.Keys(all)) {
			if there.of(profile) != here.of(profile) {
				differing = append(differing, fmt.Sprintf("%s (%s against %s)", profile, there.of(profile), here.of(profile)))
			}
		}
		if len(differing) > 0 {
			fmt.Fprintf(&t.said, "NOTICE %s and %s differ on form %s: %s. Write both with cheapshot rank --write\n", RankingFile, name, form, strings.Join(differing, ", "))
		}
	}
}
