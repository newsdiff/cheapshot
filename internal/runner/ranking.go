package runner

import (
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/step"
)

const rankingNotice = "*This page is written by `cheapshot rank` from stored answers, never edited by hand.*\n\n"

//go:embed ranking_guide.md
var rankingGuide string

// Ranking is a run in which every draw was scored.
type Ranking struct {
	draws    int
	contests []*Contest
}

// pageRow is one profile on one form.
type pageRow struct {
	config.Choice
	state                string // why there are no figures, "" when there are
	passes               []int  // the draws passed, by case
	passed, worst, best  int
	firstTries, recorded int
	rowsHeld, rows       int
	reported, medianTime string
	lastAnswer           string
}

// WritePage writes the page of the one prompt that was ranked, to stand by itself.
func (r *Ranking) WritePage(path string, lineup *config.Lineup) error {
	return step.WriteProjectFile(path, r.page(r.contests[0], lineup, "\n\n"+rankingGuide))
}

// WritePages writes the page of each prompt that was asked into its folder, and the one of all prompts into the
// project's.
func (r *Ranking) WritePages(root string, lineup *config.Lineup) error {
	var errs []error
	for _, c := range r.contests {
		if !slices.ContainsFunc(c.Forms, func(f *FormContest) bool { return len(f.Targets) > 0 }) {
			continue
		}
		overview, err := filepath.Rel(c.Dir, filepath.Join(root, step.RankingFile))
		if err != nil {
			return err
		}
		guide := fmt.Sprintf(" How to read it, and every prompt beside this one: [the project's ranking](%s).\n", filepath.ToSlash(overview))
		errs = append(errs, step.WriteProjectFile(filepath.Join(c.Dir, step.RankingFile), r.page(c, lineup, guide)))
	}
	return errors.Join(append(errs, step.WriteProjectFile(filepath.Join(root, step.RankingFile), r.overview(root, lineup)))...)
}

// overview is one table of every prompt on every profile that has a figure or a line-up.
func (r *Ranking) overview(root string, lineup *config.Lineup) string {
	type line struct {
		cells []string
		rows  []*pageRow
	}
	var lines []line
	settings := make(map[string]string) // of the profiles that have a column
	workflow := ""
	for _, c := range r.contests {
		for _, f := range c.Forms {
			page, _ := filepath.Rel(root, filepath.Join(c.Dir, step.RankingFile))
			one := line{[]string{"", fmt.Sprintf("[%s](%s)", c.Name, filepath.ToSlash(page)), f.Pack.Step.Form}, f.rows(r.draws)}
			if c.Workflow != workflow {
				workflow = c.Workflow
				one.cells[0] = filepath.ToSlash(workflow)
			}
			for _, row := range one.rows {
				settings[row.Profile] = row.Settings
			}
			lines = append(lines, one)
		}
	}
	columns := slices.DeleteFunc(lineup.Columns(), func(profile string) bool { _, ok := settings[profile]; return !ok })

	var out strings.Builder
	out.WriteString(rankingNotice + "# Ranking\n\n")
	header := []string{"Workflow", "Prompt", "Form"}
	for _, profile := range columns {
		if settings[profile] != "" {
			profile += "<br>`" + settings[profile] + "`"
		}
		header = append(header, profile)
	}
	writeHeader(&out, header...)
	for _, one := range lines {
		for _, profile := range columns {
			cell := "–"
			if i := slices.IndexFunc(one.rows, func(row *pageRow) bool { return row.Profile == profile }); i >= 0 {
				if cell = one.rows[i].summary(); i == 0 {
					cell = "**" + cell + "**"
				}
			}
			one.cells = append(one.cells, cell)
		}
		writeCells(&out, one.cells...)
	}
	fmt.Fprintf(&out, `
Each prompt is held to its own test cases, each case in %s. A cell holds the cases passed, in brackets the spread, and the median time of a call. **Bold** is the profile that the default line-up of %s, %s, gives the prompt in that form. %s: no line-up gives it this profile, and the store does not hold all its answers. The name of a prompt leads to its own page, with the versions, every figure and the cases failed.

%s`, plural(r.draws, "draw"), "`"+filepath.Base(lineup.Path)+"`", lineup.Default, "`–`", rankingGuide)
	return out.String()
}

func (r *Ranking) page(c *Contest, lineup *config.Lineup, guide string) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s# %s: ranking\n\nOne table per form, one row per profile.%s", rankingNotice, c.Forms[0].Pack.Step.Name, guide)
	for _, f := range c.Forms {
		r.writeForm(&out, f.Pack, f.rows(r.draws), lineup)
	}
	return out.String()
}

// rows returns the profiles that have figures, and those a line-up gives the form that have none; the default line-up's
// profile is the first.
func (f *FormContest) rows(draws int) (rows []*pageRow) {
	runs := slices.Concat(f.asked, f.stored)
	for _, choice := range f.Choices {
		row := &pageRow{state: "not yet run"}
		i := slices.IndexFunc(runs, func(one *ranked) bool { return one.target.Name == choice.Profile })
		switch {
		case i >= 0:
			row = runs[i].score(draws)
		case len(choice.Lineups) == 0:
			continue
		case choice.IsLeftOut:
			row.state = "left out"
		}
		row.Choice = choice
		rows = append(rows, row)
	}
	return rows
}

// summary is the row in one cell.
func (r *pageRow) summary() string {
	if r.state != "" {
		return r.state
	}
	return fmt.Sprintf("%d of %d (%s), %s", r.passed, len(r.passes), r.spread(), r.medianTime)
}

func (r *Ranking) writeForm(out *strings.Builder, pack *step.Pack, rows []*pageRow, lineup *config.Lineup) {
	s := pack.Step
	fmt.Fprintf(out, "\n## %s, %s pack of %s %s\n\n", s.Heading(), dataOf(pack), plural(len(pack.Cases), "case"), pack.Mark())
	writeHeader(out, "Profile", "Settings", "Line-ups", "Model asked for", "Model reported", "Maker", "Draws", "Cases passed", "Spread",
		"Against the default", "Accepted without a retry", "Recorded faults", "Key rows held", "Median time", "Run on")

	byDefault, scored := rows[0], make([]*pageRow, 0, len(rows))
	if byDefault.state != "" {
		byDefault = nil
	}
	for _, row := range rows {
		settings, lineups := "–", "–"
		if row.Settings != "" {
			settings = "`" + row.Settings + "`"
		}
		if len(row.Lineups) > 0 {
			lineups = strings.Join(row.Lineups, ", ")
		}
		if row.state != "" {
			writeCells(out, append([]string{row.Profile, settings, lineups, row.Model, "–", row.Maker, "–", row.state}, slices.Repeat([]string{"–"}, 7)...)...)
			continue
		}
		scored = append(scored, row)
		writeCells(out, row.Profile, settings, lineups, row.Model, row.reported, row.Maker, fmt.Sprint(r.draws),
			fmt.Sprintf("%d of %d", row.passed, len(pack.Cases)), row.spread(), row.against(byDefault),
			fmt.Sprintf("%d of %d", row.firstTries, len(pack.Cases)*r.draws), fmt.Sprint(row.recorded),
			fmt.Sprintf("%d of %d", row.rowsHeld, row.rows), row.medianTime, row.lastAnswer)
	}
	fmt.Fprintf(out, "\n**Tier: %s.** Default by `%s`: %s. %s\n", s.Tier, filepath.Base(lineup.Path), rows[0].Profile, beside(rows[0].Profile, byDefault, scored))
	r.writeFailures(out, pack, scored)
}

func writeHeader(out *strings.Builder, cells ...string) {
	writeCells(out, cells...)
	out.WriteString("|" + strings.Repeat("---|", len(cells)) + "\n")
}

func writeCells(out *strings.Builder, cells ...string) {
	for _, cell := range cells {
		out.WriteString("| " + strings.ReplaceAll(cell, "|", `\|`) + " ")
	}
	out.WriteString("|\n")
}

// beside says which profiles hold against the default one, and whether one of another maker does.
func beside(name string, byDefault *pageRow, rows []*pageRow) string {
	const line = "Profiles that hold beside it: %s. Holds on another maker's model: %s."
	if byDefault == nil {
		unknown := "not known, " + name + " has not been run on this form"
		return fmt.Sprintf(line, unknown, unknown)
	}
	others := slices.DeleteFunc(slices.Clone(rows), func(row *pageRow) bool { return row == byDefault })
	var holding, otherHolds, otherShort []string
	for _, row := range others {
		isOther := row.Maker != byDefault.Maker
		switch {
		case row.isHolding(byDefault):
			holding = append(holding, row.Profile)
			if isOther {
				otherHolds = append(otherHolds, fmt.Sprintf("%s holds: %s against %s", row.Profile, row.spread(), byDefault.spread()))
			}
		case isOther:
			otherShort = append(otherShort, fmt.Sprintf("%s falls short: best draw %d, the default's worst %d", row.Profile, row.best, byDefault.worst))
		}
	}
	besideIt := strings.Join(holding, ", ")
	switch {
	case len(others) == 0:
		besideIt = "none ranked yet"
	case len(holding) == 0:
		besideIt = "none"
	}
	other := "not known, no other maker's model has been run on this form"
	switch {
	case len(otherHolds) > 0:
		other = "yes (" + strings.Join(otherHolds, "; ") + ")"
	case len(otherShort) > 0:
		other = "no (" + strings.Join(otherShort, "; ") + ")"
	}
	return fmt.Sprintf(line, besideIt, other)
}

func (r *Ranking) writeFailures(out *strings.Builder, pack *step.Pack, rows []*pageRow) {
	out.WriteString("\n**Cases a profile fails** in one draw or more:")
	isNone := true
	for i, c := range pack.Cases {
		var failing []string
		for _, row := range rows {
			if row.passes[i] < r.draws {
				failing = append(failing, fmt.Sprintf("%s %d of %d", row.Profile, row.passes[i], r.draws))
			}
		}
		if failing == nil {
			continue
		}
		if isNone {
			out.WriteString("\n\n| Case | Draws passed |\n|---|---|\n")
			isNone = false
		}
		writeCells(out, c.Name, strings.Join(failing, ", "))
	}
	if isNone {
		out.WriteString(" none.\n")
	}
}

func (r *pageRow) isHolding(byDefault *pageRow) bool { return r.best >= byDefault.worst }

func (r *pageRow) against(byDefault *pageRow) string {
	switch {
	case byDefault == nil:
		return "not known"
	case r == byDefault:
		return "the default"
	case r.isHolding(byDefault):
		return "holds"
	default:
		return "falls short"
	}
}

func (r *pageRow) spread() string { return fmt.Sprintf("%d–%d", r.worst, r.best) }

// isMost leaves a tie out: a case that passes in half of the draws does not pass.
func isMost(n, draws int) bool { return 2*n > draws }

func (r *ranked) score(draws int) *pageRow {
	row := &pageRow{}
	inDraw := make([]int, draws)
	for i := range r.pack.Cases {
		passes := 0
		held := make([]int, len(r.pack.Cases[i].Rows()))
		for draw := range draws {
			line := &r.lines[i*draws+draw]
			if *line.Passed {
				passes++
				inDraw[draw]++
			}
			for n, holds := range line.holds {
				if holds {
					held[n]++
				}
			}
			if line.Error == "" && len(line.Answers) == 1 {
				row.firstTries++
			}
			row.recorded += len(line.RecordedFaults)
		}
		row.passes = append(row.passes, passes)
		if isMost(passes, draws) {
			row.passed++
		}
		row.rows += len(held)
		for _, n := range held {
			if isMost(n, draws) {
				row.rowsHeld++
			}
		}
	}
	row.worst, row.best = slices.Min(inDraw), slices.Max(inDraw)
	row.measure(r.lines)
	return row
}

// measure reads what the calls themselves reported and took.
func (r *pageRow) measure(lines []rankLine) {
	var reported []string
	var times []int64
	var last time.Time
	for i := range lines {
		for j := range lines[i].Answers {
			a := &lines[i].Answers[j]
			model := a.ReportedModel
			if model == "" {
				model = "not reported"
			}
			if !slices.Contains(reported, model) {
				reported = append(reported, model)
			}
			times = append(times, a.latencyMs)
			if a.arrivedAt.After(last) {
				last = a.arrivedAt
			}
		}
	}
	slices.Sort(reported)
	r.reported, r.lastAnswer = strings.Join(reported, ", "), last.Format(time.DateOnly)
	slices.Sort(times)
	r.medianTime = seconds((times[(len(times)-1)/2] + times[len(times)/2]) / 2)
}

func seconds(ms int64) string {
	if ms < 1000 {
		return "under 1 s"
	}
	return fmt.Sprintf("%.0f s", float64(ms)/1000)
}

func dataOf(pack *step.Pack) string {
	var kinds []string
	for _, c := range pack.Cases {
		if !slices.Contains(kinds, c.Data) {
			kinds = append(kinds, c.Data)
		}
	}
	slices.Sort(kinds)
	return strings.Join(kinds, " and ")
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
